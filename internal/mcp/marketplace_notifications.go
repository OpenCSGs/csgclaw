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

func listenMarketplaceToolChanges(ctx context.Context, config map[string]any, session *mcpsdk.ClientSession, changed func()) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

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
	timer := time.AfterFunc(probeTimeout(config, "startup_timeout_sec", defaultProbeStartupTimeout), cancel)
	response, err := client.Do(request)
	timer.Stop()
	if err != nil {
		return
	}
	defer response.Body.Close()
	mediaType, _, _ := mime.ParseMediaType(response.Header.Get("Content-Type"))
	if response.StatusCode != http.StatusOK || mediaType != "text/event-stream" {
		return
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
			if data.Len() != 0 && json.Unmarshal([]byte(data.String()), &message) == nil &&
				message.Method == "notifications/tools/list_changed" && len(message.ID) == 0 {
				changed()
			}
			data.Reset()
			continue
		}
		if value, ok := strings.CutPrefix(line, "data:"); ok {
			if data.Len()+len(value)+1 > maxEventSize {
				return
			}
			data.WriteString(strings.TrimPrefix(value, " "))
			data.WriteByte('\n')
		}
	}
}
