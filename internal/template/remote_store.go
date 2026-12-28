package template

import (
	"archive/zip"
	"bytes"
	"context"
	"csgclaw/internal/migrations/retiredclaws"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"csgclaw/internal/apitypes"

	toml "github.com/pelletier/go-toml/v2"
)

const (
	defaultRemoteHTTPTimeout  = 60 * time.Second
	defaultRemoteMaxJSONBytes = 4 * 1024 * 1024
	defaultRemoteMaxFileBytes = 50 * 1024 * 1024
	// Allow a full publishable snapshot plus repository files and ZIP overhead.
	defaultRemoteMaxWorkspaceBytes      = 128 * 1024 * 1024
	officialTemplateNamespace           = "agentichub"
	remoteManifestFileName              = "agent.toml"
	remoteAgentTemplatesPerPage         = 100
	remoteAgentTemplatesFallbackPerPage = 20
	remoteCommunityTemplateType         = "csgclaw"
)

var errRemoteResponseTooLarge = errors.New("remote hub response exceeds size limit")

type RemoteStore struct {
	hubBaseURL     string
	contentBaseURL string
	token          string
	username       string
	httpClient     *http.Client
	maxJSON        int64
	maxWorkspace   int64
}

// RemoteAPIError preserves the stable error contract returned by the Hub API.
type RemoteAPIError struct {
	StatusCode int
	Code       string
	Message    string
	Path       string
	Cause      error
}

func (e *RemoteAPIError) Error() string {
	if e == nil {
		return ""
	}
	if e.Code != "" && e.Message != "" {
		return fmt.Sprintf("remote hub request failed with status %d: %s: %s", e.StatusCode, e.Code, e.Message)
	}
	if e.Code != "" {
		return fmt.Sprintf("remote hub request failed with status %d: %s", e.StatusCode, e.Code)
	}
	return fmt.Sprintf("remote hub request failed with status %d: %s", e.StatusCode, e.Message)
}

func (e *RemoteAPIError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Cause
}

func RemoteAPIErrorCode(err error) string {
	var remoteErr *RemoteAPIError
	if errors.As(err, &remoteErr) {
		return strings.TrimSpace(remoteErr.Code)
	}
	return ""
}

type remoteCodeListResponse struct {
	Data  []remoteCodeRepository `json:"data"`
	Total int                    `json:"total"`
}

type remoteAgentTemplateListResponse struct {
	Data  []remoteAgentTemplate `json:"data"`
	Total int                   `json:"total"`
}

type remoteAgentTemplate struct {
	Recommended bool                        `json:"recommended"`
	ID          int64                       `json:"id"`
	Type        string                      `json:"type"`
	Name        string                      `json:"name"`
	Description string                      `json:"description"`
	Public      bool                        `json:"public"`
	Metadata    remoteAgentTemplateMetadata `json:"metadata"`
	UpdatedAt   time.Time                   `json:"updated_at"`
}

type remoteAgentTemplateMetadata struct {
	RepoPath       string                        `json:"repo_path"`
	SensitiveCheck *remoteTemplateSensitiveCheck `json:"sensitive_check"`
	AgentFile      json.RawMessage               `json:"agent_file"`
}

// remoteAgentFile mirrors the agent_file projection returned in the catalog.
// The catalog is a list-time summary; the manifest remains the source of truth
// for the detail page.
type remoteAgentFile struct {
	TemplateType   string                        `json:"template_type"`
	Team           *TeamTemplate                 `json:"team"`
	UID            string                        `json:"template_uid"`
	Revision       int                           `json:"revision"`
	SchemaVersion  string                        `json:"schema_version"`
	Name           string                        `json:"name"`
	Avatar         string                        `json:"avatar"`
	DisplayName    string                        `json:"display_name"`
	Description    string                        `json:"description"`
	RuntimeKind    string                        `json:"runtime_kind"`
	Version        string                        `json:"version"`
	Image          remoteAgentFileImage          `json:"image"`
	RuntimeOptions map[string]any                `json:"runtime_options"`
	ModelConfig    *apitypes.TemplateModelConfig `json:"model_config"`
	UpdatedAt      string                        `json:"updated_at"`
}

type remoteAgentFileImage struct {
	Ref string                      `json:"ref"`
	Env []apitypes.ImageEnvContract `json:"env"`
}

type remoteTemplateSensitiveCheck struct {
	Status         string                                `json:"status"`
	FailureDetails []remoteTemplateSensitiveCheckFailure `json:"failure_details"`
}

type remoteTemplateSensitiveCheckFailure struct {
	Path    string `json:"path"`
	Status  string `json:"status"`
	Message string `json:"message"`
}

type remoteCodeResponse struct {
	Data remoteCodeRepository `json:"data"`
}

type remoteCreateCodeRequest struct {
	Namespace     string `json:"namespace"`
	Name          string `json:"name"`
	Nickname      string `json:"nickname"`
	Description   string `json:"description"`
	Private       bool   `json:"private"`
	DefaultBranch string `json:"default_branch"`
	Type          string `json:"type"`
	CodeFile      string `json:"code_file,omitempty"`
}

type remoteUpdateCodeRequest struct {
	Nickname string `json:"nickname"`
}

type remoteCodeRepository struct {
	Recommended   bool              `json:"-"`
	Name          string            `json:"name"`
	Nickname      string            `json:"nickname"`
	Description   string            `json:"description"`
	Path          string            `json:"path"`
	DefaultBranch string            `json:"default_branch"`
	UpdatedAt     time.Time         `json:"updated_at"`
	Metadata      *TemplateMetadata `json:"-"`
}

type remoteTreeResponse struct {
	Data remoteTreeData `json:"data"`
}

type remoteTreeData struct {
	Files  []remoteTreeEntry `json:"Files"`
	Cursor string            `json:"Cursor"`
}

type remoteTreeEntry struct {
	Name string `json:"name"`
	Type string `json:"type"`
	Path string `json:"path"`
	Size int64  `json:"size"`
	SHA  string `json:"sha"`
}

type remoteBlobResponse struct {
	Data remoteBlob `json:"data"`
}

type remoteBlob struct {
	Path    string `json:"path"`
	Content string `json:"content"`
}

