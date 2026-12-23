package codex

import (
	"context"
	"strings"
	"testing"

	"csgclaw/internal/diagnostics"
	agentruntime "csgclaw/internal/runtime"
)

func TestGatewayStreamRetryConfig(t *testing.T) {
	for _, provider := range []string{"opencsg", "csghub", "api"} {
		profile := agentruntime.Profile{Provider: provider, BaseURL: "http://localhost/v1", ModelID: "fixture"}
		block := buildProviderConfigBlock(profile)
		ctx := context.WithValue(t.Context(), roomThreadSettingsKey{}, roomThreadSettings{Profile: profile})
		params := roomThreadParams(ctx, map[string]any{})
		cfg := params["config"].(map[string]any)
		live := &liveSession{spec: SessionSpec{Profile: profile, CodexHomeDir: t.TempDir()}}
		shared := map[string]any{}
		if err := live.projectThread(t.Context(), shared); err != nil {
			t.Fatal(err)
		}
		key := "model_providers." + codexProxyProviderName
		projected := shared["config"].(map[string]any)[key].(map[string]any)
		for _, k := range []string{"request_max_retries", "stream_max_retries"} {
			var want any
			if provider != "api" {
				want = 0
				if k == "stream_max_retries" {
					want = 5
				}
			}
			if cfg[key+"."+k] != want || projected[k] != want || strings.Contains(block, k) != (want != nil) {
				t.Fatalf("%s %s: room=%v shared=%v block=%s", provider, k, cfg[key+"."+k], projected[k], block)
			}
		}
	}
}

func TestNativeReconnectProgress(t *testing.T) {
	r := diagnostics.New("").Begin("room", "source", "", "agent", "turn")
	var states []diagnostics.ModelRequestStatus
	r.ObserveModelRequest(func(s diagnostics.ModelRequestStatus) { states = append(states, s) })
	live := &liveSession{}
	w, err := live.registerAppServerTurnWaiter("thread")
	if err != nil {
		t.Fatal(err)
	}
	w.diagnostic = r
	m := &appServerManager{}
	failure := diagnostics.ModelRequestStatus{State: "failed", RequestID: "first", Source: "client", Category: "timeout", Code: "model_idle_timeout"}
	diagnostics.ReportModelRequest(diagnostics.WithRecord(t.Context(), r), failure)
	m.handleRawErrorNotification("runtime", live, "thread", map[string]any{"willRetry": true, "error": map[string]any{"message": "Reconnecting... 1/5"}})
	r.FinishStreamRetry(nil)
	if len(states) != 3 || states[1].State != "retrying" || states[1].Attempt != 1 || states[1].MaxAttempts != 5 || states[1].Code != failure.Code || states[2].State != "recovered" || !r.StreamRetryStart().IsZero() {
		t.Fatalf("states=%+v", states)
	}
}
