package apps

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"csgclaw/internal/connectorcli"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type profileRuntime struct {
	*packageRuntime
	profile map[string]string
}

func (r *profileRuntime) ProfileEnvironment(string) (map[string]string, error) { return r.profile, nil }

func TestGitHubBindingPreflightsRuntimeEnvironment(t *testing.T) {
	ctx := context.Background()
	for _, key := range []string{"GH_TOKEN", "GITHUB_TOKEN", "NO_COLOR", "GH_CONFIG_DIR"} {
		t.Run(key, func(t *testing.T) {
			rt := &profileRuntime{newPackageRuntime(t), map[string]string{key: "fixture"}}
			s := newTestService(t, Options{Runtime: rt})
			resource, err := s.Create(ctx, "", CreateRequest{AppID: "github", Kind: KindCLI})
			if err != nil {
				t.Fatal(err)
			}
			_, err = s.Bind(ctx, "worker", BindRequest{ResourceID: resource.InstallationID})
			if err == nil || !strings.Contains(err.Error(), key) || strings.Contains(err.Error(), "fixture") {
				t.Fatalf("expected key-only conflict, got %v", err)
			}
			if bindings, err := s.List(ctx, "worker"); err != nil || len(bindings) != 0 {
				t.Fatalf("rejected binding persisted: %v %v", bindings, err)
			}
			if rt.profile[key] != "fixture" {
				t.Fatal("profile changed")
			}
		})
	}
}

func TestGitHubProfileConflictBeforeApplyDoesNotBlockStartup(t *testing.T) {
	ctx := context.Background()
	rt := &profileRuntime{newPackageRuntime(t), map[string]string{"NO_COLOR": "1"}}
	s := newTestService(t, Options{Runtime: rt})
	resource, err := s.Create(ctx, "", CreateRequest{AppID: "github", Kind: KindCLI})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.editCLI(resource.InstallationID, func(r *record) error { r.CLI.Ready = true; return nil }); err != nil {
		t.Fatal(err)
	}
	// Change the profile after the initial preflight, before the worker can apply it.
	s.cliWorkMu.Lock()
	binding, err := s.Bind(ctx, "worker", BindRequest{ResourceID: resource.InstallationID})
	rt.profile["GH_TOKEN"] = "fixture"
	s.cliWorkMu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	got := waitPackageBinding(t, s, "worker", binding.InstallationID)
	if got.Enabled || got.LastErrorCode != "cli_environment_conflict" {
		t.Fatalf("binding enabled=%v code=%q", got.Enabled, got.LastErrorCode)
	}
	if err := s.CheckCLIReady("worker"); err != nil {
		t.Fatal(err)
	}
	if p, _, err := s.CLIProjection("worker", resource.InstallationID); err != nil || p != nil {
		t.Fatal("conflicting projection exposed")
	}
}