func NewRemoteStore(baseURL, token string) *RemoteStore {
	hubBaseURL := strings.TrimSpace(strings.TrimRight(baseURL, "/"))
	return &RemoteStore{
		hubBaseURL:     hubBaseURL,
		contentBaseURL: hubBaseURL,
		token:          strings.TrimSpace(token),
		httpClient: &http.Client{
			Timeout: defaultRemoteHTTPTimeout,
		},
		maxJSON:      defaultRemoteMaxJSONBytes,
		maxWorkspace: defaultRemoteMaxWorkspaceBytes,
	}
}

func NewAuthenticatedRemoteStore(baseURL, token, username string) *RemoteStore {
	store := NewRemoteStore(baseURL, token)
	store.username = strings.TrimSpace(username)
	return store
}

var errInvalidRemoteTemplate = errors.New("invalid remote template")

func (s *RemoteStore) List(ctx context.Context) ([]Template, error) {
	return s.list(ctx, false)
}

// ListOfficialAndOwned skips unrelated repositories before loading their manifests.
func (s *RemoteStore) ListOfficialAndOwned(ctx context.Context) ([]Template, error) {
	return s.list(ctx, true)
}

func (s *RemoteStore) list(ctx context.Context, officialAndOwned bool) ([]Template, error) {
	repositories := make([]remoteCodeRepository, 0)
	agentFiles := make(map[string]*remoteAgentFile)
	seen := make(map[string]int)
	agentTemplates, err := s.listAgentTemplates(ctx)
	if err != nil {
		if !errors.Is(err, ErrTemplateNotFound) || len(agentTemplates) != 0 {
			return nil, err
		}
		// Older Hub deployments do not expose the agent template catalog.
		var legacy remoteCodeListResponse
		if err := s.getJSON(ctx, s.templatesURL(), &legacy); err != nil {
			return nil, err
		}
		repositories = appendRemoteTemplateRepositories(repositories, seen, legacy.Data)
	}
	for _, item := range agentTemplates {
		if !strings.EqualFold(strings.TrimSpace(item.Type), remoteCommunityTemplateType) {
			continue
		}
		id, err := normalizeRemoteTemplateID(item.Metadata.RepoPath)
		if err != nil {
			slog.Warn("skip invalid remote hub template path", "path", item.Metadata.RepoPath, "error", err)
			continue
		}
		agentFile, err := parseRemoteAgentFile(item.Metadata.AgentFile)
		if err != nil {
			slog.Warn("ignore invalid remote hub agent_file", "id", id, "error", err)
		} else if agentFile != nil {
			agentFiles[id] = agentFile
		}
		repositories = appendRemoteTemplateRepositories(repositories, seen, []remoteCodeRepository{{
			Name:        strings.TrimSpace(item.Name),
			Nickname:    strings.TrimSpace(item.Name),
			Description: strings.TrimSpace(item.Description),
			Path:        strings.TrimSpace(item.Metadata.RepoPath),
			UpdatedAt:   item.UpdatedAt,
			Metadata:    remoteTemplateMetadata(item.Metadata),
			Recommended: item.Recommended,
		}})
	}

	items := make([]Template, 0, len(repositories))
	for _, repository := range repositories {
		id, err := normalizeRemoteTemplateID(repository.Path)
		if err != nil {
			slog.Warn("skip invalid remote hub template path", "path", repository.Path, "error", err)
			continue
		}
		if officialAndOwned {
			namespace := strings.SplitN(id, "/", 2)[0]
			if !strings.EqualFold(namespace, officialTemplateNamespace) &&
				(s.username == "" || !strings.EqualFold(namespace, s.username)) {
				continue
			}
		}
		if agentFile := agentFiles[id]; agentFile != nil {
			item, err := s.templateFromCatalog(id, repository, agentFile)
			if err == nil {
				items = append(items, item)
				continue
			}
			slog.Warn("fall back to remote hub manifest after catalog summary failure", "id", id, "error", err)
		}
		item, err := s.getTemplate(ctx, id, repository)
		if err != nil {
			if !errors.Is(err, errInvalidRemoteTemplate) && !errors.Is(err, ErrTemplateNotFound) {
				return nil, fmt.Errorf("load remote template %q: %w", id, err)
			}
			slog.Warn("skip invalid remote hub template", "id", id, "error", err)
			continue
		}
		items = append(items, item)
	}
	return items, nil
}

func parseRemoteAgentFile(raw json.RawMessage) (*remoteAgentFile, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil
	}
	var file remoteAgentFile
	if err := json.Unmarshal(raw, &file); err != nil {
		return nil, err
	}
	return &file, nil
}

