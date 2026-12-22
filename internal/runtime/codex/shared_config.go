package codex

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	agentruntime "csgclaw/internal/runtime"
	"csgclaw/internal/skill/local"
	toml "github.com/pelletier/go-toml/v2"
)

// Pass only the Agent's own overrides, never serialize the entire host environment.
func agentShellEnvironment(spec SessionSpec, env []string) map[string]string {
	values := map[string]string{}
	for _, v := range env {
		k, val, ok := strings.Cut(v, "=")
		if !ok {
			continue
		}
		_, explicit := spec.Profile.Env[k]
		switch agentruntime.CanonicalEnvironmentKey(k) {
		case "HOME", "CODEX_HOME", "PATH", "LARKSUITE_CLI_CONFIG_DIR":
			explicit = true
		case "OPENAI_API_KEY":
			continue
		}
		if explicit || os.Getenv(k) != val {
			values[k] = val
		}
	}
	return values
}

// Read the existing Agent projection on demand. No Agent config is written to
// the process home. In particular env_key and bearer_token_env_var would
// otherwise resolve in the same host process for every thread.
func (l *liveSession) projectThread(ctx context.Context, params map[string]any) error {
	spec := roomThreadSpec(ctx, l.spec)
	home := spec.CodexHomeDir
	cfg := map[string]any{}
	raw, err := os.ReadFile(filepath.Join(home, configFileName))
	if err == nil {
		if err := toml.Unmarshal(raw, &cfg); err != nil {
			return fmt.Errorf("invalid Agent Codex configuration: %w", err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	for _, key := range []string{"features", "memories", "skills", "shell_environment_policy"} {
		// Merge dotted per-thread overrides deterministically.
		section, _ := cfg[key].(map[string]any)
		delete(cfg, key)
		for k, v := range section {
			cfg[key+"."+k] = v
		}
	}
	for _, key := range []string{"sqlite_home", "log_dir", "otel", "history", "model_providers", "model_provider", "model", "model_catalog_json"} {
		delete(cfg, key)
	}
	if spec.Profile.BaseURL != "" {
		params["modelProvider"] = codexProxyProviderName
		provider := map[string]any{"base_url": spec.Profile.BaseURL, "name": "CSGClaw", "wire_api": "responses", "supports_websockets": false}
		if spec.Profile.APIKey != "" {
			provider["experimental_bearer_token"] = spec.Profile.APIKey
		}
		if spec.Profile.Provider == "opencsg" || spec.Profile.Provider == "csghub" {
			provider["request_max_retries"] = 0
			provider["stream_max_retries"] = 0
		}
		cfg["model_providers."+codexProxyProviderName] = provider
		if path := filepath.Join(home, modelCatalogFileName); isRegular(path) {
			cfg["model_catalog_json"] = path
		}
	}
	servers, _ := cfg["mcp_servers"].(map[string]any)
	for name, raw := range servers {
		entry, _ := raw.(map[string]any)
		if key, _ := entry["bearer_token_env_var"].(string); key != "" {
			if token := l.shellEnv[key]; token != "" {
				headers, _ := entry["http_headers"].(map[string]any)
				if headers == nil {
					headers = map[string]any{}
				}
				headers["Authorization"] = "Bearer " + token
				entry["http_headers"] = headers
				delete(entry, "bearer_token_env_var")
			} else if key == agentAccessTokenEnv {
				return fmt.Errorf("missing scoped MCP credential for %s", name)
			}
		}
		if keys, ok := entry["env_http_headers"].(map[string]any); ok {
			for header, key := range keys {
				k, _ := key.(string)
				if value, present := l.shellEnv[k]; present {
					headers, _ := entry["http_headers"].(map[string]any)
					if headers == nil {
						headers = map[string]any{}
					}
					headers[header] = value
					entry["http_headers"] = headers
					delete(keys, header)
				}
			}
		}
		if entry["command"] != nil {
			env, _ := entry["env"].(map[string]any)
			if env == nil {
				env = map[string]any{}
			}
			for k, v := range l.shellEnv {
				if k == agentAccessTokenEnv {
					continue
				}
				if _, set := env[k]; !set {
					env[k] = v
				}
			}
			entry["env"] = env
		}
	}
	overrides, _ := params["config"].(map[string]any)
	for k, v := range overrides {
		if !strings.HasPrefix(k, "model_providers.") {
			cfg[k] = v
		}
	}
	cfg["features.memories"] = false
	cfg["memories.use_memories"] = false
	cfg["memories.generate_memories"] = false
	delete(cfg, "features.multi_agent")
	agents, _ := cfg["agents"].(map[string]any)
	if agents == nil {
		agents = map[string]any{}
	}
	agents["enabled"] = false
	cfg["agents"] = agents
	cfg["allow_login_shell"] = false
	if spec.ExecutionMode == ExecutionModeReadOnly {
		cfg["shell_environment_policy.inherit"] = "none"
		cfg["shell_environment_policy.set"] = map[string]string{}
		cfg["project_doc_max_bytes"] = 0
		cfg["features.hooks"] = false
		cfg["skills.include_instructions"] = false
	} else {
		shell, _ := cfg["shell_environment_policy.set"].(map[string]any)
		if shell == nil {
			shell = map[string]any{}
		}
		for k, v := range l.shellEnv {
			shell[k] = v
		}
		cfg["shell_environment_policy.set"] = shell
	}
	params["config"] = cfg
	text, _ := params["developerInstructions"].(string)
	if doc, err := os.ReadFile(filepath.Join(home, "AGENTS.md")); err == nil {
		text += "\n\n" + string(doc)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	// Agent skills stay in their existing private directory. Do not install a
	// union of all Agents' skills in the process-wide discovery path.
	if spec.ExecutionMode != ExecutionModeReadOnly {
		items, err := local.ListSummaries(ctx, filepath.Join(home, "skills"))
		if err != nil {
			return err
		}
		var rules codexSkillConfig
		if err := toml.Unmarshal(raw, &rules); err != nil {
			return err
		}
		disabled := map[string]bool{}
		for _, s := range rules.Skills.Config {
			if s.Enabled != nil {
				disabled[filepath.Clean(s.Path)] = !*s.Enabled
			}
		}
		var catalog strings.Builder
		for _, skill := range items {
			path := filepath.Join(home, "skills", skill.ID, "SKILL.md")
			if disabled[path] || strings.HasPrefix(skill.ID, ".") {
				continue
			}
			fmt.Fprintf(&catalog, "\n- %s: %s (file: %s)", skill.Name, skill.Description, path)
		}
		if catalog.Len() != 0 {
			text += "\n\nAvailable Agent skills. Read the relevant SKILL.md before using a skill:" + catalog.String()
		}
	}
	params["developerInstructions"] = text
	return nil
}

func isRegular(path string) bool {
	info, err := os.Lstat(path)
	return err == nil && info.Mode().IsRegular()
}
