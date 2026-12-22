package relay

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"slices"
	"time"

	"csgclaw/internal/apitypes"
)

var ErrChatReference = errors.New("published agent or relay connection is no longer available")
var ErrInvalidChatResponse = errors.New("invalid relay chat response")

// ErrNotSubmitted marks chat failures that occurred before Relay received the
// POST, so callers can keep treating the attempt as definitely unsubmitted.
var ErrNotSubmitted = errors.New("relay request was not submitted")

// notSubmittedError preserves the original failure message while matching
// ErrNotSubmitted, so existing user-facing error text does not change.
type notSubmittedError struct{ err error }

func (e *notSubmittedError) Error() string        { return e.err.Error() }
func (e *notSubmittedError) Unwrap() error        { return e.err }
func (e *notSubmittedError) Is(target error) bool { return target == ErrNotSubmitted }

var ErrExecutorFilesUnsupported = errors.New("update the cloud agent to support attachments")

func (m *Manager) CheckAttachmentSupport(ctx context.Context, id, connectionID string) error {
	client, err := m.invocationClient(ctx, id, connectionID)
	if err != nil {
		return err
	}
	return client.checkAttachmentSupport(ctx, id)
}

func (c *Client) checkAttachmentSupport(ctx context.Context, id string) error {
	var agent Agent
	if err := c.Request(ctx, http.MethodGet, "/v1/agents/"+url.PathEscape(id), "", nil, &agent); err != nil {
		return err
	}
	if agent.ID != id || !slices.Contains(agent.Capabilities, CapabilityInputFiles) {
		return ErrExecutorFilesUnsupported
	}
	return nil
}

// invocationClient resolves only a server-owned reference. Browsers cannot
// supply a URL or a token and cannot silently switch to another identity.
func (m *Manager) invocationClient(ctx context.Context, id, connectionID string) (*Client, error) {
	if err := m.lockInvocation(ctx); err != nil {
		return nil, err
	}
	if m.community != nil {
		client, community, expected, err := m.consumerConnection()
		if err != nil {
			m.mu.Unlock()
			return nil, err
		}
		if connectionID == "" || connectionID != expected || !safeID(id) {
			m.mu.Unlock()
			return nil, ErrChatReference
		}
		m.mu.Unlock()
		// Catalog reads use the caller's deadline without holding the manager
		// mutex, so a slow invocation cannot block another room's preflight.
		instances, err := community.List(ctx)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if err != nil {
			return nil, err
		}
		for _, item := range instances {
			if item.relayID() == id {
				if !item.Public && item.Source == "external" {
					client.canSendCallerContext = true
					if name, err := os.Hostname(); err == nil && len(name) <= 128 {
						client.callerDeviceHeader = base64.RawURLEncoding.EncodeToString([]byte(name))
					}
				}
				return client, nil
			}
		}
		return nil, ErrChatReference
	}
	defer m.mu.Unlock()
	req, exists := m.manifest.Agents[id]
	if !exists || req.Visibility != "public" || connectionID == "" || connectionID != m.manifest.ConnectionID || !safeID(id) {
		return nil, ErrChatReference
	}
	return m.client(m.manifest.Endpoint, m.manifest.Token)
}

// Publication can hold mu across network calls. Invocation callers must be able
// to abandon that wait without leaving a goroutine queued to acquire the lock.
func (m *Manager) lockInvocation(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if m.mu.TryLock() {
		return nil
	}
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
			if err := ctx.Err(); err != nil {
				return err
			}
			if m.mu.TryLock() {
				return nil
			}
		}
	}
}
func (m *Manager) Chat(ctx context.Context, id, connectionID, key string, input string, previous string, attachments ...File) (Response, error) {
	return m.ChatWithResources(ctx, id, connectionID, key, input, previous, nil, attachments...)
}