func (s *RemoteStore) templateFromCatalog(id string, repository remoteCodeRepository, file *remoteAgentFile) (Template, error) {
	// Compare catalog and detail using the same manifest clock, including after a rollback.
	updatedAt, err := parseManifestUpdatedAt(file.UpdatedAt)
	if err != nil {
		return Template{}, fmt.Errorf("%w: validate catalog updated_at: %w", errInvalidRemoteTemplate, err)
	}
	if updatedAt.IsZero() {
		updatedAt = repository.UpdatedAt
	}
	if strings.EqualFold(strings.TrimSpace(file.TemplateType), TemplateTypeTeam) {
		if err := validateTeamTemplate(file.Team); err != nil {
			return Template{}, fmt.Errorf("%w: validate catalog team template: %w", errInvalidRemoteTemplate, err)
		}
		return Template{
			TemplateType: TemplateTypeTeam,
			Team:         cloneTeamTemplate(file.Team),
			ID:           remoteTemplateName(id),
			UID:          strings.TrimSpace(file.UID),
			Revision:     file.Revision,
			Version:      strings.TrimSpace(file.Version),
			Namespace:    strings.SplitN(id, "/", 2)[0],
			Name:         firstNonEmptyTemplateValue(file.Name, remoteTemplateName(id), repository.Nickname, repository.Name),
			DisplayName:  firstNonEmptyTemplateValue(file.DisplayName, file.Name, remoteTemplateName(id)),
			Description:  firstNonEmptyTemplateValue(file.Description, repository.Description),
			Metadata:     repository.Metadata,
			Recommended:  repository.Recommended,
			WorkspaceRef: WorkspaceRef{Kind: WorkspaceKindDir},
			UpdatedAt:    updatedAt,
		}, nil
	}
	runtimeKind := normalizeTemplateRuntimeKind(file.RuntimeKind)
	if !isSupportedTemplateRuntimeKind(runtimeKind) {
		return Template{}, fmt.Errorf("%w: unsupported runtime kind %q", errInvalidRemoteTemplate, file.RuntimeKind)
	}
	runtimeOptions, err := normalizeTemplateRuntimeOptions(runtimeKind, file.RuntimeOptions)
	if err != nil {
		return Template{}, fmt.Errorf("%w: validate catalog runtime options: %w", errInvalidRemoteTemplate, err)
	}
	modelConfig, err := normalizeTemplateModelConfig(file.ModelConfig)
	if err != nil {
		return Template{}, fmt.Errorf("%w: validate catalog model config: %w", errInvalidRemoteTemplate, err)
	}
	imageEnv, err := normalizeRemoteAgentImageEnv(file.Image.Env)
	if err != nil {
		return Template{}, fmt.Errorf("%w: validate catalog image env: %w", errInvalidRemoteTemplate, err)
	}
	name := firstNonEmptyTemplateValue(file.Name, remoteTemplateName(id), repository.Nickname, repository.Name)
	displayName := firstNonEmptyTemplateValue(file.DisplayName, file.Name, remoteTemplateName(id))
	description := firstNonEmptyTemplateValue(file.Description, repository.Description)
	return Template{
		TemplateType:   TemplateTypeAgent,
		ID:             remoteTemplateName(id),
		Namespace:      strings.SplitN(id, "/", 2)[0],
		Avatar:         strings.TrimSpace(file.Avatar),
		Name:           name,
		DisplayName:    displayName,
		Description:    description,
		Role:           TemplateRoleWorker,
		RuntimeKind:    runtimeKind,
		Version:        strings.TrimSpace(file.Version),
		UID:            strings.TrimSpace(file.UID),
		Revision:       file.Revision,
		Image:          strings.TrimSpace(file.Image.Ref),
		ImageEnv:       imageEnv,
		RuntimeOptions: runtimeOptions,
		ModelConfig:    modelConfig,
		Metadata:       repository.Metadata,
		Recommended:    repository.Recommended,
		WorkspaceRef:   WorkspaceRef{Kind: WorkspaceKindDir},
		UpdatedAt:      updatedAt,
	}, nil
}

func normalizeRemoteAgentImageEnv(items []apitypes.ImageEnvContract) ([]apitypes.ImageEnvContract, error) {
	raw := make([]templateImageEnvItem, 0, len(items))
	for _, item := range items {
		raw = append(raw, templateImageEnvItem{
			Name:     item.Name,
			Required: item.Required,
			Secret:   item.Secret,
			Default:  item.Default,
		})
	}
	if err := validateImageEnvContracts(raw); err != nil {
		return nil, err
	}
	out := make([]apitypes.ImageEnvContract, 0, len(items))
	for _, item := range items {
		out = append(out, apitypes.ImageEnvContract{
			Name:     strings.TrimSpace(item.Name),
			Required: item.Required,
			Secret:   item.Secret,
			Default:  strings.TrimSpace(item.Default),
		})
	}
	if len(out) == 0 {
		return nil, nil
	}
	return out, nil
}

