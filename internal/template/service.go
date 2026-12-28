package template

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"reflect"
	"strings"
	"sync"
	"time"

	"csgclaw/internal/agentworkspace"
	"csgclaw/internal/apitypes"
	"csgclaw/internal/config"
)

var (
	ErrStoreFactoryRequired   = errors.New("hub store factory is required")
	ErrRegistryNotFound       = errors.New("hub registry not found")
	ErrRegistryNotReadable    = errors.New("hub registry is not readable")
	ErrRegistryNotWritable    = errors.New("hub registry is not writable")
	ErrTemplateVersionChanged = errors.New("template version changed")
	ErrRegistryNotDeletable   = errors.New("hub registry is not deletable")
)

const templateIDNamespaceSeparator = "."

type Store interface {
	List(ctx context.Context) ([]Template, error)
	Get(ctx context.Context, id string) (Template, error)
	FetchWorkspace(ctx context.Context, id string) (WorkspaceRef, error)
	Publish(ctx context.Context, spec PublishSpec) (Template, error)
	Delete(ctx context.Context, id string) error
}

type WorkspaceBrowser interface {
	ListWorkspace(ctx context.Context, id, workspacePath string) (apitypes.WorkspaceListing, error)
	ReadWorkspaceFile(ctx context.Context, id, workspacePath string) (apitypes.WorkspaceFile, error)
}

type WorkspaceWriter interface {
	WriteWorkspaceFile(ctx context.Context, id, workspacePath, content string) error
}

type StoreFactory func(cfg config.HubRegistryConfig) (Store, error)

type Service struct {
	defaultRegistry        string
	defaultPublishRegistry string
	stores                 map[string]configuredStore
	order                  []string
}

type configuredStore struct {
	ref     RegistryRef
	baseURL string
	store   Store
}

type ServiceOption func(*Service)

func NewService(cfg config.HubConfig, factory StoreFactory, options ...ServiceOption) (*Service, error) {
	if factory == nil {
		return nil, ErrStoreFactoryRequired
	}

	resolved := cfg.Resolved()
	svc := &Service{
		defaultRegistry:        resolved.DefaultRegistry,
		defaultPublishRegistry: resolved.DefaultPublishRegistry,
		stores:                 make(map[string]configuredStore, len(resolved.Registries)),
		order:                  make([]string, 0, len(resolved.Registries)),
	}
	for _, option := range options {
		if option != nil {
			option(svc)
		}
	}

	for _, registry := range resolved.Registries {
		if !registry.Enabled {
			continue
		}
		store, err := factory(registry)
		if err != nil {
			return nil, fmt.Errorf("create hub store %q: %w", registry.Name, err)
		}
		svc.stores[registry.Name] = configuredStore{
			ref: RegistryRef{
				Name: registry.Name,
				Kind: normalizeRegistryKind(registry.Kind),
			},
			baseURL: strings.TrimRight(strings.TrimSpace(registry.URL), "/"),
			store:   store,
		}
		svc.order = append(svc.order, registry.Name)
	}

	return svc, nil
}

func (s *Service) List(ctx context.Context) ([]Template, error) {
	return s.list(ctx, "", false)
}

// ListLocal returns disk-backed templates without waiting for community requests.
func (s *Service) ListLocal(ctx context.Context) ([]Template, error) {
	return s.list(ctx, "local", false)
}

// ListRemote loads only community registries for background refreshes.
func (s *Service) ListRemote(ctx context.Context) ([]Template, error) {
	return s.list(ctx, "remote", false)
}

// ListRemoteOfficialAndOwned loads only the template groups used by the agent overview.
func (s *Service) ListRemoteOfficialAndOwned(ctx context.Context) ([]Template, error) {
	return s.list(ctx, "remote", true)
}

