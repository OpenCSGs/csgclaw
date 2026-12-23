package llm

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"csgclaw/internal/agentengine/agents"
	"csgclaw/internal/config"
	"csgclaw/internal/modelprovider"
)

func TestWorkerGatewayOnlyAcceptsOperatorHTTPSBase(t *testing.T) {
	for _, raw := range []string{"", "http://gw.example/v1", "https://gw:443/v1", "https://gw.ns.svc.cluster.local/v1", "https://127.0.0.1/v1", "https://user@gw.example/v1", "https://gw.example/v1?secret", "https://gw.example/v1#", "https://gw.example:65536/v1", "https://gw.internal/v1", "https://*.example/v1", "https://gw.example/../v1"} {
		if _, err := NewWorkerGateway(raw); err == nil {
			t.Errorf("accepted %q", raw)
		}
	}
	g, err := NewWorkerGateway("https://gw.example:8443/aigateway/v1/")
	if err != nil || g.base != "https://gw.example:8443/aigateway/v1" {
		t.Fatal(err)
	}
	if g.Assign("demo", "auto", "bad\nheader") == nil || g.Assign("demo", "model", "economy") == nil || g.Assign("demo", "", "") == nil {
		t.Fatal("invalid release accepted")
	}
}

// Use a real HTTP upstream. A 401 must not trigger an account lookup, nor
// may a redirect replay a prompt to another origin.
func TestWorkerGatewayDirectInference(t *testing.T) {
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		if r.Header.Get("Authorization") != "Bearer csghub-egress-injected" {
			t.Error("expected only the egress placeholder")
		}
		var data struct{ Model string }
		if err := json.NewDecoder(r.Body).Decode(&data); err != nil {
			t.Error(err)
		}
		profile := r.Header.Get(modelprovider.OpenCSGAutoProfileHeader)
		switch n {
		case 1:
			if r.URL.Path != "/aigateway/v1/responses" || data.Model != "auto" || profile != "quality" {
				t.Errorf("incorrect Auto route %q %q %q", r.URL.Path, data.Model, profile)
			}
		case 2:
			if r.URL.Path != "/aigateway/v1/chat/completions" || data.Model != "published" || profile != "" {
				t.Errorf("incorrect fixed route %q %q %q", r.URL.Path, data.Model, profile)
			}
		case 3:
			w.WriteHeader(http.StatusUnauthorized)
			return
		case 4:
			http.Redirect(w, r, "/unexpected", http.StatusTemporaryRedirect)
			return
		default:
			t.Error("unexpected model retry or redirect")
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"id":"fixture","output":[],"choices":[]}`)
	}))
	defer upstream.Close()
	g := &WorkerGateway{base: upstream.URL + "/aigateway/v1"}
	service := g.Service(config.ModelConfig{})
	ctx := WithTaskProfile(t.Context(), agents.AgentProfile{APIKey: "wrong", ModelID: "wrong", BaseURL: upstream.URL + "/wrong"})
	if _, err := service.Responses(ctx, "demo", nil); err == nil {
		t.Fatal("dispatched before assignment")
	}
	if err := g.Assign("demo", "auto", "quality"); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := service.Models(ctx, "other"); err == nil {
		t.Fatal("wrong agent")
	}
	response, err := service.Responses(ctx, "agent-demo", []byte(`{"model":"override","input":"hello"}`))
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if err := g.Assign("demo", "published", ""); err != nil {
		t.Fatal(err)
	}
	for _, expected := range []int{200, 401, 307} {
		_, status, _, err := service.ChatCompletions(ctx, "demo", []byte(`{"model":"wrong","messages":[{"role":"user","content":"test"}]}`))
		if err != nil || status != expected {
			t.Fatalf("expected %d, got %d: %v", expected, status, err)
		}
	}
	if calls.Load() != 4 {
		t.Fatalf("unexpected requests %d", calls.Load())
	}
}