func firstNonEmptyTemplateValue(values ...string) string {
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func (s *RemoteStore) listAgentTemplates(ctx context.Context) ([]remoteAgentTemplate, error) {
	items, err := s.listAgentTemplatesWithPageSize(ctx, remoteAgentTemplatesPerPage)
	if err == nil || !errors.Is(err, errRemoteResponseTooLarge) {
		return items, err
	}
	// A 100-entry catalog can exceed the shared JSON response cap even though
	// every individual manifest is small. Retry the catalog with smaller pages
	// instead of failing the whole list before per-template fallback can run.
	return s.listAgentTemplatesWithPageSize(ctx, remoteAgentTemplatesFallbackPerPage)
}

func (s *RemoteStore) listAgentTemplatesWithPageSize(ctx context.Context, perPage int) ([]remoteAgentTemplate, error) {
	items := make([]remoteAgentTemplate, 0)
	for page := 1; ; page++ {
		var payload remoteAgentTemplateListResponse
		if err := s.getJSON(ctx, s.agentTemplatesURL(page, perPage), &payload); err != nil {
			return items, err
		}
		items = append(items, payload.Data...)
		if len(items) >= payload.Total || len(payload.Data) == 0 {
			return items, nil
		}
	}
}

func appendRemoteTemplateRepositories(
	repositories []remoteCodeRepository,
	seen map[string]int,
	items []remoteCodeRepository,
) []remoteCodeRepository {
	for _, repository := range items {
		id, err := normalizeRemoteTemplateID(repository.Path)
		if err != nil {
			slog.Warn("skip invalid remote hub template path", "path", repository.Path, "error", err)
			continue
		}
		if index, ok := seen[id]; ok {
			if repository.Metadata != nil {
				repositories[index].Metadata = repository.Metadata
			}
			continue
		}
		seen[id] = len(repositories)
		repositories = append(repositories, repository)
	}
	return repositories
}

func (s *RemoteStore) Get(ctx context.Context, id string) (Template, error) {
	id, err := normalizeRemoteTemplateID(id)
	if err != nil {
		return Template{}, err
	}

	var payload remoteCodeResponse
	if err := s.getJSON(ctx, s.templateURL(id), &payload); err != nil {
		return Template{}, err
	}
	return s.getTemplate(ctx, id, payload.Data)
}

func (s *RemoteStore) getTemplate(ctx context.Context, id string, repository remoteCodeRepository) (Template, error) {
	branch := strings.TrimSpace(repository.DefaultBranch)
	if branch == "" {
		metadata := repository.Metadata
		recommended := repository.Recommended
		var payload remoteCodeResponse
		if err := s.getJSON(ctx, s.templateURL(id), &payload); err != nil {
			return Template{}, err
		}
		repository = payload.Data
		repository.Recommended = recommended
		if repository.Metadata == nil {
			repository.Metadata = metadata
		}
		branch = strings.TrimSpace(repository.DefaultBranch)
	}
	if branch == "" {
		branch = "main"
	}

	manifest, err := s.fetchManifest(ctx, id, branch)
	if err != nil {
		return Template{}, err
	}
	updatedAt, err := parseManifestUpdatedAt(manifest.UpdatedAt)
	if err != nil {
		return Template{}, fmt.Errorf("%w: validate remote hub manifest %q: %w", errInvalidRemoteTemplate, id, err)
	}
	if updatedAt.IsZero() {
		updatedAt = repository.UpdatedAt
	}
	if manifest.TemplateType == TemplateTypeTeam {
		return Template{
			TemplateType: TemplateTypeTeam,
			Team:         cloneTeamTemplate(manifest.Team),
			ID:           remoteTemplateName(id),
			UID:          strings.TrimSpace(manifest.UID),
			Revision:     manifest.Revision,
			Version:      strings.TrimSpace(manifest.Version),
			Namespace:    strings.SplitN(id, "/", 2)[0],
			Name:         firstNonEmptyTemplateValue(manifest.Name, repository.Nickname, repository.Name),
			DisplayName:  firstNonEmptyTemplateValue(manifest.DisplayName, repository.Nickname),
			Description:  firstNonEmptyTemplateValue(manifest.Description, repository.Description),
			Metadata:     repository.Metadata,
			Recommended:  repository.Recommended,
			WorkspaceRef: WorkspaceRef{Kind: WorkspaceKindDir},
			UpdatedAt:    updatedAt,
		}, nil
	}
	description := strings.TrimSpace(manifest.Description)
	if description == "" {
		description = strings.TrimSpace(repository.Description)
	}
	name := strings.TrimSpace(manifest.Name)
	if name == "" {
		name = strings.TrimSpace(repository.Nickname)
	}
	if name == "" {
		name = strings.TrimSpace(repository.Name)
	}
	displayName := strings.TrimSpace(manifest.DisplayName)
	if displayName == "" {
		displayName = strings.TrimSpace(repository.Nickname)
	}
	namespace := strings.SplitN(id, "/", 2)[0]
	runtimeOptions, err := normalizeTemplateRuntimeOptions(manifest.RuntimeKind, manifest.RuntimeOptions)
	if err != nil {
		return Template{}, fmt.Errorf("%w: validate remote hub manifest %q runtime options: %w", errInvalidRemoteTemplate, id, err)
	}
	modelConfig, err := normalizeTemplateModelConfig(manifest.ModelConfig)
	if err != nil {
		return Template{}, fmt.Errorf("%w: validate remote hub manifest %q model config: %w", errInvalidRemoteTemplate, id, err)
	}
	return Template{
		TemplateType:   TemplateTypeAgent,
		ID:             remoteTemplateName(id),
		Namespace:      namespace,
		Name:           name,
		DisplayName:    displayName,
		Description:    description,
		Role:           TemplateRoleWorker,
		RuntimeKind:    normalizeTemplateRuntimeKind(manifest.RuntimeKind),
		Version:        strings.TrimSpace(manifest.Version),
		UID:            manifest.UID,
		Revision:       manifest.Revision,
		Image:          manifestImageRef(manifest.Image),
		ImageEnv:       manifestImageEnv(manifest.Image),
		RuntimeOptions: runtimeOptions,
		ModelConfig:    modelConfig,
		Metadata:       repository.Metadata,
		Recommended:    repository.Recommended,
		WorkspaceRef:   WorkspaceRef{Kind: WorkspaceKindDir},
		UpdatedAt:      updatedAt,
	}, nil
}

func remoteTemplateMetadata(metadata remoteAgentTemplateMetadata) *TemplateMetadata {
	if metadata.SensitiveCheck == nil {
		return nil
	}
	details := make([]TemplateSensitiveCheckFailure, 0, len(metadata.SensitiveCheck.FailureDetails))
	for _, detail := range metadata.SensitiveCheck.FailureDetails {
		details = append(details, TemplateSensitiveCheckFailure{
			Path: strings.TrimSpace(detail.Path), Status: strings.TrimSpace(detail.Status), Message: strings.TrimSpace(detail.Message),
		})
	}
	return &TemplateMetadata{SensitiveCheck: &TemplateSensitiveCheck{
		Status: strings.TrimSpace(metadata.SensitiveCheck.Status), FailureDetails: details,
	}}
}

func (s *RemoteStore) fetchManifest(ctx context.Context, id, branch string) (templateManifest, error) {
	data, err := s.fetchBlob(ctx, id, remoteManifestFileName, branch)
	if err != nil {
		return templateManifest{}, err
	}
	var manifest templateManifest
	if err := toml.Unmarshal(data, &manifest); err != nil {
		return templateManifest{}, fmt.Errorf("%w: decode remote hub manifest %q: %w", errInvalidRemoteTemplate, id, err)
	}
	retiredclaws.TemplateManifest(&manifest.RuntimeKind, &manifest.RuntimeOptions, &manifest.Image.Ref)
	if err := validateManifest(manifest); err != nil {
		return templateManifest{}, fmt.Errorf("%w: validate remote hub manifest %q: %w", errInvalidRemoteTemplate, id, err)
	}
	return manifest, nil
}

func (s *RemoteStore) FetchWorkspace(ctx context.Context, id string) (WorkspaceRef, error) {
	root, err := s.downloadTemplateDir(ctx, id)
	if err != nil {
		return WorkspaceRef{}, err
	}
	defer os.RemoveAll(root)
	_, manifest, err := loadManifestFS(os.DirFS(filepath.Dir(root)), templateManifestFSPath(root), "remote template")
	if errors.Is(err, ErrTemplateNotFound) && legacyTemplateWorkspaceExists(root) {
		return materializeLegacyTemplateWorkspace(root)
	}
	if err != nil {
		return WorkspaceRef{}, err
	}
	if manifest.TemplateType == TemplateTypeTeam {
		dst, err := mkdirHubWorkspaceTemp("csgclaw-team-template-workspace-*")
		if err != nil {
			return WorkspaceRef{}, err
		}
		if err := copyWorkspaceTree(filepath.Join(root, "agents"), filepath.Join(dst, "agents")); err != nil {
			_ = os.RemoveAll(dst)
			return WorkspaceRef{}, err
		}
		return WorkspaceRef{Kind: WorkspaceKindDir, Path: dst, Temporary: true, teamManifest: &manifest}, nil
	}
	return materializeTemplateDir(root, "")
}

func (s *RemoteStore) downloadTemplateDir(ctx context.Context, id string) (string, error) {
	id, err := normalizeRemoteTemplateID(id)
	if err != nil {
		return "", err
	}

	branch, err := s.defaultBranch(ctx, id)
	if err != nil {
		return "", err
	}
	archive, err := s.downloadArchive(ctx, id, branch)
	if err != nil {
		return "", err
	}
	templateDir, err := mkdirHubWorkspaceTemp("csgclaw-hub-remote-*")
	if err != nil {
		return "", fmt.Errorf("create remote hub workspace temp dir: %w", err)
	}
	if err := extractRemoteTemplateArchive(archive, templateDir, s.maxWorkspace); err != nil {
		_ = os.RemoveAll(templateDir)
		return "", err
	}
	return templateDir, nil
}

func (s *RemoteStore) downloadArchive(ctx context.Context, id, branch string) ([]byte, error) {
	body, status, err := s.requestAccept(ctx, http.MethodGet, s.archiveURL(id, branch), "application/zip", s.maxWorkspace+1)
	if err != nil {
		return nil, err
	}
	if int64(len(body)) > s.maxWorkspace {
		return nil, fmt.Errorf("remote hub template archive exceeds %d bytes", s.maxWorkspace)
	}
	if status == http.StatusNotFound {
		return nil, fmt.Errorf("%w", ErrTemplateNotFound)
	}
	if status < 200 || status >= 300 {
		return nil, fmt.Errorf("remote hub archive request failed with status %d: %s", status, truncateRemoteBody(body))
	}
	if len(body) == 0 {
		return nil, fmt.Errorf("remote hub template archive is empty")
	}
	return body, nil
}

func extractRemoteTemplateArchive(archive []byte, dstRoot string, maxBytes int64) error {
	reader, err := zip.NewReader(bytes.NewReader(archive), int64(len(archive)))
	if err != nil {
		return fmt.Errorf("open remote hub template archive: %w", err)
	}
	if len(reader.File) == 0 {
		return fmt.Errorf("remote hub template archive is empty")
	}
	prefix := remoteArchiveRootPrefix(reader.File)
	var totalBytes int64
	for _, file := range reader.File {
		if file == nil {
			continue
		}
		if file.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("%w: %s", ErrWorkspacePathUnsafe, file.Name)
		}
		archiveName := strings.TrimSpace(file.Name)
		if prefix != "" && !strings.HasPrefix(archiveName, prefix) {
			continue
		}
		name := strings.TrimPrefix(archiveName, prefix)
		name = strings.TrimPrefix(name, "/")
		if name == "" {
			continue
		}
		rel := filepath.Clean(filepath.FromSlash(name))
		if err := validateWorkspaceRelativePath(rel); err != nil {
			return err
		}
		target := filepath.Join(dstRoot, rel)
		if err := ensurePathInsideRoot(dstRoot, target); err != nil {
			return err
		}
		if file.FileInfo().IsDir() {
			if err := os.MkdirAll(target, 0o755); err != nil {
				return fmt.Errorf("create remote hub archive directory %q: %w", rel, err)
			}
			continue
		}
		if !file.Mode().IsRegular() {
			continue
		}
		if file.UncompressedSize64 > uint64(maxBytes) || totalBytes > maxBytes-int64(file.UncompressedSize64) {
			return fmt.Errorf("remote hub template archive exceeds %d uncompressed bytes", maxBytes)
		}
		totalBytes += int64(file.UncompressedSize64)
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return fmt.Errorf("create remote hub archive parent %q: %w", rel, err)
		}
		if err := extractRemoteArchiveFile(file, target, maxBytes); err != nil {
			return err
		}
	}
	return nil
}