func (s *Service) list(ctx context.Context, scope string, officialAndOwned bool) ([]Template, error) {
	var out []Template
	var listErrs []error
	for _, name := range s.order {
		cfgStore, ok := s.stores[name]
		if !ok || !isReadableKind(cfgStore.ref.Kind) || (scope == "local" && cfgStore.ref.Kind == RegistryKindRemote) || (scope == "remote" && cfgStore.ref.Kind != RegistryKindRemote) {
			continue
		}
		var items []Template
		var err error
		if filtered, ok := cfgStore.store.(interface {
			ListOfficialAndOwned(context.Context) ([]Template, error)
		}); ok && officialAndOwned {
			items, err = filtered.ListOfficialAndOwned(ctx)
		} else {
			items, err = cfgStore.store.List(ctx)
		}
		if err != nil {
			listErr := fmt.Errorf("list hub registry %q: %w", name, err)
			listErrs = append(listErrs, listErr)
			slog.Warn("hub registry list failed", "registry", name, "kind", cfgStore.ref.Kind, "error", err)
			continue
		}
		for _, item := range items {
			out = append(out, decorateTemplate(cfgStore, item))
		}
	}
	if len(listErrs) > 0 {
		joined := errors.Join(listErrs...)
		if len(out) == 0 {
			return nil, joined
		}
		slog.Warn("hub list returned partial results", "template_count", len(out), "error", joined)
	}
	return out, nil
}

func (s *Service) Get(ctx context.Context, id string) (Template, error) {
	cfgStore, templateID, err := s.resolveRead(id)
	if err != nil {
		return Template{}, err
	}
	item, err := cfgStore.store.Get(ctx, templateID)
	if err != nil {
		return Template{}, fmt.Errorf("get hub template %q from %q: %w", templateID, cfgStore.ref.Name, err)
	}
	return decorateTemplate(cfgStore, item), nil
}

func (s *Service) FetchWorkspace(ctx context.Context, id string) (WorkspaceRef, error) {
	cfgStore, templateID, err := s.resolveRead(id)
	if err != nil {
		return WorkspaceRef{}, err
	}
	workspace, err := cfgStore.store.FetchWorkspace(ctx, templateID)
	if err != nil {
		return WorkspaceRef{}, fmt.Errorf("fetch hub workspace %q from %q: %w", templateID, cfgStore.ref.Name, err)
	}
	return workspace, nil
}

// FetchTeamWorkspace rejects a different snapshot if the active template changed
// between the metadata lookup and the workspace copy or remote archive download.
func (s *Service) FetchTeamWorkspace(ctx context.Context, item Template) (WorkspaceRef, error) {
	if item.Source.Kind == RegistryKindLocal {
		localTemplateReplaceMu.Lock()
		defer localTemplateReplaceMu.Unlock()
	}
	workspace, err := s.FetchWorkspace(ctx, item.ID)
	if err != nil {
		return WorkspaceRef{}, err
	}
	if manifest := workspace.teamManifest; manifest != nil {
		revision := manifest.Revision
		if item.Source.Kind == RegistryKindLocal {
			revision = max(1, revision)
		}
		updatedAt, err := parseManifestUpdatedAt(manifest.UpdatedAt)
		if err == nil && (updatedAt.IsZero() || updatedAt.Equal(item.UpdatedAt)) &&
			strings.TrimSpace(manifest.UID) == item.UID && revision == item.Revision &&
			reflect.DeepEqual(manifest.Team, item.Team) {
			return workspace, nil
		}
	}
	if workspace.Temporary && workspace.Path != "" {
		_ = os.RemoveAll(workspace.Path)
	}
	return WorkspaceRef{}, ErrTemplateVersionChanged
}

