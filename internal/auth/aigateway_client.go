package auth

import (
	"log/slog"
	"net/http"
	"strings"
)

// AIGatewayClient is for built-in model discovery, connection probes and
// media requests. It leaves custom providers and their API keys untouched.
func AIGatewayClient(client *http.Client, baseURL string) *http.Client {
	c := *client
	if c.CheckRedirect == nil {
		c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	}
	transport := c.Transport
	if transport == nil {
		transport = http.DefaultTransport
	}
	c.Transport = gatewayTransport{transport, client, baseURL}
	return &c
}

type gatewayTransport struct {
	http.RoundTripper
	client  *http.Client
	baseURL string
}

func (t gatewayTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if !strings.HasPrefix(req.URL.String(), t.baseURL+"/") {
		return t.RoundTripper.RoundTrip(req)
	}
	return DoAIGatewayRequest(req, t.RoundTripper.RoundTrip, func(rejected string) (string, error) {
		return Default().Store.RetryAIGatewayKey(req.Context(), t.client, t.baseURL, rejected)
	})
}

// DoAIGatewayRequest allows one authenticated replay before the caller starts
// consuming a response. The LLM proxy supplies its own instrumented sender.
func DoAIGatewayRequest(req *http.Request, send func(*http.Request) (*http.Response, error), refresh func(rejected string) (string, error)) (*http.Response, error) {
	resp, err := send(req)
	if err != nil || resp.StatusCode != http.StatusUnauthorized || req.Context().Err() != nil ||
		(req.Body != nil && req.GetBody == nil) {
		return resp, err
	}
	rejected, ok := strings.CutPrefix(req.Header.Get("Authorization"), "Bearer ")
	if !ok || rejected == "" {
		return resp, nil
	}
	next, err := refresh(rejected)
	if err != nil {
		slog.WarnContext(req.Context(), "could not refresh AI Gateway credentials after unauthorized response")
		return resp, nil
	}
	if next == "" || next == rejected {
		return resp, nil
	}
	_ = resp.Body.Close()
	retry := req.Clone(req.Context())
	if req.GetBody != nil {
		retry.Body, err = req.GetBody()
		if err != nil {
			return nil, err
		}
	}
	retry.Header.Set("Authorization", "Bearer "+next)
	return send(retry)
}
