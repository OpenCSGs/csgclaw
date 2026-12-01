package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"strings"
	"time"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

func listenMarketplaceToolChanges(ctx context.Context, config map[string]any, session *mcpsdk.ClientSession, toolsListed func() bool, changed func()) {
	endpoint := stringField(config, "url")
	version := session.InitializeResult().ProtocolVersion
	method := http.MethodGet
	var body io.Reader
	if version >= "2026-07-28" {
		method = http.MethodPost
		payload, err := json.Marshal(struct {
			JSONRPC string                           `json:"jsonrpc"`
			ID      int                              `json:"id"`
			Method  string                           `json:"method"`
			Params  mcpsdk.SubscriptionsListenParams `json:"params"`
		}{
			JSONRPC: "2.0", ID: 1, Method: "subscriptions/listen",
			Params: mcpsdk.SubscriptionsListenParams{
				Meta:          mcpsdk.Meta{mcpsdk.MetaKeyProtocolVersion: version, mcpsdk.MetaKeyClientCapabilities: struct{}{}},
				Notifications: &mcpsdk.NotificationSubscriptions{ToolsListChanged: true},
			},
		})
		if err != nil {
			return
		}
		body = bytes.NewReader(payload)
	}
	request, err := http.NewRequestWithContext(ctx, method, endpoint, body)
	if err != nil {
		return
	}
	request.Header.Set("Accept", "text/event-stream")
	request.Header.Set("Mcp-Protocol-Version", version)
	if method == http.MethodPost {
		request.Header.Set("Mcp-Method", "subscriptions/listen")
		request.Header.Set("Accept", "application/json, text/event-stream")
		request.Header.Set("Content-Type", "application/json")
	}
	if id := session.ID(); id != "" {
		request.Header.Set("Mcp-Session-Id", id)
	}

	client := probeHTTPClient(config, endpoint, func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse })
	const initialBackoff = 100 * time.Millisecond
	const maxBackoff = 30 * time.Second
	backoff := initialBackoff
	connectedBefore := false
	onConnected := func() {
		if connectedBefore || toolsListed() {
			// The client may have listed tools before the first stream was ready.
			// Replacement streams may also miss changes during a gap.
			changed()
		}
		connectedBefore = true
	}
	for ctx.Err() == nil {
		started := time.Now()
		if !readMarketplaceToolChanges(client, request, probeTimeout(config, "startup_timeout_sec", defaultProbeStartupTimeout), onConnected, changed) {
			return
		}
		if time.Since(started) >= maxBackoff {
			backoff = initialBackoff
		}
		timer := time.NewTimer(backoff)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		backoff = min(2*backoff, maxBackoff)
	}
}

func readMarketplaceToolChanges(client *http.Client, template *http.Request, headerTimeout time.Duration, connected, changed func()) bool {
	ctx, cancel := context.WithCancel(template.Context())
	defer cancel()
	request := template.Clone(ctx)
	if template.GetBody != nil {
		body, err := template.GetBody()
		if err != nil {
			return false
		}
		request.Body = body
	}
	timer := time.AfterFunc(headerTimeout, cancel)
	response, err := client.Do(request)
	timer.Stop()
	if err != nil {
		return true
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return response.StatusCode >= 500 || response.StatusCode == http.StatusRequestTimeout || response.StatusCode == http.StatusTooManyRequests
	}
	mediaType, _, _ := mime.ParseMediaType(response.Header.Get("Content-Type"))
	if mediaType != "text/event-stream" {
		return false
	}

	// Legacy GET is ready with the response headers. A subscription POST
	// confirms readiness explicitly before it sends change notifications.
	ready := request.Method == http.MethodGet
	if ready {
		connected()
	}
	scanner := bufio.NewScanner(response.Body)
	const maxEventSize = 1 << 20
	scanner.Buffer(make([]byte, 4096), maxEventSize)
	var data strings.Builder
	for scanner.Scan() {
		line := scanner.Text()
		if line == "" {
			var message struct {
				Method string          `json:"method"`
				ID     json.RawMessage `json:"id"`
			}
			if data.Len() != 0 && json.Unmarshal([]byte(data.String()), &message) == nil && len(message.ID) == 0 {
				switch message.Method {
				case "notifications/subscriptions/acknowledged":
					if !ready {
						ready = true
						connected()
					}
				case "notifications/tools/list_changed":
					changed()
				}
			}
			data.Reset()
			continue
		}
		if value, ok := strings.CutPrefix(line, "data:"); ok {
			if data.Len()+len(value)+1 > maxEventSize {
				return true
			}
			data.WriteString(strings.TrimPrefix(value, " "))
			data.WriteByte('\n')
		}
	}
	return true
}