func (s *Service) ListWorkspace(ctx context.Context, id, workspacePath string) (apitypes.WorkspaceListing, error) {
	cfgStore, templateID, err := s.resolveRead(id)
	if err != nil {
		return apitypes.WorkspaceListing{}, err
	}
	if browser, ok := cfgStore.store.(WorkspaceBrowser); ok {
		return browser.ListWorkspace(ctx, templateID, workspacePath)
	}
	workspace, err := cfgStore.store.FetchWorkspace(ctx, templateID)
	if err != nil {
		return apitypes.WorkspaceListing{}, err
	}
	if normalizeRegistryKind(cfgStore.ref.Kind) != RegistryKindLocal {
		defer func() { _ = os.RemoveAll(workspace.Path) }()
	}
	if strings.TrimSpace(workspace.Path) == "" {
		if strings.TrimSpace(workspacePath) == "" {
			return apitypes.WorkspaceListing{Kind: WorkspaceKindDir}, nil
		}
		return apitypes.WorkspaceListing{}, ErrWorkspaceDirRequired
	}
	return agentworkspace.ListDirectory(workspace.Path, workspacePath)
}

func (s *Service) ReadWorkspaceFile(ctx context.Context, id, workspacePath string) (apitypes.WorkspaceFile, error) {
	cfgStore, templateID, err := s.resolveRead(id)
	if err != nil {
		return apitypes.WorkspaceFile{}, err
	}
	if browser, ok := cfgStore.store.(WorkspaceBrowser); ok {
		return browser.ReadWorkspaceFile(ctx, templateID, workspacePath)
	}
	workspace, err := cfgStore.store.FetchWorkspace(ctx, templateID)
	if err != nil {
		return apitypes.WorkspaceFile{}, err
	}
	if normalizeRegistryKind(cfgStore.ref.Kind) != RegistryKindLocal {
		defer func() { _ = os.RemoveAll(workspace.Path) }()
	}
	if strings.TrimSpace(workspace.Path) == "" {
		return apitypes.WorkspaceFile{}, ErrWorkspaceDirRequired
	}
	return agentworkspace.ReadFile(workspace.Path, workspacePath)
}

func (s *Service) WriteWorkspaceFile(ctx context.Context, id, workspacePath, content string) error {
	cfgStore, templateID, err := s.resolveRead(id)
	if err != nil {
		return err
	}
	if normalizeRegistryKind(cfgStore.ref.Kind) != RegistryKindLocal {
		return ErrRegistryNotWritable
	}
	writer, ok := cfgStore.store.(WorkspaceWriter)
	if !ok {
		return ErrRegistryNotWritable
	}
	return writer.WriteWorkspaceFile(ctx, templateID, workspacePath, content)
}

func (s *Service) Publish(ctx context.Context, spec PublishSpec) (Template, error) {
	target := strings.TrimSpace(spec.Registry)
	if target == "" {
		target = s.defaultPublishRegistry
	}
	cfgStore, ok := s.stores[target]
	if !ok {
		return Template{}, fmt.Errorf("%w: %s", ErrRegistryNotFound, target)
	}
	if !isWritableKind(cfgStore.ref.Kind) {
		return Template{}, fmt.Errorf("%w: %s", ErrRegistryNotWritable, target)
	}

	spec.Registry = cfgStore.ref.Name
	item, err := cfgStore.store.Publish(ctx, spec)
	if err != nil {
		return Template{}, fmt.Errorf("publish hub template to %q: %w", cfgStore.ref.Name, err)
	}
	return decorateTemplate(cfgStore, item), nil
}