func remoteArchiveRootPrefix(files []*zip.File) string {
	for _, file := range files {
		if file == nil {
			continue
		}
		name := strings.Trim(strings.TrimSpace(file.Name), "/")
		if name == remoteManifestFileName {
			return ""
		}
		if strings.HasSuffix(name, "/"+remoteManifestFileName) && strings.Count(name, "/") == 1 {
			return strings.SplitN(name, "/", 2)[0] + "/"
		}
	}
	return ""
}

func extractRemoteArchiveFile(file *zip.File, target string, maxBytes int64) error {
	source, err := file.Open()
	if err != nil {
		return fmt.Errorf("open remote hub archive entry %q: %w", file.Name, err)
	}
	defer source.Close()
	mode := file.Mode().Perm()
	if mode == 0 {
		mode = 0o644
	}
	mode |= 0o200
	destination, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
	if err != nil {
		return fmt.Errorf("create remote hub archive file %q: %w", file.Name, err)
	}
	written, copyErr := io.Copy(destination, io.LimitReader(source, maxBytes+1))
	closeErr := destination.Close()
	if copyErr != nil {
		return fmt.Errorf("extract remote hub archive file %q: %w", file.Name, copyErr)
	}
	if written > maxBytes {
		return fmt.Errorf("remote hub template archive entry %q exceeds %d bytes", file.Name, maxBytes)
	}
	if closeErr != nil {
		return fmt.Errorf("close remote hub archive file %q: %w", file.Name, closeErr)
	}
	return nil
}

func (s *RemoteStore) ListWorkspace(
	ctx context.Context,
	id string,
	workspacePath string,
) (apitypes.WorkspaceListing, error) {
	id, err := normalizeRemoteTemplateID(id)
	if err != nil {
		return apitypes.WorkspaceListing{}, err
	}
	cleanPath, err := normalizeRemoteWorkspacePath(workspacePath)
	if err != nil {
		return apitypes.WorkspaceListing{}, err
	}
	branch, err := s.defaultBranch(ctx, id)
	if err != nil {
		return apitypes.WorkspaceListing{}, err
	}

	return s.listWorkspaceAtBranch(ctx, id, branch, cleanPath)
}

func (s *RemoteStore) listWorkspaceAtBranch(ctx context.Context, id, branch, cleanPath string) (apitypes.WorkspaceListing, error) {
	treePath := cleanPath
	entries := make([]apitypes.WorkspaceEntry, 0)
	cursor := ""
	for {
		var payload remoteTreeResponse
		if err := s.getJSON(ctx, s.treeURL(id, branch, treePath, cursor), &payload); err != nil {
			if cleanPath == "" && errors.Is(err, ErrTemplateNotFound) {
				return apitypes.WorkspaceListing{Kind: WorkspaceKindDir}, nil
			}
			return apitypes.WorkspaceListing{}, err
		}
		for _, entry := range payload.Data.Files {
			entryPath := strings.Trim(strings.TrimSpace(entry.Path), "/")
			relativePath := entryPath
			if path.Dir(relativePath) != path.Clean(cleanPath) && !(cleanPath == "" && !strings.Contains(relativePath, "/")) {
				continue
			}
			entryType := "file"
			if entry.Type == "dir" || entry.Type == "tree" {
				entryType = "dir"
			}
			entries = append(entries, apitypes.WorkspaceEntry{
				Path:  relativePath,
				Name:  entry.Name,
				Type:  entryType,
				Depth: strings.Count(relativePath, "/"),
				Size:  entry.Size,
			})
		}
		cursor = strings.TrimSpace(payload.Data.Cursor)
		if cursor == "" {
			break
		}
	}
	return apitypes.WorkspaceListing{
		Kind:    WorkspaceKindDir,
		Path:    cleanPath,
		Entries: entries,
	}, nil
}

