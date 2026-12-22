package llm

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	agent "csgclaw/internal/agentengine/agents"
	"csgclaw/internal/config"
)

func TestCustomOpenCSGGatewayRetry(t *testing.T) {
	for _, provider := range []string{"opencsg", "custom"} {
		t.Run(provider, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				base := "https://openeast.opencsg.com/aigateway/v1"
				s := NewService(config.ModelConfig{}, nil)
				n := 0
				rt := roundTripFunc(func(r *http.Request) (*http.Response, error) {
					n++
					code, body := 429, `{"error":{"code":"user_g_rate_limit_exceeded"}}`
					if n == 2 {
						code, body = 200, "{}"
					}
					return &http.Response{StatusCode: code, Header: http.Header{"Retry-After": {"32"}}, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
				})
				s.client.Transport = rt
				s.gatewayClient.Transport = rt
				profile := agent.AgentProfile{Provider: agent.ProviderAPI, BaseURL: base, ModelProviderID: provider, ModelID: "example"}
				ctx := s.withModelRequestContext(context.Background(), "worker", profile, nil)
				req, _ := http.NewRequestWithContext(ctx, "POST", base+"/responses", strings.NewReader("{}"))
				start := time.Now()
				res, err := s.modelRequest(req, false)
				if err != nil {
					t.Fatal(err)
				}
				defer res.Body.Close()
				if n != 2 || res.StatusCode != 200 || time.Since(start) < 32*time.Second {
					t.Fatal(n, res.StatusCode, time.Since(start))
				}
				status := modelRequestFailure(ctx, &http.Response{StatusCode: 429}, []byte(`{"error":{"code":"user_g_rate_limit_exceeded"}}`), nil)
				if status.Source != "gateway" {
					t.Fatal(status)
				}
			})
		})
	}
	for _, base := range []string{"https://openeast.opencsg.com/other", "http://openeast.opencsg.com/aigateway/v1", "https://openeast.opencsg.com.example.org/aigateway/v1", "https://openeast.opencsg.com:8443/aigateway/v1"} {
		if isOpenCSGGateway(agent.AgentProfile{Provider: agent.ProviderAPI, ModelProviderID: "custom", BaseURL: base}) {
			t.Fatal(base)
		}
	}
}