func (s *Service) PublishTemplate(ctx context.Context, id, registry string, includeMemory bool, expectedRevision ...int) (Template, error) {
	templatePublicationMu.Lock()
	defer templatePublicationMu.Unlock()
	// Freeze metadata and workspace under the same lock used by local commits.
	// The network upload runs after the independent workspace has been materialized.
	item, workspace, err := func() (Template, WorkspaceRef, error) {
		if local, rawID, localErr := s.localVersionStore(id); localErr == nil {
			localTemplateReplaceMu.Lock()
			defer localTemplateReplaceMu.Unlock()
			if err := local.ensureIdentityLocked(rawID); err != nil {
				return Template{}, WorkspaceRef{}, err
			}
		}
		item, err := s.Get(ctx, id)
		if err != nil {
			return Template{}, WorkspaceRef{}, err
		}
		if len(expectedRevision) > 0 && item.Revision != expectedRevision[0] {
			return Template{}, WorkspaceRef{}, ErrTemplateVersionChanged
		}
		workspace, err := s.FetchWorkspace(ctx, id)
		return item, workspace, err
	}()
	if err != nil {
		return Template{}, err
	}
	if workspace.Temporary && strings.TrimSpace(workspace.Path) != "" {
		defer func() { _ = os.RemoveAll(workspace.Path) }()
	}
	if !includeMemory {
		workspace.MemoryPath = ""
	}
	var mcpServers map[string]any
	if raw := strings.TrimSpace(workspace.MCPServersJSON); raw != "" {
		if err := json.Unmarshal([]byte(raw), &mcpServers); err != nil {
			return Template{}, fmt.Errorf("decode hub template MCP servers: %w", err)
		}
	}
	target := registry
	if target == "" {
		target = s.defaultPublishRegistry
	}
	remotePath := ""
	targetStore, found := s.stores[target]
	if found {
		if remote, ok := targetStore.store.(*RemoteStore); ok {
			for _, publication := range item.Publications {
				if publication.Site == remote.hubBaseURL && publication.Namespace == remote.username {
					remotePath = publication.TemplateID
					break
				}
			}
		}
	}
	published, err := s.Publish(ctx, PublishSpec{
		TemplateType:   item.TemplateType,
		Team:           cloneTeamTemplate(item.Team),
		ReplaceRemote:  item.Source.Kind == RegistryKindLocal,
		RemotePath:     remotePath,
		Registry:       registry,
		IncludeMemory:  includeMemory,
		ID:             item.Name,
		UID:            item.UID,
		Revision:       item.Revision,
		Name:           item.Name,
		Avatar:         item.Avatar,
		DisplayName:    item.DisplayName,
		Description:    item.Description,
		RuntimeKind:    item.RuntimeKind,
		Version:        item.Version,
		Image:          item.Image,
		ImageEnv:       append([]apitypes.ImageEnvContract(nil), item.ImageEnv...),
		RuntimeOptions: cloneTemplateRuntimeOptions(item.RuntimeOptions),
		ModelConfig:    item.ModelConfig,
		WorkspaceRef:   workspace,
		MCPServers:     mcpServers,
		UpdatedAt:      item.UpdatedAt,
	})
	if err != nil {
		return Template{}, err
	}
	if found {
		if remote, ok := targetStore.store.(*RemoteStore); ok {
			if local, rawID, localErr := s.localVersionStore(id); localErr == nil {
				if err := local.recordPublication(ctx, rawID, item.UID, apitypes.TemplatePublication{Site: remote.hubBaseURL, Namespace: remote.username, TemplateID: published.ID, Revision: item.Revision, PublishedAt: time.Now().UTC()}); err != nil {
					return Template{}, fmt.Errorf("cloud template published but local association could not be saved: %w", err)
				}
			}
		}
	}
	return published, nil
}

func (s *Service) Delete(ctx context.Context, id string) error {
	cfgStore, templateID, err := s.resolveRead(id)
	if err != nil {
		return err
	}
	if normalizeRegistryKind(cfgStore.ref.Kind) != RegistryKindLocal {
		return fmt.Errorf("%w: %s", ErrRegistryNotDeletable, cfgStore.ref.Name)
	}
	if err := cfgStore.store.Delete(ctx, templateID); err != nil {
		return fmt.Errorf("delete hub template %q from %q: %w", templateID, cfgStore.ref.Name, err)
	}
	return nil
}