func (s *RemoteStore) ReadWorkspaceFile(
	ctx context.Context,
	id string,
	workspacePath string,
) (apitypes.WorkspaceFile, error) {
	id, err := normalizeRemoteTemplateID(id)
	if err != nil {
		return apitypes.WorkspaceFile{}, err
	}
	cleanPath, err := normalizeRemoteWorkspacePath(workspacePath)
	if err != nil || cleanPath == "" {
		return apitypes.WorkspaceFile{}, ErrWorkspacePathUnsafe
	}
	branch, err := s.defaultBranch(ctx, id)
	if err != nil {
		return apitypes.WorkspaceFile{}, err
	}
	data, err := s.fetchBlobWithLimit(ctx, id, cleanPath, branch, 0)
	if errors.Is(err, ErrTemplateNotFound) {
		if legacyPath := legacyRemoteWorkspacePath(cleanPath); legacyPath != "" {
			data, err = s.fetchBlobWithLimit(ctx, id, legacyPath, branch, 0)
		}
	}
	if err != nil {
		return apitypes.WorkspaceFile{}, err
	}
	file := apitypes.WorkspaceFile{Path: cleanPath, Size: int64(len(data))}
	if !utf8.Valid(data) {
		file.Binary = true
		return file, nil
	}
	file.Content = string(data)
	return file, nil
}

func legacyRemoteWorkspacePath(workspacePath string) string {
	switch workspacePath {
	case localInstructionsDirName + "/" + requiredInstructionsFile:
		return "workspace/" + requiredInstructionsFile
	}
	if strings.HasPrefix(workspacePath, localSkillsDirName+"/") {
		return "workspace/" + workspacePath
	}
	return ""
}

func (s *RemoteStore) defaultBranch(ctx context.Context, id string) (string, error) {
	var payload remoteCodeResponse
	if err := s.getJSON(ctx, s.templateURL(id), &payload); err != nil {
		return "", err
	}
	branch := strings.TrimSpace(payload.Data.DefaultBranch)
	if branch == "" {
		branch = "main"
	}
	return branch, nil
}

func (s *RemoteStore) fetchWorkspaceTree(
	ctx context.Context,
	id string,
	branch string,
	treePath string,
	dstRoot string,
	totalBytes *int64,
) error {
	cursor := ""
	for {
		var payload remoteTreeResponse
		if err := s.getJSON(ctx, s.treeURL(id, branch, treePath, cursor), &payload); err != nil {
			return err
		}
		for _, entry := range payload.Data.Files {
			entryPath := strings.Trim(strings.TrimSpace(entry.Path), "/")
			rootName := strings.Split(strings.Trim(treePath, "/"), "/")[0]
			if entryPath != rootName && !strings.HasPrefix(entryPath, rootName+"/") {
				return fmt.Errorf("%w: %s", ErrWorkspacePathUnsafe, entryPath)
			}
			rel := entryPath
			if entryPath == rootName {
				rel = ""
			}
			if rel != "" {
				if err := validateWorkspaceRelativePath(filepath.FromSlash(rel)); err != nil {
					return err
				}
			}
			switch strings.ToLower(strings.TrimSpace(entry.Type)) {
			case "dir", "tree":
				if rel != "" {
					if err := os.MkdirAll(filepath.Join(dstRoot, filepath.FromSlash(rel)), 0o755); err != nil {
						return fmt.Errorf("create remote hub workspace dir %q: %w", rel, err)
					}
				}
				if err := s.fetchWorkspaceTree(ctx, id, branch, entryPath, dstRoot, totalBytes); err != nil {
					return err
				}
			case "file", "blob":
				data, err := s.fetchBlob(ctx, id, entryPath, branch)
				if err != nil {
					return err
				}
				*totalBytes += int64(len(data))
				if *totalBytes > s.maxWorkspace {
					return fmt.Errorf("remote hub workspace exceeds %d bytes", s.maxWorkspace)
				}
				target := filepath.Join(dstRoot, filepath.FromSlash(rel))
				if err := ensurePathInsideRoot(dstRoot, target); err != nil {
					return err
				}
				if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
					return fmt.Errorf("create remote hub workspace parent %q: %w", filepath.Dir(target), err)
				}
				if err := os.WriteFile(target, data, 0o644); err != nil {
					return fmt.Errorf("write remote hub workspace file %q: %w", target, err)
				}
			}
		}
		cursor = strings.TrimSpace(payload.Data.Cursor)
		if cursor == "" {
			return nil
		}
	}
}

func (s *RemoteStore) fetchBlob(ctx context.Context, id, filePath, branch string) ([]byte, error) {
	return s.fetchBlobWithLimit(ctx, id, filePath, branch, min(s.maxWorkspace, defaultRemoteMaxFileBytes))
}

func (s *RemoteStore) fetchBlobWithLimit(ctx context.Context, id, filePath, branch string, maxBytes int64) ([]byte, error) {
	var payload remoteBlobResponse
	// Blob responses include base64 file content in addition to ordinary JSON metadata.
	var maxBlobJSON int64
	if maxBytes > 0 {
		maxBlobJSON = int64(base64.StdEncoding.EncodedLen(int(maxBytes))) + s.maxJSON
	}
	if err := s.getJSONWithLimit(ctx, s.blobURL(id, filePath, branch), &payload, maxBlobJSON); err != nil {
		return nil, err
	}
	data, err := base64.StdEncoding.DecodeString(payload.Data.Content)
	if err != nil {
		return nil, fmt.Errorf("decode remote hub blob %q: %w", filePath, err)
	}
	if maxBytes > 0 && int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("remote hub blob %q exceeds %d bytes", filePath, maxBytes)
	}
	return data, nil
}

