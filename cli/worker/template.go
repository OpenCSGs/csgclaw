package worker

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"csgclaw/internal/agentengine/agents"
	"csgclaw/internal/agentengine/contract"
	"csgclaw/internal/config"
	hub "csgclaw/internal/template"
	"github.com/pelletier/go-toml/v2"
)

type templateBundle struct {
	Files       map[string][]byte `json:"files"`
	Environment map[string]string `json:"environment,omitempty"`
}

const maxTemplateSize = 96 << 20

func (s *executor) downloadTemplate(ctx context.Context, spec agentSpec) (templateBundle, error) {
	var bundle templateBundle
	if s.files == nil || spec.Generation < 1 || len(spec.TemplateDigest) != 64 {
		return bundle, errors.New("invalid worker template reference")
	}
	req, err := s.files.request(ctx, http.MethodGet, fmt.Sprintf("/v1/worker/templates/%s/%d", spec.ID, spec.Generation), nil)
	if err != nil {
		return bundle, err
	}
	resp, err := s.files.client.Do(req)
	if err != nil {
		return bundle, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return bundle, fmt.Errorf("worker template status %d", resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxTemplateSize+1))
	sum := sha256.Sum256(b)
	if err != nil || len(b) > maxTemplateSize || hex.EncodeToString(sum[:]) != spec.TemplateDigest {
		return bundle, errors.New("invalid worker template digest")
	}
	if err = json.Unmarshal(b, &bundle); err != nil {
		return bundle, err
	}
	return bundle, nil
}

// Use an isolated, short-lived local registry. Neither the repository URL nor
// any platform credential is required by the template loader.
func (b templateBundle) stage(dir string, spec agentSpec, operator map[string]contract.MCPServerConfig) (*hub.Service, []string, error) {
	if len(b.Files) > 10000 || len(b.Files["agent.toml"]) == 0 {
		return nil, nil, errors.New("invalid worker template")
	}
	var manifest map[string]any
	if err := toml.Unmarshal(b.Files["agent.toml"], &manifest); err != nil {
		return nil, nil, err
	}
	// The operator owns the executable, private workspace and model transport.
	delete(manifest, "image")
	manifest["runtime_kind"] = spec.Adapter
	if opts, ok := manifest["runtime_options"].(map[string]any); ok {
		delete(opts, "local_workspace_dir")
		delete(opts, "execution_mode")
	}
	if model, ok := manifest["model_config"].(map[string]any); ok {
		delete(model, "model_id")
		delete(model, "auto_profile")
	}
	data, err := toml.Marshal(manifest)
	if err != nil {
		return nil, nil, err
	}
	b.Files["agent.toml"] = data
	var servers map[string]json.RawMessage
	if err = json.Unmarshal(b.Files["mcps/mcp.json"], &servers); err != nil || servers == nil {
		return nil, nil, errors.New("invalid template MCP list")
	}
	if wrapper, ok := servers["mcpServers"]; ok && len(servers) == 1 {
		servers = nil
		if err = json.Unmarshal(wrapper, &servers); err != nil || servers == nil {
			return nil, nil, errors.New("invalid MCP wrapper")
		}
	}
	if err := bindTemplateTools(servers); err != nil {
		return nil, nil, err
	}
	for key, server := range operator {
		if _, ok := servers[key]; ok {
			return nil, nil, errors.New("operator MCP name conflict")
		}
		servers[key], err = json.Marshal(server)
		if err != nil {
			return nil, nil, err
		}
	}
	b.Files["mcps/mcp.json"], err = json.Marshal(servers)
	if err != nil {
		return nil, nil, err
	}
	root := filepath.Join(dir, "templates", "release")
	var skills []string
	for path, data := range b.Files {
		if !fs.ValidPath(path) || strings.Contains(path, "\\") || !filepath.IsLocal(path) || !(path == "agent.toml" || path == "mcps/mcp.json" || strings.HasPrefix(path, "skills/") || strings.HasPrefix(path, "instructions/") || strings.HasPrefix(path, "memories/")) {
			return nil, nil, errors.New("invalid worker template path")
		}
		if name, ok := strings.CutPrefix(path, "skills/"); ok {
			skills = append(skills, name)
		}
		dest := filepath.Join(root, filepath.FromSlash(path))
		if err := os.MkdirAll(filepath.Dir(dest), 0700); err != nil {
			return nil, nil, err
		}
		if err := os.WriteFile(dest, data, 0600); err != nil {
			return nil, nil, err
		}
	}
	slices.Sort(skills)
	service, err := hub.NewService(config.HubConfig{DefaultRegistry: "managed", Registries: []config.HubRegistryConfig{{Name: "managed", Kind: "local", Path: dir, Enabled: true}}}, hub.DefaultStoreFactory)
	return service, skills, err
}