func (s *Service) resolveRead(id string) (configuredStore, string, error) {
	registryName, templateID := s.splitTemplateRef(id)
	if registryName == "" {
		registryName = s.defaultRegistry
		if strings.Contains(templateID, "/") {
			if cfgStore, ok := s.stores[config.DefaultOfficialHubRegistryName]; ok &&
				normalizeRegistryKind(cfgStore.ref.Kind) == RegistryKindRemote {
				registryName = config.DefaultOfficialHubRegistryName
			}
		}
	}
	cfgStore, ok := s.stores[registryName]
	if !ok {
		return configuredStore{}, "", fmt.Errorf("%w: %s", ErrRegistryNotFound, registryName)
	}
	if !isReadableKind(cfgStore.ref.Kind) {
		return configuredStore{}, "", fmt.Errorf("%w: %s", ErrRegistryNotReadable, registryName)
	}
	return cfgStore, templateID, nil
}
func decorateTemplate(cfgStore configuredStore, item Template) Template {
	item.Source = cfgStore.ref
	templateID := localTemplateID(cfgStore.ref.Name, item)
	if normalizeRegistryKind(cfgStore.ref.Kind) == RegistryKindRemote {
		item.ID = templateID
	} else {
		item.ID = namespacedTemplateID(cfgStore.ref.Name, templateID)
	}
	return item
}

func localTemplateID(registryName string, item Template) string {
	id := strings.TrimSpace(item.ID)
	if id == "" {
		id = strings.TrimSpace(item.Name)
	}
	registryName = strings.TrimSpace(registryName)
	for _, prefix := range []string{registryName + templateIDNamespaceSeparator, registryName + "/"} {
		if registryName != "" && strings.HasPrefix(id, prefix) {
			return strings.TrimPrefix(id, prefix)
		}
	}
	return id
}

func (s *Service) splitTemplateRef(id string) (string, string) {
	id = strings.TrimSpace(id)
	if id == "" {
		return "", ""
	}
	var (
		matchRegistry string
		matchTemplate string
	)
	for registryName := range s.stores {
		registryName = strings.TrimSpace(registryName)
		if registryName == "" {
			continue
		}
		prefix := registryName + templateIDNamespaceSeparator
		if !strings.HasPrefix(id, prefix) {
			continue
		}
		templateID := strings.TrimSpace(strings.TrimPrefix(id, prefix))
		if templateID == "" {
			continue
		}
		if len(registryName) > len(matchRegistry) {
			matchRegistry = registryName
			matchTemplate = templateID
		}
	}
	if matchRegistry == "" {
		return "", id
	}
	return matchRegistry, matchTemplate
}

func namespacedTemplateID(registryName, templateID string) string {
	registryName = strings.TrimSpace(registryName)
	templateID = strings.TrimSpace(templateID)
	if registryName == "" {
		return templateID
	}
	if templateID == "" {
		return registryName + templateIDNamespaceSeparator
	}
	return registryName + templateIDNamespaceSeparator + templateID
}

func normalizeRegistryKind(kind string) string {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case RegistryKindBuiltin:
		return RegistryKindBuiltin
	case RegistryKindLocal:
		return RegistryKindLocal
	case RegistryKindRemote:
		return RegistryKindRemote
	default:
		return strings.ToLower(strings.TrimSpace(kind))
	}
}

func isReadableKind(kind string) bool {
	switch normalizeRegistryKind(kind) {
	case RegistryKindBuiltin, RegistryKindLocal, RegistryKindRemote:
		return true
	default:
		return false
	}
}

func isWritableKind(kind string) bool {
	switch normalizeRegistryKind(kind) {
	case RegistryKindLocal, RegistryKindRemote:
		return true
	default:
		return false
	}
}

// ReplaceLocal refreshes only an explicitly identified local snapshot.
func (s *Service) ReplaceLocal(ctx context.Context, id string, spec PublishSpec) (Template, error) {
	store, templateID, err := s.resolveRead(id)
	if err != nil {
		return Template{}, err
	}
	if store.ref.Kind != RegistryKindLocal || spec.Registry != store.ref.Name {
		return Template{}, fmt.Errorf("only local templates in the requested registry can be replaced")
	}
	replacer, ok := store.store.(interface {
		Replace(context.Context, string, PublishSpec) (Template, error)
	})
	if !ok {
		return Template{}, ErrRegistryNotWritable
	}
	item, err := replacer.Replace(ctx, templateID, spec)
	if err != nil {
		return Template{}, err
	}
	return decorateTemplate(store, item), nil
}

var templatePublicationMu sync.Mutex