func TestOfficeConnectorLifecycle(t *testing.T) {
	for _, tc := range []struct{ id, exe, env, ready, missing, url string }{
		{"github", "gh", "GH_CONFIG_DIR", `{"ready":true}`, `{"ready":false}`, "https://github.com/login/device"},
		{"wecom", "wecom-cli", "WECOM_CLI_CONFIG_DIR", "authorized\n", "unauthorized\n", "https://work.weixin.qq.com/ai/qc/gen"},
		{"dingtalk", "dws", "DWS_CONFIG_DIR", `{"authenticated":true}`, `{"authenticated":false}`, "https://login.dingtalk.com/device?user_code=fixture"},
		{"tencent-meeting", "tmeet", "TMEET_CLI_CONFIG_DIR", "Logged in\n  OpenId: example\n", "Not logged in. Please use 'tmeet auth login' to authenticate.", "https://meeting.tencent.com/authorize"},
	} {
		t.Run(tc.id, func(t *testing.T) {
			ctx := context.Background()
			packages, err := loadPackages()
			if err != nil {
				t.Fatal(err)
			}
			spec := packages[tc.id].CLI
			if ready, _, err := spec.ReadStatus([]byte(tc.missing)); err != nil || ready {
				t.Fatalf("invalid unauthenticated state: %v", err)
			}
			if !connectorcli.AllowedAuthorizationURL(tc.url, spec.AuthorizationDomains) || connectorcli.AllowedAuthorizationURL("https://invalid.example/", spec.AuthorizationDomains) {
				t.Fatal("authorization URL mismatch")
			}
			var s *Service
			var resourceID string
			options := CLIOptions{Install: func(_ context.Context, root string, _ func(string)) (connectorcli.Package, error) {
				return connectorcli.Package{Executable: filepath.Join(root, "bin", tc.exe), Version: spec.Install.Version}, nil
			}, Run: func(_ context.Context, c connectorcli.Client, _ io.Reader, args ...string) ([]byte, error) {
				switch {
				case slices.Equal(args, spec.Auth[0].Args):
					if tc.id == "github" {
						c.GitHubUserCode("ABCD-1234")
					}
					c.URL(tc.url)
					if tc.id == "dingtalk" {
						c.URL("https://login.dingtalk.com/device")
					}
					op, err := s.cliSnapshot(resourceID)
					if err != nil || op.CLI.Operation.URL != tc.url {
						return nil, ErrInvalid
					}
					if tc.id == "github" {
						detail, err := s.CheckResource(ctx, resourceID, false)
						if err != nil || detail.Operation == nil || detail.Operation.UserCode != "ABCD-1234" {
							return nil, ErrInvalid
						}
						data, err := os.ReadFile(s.path)
						if err != nil || strings.Contains(string(data), "ABCD-1234") {
							return nil, ErrInvalid
						}
					}
					if spec.LogoutFile != "" {
						return nil, connectorcli.AtomicWrite(filepath.Join(c.ConfigDir, spec.LogoutFile), []byte("fixture"))
					}
					return nil, nil
				case slices.Equal(args, spec.Status):
					return []byte(tc.ready), nil
				case len(spec.UnAuth) > 0 && slices.Equal(args, spec.UnAuth[0].Args):
					return nil, nil
				}
				return nil, ErrInvalid
			}}
			rt := &profileRuntime{newPackageRuntime(t), map[string]string{}}
			s = newTestService(t, Options{Runtime: rt, CLI: &options})
			def, err := s.Definition(tc.id)
			if err != nil || def.Kind != KindCLI || !def.OAuthSupported {
				t.Fatalf("definition: %+v %v", def, err)
			}
			r, err := s.Create(ctx, "", CreateRequest{AppID: tc.id, Kind: KindCLI})
			if err != nil {
				t.Fatal(err)
			}
			resourceID = r.InstallationID
			run := func(action string) {
				op := startCLITest(t, s, r.InstallationID, action, action)
				if got := waitCLIOperation(t, s, r.InstallationID, op); got.Status != "completed" {
					t.Fatalf("%s: %+v", action, got)
				}
			}
			if tc.id == "github" {
				run("check")
				current, err := s.Get(ctx, "", resourceID)
				if err != nil || current.Authorized {
					t.Fatal("accepted an unrelated host login")
				}
			}
			run("connect")
			b, err := s.Bind(ctx, "worker", BindRequest{ResourceID: r.InstallationID})
			if err != nil {
				t.Fatal(err)
			}
			item := waitPackageBinding(t, s, "worker", b.InstallationID)
			if !item.Authorized || item.Status != "connected" || len(item.Skills) != 1 {
				t.Fatalf("binding: %+v", item)
			}
			p, _, err := s.CLIProjection("worker", r.InstallationID)
			if err != nil || p == nil || p.Environment[tc.env] != p.ConfigDir || p.ConnectorID != tc.id {
				t.Fatalf("projection error: %v", err)
			}
			run("disconnect")
			if spec.LogoutFile != "" {
				if _, err := os.Stat(filepath.Join(p.ConfigDir, spec.LogoutFile)); !os.IsNotExist(err) {
					t.Fatal("credential retained")
				}
			}
			if p, _, _ := s.CLIProjection("worker", r.InstallationID); p != nil {
				t.Fatal("disconnected CLI still projected")
			}
			if tc.id == "github" {
				assertRunning := func() {
					t.Helper()
					if err := s.CheckCLIReady("worker"); err != nil {
						t.Fatal(err)
					}
					if running, err := rt.State(ctx, "worker", KindCLI); err != nil || !running {
						t.Fatalf("worker running=%v err=%v", running, err)
					}
				}
				reconnect := func(operation string) CLIOperation {
					return waitCLIOperation(t, s, resourceID, startCLITest(t, s, resourceID, "connect", operation))
				}
				assertRunning()
				rt.profile["GH_TOKEN"] = "fixture"
				events := len(rt.events)
				if got := reconnect("conflict"); got.Status != "failed" || got.ErrorCode != "cli_environment_conflict" || len(rt.events) != events {
					t.Fatalf("preflight: %s %s events=%v", got.Status, got.ErrorCode, rt.events)
				}
				assertRunning()
				delete(rt.profile, "GH_TOKEN")
				if got := reconnect("retry"); got.Status != "completed" || rt.resources[resourceID] == nil {
					t.Fatalf("compatible retry: %s %s", got.Status, got.ErrorCode)
				}
				assertRunning()
				// Inject a conflict after suspension, while the previous projection exists.
				rt.mu.Lock()
				rt.beforeApply = func(context.Context) error { rt.profile["GH_TOKEN"] = "fixture"; return nil }
				rt.mu.Unlock()
				if got := reconnect("late"); got.Status != "completed" || got.ErrorCode != "" {
					t.Fatalf("late conflict: %s %s", got.Status, got.ErrorCode)
				}
				assertRunning()
				item, err := s.Get(ctx, "worker", b.InstallationID)
				if err != nil || item.Enabled || item.LastErrorCode != "cli_environment_conflict" || len(item.Skills) != 0 || rt.resources[resourceID] != nil {
					t.Fatalf("cleanup: enabled=%v code=%s err=%v", item.Enabled, item.LastErrorCode, err)
				}
			}
		})
	}
}

func TestGitHubConnectorGateway(t *testing.T) {
	upstream := upstreamServer(t)
	s := newTestService(t, Options{Runtime: newPackageRuntime(t)})
	ctx := context.Background()
	item, err := s.Create(ctx, "worker", CreateRequest{AppID: "github", Kind: KindMCP, Name: "GitHub", Config: Config{URL: upstream.URL}, Credentials: Credentials{Token: "fixture-token"}, Connect: true})
	if err != nil || len(item.Tools) != 1 {
		t.Fatalf("discovery: %v", err)
	}
	client := gatewayClient(t, s, "worker")
	result, err := client.CallTool(ctx, &mcp.CallToolParams{Name: toolName(item.InstallationID, "inspect")})
	if err != nil || result.IsError {
		t.Fatalf("call: %v", err)
	}
}