func (s *executor) applyTemplate(ctx context.Context, spec agentSpec) error {
	bundle, err := s.downloadTemplate(ctx, spec)
	if err != nil {
		return err
	}
	dir, err := os.MkdirTemp("", "agent-release-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	service, skills, err := bundle.stage(dir, spec, s.mcp)
	if err != nil {
		return err
	}
	ctx = agents.WithLocalTemplateService(ctx, service)
	path := filepath.Join(s.state, "template-"+spec.ID+".json")
	var previous []string
	if data, err := os.ReadFile(path); err == nil {
		if err = json.Unmarshal(data, &previous); err != nil {
			return err
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	collection := s.engine.Agents()
	existing, err := collection.Get(ctx, spec.ID, contract.AgentGetOptions{})
	if err != nil {
		model := s.model
		model.Env = bundle.Environment
		_, err = collection.Create(ctx, contract.AgentCreateRequest{ID: spec.ID, FromTemplate: "managed.release", Spec: contract.AgentSpec{
			Name: spec.ID, DisplayName: spec.Name, Role: contract.AgentRoleWorker,
			Runtime: contract.RuntimeSpec{Adapter: spec.Adapter}, Model: model,
		}})
	} else {
		if existing.Spec.Runtime.Adapter != spec.Adapter {
			return errWorkerAdapterChange
		}
		ctx = agents.WithManagedRelease(ctx, bundle.Environment, previous)
		_, err = collection.Update(ctx, spec.ID, contract.AgentUpdateRequest{RefreshTemplate: "managed.release"})
	}
	if err != nil {
		return err
	}
	data, err := json.Marshal(skills)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(s.state, ".template-index-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

// Managed catalog traffic uses the same private, Actor-authenticated listener
// as enrollment. The gateway resolves the destination and user credential.
func bindTemplateTools(servers map[string]json.RawMessage) error {
	for key, data := range servers {
		var entry map[string]any
		if err := json.Unmarshal(data, &entry); err != nil {
			return err
		}
		meta, _ := entry["_meta"].(map[string]any)
		managed, _ := meta["com.opencsg/mcp"].(map[string]any)
		if managed["auth_type"] != "csghub_access_token" {
			continue
		}
		if managed["type"] == "opencsg_mcp_gateway" {
			continue
		}
		if managed["type"] != "llm_wiki" && managed["type"] != "agentichub_mcp" {
			return errors.New("unsupported managed tool")
		}
		endpoint, ok := strings.CutSuffix(os.Getenv("AGENT_WORKER_ENROLLMENT_URL"), "/credential")
		if !ok || !safeID.MatchString(key) {
			return errors.New("managed tools require a private enrollment service")
		}
		routed := map[string]any{"url": endpoint + "/tools/" + key, "transport": "streamable-http", "enabled": true, "headers": map[string]string{"Authorization": "Bearer substrate-actor"}}
		b, err := json.Marshal(routed)
		if err != nil {
			return err
		}
		servers[key] = b
	}
	return nil
}