func (s *RemoteStore) Publish(ctx context.Context, spec PublishSpec) (Template, error) {
	if strings.TrimSpace(s.token) == "" || strings.TrimSpace(s.username) == "" {
		return Template{}, fmt.Errorf("OpenCSG sign-in is required to publish templates")
	}
	normalized, err := normalizePublishSpec(spec)
	if err != nil {
		return Template{}, err
	}
	if normalized.TemplateType != TemplateTypeTeam && !CanPublishCommunityTemplateRuntime(normalized.RuntimeKind) {
		return Template{}, fmt.Errorf("runtime_kind %q cannot be published to the community", normalized.RuntimeKind)
	}
	files, err := buildRemoteTemplateFiles(normalized, remotePublishMaxFileBytes)
	if err != nil {
		return Template{}, err
	}

	request := remoteCreateCodeRequest{
		Namespace:     s.username,
		Name:          normalized.Name,
		Nickname:      normalized.DisplayName,
		Description:   normalized.Description,
		Private:       true,
		DefaultBranch: "main",
		Type:          "template",
	}
	if normalized.RemotePath != "" {
		parts := strings.Split(normalized.RemotePath, "/")
		if len(parts) != 2 || parts[0] != s.username || ValidatePublishTemplateName(parts[1]) != nil {
			return Template{}, fmt.Errorf("invalid associated cloud template path")
		}
		request.Name = parts[1]
	}
	id := path.Join(s.username, request.Name)
	branch, exists, err := s.lookupRemoteTemplate(ctx, request.Name)
	if err != nil {
		return Template{}, err
	}
	if exists && !normalized.ReplaceRemote {
		return Template{}, &RemoteAPIError{StatusCode: http.StatusConflict, Code: "SYS-ERR-4", Message: "Cloud template repository already exists"}
	}
	if !exists {
		var created remoteCodeResponse
		if err := s.postJSON(ctx, s.codesURL(), request, &created); err != nil {
			return Template{}, fmt.Errorf("create remote hub template: %w", err)
		}
		branch = strings.TrimSpace(created.Data.DefaultBranch)
	}
	if branch == "" {
		branch = "main"
	}
	if err := s.commitRemoteTemplate(ctx, request.Name, branch, files, exists, request.Nickname); err != nil {
		return Template{}, err
	}
	return Template{
		TemplateType:   normalized.TemplateType,
		Team:           cloneTeamTemplate(normalized.Team),
		ID:             id,
		Namespace:      s.username,
		Name:           normalized.Name,
		DisplayName:    normalized.DisplayName,
		Description:    normalized.Description,
		Role:           TemplateRoleWorker,
		RuntimeKind:    normalized.RuntimeKind,
		Version:        normalized.Version,
		UID:            normalized.UID,
		Revision:       normalized.Revision,
		Image:          normalized.Image,
		ImageEnv:       append([]apitypes.ImageEnvContract(nil), normalized.ImageEnv...),
		RuntimeOptions: cloneTemplateRuntimeOptions(normalized.RuntimeOptions),
		ModelConfig:    normalized.ModelConfig,
		WorkspaceRef:   WorkspaceRef{Kind: WorkspaceKindDir},
		UpdatedAt:      normalized.UpdatedAt,
	}, nil
}

func (s *RemoteStore) Delete(context.Context, string) error {
	return ErrRegistryNotDeletable
}

func (s *RemoteStore) templatesURL() string {
	return s.hubBaseURL + "/api/v1/organization/" + url.PathEscape(officialTemplateNamespace) + "/codes"
}

func (s *RemoteStore) agentTemplatesURL(page, perPage int) string {
	query := url.Values{}
	query.Set("type", remoteCommunityTemplateType)
	query.Set("page", strconv.Itoa(page))
	query.Set("per", strconv.Itoa(perPage))
	return s.hubBaseURL + "/api/v1/agent/templates?" + query.Encode()
}

func (s *RemoteStore) codesURL() string {
	query := url.Values{}
	query.Set("current_user", s.username)
	return s.hubBaseURL + "/api/v1/codes?" + query.Encode()
}

func (s *RemoteStore) templateURL(id string) string {
	return s.contentBaseURL + "/api/v1/codes/" + escapeRemotePath(id)
}

func (s *RemoteStore) treeURL(id, branch, treePath, cursor string) string {
	endpoint := s.templateURL(id) + "/refs/" + url.PathEscape(branch) + "/tree/"
	if treePath != "" {
		endpoint += escapeRemotePath(treePath)
	}
	query := url.Values{}
	query.Set("cursor", cursor)
	query.Set("limit", "500")
	return endpoint + "?" + query.Encode()
}

func (s *RemoteStore) archiveURL(id, branch string) string {
	return s.templateURL(id) + "/download_archive/refs/" + url.PathEscape(branch)
}

func (s *RemoteStore) blobURL(id, filePath, branch string) string {
	query := url.Values{}
	query.Set("ref", branch)
	return s.templateURL(id) + "/blob/" + escapeRemotePath(filePath) + "?" + query.Encode()
}

func (s *RemoteStore) getJSON(ctx context.Context, endpoint string, out any) error {
	return s.getJSONWithLimit(ctx, endpoint, out, s.maxJSON)
}

func (s *RemoteStore) getJSONWithLimit(ctx context.Context, endpoint string, out any, maxBytes int64) error {
	var readLimit int64
	if maxBytes > 0 {
		readLimit = maxBytes + 1
	}
	body, status, err := s.request(ctx, http.MethodGet, endpoint, readLimit)
	if err != nil {
		return err
	}
	if maxBytes > 0 && int64(len(body)) > maxBytes {
		return fmt.Errorf("%w: remote hub response exceeds %d bytes", errRemoteResponseTooLarge, maxBytes)
	}
	if status == http.StatusNotFound {
		return fmt.Errorf("%w", ErrTemplateNotFound)
	}
	if status < 200 || status >= 300 {
		return decodeRemoteAPIError(status, body)
	}
	if len(strings.TrimSpace(string(body))) == 0 {
		return fmt.Errorf("%w", ErrTemplateNotFound)
	}
	if err := json.Unmarshal(body, out); err != nil {
		return fmt.Errorf("decode remote hub response: %w", err)
	}
	return nil
}

func (s *RemoteStore) postJSON(ctx context.Context, endpoint string, input, out any) error {
	return s.sendJSON(ctx, http.MethodPost, endpoint, input, out)
}

func (s *RemoteStore) putJSON(ctx context.Context, endpoint string, input, out any) error {
	return s.sendJSON(ctx, http.MethodPut, endpoint, input, out)
}

