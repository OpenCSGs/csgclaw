package auth

import (
	"bufio"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"strconv"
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
	attempt := func(r *http.Request) (*http.Response, error) {
		resp, err := send(r)
		if err == nil && resp.StatusCode == http.StatusUnauthorized && resp.Body != nil {
			classifyGatewayUnauthorized(resp)
		}
		return resp, err
	}
	resp, err := attempt(req)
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
	return attempt(retry)
}

type gatewayErrorBody struct {
	io.Reader
	io.Closer
}

// A provider subscription failure is independent of the user's OAuth session.
// Inspect only small JSON errors and preserve other 401 bodies for the caller.
func classifyGatewayUnauthorized(resp *http.Response) {
	const limit = 4096
	if resp.ContentLength > limit {
		return
	}
	reader := bufio.NewReaderSize(resp.Body, limit+1)
	resp.Body = gatewayErrorBody{Reader: reader, Closer: resp.Body}
	data, err := reader.Peek(limit + 1)
	if err != io.EOF {
		return
	}
	var payload struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal(data, &payload) != nil || !strings.Contains(strings.ToLower(payload.Error.Message), "invalid subscription key or wrong api endpoint") {
		return
	}

	_ = resp.Body.Close()
	const body = `{"error":{"code":"model_unavailable","message":"The model provider rejected the gateway subscription. Choose another model or contact an administrator."}}`
	resp.StatusCode = http.StatusBadGateway
	resp.Status = "502 Bad Gateway"
	resp.Header = make(http.Header)
	resp.Header.Set("Content-Type", "application/json")
	resp.Header.Set("Content-Length", strconv.Itoa(len(body)))
	resp.ContentLength = int64(len(body))
	resp.TransferEncoding = nil
	resp.Body = io.NopCloser(strings.NewReader(body))
}