func (m *Manager) ChatWithResources(ctx context.Context, id, connectionID, key, input, previous string, refs []apitypes.ResourceReference, attachments ...File) (Response, error) {
	return m.chatWithCallerContext(ctx, id, connectionID, key, input, previous, nil, refs, attachments...)
}

func (m *Manager) ChatWithTaskResources(ctx context.Context, id, connectionID, key, input, previous, roomID, anchorResponseID string, refs []apitypes.ResourceReference, attachments ...File) (Response, error) {
	caller := &CallerContext{
		ConversationID:   fmt.Sprintf("%x", sha256.Sum256([]byte(roomID))),
		AnchorResponseID: anchorResponseID,
	}
	return m.chatWithCallerContext(ctx, id, connectionID, key, input, previous, caller, refs, attachments...)
}

func (m *Manager) chatWithCallerContext(ctx context.Context, id, connectionID, key, input, previous string, caller *CallerContext, refs []apitypes.ResourceReference, attachments ...File) (Response, error) {
	c, err := m.invocationClient(ctx, id, connectionID)
	if err != nil {
		return Response{}, &notSubmittedError{err: err}
	}
	if caller != nil && c.canSendCallerContext {
		var live Agent
		probeCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		err := c.Request(probeCtx, http.MethodGet, "/v1/agents/"+url.PathEscape(id), "", nil, &live)
		cancel()
		if err != nil {
			return Response{}, &notSubmittedError{err: fmt.Errorf("check Relay caller context: %w", err)}
		}
		if live.ID != id {
			return Response{}, &notSubmittedError{err: errors.New("Relay caller context probe returned a different agent")}
		}
		if !live.CallerContextAvailable {
			// Capabilities describe the current connection. A disconnected
			// executor may advertise them again before the POST is admitted.
			if live.Status != "online" {
				return Response{}, &notSubmittedError{err: errors.New("Relay executor is not ready for caller context negotiation")}
			}
			caller = nil
		} else {
			name, _ := base64.RawURLEncoding.DecodeString(c.callerDeviceHeader)
			caller.DeviceName = string(name)
		}
	} else {
		caller = nil
	}
	var wireInput any = input
	if len(attachments) > 0 {
		parts := make([]map[string]string, 0, len(attachments)+1)
		if input != "" {
			parts = append(parts, map[string]string{"type": "input_text", "text": input})
		}
		for _, attachment := range attachments {
			parts = append(parts, map[string]string{"type": "input_file", "file_id": attachment.ID})
		}
		wireInput = []map[string]any{{"role": "user", "content": parts}}
	}
	raw, err := json.Marshal(wireInput)
	if err != nil {
		return Response{}, err
	}
	result, err := c.Call(ctx, key, CallRequest{Model: id, Input: raw, PreviousResponseID: previous, ResourceRefs: refs, CallerContext: caller})
	if err == nil && result.Model != id {
		// A successful submission can still be confirmed using its response ID.
		return Response{}, responseBodyUnavailable(result.ID)
	}
	return result, err
}
func (m *Manager) ChatResponse(ctx context.Context, id, connectionID, responseID string) (Response, error) {
	c, err := m.invocationClient(ctx, id, connectionID)
	if err != nil {
		return Response{}, err
	}
	if !safeID(responseID) {
		return Response{}, ErrChatReference
	}
	var result Response
	err = c.Request(ctx, http.MethodGet, "/v1/responses/"+url.PathEscape(responseID), "", nil, &result)
	if err != nil {
		var syntax *json.SyntaxError
		var fieldType *json.UnmarshalTypeError
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.As(err, &syntax) || errors.As(err, &fieldType) {
			return Response{}, ErrInvalidChatResponse
		}
		return Response{}, err
	}
	if result.ID == "" || result.Model == "" || result.Status == "" {
		return Response{}, ErrInvalidChatResponse
	}
	if result.ID != responseID || result.Model != id {
		return Response{}, ErrChatReference
	}
	return result, nil
}