func (s *RemoteStore) sendJSON(ctx context.Context, method, endpoint string, input, out any) error {
	var body io.Reader
	if input != nil {
		data, err := json.Marshal(input)
		if err != nil {
			return fmt.Errorf("encode remote hub request: %w", err)
		}
		body = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, body)
	if err != nil {
		return fmt.Errorf("create remote hub request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+s.token)
	req.Header.Set("Accept", "application/json")
	if input != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := s.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("remote hub request %s %s: %w", method, endpoint, err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, s.maxJSON+1))
	if err != nil {
		return fmt.Errorf("read remote hub response: %w", err)
	}
	if int64(len(data)) > s.maxJSON {
		return fmt.Errorf("%w: remote hub response exceeds %d bytes", errRemoteResponseTooLarge, s.maxJSON)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		remoteErr := decodeRemoteAPIError(resp.StatusCode, data)
		if strings.EqualFold(remoteErr.Code, "SENSITIVE-ERR-0") {
			remoteErr.Cause = ErrTemplateSensitiveInfo
		}
		return remoteErr
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("decode remote hub response: %w", err)
	}
	return nil
}

func decodeRemoteAPIError(statusCode int, data []byte) *RemoteAPIError {
	var payload struct {
		Code    string          `json:"code"`
		Msg     string          `json:"msg"`
		Context json.RawMessage `json:"context"`
	}
	if err := json.Unmarshal(data, &payload); err == nil {
		remoteErr := &RemoteAPIError{
			StatusCode: statusCode,
			Code:       strings.TrimSpace(payload.Code),
			Message:    strings.TrimSpace(payload.Msg),
		}
		var details struct {
			Path string `json:"path"`
		}
		if json.Unmarshal(payload.Context, &details) == nil {
			remoteErr.Path = details.Path
		}
		if remoteErr.Code != "" || remoteErr.Message != "" {
			return remoteErr
		}
	}
	return &RemoteAPIError{StatusCode: statusCode, Message: truncateRemoteBody(data)}
}

func (s *RemoteStore) request(ctx context.Context, method, endpoint string, maxBody int64) ([]byte, int, error) {
	return s.requestAccept(ctx, method, endpoint, "application/json", maxBody)
}

func (s *RemoteStore) requestAccept(ctx context.Context, method, endpoint, accept string, maxBody int64) ([]byte, int, error) {
	req, err := http.NewRequestWithContext(ctx, method, endpoint, nil)
	if err != nil {
		return nil, 0, fmt.Errorf("create remote hub request: %w", err)
	}
	if s.token != "" {
		req.Header.Set("Authorization", "Bearer "+s.token)
	}
	req.Header.Set("Accept", accept)
	started := time.Now()

	resp, err := s.httpClient.Do(req)
	if err != nil {
		slog.WarnContext(ctx, "remote template request failed", "method", method, "url", s.remoteLogURL(req.URL),
			"accept", accept, "duration", time.Since(started), "error", s.remoteLogText(err.Error()))
		return nil, 0, fmt.Errorf("remote hub request %s %s: %w", method, endpoint, err)
	}
	defer resp.Body.Close()

	var reader io.Reader = resp.Body
	if maxBody > 0 {
		reader = io.LimitReader(resp.Body, maxBody)
	}
	body, err := io.ReadAll(reader)
	if err == nil && resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return body, resp.StatusCode, nil
	}
	attrs := []slog.Attr{
		slog.String("method", method), slog.String("url", s.remoteLogURL(req.URL)), slog.String("accept", accept),
		slog.Int("status", resp.StatusCode), slog.Duration("duration", time.Since(started)),
		slog.String("request_id", s.remoteLogText(resp.Header.Get("X-Request-ID"))),
		slog.String("content_type", resp.Header.Get("Content-Type")), slog.Int("response_bytes", len(body)),
		slog.Bool("response_read_limit_reached", maxBody > 0 && int64(len(body)) >= maxBody),
	}
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		// Even a partial successful response may contain encoded file contents.
		attrs = append(attrs, slog.String("response_body", "[successful response body omitted]"))
	} else {
		attrs = append(attrs, slog.String("response_body", s.remoteLogBody(body)))
	}
	if err != nil {
		attrs = append(attrs, slog.String("error", s.remoteLogText(err.Error())))
	}
	slog.LogAttrs(ctx, slog.LevelWarn, "remote template request failed", attrs...)
	if err != nil {
		return nil, resp.StatusCode, fmt.Errorf("read remote hub response: %w", err)
	}
	return body, resp.StatusCode, nil
}

func normalizeRemoteTemplateID(id string) (string, error) {
	id = strings.Trim(strings.TrimSpace(id), "/")
	if id == "" {
		return "", ErrTemplateIDRequired
	}
	if !strings.Contains(id, "/") {
		id = officialTemplateNamespace + "/" + id
	}
	parts := strings.Split(id, "/")
	if len(parts) != 2 {
		return "", ErrWorkspacePathUnsafe
	}
	for _, part := range parts {
		if err := validateLocalTemplateID(part); err != nil {
			return "", err
		}
	}
	return strings.Join(parts, "/"), nil
}

func escapeRemotePath(value string) string {
	parts := strings.Split(strings.Trim(value, "/"), "/")
	for index := range parts {
		parts[index] = url.PathEscape(parts[index])
	}
	return path.Join(parts...)
}

func remoteTemplateName(id string) string {
	return strings.Trim(strings.TrimSpace(id), "/")
}

func normalizeRemoteWorkspacePath(value string) (string, error) {
	value = strings.Trim(strings.TrimSpace(value), "/")
	if value == "" {
		return "", nil
	}
	if err := validateWorkspaceRelativePath(filepath.FromSlash(value)); err != nil {
		return "", err
	}
	return path.Clean(value), nil
}

func ensurePathInsideRoot(root, target string) error {
	root = filepath.Clean(root)
	target = filepath.Clean(target)
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return fmt.Errorf("%w: %s", ErrWorkspacePathUnsafe, target)
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return fmt.Errorf("%w: %s", ErrWorkspacePathUnsafe, target)
	}
	return nil
}

func truncateRemoteBody(body []byte) string {
	const limit = 512
	text := strings.TrimSpace(string(body))
	if len(text) <= limit {
		return text
	}
	return text[:limit] + "..."
}
