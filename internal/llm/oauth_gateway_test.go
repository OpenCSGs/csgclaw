package llm

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	agent "csgclaw/internal/agentengine/agents"
	"csgclaw/internal/auth"
	"csgclaw/internal/config"
)

func TestOAuthGatewayModelDiscoveryAndChat(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	var models, requests, refresh atomic.Int32
	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/aigateway/v1/models":
			models.Add(1)
			if r.Header.Get("Authorization") != "Bearer first" {
				t.Error("unexpected models authorization")
			}
			fmt.Fprint(w, `{"data":[{"id":"text-model","object":"model"}]}`)
		case "/aigateway/v1/responses", "/aigateway/v1/chat/completions":
			n := requests.Add(1)
			body, _ := io.ReadAll(r.Body)
			if len(body) == 0 {
				t.Error("model request dropped body")
			}
			if n == 1 {
				if r.Header.Get("Authorization") != "Bearer first" {
					t.Error("unexpected initial authorization")
				}
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			if r.Header.Get("Authorization") != "Bearer second" {
				t.Error("unexpected refreshed authorization")
			}
			if r.URL.Path == "/aigateway/v1/responses" {
				fmt.Fprint(w, `{"id":"reply","output":[]}`)
			} else {
				fmt.Fprint(w, `{"id":"reply","choices":[{"message":{"role":"assistant","content":"OK"}}]}`)
			}
		case "/token":
			refresh.Add(1)
			if r.PostFormValue("grant_type") != "refresh_token" || r.PostFormValue("refresh_token") != "old" {
				t.Error("invalid refresh")
			}
			fmt.Fprint(w, `{"token_type":"Bearer","access_token":"second","refresh_token":"new","expires_in":1800}`)
		default:
			t.Errorf("unexpected Hub path %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer hub.Close()
	store, err := auth.DefaultStore()
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Save(auth.Record{
		Tokens:  auth.Tokens{AccessToken: "first"},
		Account: auth.Account{LoginMethod: auth.LoginMethodOAuth, BaseURL: hub.URL, OpenCSGBaseURL: hub.URL, UserUUID: "user", UserID: "name"},
		OAuth:   &auth.OAuthSession{ID: "grant", ClientID: "client", Issuer: hub.URL, TokenEndpoint: hub.URL + "/token", RevocationEndpoint: hub.URL + "/revoke", RefreshToken: "old", ExpiresAt: time.Now().Add(time.Hour)},
	}); err != nil {
		t.Fatal(err)
	}
	result := agent.CheckModelProvider(t.Context(), agent.ModelProviderCheckInput{ID: agent.ModelProviderIDOpenCSG})
	if result.Status != agent.ModelProviderStatusConnected || len(result.Models) == 0 {
		t.Fatalf("model discovery failed: %s", result.Message)
	}
	service := NewService(config.ModelConfig{}, nil)
	ctx := WithTaskProfile(t.Context(), agent.AgentProfile{Provider: agent.ProviderCSGHub, ModelID: "text-model"})
	response, err := service.Responses(ctx, "manager", []byte(`{"input":"hello"}`))
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("responses HTTP %d", response.StatusCode)
	}
	chat, err := service.ChatCompletionsStream(ctx, "manager", []byte(`{"messages":[{"role":"user","content":"hello"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	chat.Body.Close()
	if chat.StatusCode != http.StatusOK || models.Load() != 1 || requests.Load() != 3 || refresh.Load() != 1 {
		t.Fatalf("chat HTTP %d, models=%d requests=%d refresh=%d", chat.StatusCode, models.Load(), requests.Load(), refresh.Load())
	}
}
