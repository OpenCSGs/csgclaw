package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"csgclaw/internal/apitypes"
	"csgclaw/internal/im"
	"csgclaw/internal/participant"
	agentruntime "csgclaw/internal/runtime"
	"csgclaw/internal/taskmeta"
	"csgclaw/internal/worklease"
)

type apiTurnControllerFunc func(context.Context, agentruntime.TurnRef) error

func (f apiTurnControllerFunc) StopTurn(ctx context.Context, ref agentruntime.TurnRef) error {
	return f(ctx, ref)
}

type participantWorkSSEWriter struct {
	header  http.Header
	body    bytes.Buffer
	flushed chan struct{}
}

func (w *participantWorkSSEWriter) Header() http.Header { return w.header }
func (w *participantWorkSSEWriter) WriteHeader(int)     {}
func (w *participantWorkSSEWriter) Write(data []byte) (int, error) {
	return w.body.Write(data)
}
func (w *participantWorkSSEWriter) Flush() {
	w.flushed <- struct{}{}
}

func TestParticipantWorkLeaseAPI(t *testing.T) {
	handler, registry := newParticipantWorkTestHandler(t, true)
	leaseID := worklease.NewID()
	path := "/api/v1/channels/csgclaw/participants/worker/work-leases/" + leaseID

	started := performParticipantWorkRequest(t, handler, http.MethodPut, path, map[string]any{

		"renew": false, "room_id": "room-1",
		"request_id": "message-1",
		"kind":       "agent_turn",
	})
	if started.Code != http.StatusOK {
		t.Fatalf("start status = %d, body=%s", started.Code, started.Body.String())
	}
	var startUpdate apitypes.ParticipantWorkUpdate
	if err := json.Unmarshal(started.Body.Bytes(), &startUpdate); err != nil {
		t.Fatal(err)
	}
	if startUpdate.Revision != 1 || startUpdate.ParticipantID != "pt-worker" || startUpdate.UserID != "user-worker" {
		t.Fatalf("start update = %#v", startUpdate)
	}
	if delta := startUpdate.ExpiresAt.Sub(time.Now().UTC()); delta < 14*time.Second || delta > 16*time.Second {
		t.Fatalf("default ttl delta = %s", delta)
	}

	renewed := performParticipantWorkRequest(t, handler, http.MethodPut, path, map[string]any{

		"renew": false, "room_id": "room-1",
		"request_id":  "message-1",
		"kind":        "agent_turn",
		"ttl_seconds": 90,
	})
	if renewed.Code != http.StatusOK {
		t.Fatalf("renew status = %d, body=%s", renewed.Code, renewed.Body.String())
	}
	var renewUpdate apitypes.ParticipantWorkUpdate
	if err := json.Unmarshal(renewed.Body.Bytes(), &renewUpdate); err != nil {
		t.Fatal(err)
	}
	if renewUpdate.Revision != 2 {
		t.Fatalf("renew revision = %d", renewUpdate.Revision)
	}
	if delta := renewUpdate.ExpiresAt.Sub(time.Now().UTC()); delta < 59*time.Second || delta > 61*time.Second {
		t.Fatalf("upper-clamped ttl delta = %s", delta)
	}

	conflict := performParticipantWorkRequest(t, handler, http.MethodPut, path, map[string]any{

		"renew": false, "room_id": "room-1",
		"request_id": "message-other",
		"kind":       "agent_turn",
	})
	if conflict.Code != http.StatusConflict {
		t.Fatalf("conflict status = %d, body=%s", conflict.Code, conflict.Body.String())
	}

	released := performParticipantWorkRequest(t, handler, http.MethodDelete, path, nil)
	if released.Code != http.StatusNoContent {
		t.Fatalf("release status = %d, body=%s", released.Code, released.Body.String())
	}
	if got := registry.ActiveCount("room-1", "pt-worker"); got != 0 {
		t.Fatalf("active count = %d", got)
	}
	duplicate := performParticipantWorkRequest(t, handler, http.MethodDelete, path, nil)
	if duplicate.Code != http.StatusNoContent {
		t.Fatalf("duplicate release status = %d", duplicate.Code)
	}
	closed := performParticipantWorkRequest(t, handler, http.MethodPut, path, map[string]any{

		"renew": false, "room_id": "room-1",
		"request_id": "message-1",
		"kind":       "agent_turn",
	})
	if closed.Code != http.StatusGone {
		t.Fatalf("closed status = %d, body=%s", closed.Code, closed.Body.String())
	}
}

func TestParticipantWorkLeaseAPICapabilitiesAndExplicitRenew(t *testing.T) {
	handler, _ := newParticipantWorkTestHandler(t, true)
	leaseID := worklease.NewID()
	leasePath := "/api/v1/channels/csgclaw/participants/worker/work-leases/" + leaseID
	started := performParticipantWorkRequest(t, handler, http.MethodPut, leasePath, map[string]any{

		"renew": false, "room_id": "room-1",
		"request_id":   "message-cap",
		"kind":         "agent_turn",
		"capabilities": []string{"turn_stop_v1"},
	})
	if started.Code != http.StatusOK {
		t.Fatalf("start status = %d, body=%s", started.Code, started.Body.String())
	}
	var update apitypes.ParticipantWorkUpdate
	if err := json.Unmarshal(started.Body.Bytes(), &update); err != nil {
		t.Fatal(err)
	}
	if len(update.Capabilities) != 1 || update.Capabilities[0] != apitypes.ParticipantWorkCapabilityTurnStopV1 {
		t.Fatalf("started capabilities = %#v", update.Capabilities)
	}
	stopped := performParticipantWorkRequest(t, handler, http.MethodPost,
		"/api/v1/channels/csgclaw/participants/worker/work:stop",
		map[string]any{"room_id": "room-1", "lease_id": leaseID, "request_id": "message-cap"})
	if stopped.Code != http.StatusAccepted {
		t.Fatalf("stop before status patch status = %d, body=%s", stopped.Code, stopped.Body.String())
	}

	renewPath := "/api/v1/channels/csgclaw/participants/worker/work-leases/" + worklease.NewID()
	body := map[string]any{

		"renew": false, "room_id": "room-1",
		"request_id": "message-renew-only",
		"kind":       "agent_turn",
	}
	if rec := performParticipantWorkRequest(t, handler, http.MethodPut, renewPath, body); rec.Code != http.StatusOK {
		t.Fatalf("start status = %d, body=%s", rec.Code, rec.Body.String())
	}
	renewBody := map[string]any{
		"room_id":    "room-1",
		"request_id": "message-renew-only",
		"kind":       "agent_turn",
		"renew":      true,
	}
	if rec := performParticipantWorkRequest(t, handler, http.MethodPut, renewPath, renewBody); rec.Code != http.StatusOK {
		t.Fatalf("renew status = %d, body=%s", rec.Code, rec.Body.String())
	}
	if rec := performParticipantWorkRequest(t, handler, http.MethodDelete, renewPath, nil); rec.Code != http.StatusNoContent {
		t.Fatalf("delete status = %d, body=%s", rec.Code, rec.Body.String())
	}
	if rec := performParticipantWorkRequest(t, handler, http.MethodPut, renewPath, renewBody); rec.Code != http.StatusGone {
		t.Fatalf("renew after finish status = %d, body=%s", rec.Code, rec.Body.String())
	}

	missingPath := "/api/v1/channels/csgclaw/participants/worker/work-leases/" + worklease.NewID()
	if rec := performParticipantWorkRequest(t, handler, http.MethodPut, missingPath, renewBody); rec.Code != http.StatusNotFound {
		t.Fatalf("renew missing lease status = %d, body=%s", rec.Code, rec.Body.String())
	}
	invalidCapability := performParticipantWorkRequest(t, handler, http.MethodPut, missingPath, map[string]any{

		"renew": false, "room_id": "room-1",
		"request_id":   "message-invalid-cap",
		"kind":         "agent_turn",
		"capabilities": []string{"turn_stop_v2"},
	})
	if invalidCapability.Code != http.StatusBadRequest {
		t.Fatalf("invalid capability status = %d, body=%s", invalidCapability.Code, invalidCapability.Body.String())
	}
}

func TestParticipantWorkLeaseAPILegacyInitialPutCreatesAndRenewsLease(t *testing.T) {
	handler, registry := newParticipantWorkTestHandler(t, true)
	leaseID := worklease.NewID()
	leasePath := "/api/v1/channels/csgclaw/participants/worker/work-leases/" + leaseID
	// Legacy clients document PUT without renew as the only lease registration
	// path: the first PUT creates a revision-1 lease and later PUTs renew it.
	legacyBody := map[string]any{
		"room_id":    "room-1",
		"request_id": "message-legacy-initial",
		"kind":       "agent_turn",
	}
	created := performParticipantWorkRequest(t, handler, http.MethodPut, leasePath, legacyBody)
	if created.Code != http.StatusOK {
		t.Fatalf("legacy initial PUT status = %d, body=%s; want 200", created.Code, created.Body.String())
	}
	var first apitypes.ParticipantWorkUpdate
	if err := json.Unmarshal(created.Body.Bytes(), &first); err != nil {
		t.Fatal(err)
	}
	if first.Revision != 1 || first.Reason != apitypes.ParticipantWorkReasonStarted || first.LeaseID != leaseID {
		t.Fatalf("legacy initial update = %+v, want revision 1 started", first)
	}

	patched := performParticipantWorkRequest(t, handler, http.MethodPatch, leasePath, map[string]any{
		"capabilities": []string{"turn_stop_v1"},
		"sequence":     1,
		"phase":        "working",
	})
	if patched.Code != http.StatusOK {
		t.Fatalf("patch status = %d, body=%s", patched.Code, patched.Body.String())
	}

	renewed := performParticipantWorkRequest(t, handler, http.MethodPut, leasePath, legacyBody)
	if renewed.Code != http.StatusOK {
		t.Fatalf("legacy renewal PUT status = %d, body=%s; want 200", renewed.Code, renewed.Body.String())
	}
	var second apitypes.ParticipantWorkUpdate
	if err := json.Unmarshal(renewed.Body.Bytes(), &second); err != nil {
		t.Fatal(err)
	}
	if second.Revision != 3 || second.Reason != apitypes.ParticipantWorkReasonRenewed ||
		len(second.Capabilities) != 1 || second.Capabilities[0] != apitypes.ParticipantWorkCapabilityTurnStopV1 {
		t.Fatalf("legacy renewal update = %+v, want revision 3 renewed preserving turn_stop_v1", second)
	}

	if released := performParticipantWorkRequest(t, handler, http.MethodDelete, leasePath, nil); released.Code != http.StatusNoContent {
		t.Fatalf("legacy lease release status = %d, body=%s", released.Code, released.Body.String())
	}
	late := performParticipantWorkRequest(t, handler, http.MethodPut, leasePath, legacyBody)
	if late.Code != http.StatusNotFound {
		t.Fatalf("legacy PUT after release status = %d, body=%s; want 404", late.Code, late.Body.String())
	}
	assertLegacyErrorResponse(t, late, participantWorkLegacyClosedCode)
	if got := registry.ActiveCount("room-1", "pt-worker"); got != 0 {
		t.Fatalf("late legacy PUT recreated released lease: count = %d", got)
	}
}

func TestParticipantWorkLeaseAPILegacyRenewalAfterRetentionDoesNotRecreateLease(t *testing.T) {
	handler, registry := newParticipantWorkTestHandler(t, true)
	leaseID := worklease.NewID()
	leasePath := "/api/v1/channels/csgclaw/participants/worker/work-leases/" + leaseID
	legacyBody := map[string]any{
		"room_id":    "room-1",
		"request_id": "message-legacy",
		"kind":       "agent_turn",
	}
	startBody := map[string]any{
		"room_id":    "room-1",
		"request_id": "message-legacy",
		"kind":       "agent_turn",
		"renew":      false,
	}
	started := performParticipantWorkRequest(t, handler, http.MethodPut, leasePath, startBody)
	if started.Code != http.StatusOK {
		t.Fatalf("start status = %d, body=%s", started.Code, started.Body.String())
	}
	patched := performParticipantWorkRequest(t, handler, http.MethodPatch, leasePath, map[string]any{
		"capabilities": []string{"turn_stop_v1"},
		"sequence":     1,
		"phase":        "working",
	})
	if patched.Code != http.StatusOK {
		t.Fatalf("patch status = %d, body=%s", patched.Code, patched.Body.String())
	}
	now := time.Now().UTC()
	expireAt := now.Add(30 * time.Second)
	registry.Sweep(expireAt)
	registry.Sweep(expireAt.Add(worklease.ExpiredLeaseRetention + time.Second))

	// Legacy clients renew by repeating PUT without the renew field. Once the
	// grace retention has passed, the old ID is retired and must return 404
	// without creating a replacement record at revision 1.
	legacyRenew := performParticipantWorkRequest(t, handler, http.MethodPut, leasePath, legacyBody)
	if legacyRenew.Code != http.StatusNotFound {
		t.Fatalf("legacy renew after retention status = %d, body=%s; want 404", legacyRenew.Code, legacyRenew.Body.String())
	}
	assertLegacyErrorResponse(t, legacyRenew, participantWorkLegacyClosedCode)
	if got := registry.ActiveCount("room-1", "pt-worker"); got != 0 {
		t.Fatalf("legacy renew created active lease: count = %d", got)
	}
	// After the retired tombstone is swept, a late legacy PUT must still not
	// resurrect the old lease ID. The dedicated forgotten code separates the
	// compacted guard from a remembered closed/retired record.
	registry.Sweep(expireAt.Add(worklease.ExpiredLeaseRetention + worklease.RetiredLeaseRetention + 2*time.Second))
	lateLegacy := performParticipantWorkRequest(t, handler, http.MethodPut, leasePath, legacyBody)
	if lateLegacy.Code != http.StatusNotFound {
		t.Fatalf("late legacy renew after tombstone sweep status = %d, body=%s; want 404", lateLegacy.Code, lateLegacy.Body.String())
	}
	assertLegacyErrorResponse(t, lateLegacy, participantWorkLegacyForgottenCode)
	if got := registry.ActiveCount("room-1", "pt-worker"); got != 0 {
		t.Fatalf("late legacy renew resurrected lease: count = %d", got)
	}
	freshPath := "/api/v1/channels/csgclaw/participants/worker/work-leases/" + worklease.NewID()
	freshBody := map[string]any{

		"renew": false, "room_id": "room-1",
		"request_id":   "message-fresh-legacy",
		"kind":         "agent_turn",
		"capabilities": []string{"turn_stop_v1"},
	}
	fresh := performParticipantWorkRequest(t, handler, http.MethodPut, freshPath, freshBody)
	if fresh.Code != http.StatusOK {
		t.Fatalf("fresh lease status = %d, body=%s", fresh.Code, fresh.Body.String())
	}
	var update apitypes.ParticipantWorkUpdate
	if err := json.Unmarshal(fresh.Body.Bytes(), &update); err != nil {
		t.Fatal(err)
	}
	if update.Revision != 1 || len(update.Capabilities) != 1 || update.Capabilities[0] != "turn_stop_v1" {
		t.Fatalf("fresh lease update = %+v, want revision 1 with turn_stop_v1", update)
	}

	// The same terminal-ID rule applies after a closed lease tombstone is
	// swept: an old closed ID is never created again by a legacy PUT.
	closedPath := "/api/v1/channels/csgclaw/participants/worker/work-leases/" + worklease.NewID()
	closedBody := map[string]any{
		"room_id":      "room-1",
		"request_id":   "message-closed-legacy",
		"kind":         "agent_turn",
		"capabilities": []string{"turn_stop_v1"},
		"renew":        false,
	}
	if rec := performParticipantWorkRequest(t, handler, http.MethodPut, closedPath, closedBody); rec.Code != http.StatusOK {
		t.Fatalf("closed fixture create status = %d, body=%s", rec.Code, rec.Body.String())
	}
	if rec := performParticipantWorkRequest(t, handler, http.MethodDelete, closedPath, nil); rec.Code != http.StatusNoContent {
		t.Fatalf("closed fixture delete status = %d, body=%s", rec.Code, rec.Body.String())
	}
	if rec := performParticipantWorkRequest(t, handler, http.MethodDelete, freshPath, nil); rec.Code != http.StatusNoContent {
		t.Fatalf("fresh fixture delete status = %d, body=%s", rec.Code, rec.Body.String())
	}
	registry.Sweep(expireAt.Add(worklease.ExpiredLeaseRetention + worklease.TombstoneTTL + 3*time.Second))
	legacyClosedBody := map[string]any{
		"room_id":    "room-1",
		"request_id": "message-closed-legacy",
		"kind":       "agent_turn",
	}
	lateClosed := performParticipantWorkRequest(t, handler, http.MethodPut, closedPath, legacyClosedBody)
	if lateClosed.Code != http.StatusNotFound {
		t.Fatalf("legacy renew after closed tombstone sweep status = %d, body=%s; want 404", lateClosed.Code, lateClosed.Body.String())
	}
	if got := registry.ActiveCount("room-1", "pt-worker"); got != 0 {
		t.Fatalf("late legacy renew recreated closed lease: count = %d", got)
	}
}

func TestParticipantWorkLeaseAPIValidationAndAuth(t *testing.T) {
	handler, _ := newParticipantWorkTestHandler(t, false)
	leaseID := worklease.NewID()
	path := "/api/v1/channels/csgclaw/participants/worker/work-leases/" + leaseID

	unauthorized := performParticipantWorkRequest(t, handler, http.MethodPut, path, map[string]any{

		"renew": false, "room_id": "room-1",
		"request_id": "message-1",
		"kind":       "agent_turn",
	})
	if unauthorized.Code != http.StatusUnauthorized {
		t.Fatalf("unauthorized status = %d", unauthorized.Code)
	}

	request := httptest.NewRequest(http.MethodPut, path, bytes.NewBufferString(`{"room_id":"room-1","request_id":"message-1","kind":"other"}`))
	request.Header.Set("Authorization", "Bearer secret")
	recorder := httptest.NewRecorder()
	handler.Routes().ServeHTTP(recorder, request)
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("invalid kind status = %d", recorder.Code)
	}

	unknownRoom := httptest.NewRequest(http.MethodPut, path, bytes.NewBufferString(`{"room_id":"missing","request_id":"message-1","kind":"agent_turn"}`))
	unknownRoom.Header.Set("Authorization", "Bearer secret")
	recorder = httptest.NewRecorder()
	handler.Routes().ServeHTTP(recorder, unknownRoom)
	if recorder.Code != http.StatusNotFound {
		t.Fatalf("unknown room status = %d", recorder.Code)
	}

	wrongChannelPath := "/api/v1/channels/feishu/participants/worker/work-leases/" + leaseID
	wrongChannel := httptest.NewRequest(http.MethodDelete, wrongChannelPath, nil)
	wrongChannel.Header.Set("Authorization", "Bearer secret")
	recorder = httptest.NewRecorder()
	handler.Routes().ServeHTTP(recorder, wrongChannel)
	if recorder.Code != http.StatusNotFound {
		t.Fatalf("wrong channel status = %d", recorder.Code)
	}
}

func TestParticipantWorkStatusAndStopAPI(t *testing.T) {
	handler, registry := newParticipantWorkTestHandler(t, true)
	leaseID := worklease.NewID()
	leasePath := "/api/v1/channels/csgclaw/participants/worker/work-leases/" + leaseID
	started := performParticipantWorkRequest(t, handler, http.MethodPut, leasePath, map[string]any{

		"renew": false, "room_id": "room-1",
		"request_id":   "message-1",
		"task_id":      "task-7",
		"task_attempt": 2,
		"kind":         "agent_turn",
	})
	if started.Code != http.StatusOK {
		t.Fatalf("start status = %d, body=%s", started.Code, started.Body.String())
	}

	patchBody := map[string]any{
		"capabilities": []string{"thinking_status_v1", "turn_stop_v1", "work_stage_v1"},
		"sequence":     1,
		"phase":        "thinking",
		"stage":        "thinking",
		"thinking": map[string]any{
			"format":    "plain_text",
			"text":      "checking configuration",
			"truncated": false,
		},
	}
	patched := performParticipantWorkRequest(t, handler, http.MethodPatch, leasePath, patchBody)
	if patched.Code != http.StatusOK {
		t.Fatalf("patch status = %d, body=%s", patched.Code, patched.Body.String())
	}
	if !bytes.Contains(patched.Body.Bytes(), []byte(`"thinking":{"format":"plain_text","text":"checking configuration"`)) {
		t.Fatalf("patch body = %s", patched.Body.String())
	}
	if !bytes.Contains(patched.Body.Bytes(), []byte(`"stage":"thinking"`)) {
		t.Fatalf("patch stage body = %s", patched.Body.String())
	}
	stale := performParticipantWorkRequest(t, handler, http.MethodPatch, leasePath, patchBody)
	if stale.Code != http.StatusNoContent {
		t.Fatalf("stale patch status = %d, body=%s", stale.Code, stale.Body.String())
	}

	stopPath := "/api/v1/channels/csgclaw/participants/worker/work:stop"
	stopped := performParticipantWorkRequest(t, handler, http.MethodPost, stopPath, map[string]any{
		"room_id":    "room-1",
		"lease_id":   leaseID,
		"request_id": "message-1",
	})
	if stopped.Code != http.StatusAccepted {
		t.Fatalf("stop status = %d, body=%s", stopped.Code, stopped.Body.String())
	}
	var stopResponse apitypes.ParticipantWorkStopResponse
	if err := json.Unmarshal(stopped.Body.Bytes(), &stopResponse); err != nil {
		t.Fatal(err)
	}
	if !stopResponse.Accepted || stopResponse.LeaseID != leaseID || stopResponse.TaskID != "task-7" || stopResponse.TaskAttempt != 2 || stopResponse.State != "stop_requested" {
		t.Fatalf("stop response = %#v", stopResponse)
	}
	messages, err := handler.im.ListMessages("room-1")
	if err != nil {
		t.Fatal(err)
	}
	if len(messages) != 0 {
		t.Fatalf("messages before runtime confirmation = %#v, want none", messages)
	}
	repeatedStop := performParticipantWorkRequest(t, handler, http.MethodPost, stopPath, map[string]any{
		"room_id":    "room-1",
		"lease_id":   leaseID,
		"request_id": "message-1",
	})
	if repeatedStop.Code != http.StatusAccepted {
		t.Fatalf("repeated stop status = %d, body=%s", repeatedStop.Code, repeatedStop.Body.String())
	}
	messages, err = handler.im.ListMessages("room-1")
	if err != nil {
		t.Fatal(err)
	}
	if len(messages) != 0 {
		t.Fatalf("messages after repeated stop request = %#v, want none", messages)
	}

	renewed := performParticipantWorkRequest(t, handler, http.MethodPut, leasePath, map[string]any{

		"renew": false, "room_id": "room-1",
		"request_id":   "message-1",
		"task_id":      "task-7",
		"task_attempt": 2,
		"kind":         "agent_turn",
	})
	if renewed.Code != http.StatusOK || !bytes.Contains(renewed.Body.Bytes(), []byte(`"stop_requested_at"`)) {
		t.Fatalf("renew after stop status=%d body=%s", renewed.Code, renewed.Body.String())
	}
	released := performParticipantWorkRequest(t, handler, http.MethodDelete, leasePath, map[string]any{
		"outcome": apitypes.ParticipantWorkOutcomeStopped,
	})
	if released.Code != http.StatusNoContent || registry.ActiveCount("room-1", "worker") != 0 {
		t.Fatalf("release status=%d active=%d", released.Code, registry.ActiveCount("room-1", "worker"))
	}
	messages, err = handler.im.ListMessages("room-1")
	if err != nil {
		t.Fatal(err)
	}
	if len(messages) != 1 ||
		messages[0].ID != "msg-turn-stopped-"+leaseID ||
		messages[0].SenderID != "user-worker" ||
		messages[0].Content != "Conversation interrupted" {
		t.Fatalf("confirmed stop messages = %#v", messages)
	}
	csgclawMetadata, ok := messages[0].Metadata["csgclaw"].(map[string]any)
	if !ok || csgclawMetadata["delivery_kind"] != "turn_stopped" || csgclawMetadata["lease_id"] != leaseID {
		t.Fatalf("stop message metadata = %#v", messages[0].Metadata)
	}
	if taskmeta.ID(messages[0].Metadata) != "task-7" || taskmeta.Attempt(messages[0].Metadata) != 2 {
		t.Fatalf("stop message task metadata = %#v", messages[0].Metadata)
	}
	repeatedRelease := performParticipantWorkRequest(t, handler, http.MethodDelete, leasePath, map[string]any{
		"outcome": apitypes.ParticipantWorkOutcomeStopped,
	})
	if repeatedRelease.Code != http.StatusNoContent {
		t.Fatalf("repeated release status = %d, body=%s", repeatedRelease.Code, repeatedRelease.Body.String())
	}
	messages, err = handler.im.ListMessages("room-1")
	if err != nil {
		t.Fatal(err)
	}
	if len(messages) != 1 {
		t.Fatalf("repeated release messages = %#v, want one idempotent record", messages)
	}
	late := performParticipantWorkRequest(t, handler, http.MethodPatch, leasePath, map[string]any{
		"capabilities": []string{"thinking_status_v1", "turn_stop_v1", "work_stage_v1"},
		"sequence":     2,
		"phase":        "working",
	})
	if late.Code != http.StatusGone {
		t.Fatalf("late patch status = %d, body=%s", late.Code, late.Body.String())
	}
}

func TestParticipantControlRecordIsNotDispatchedAsAgentInput(t *testing.T) {
	if !isParticipantControlRecord(im.Message{Metadata: map[string]any{
		"csgclaw": map[string]any{"delivery_kind": "turn_stopped"},
	}}) {
		t.Fatal("turn stop record was not recognized as participant control")
	}
	if isParticipantControlRecord(im.Message{Metadata: map[string]any{
		"csgclaw": map[string]any{"delivery_kind": "final"},
	}}) {
		t.Fatal("ordinary participant message was recognized as control")
	}
}

func TestParticipantWorkStatusValidation(t *testing.T) {
	handler, _ := newParticipantWorkTestHandler(t, true)
	leaseID := worklease.NewID()
	path := "/api/v1/channels/csgclaw/participants/worker/work-leases/" + leaseID
	performParticipantWorkRequest(t, handler, http.MethodPut, path, map[string]any{

		"renew": false, "room_id": "room-1", "request_id": "message-1", "kind": "agent_turn",
	})
	unknown := httptest.NewRequest(
		http.MethodPatch,
		path,
		bytes.NewBufferString(`{"capabilities":["thinking_status_v1"],"sequence":1,"phase":"working","extra":true}`),
	)
	recorder := httptest.NewRecorder()
	handler.Routes().ServeHTTP(recorder, unknown)
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("unknown field status = %d", recorder.Code)
	}
	emptyThinking := performParticipantWorkRequest(t, handler, http.MethodPatch, path, map[string]any{
		"capabilities": []string{"thinking_status_v1", "turn_stop_v1", "work_stage_v1"},
		"sequence":     1,
		"phase":        "thinking",
		"stage":        "thinking",
		"thinking": map[string]any{
			"format":    "plain_text",
			"text":      "  ",
			"truncated": false,
		},
	})
	if emptyThinking.Code != http.StatusBadRequest {
		t.Fatalf("empty thinking status = %d, body=%s", emptyThinking.Code, emptyThinking.Body.String())
	}
}

func TestParticipantWorkStopReportsDeliveryFailureAndTimeout(t *testing.T) {
	handler, registry := newParticipantWorkTestHandler(t, true)
	leaseID := worklease.NewID()
	leasePath := "/api/v1/channels/csgclaw/participants/worker/work-leases/" + leaseID
	performParticipantWorkRequest(t, handler, http.MethodPut, leasePath, map[string]any{

		"renew": false, "room_id": "room-1", "request_id": "message-1", "kind": "agent_turn",
	})
	performParticipantWorkRequest(t, handler, http.MethodPatch, leasePath, map[string]any{
		"capabilities": []string{"turn_stop_v1"},
		"sequence":     1,
		"phase":        "working",
	})
	stopPath := "/api/v1/channels/csgclaw/participants/worker/work:stop"
	stopBody := map[string]any{"room_id": "room-1", "lease_id": leaseID, "request_id": "message-1"}

	unregister := registry.RegisterTurnController("pt-worker", apiTurnControllerFunc(func(context.Context, agentruntime.TurnRef) error {
		return agentruntime.ErrTurnControlUnavailable
	}))
	failed := performParticipantWorkRequest(t, handler, http.MethodPost, stopPath, stopBody)
	unregister()
	if failed.Code != http.StatusBadGateway {
		t.Fatalf("failed stop status = %d, body=%s", failed.Code, failed.Body.String())
	}
	messages, err := handler.im.ListMessages("room-1")
	if err != nil {
		t.Fatal(err)
	}
	if len(messages) != 0 {
		t.Fatalf("failed stop messages = %#v, want none", messages)
	}

	unregister = registry.RegisterTurnController("pt-worker", apiTurnControllerFunc(func(context.Context, agentruntime.TurnRef) error {
		return context.DeadlineExceeded
	}))
	defer unregister()
	timedOut := performParticipantWorkRequest(t, handler, http.MethodPost, stopPath, stopBody)
	if timedOut.Code != http.StatusGatewayTimeout {
		t.Fatalf("timed out stop status = %d, body=%s", timedOut.Code, timedOut.Body.String())
	}
	finished := performParticipantWorkRequest(t, handler, http.MethodDelete, leasePath, map[string]any{
		"outcome": apitypes.ParticipantWorkOutcomeStopTimedOut,
	})
	if finished.Code != http.StatusNoContent {
		t.Fatalf("timed out finish status = %d, body=%s", finished.Code, finished.Body.String())
	}
	messages, err = handler.im.ListMessages("room-1")
	if err != nil {
		t.Fatal(err)
	}
	if len(messages) != 0 {
		t.Fatalf("failed or timed out stop messages = %#v, want none", messages)
	}
}

func TestAutonomousStopKeepsHumanMessageSentDuringCancellation(t *testing.T) {
	h := newAppTaskTestHandler(t)
	h.serverNoAuth = true
	room, source := createAutonomousTaskFixture(t, h)
	h.SetParticipantService(participant.NewService(participant.NewMemoryStore([]apitypes.Participant{{
		ID: "pt-dev", Channel: participant.ChannelCSGClaw, Type: participant.TypeAgent,
		ChannelUserRef: "user-dev", LifecycleStatus: participant.LifecycleStatusActive,
	}})))
	registry := worklease.NewRegistry(h.participant, h.im, worklease.NewBus(),
		worklease.WithTurnControlDispatcher(worklease.NewTurnControlDispatcher(nil)))
	h.participantWork = registry
	leaseID := worklease.NewID()
	leasePath := "/api/v1/channels/csgclaw/participants/dev/work-leases/" + leaseID
	started := performParticipantWorkRequest(t, h, http.MethodPut, leasePath, map[string]any{

		"renew": false, "room_id": room.ID, "request_id": source.ID, "kind": "agent_turn",
	})
	if started.Code != http.StatusOK {
		t.Fatalf("start: %d %s", started.Code, started.Body.String())
	}
	patched := performParticipantWorkRequest(t, h, http.MethodPatch, leasePath, map[string]any{
		"capabilities": []string{"turn_stop_v1"}, "sequence": 1, "phase": "working",
	})
	if patched.Code != http.StatusOK {
		t.Fatalf("status: %d %s", patched.Code, patched.Body.String())
	}
	var next im.Message
	unregister := registry.RegisterTurnController("pt-dev", apiTurnControllerFunc(func(context.Context, agentruntime.TurnRef) error {
		var err error
		next, err = h.im.CreateMessage(im.CreateMessageRequest{RoomID: room.ID, SenderID: "admin", Content: "New request"})
		return err
	}))
	defer unregister()
	stopped := performParticipantWorkRequest(t, h, http.MethodPost, "/api/v1/channels/csgclaw/participants/dev/work:stop", map[string]any{
		"room_id": room.ID, "lease_id": leaseID, "request_id": source.ID,
	})
	if stopped.Code != http.StatusAccepted {
		t.Fatalf("stop: %d %s", stopped.Code, stopped.Body.String())
	}
	if _, admitted, err := h.im.AdmitAutonomousNotification(room.ID, next.ID, "pt-dev"); err != nil || !admitted {
		t.Fatalf("human message during cancellation was suppressed: admitted=%v err=%v", admitted, err)
	}
}

func TestParticipantWorkEventsMergeWithIMEvents(t *testing.T) {
	imBus := im.NewBus()
	workBus := worklease.NewBus()
	handler := &Handler{imBus: imBus, workBus: workBus}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	request := httptest.NewRequest(http.MethodGet, "/api/v1/events", nil).WithContext(ctx)
	writer := &participantWorkSSEWriter{header: make(http.Header), flushed: make(chan struct{}, 4)}
	done := make(chan struct{})
	go func() {
		handler.handleIMEvents(writer, request)
		close(done)
	}()

	waitForParticipantWorkFlush(t, writer.flushed)
	workBus.Publish(worklease.Event{
		Type:   worklease.EventTypeParticipantWorkUpdated,
		RoomID: "room-1",
		Work: apitypes.ParticipantWorkUpdate{
			RegistryEpoch: "epoch-1",
			LeaseID:       worklease.NewID(),
			ParticipantID: "pt-worker",
			UserID:        "user-worker",
			RoomID:        "room-1",
			RequestID:     "message-1",
			Kind:          apitypes.ParticipantWorkKindAgentTurn,
			State:         apitypes.ParticipantWorkStateWorking,
			Reason:        apitypes.ParticipantWorkReasonStarted,
			Revision:      1,
			ExpiresAt:     time.Now().Add(15 * time.Second),
		},
	})
	waitForParticipantWorkFlush(t, writer.flushed)
	imBus.Publish(im.Event{Type: im.EventTypeRoomDeleted, RoomID: "room-2"})
	waitForParticipantWorkFlush(t, writer.flushed)
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("SSE handler did not stop")
	}

	body, err := io.ReadAll(bytes.NewReader(writer.body.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(body, []byte(`"type":"participant.work.updated"`)) ||
		!bytes.Contains(body, []byte(`"work":{"registry_epoch":"epoch-1"`)) ||
		!bytes.Contains(body, []byte(`"type":"room.deleted"`)) {
		t.Fatalf("merged SSE body = %s", body)
	}
}

func TestParticipantWorkStopControlMergesWithParticipantEvents(t *testing.T) {
	handler, _ := newParticipantWorkTestHandler(t, true)
	leaseID := worklease.NewID()
	leasePath := "/api/v1/channels/csgclaw/participants/worker/work-leases/" + leaseID
	performParticipantWorkRequest(t, handler, http.MethodPut, leasePath, map[string]any{

		"renew": false, "room_id": "room-1", "request_id": "message-1", "kind": "agent_turn",
	})
	performParticipantWorkRequest(t, handler, http.MethodPatch, leasePath, map[string]any{
		"capabilities": []string{"thinking_status_v1", "turn_stop_v1"},
		"sequence":     1,
		"phase":        "working",
	})

	ctx, cancel := context.WithCancel(context.Background())
	request := httptest.NewRequest(
		http.MethodGet,
		"/api/v1/channels/csgclaw/participants/worker/events",
		nil,
	).WithContext(ctx)
	writer := &participantWorkSSEWriter{header: make(http.Header), flushed: make(chan struct{}, 4)}
	done := make(chan struct{})
	go func() {
		handler.Routes().ServeHTTP(writer, request)
		close(done)
	}()
	waitForParticipantWorkFlush(t, writer.flushed)

	stop := performParticipantWorkRequest(
		t,
		handler,
		http.MethodPost,
		"/api/v1/channels/csgclaw/participants/worker/work:stop",
		map[string]any{"room_id": "room-1", "lease_id": leaseID, "request_id": "message-1"},
	)
	if stop.Code != http.StatusAccepted {
		t.Fatalf("stop status = %d, body=%s", stop.Code, stop.Body.String())
	}
	waitForParticipantWorkFlush(t, writer.flushed)
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("participant SSE handler did not stop")
	}
	body := writer.body.String()
	if !strings.Contains(body, "event: participant.work.stop_requested") ||
		!strings.Contains(body, `"lease_id":"`+leaseID+`"`) {
		t.Fatalf("participant control SSE body = %s", body)
	}
}

func TestParticipantWorkStopByRequestStopsOnlyTheMatchingRoomTurn(t *testing.T) {
	handler, registry := newParticipantWorkTestHandler(t, true)
	leaseID := worklease.NewID()
	leasePath := "/api/v1/channels/csgclaw/participants/worker/work-leases/" + leaseID
	if started := performParticipantWorkRequest(t, handler, http.MethodPut, leasePath, map[string]any{

		"renew": false, "room_id": "room-1",
		"request_id": "message-1",
		"kind":       "agent_turn",
	}); started.Code != http.StatusOK {
		t.Fatalf("start status = %d, body=%s", started.Code, started.Body.String())
	}
	if patched := performParticipantWorkRequest(t, handler, http.MethodPatch, leasePath, map[string]any{
		"capabilities": []string{"thinking_status_v1", "turn_stop_v1"},
		"sequence":     1,
		"phase":        "working",
	}); patched.Code != http.StatusOK {
		t.Fatalf("patch status = %d, body=%s", patched.Code, patched.Body.String())
	}

	stopPath := "/api/v1/channels/csgclaw/work:stop"
	if missing := performParticipantWorkRequest(t, handler, http.MethodPost, stopPath, map[string]any{
		"room_id": "room-1", "request_id": "message-unknown",
	}); missing.Code != http.StatusNotFound {
		t.Fatalf("missing request status = %d, body=%s", missing.Code, missing.Body.String())
	}
	if wrongThread := performParticipantWorkRequest(t, handler, http.MethodPost, stopPath, map[string]any{
		"room_id": "room-1", "request_id": "message-1", "thread_root_id": "thread-9",
	}); wrongThread.Code != http.StatusNotFound {
		t.Fatalf("wrong thread status = %d, body=%s", wrongThread.Code, wrongThread.Body.String())
	}
	if invalid := performParticipantWorkRequest(t, handler, http.MethodPost, stopPath, map[string]any{
		"room_id": "room-1",
	}); invalid.Code != http.StatusBadRequest {
		t.Fatalf("invalid status = %d, body=%s", invalid.Code, invalid.Body.String())
	}
	if unknownRoom := performParticipantWorkRequest(t, handler, http.MethodPost, stopPath, map[string]any{
		"room_id": "room-missing", "request_id": "message-1",
	}); unknownRoom.Code != http.StatusNotFound {
		t.Fatalf("unknown room status = %d, body=%s", unknownRoom.Code, unknownRoom.Body.String())
	}
	if wrongSender := performParticipantWorkRequest(t, handler, http.MethodPost, stopPath, map[string]any{
		"room_id": "room-1", "request_id": "message-1", "sender_id": "user-other",
	}); wrongSender.Code != http.StatusNotFound {
		t.Fatalf("wrong sender status = %d, body=%s", wrongSender.Code, wrongSender.Body.String())
	}

	stopped := performParticipantWorkRequest(t, handler, http.MethodPost, stopPath, map[string]any{
		"room_id": "room-1", "request_id": "message-1", "sender_id": "user-worker",
	})
	if stopped.Code != http.StatusAccepted {
		t.Fatalf("stop status = %d, body=%s", stopped.Code, stopped.Body.String())
	}
	var stopResponse apitypes.ParticipantWorkStopResponse
	if err := json.Unmarshal(stopped.Body.Bytes(), &stopResponse); err != nil {
		t.Fatal(err)
	}
	if !stopResponse.Accepted || stopResponse.LeaseID != leaseID || stopResponse.ParticipantID != "pt-worker" ||
		stopResponse.RequestID != "message-1" || stopResponse.State != "stop_requested" {
		t.Fatalf("stop response = %#v", stopResponse)
	}
	if active := registry.ActiveWork("room-1"); len(active) != 1 || active[0].StopState != apitypes.ParticipantWorkStopStateRequested || active[0].LeaseID != leaseID {
		t.Fatalf("room-1 active work = %#v", active)
	}
}

func TestParticipantWorkStopByRequestReconcilesPersistedRunningTurnWithoutLease(t *testing.T) {
	handler, _ := newParticipantWorkTestHandler(t, true)
	metadata := map[string]any{"csgclaw": map[string]any{
		"delivery_kind": "activity",
		"request_id":    "message-stale",
		"turn_progress": map[string]any{
			"id": "turn", "revision": float64(1), "status": "running",
			"capabilities": []any{"turn_stop_v1"},
			"started_at":   "2026-12-29T11:59:00Z", "updated_at": "2026-12-29T11:59:30Z", "items": []any{},
		},
	}}
	if _, err := handler.im.DeliverMessage(im.DeliverMessageRequest{
		RoomID: "room-1", SenderID: "user-admin", MessageID: "message-stale",
		Content: "partial", Metadata: metadata,
	}); err != nil {
		t.Fatal(err)
	}
	stopPath := "/api/v1/channels/csgclaw/work:stop"
	reconciled := performParticipantWorkRequest(t, handler, http.MethodPost, stopPath, map[string]any{
		"room_id": "room-1", "request_id": "message-stale",
	})
	if reconciled.Code != http.StatusNoContent {
		t.Fatalf("reconcile status = %d, body=%s", reconciled.Code, reconciled.Body.String())
	}
	room, _ := handler.im.Room("room-1")
	if len(room.Messages) != 1 {
		t.Fatalf("room messages = %+v", room.Messages)
	}
	meta, _ := room.Messages[0].Metadata["csgclaw"].(map[string]any)
	progress, _ := meta["turn_progress"].(map[string]any)
	if progress["status"] != "interrupted" || progress["revision"] != float64(2) {
		t.Fatalf("reconciled progress = %+v", progress)
	}
	if repeated := performParticipantWorkRequest(t, handler, http.MethodPost, stopPath, map[string]any{
		"room_id": "room-1", "request_id": "message-stale",
	}); repeated.Code != http.StatusNoContent {
		t.Fatalf("repeated reconcile status = %d, body=%s", repeated.Code, repeated.Body.String())
	}
}

type apiMatchingTurnController struct {
	stop   func(context.Context, agentruntime.TurnRef) error
	room   string
	req    string
	thread string
}

func (c apiMatchingTurnController) StopTurn(ctx context.Context, ref agentruntime.TurnRef) error {
	if c.stop == nil {
		return nil
	}
	return c.stop(ctx, ref)
}

func (c apiMatchingTurnController) TurnRefForRequest(roomID, requestID, threadRootID string) (agentruntime.TurnRef, bool) {
	if roomID != c.room || requestID != c.req || threadRootID != c.thread {
		return agentruntime.TurnRef{}, false
	}
	return agentruntime.TurnRef{
		ParticipantID: "pt-worker", LeaseID: "lease-live",
		RoomID: roomID, ThreadRootID: threadRootID, RequestID: requestID,
	}, true
}

func TestParticipantWorkStopByRequestStopsLiveRuntimeWithoutLeaseBeforeReconciling(t *testing.T) {
	handler, registry := newParticipantWorkTestHandlerWithControlSubscriber(t, true, false)
	if _, err := handler.im.DeliverMessage(im.DeliverMessageRequest{
		RoomID: "room-1", SenderID: "u-worker", MessageID: "message-live", Content: "partial",
		Metadata: map[string]any{"csgclaw": map[string]any{
			"delivery_kind": "activity",
			"request_id":    "message-live",
			"turn_progress": map[string]any{
				"id": "turn", "revision": float64(1), "status": "running",
				"capabilities": []any{"turn_stop_v1"},
				"started_at":   "2026-12-29T11:59:00Z", "updated_at": "2026-12-29T11:59:30Z", "items": []any{},
			},
		}},
	}); err != nil {
		t.Fatal(err)
	}
	var stoppedRefs []agentruntime.TurnRef
	unregister := registry.RegisterTurnController("pt-worker", apiMatchingTurnController{
		room: "room-1", req: "message-live",
		stop: func(_ context.Context, ref agentruntime.TurnRef) error {
			stoppedRefs = append(stoppedRefs, ref)
			return nil
		},
	})
	stopPath := "/api/v1/channels/csgclaw/work:stop"
	if wrongSender := performParticipantWorkRequest(t, handler, http.MethodPost, stopPath, map[string]any{
		"room_id": "room-1", "request_id": "message-live", "sender_id": "user-admin",
	}); wrongSender.Code != http.StatusNotFound || len(stoppedRefs) != 0 {
		t.Fatalf("wrong sender status = %d refs=%+v body=%s", wrongSender.Code, stoppedRefs, wrongSender.Body.String())
	}
	accepted := performParticipantWorkRequest(t, handler, http.MethodPost, stopPath, map[string]any{
		"room_id": "room-1", "request_id": "message-live", "sender_id": "user-worker",
	})
	if accepted.Code != http.StatusAccepted {
		t.Fatalf("live runtime stop status = %d, body=%s", accepted.Code, accepted.Body.String())
	}
	if len(stoppedRefs) != 1 || stoppedRefs[0].ParticipantID != "pt-worker" ||
		stoppedRefs[0].RoomID != "room-1" || stoppedRefs[0].RequestID != "message-live" || stoppedRefs[0].LeaseID != "lease-live" {
		t.Fatalf("stopped refs = %+v", stoppedRefs)
	}
	room, _ := handler.im.Room("room-1")
	meta, _ := room.Messages[0].Metadata["csgclaw"].(map[string]any)
	progress, _ := meta["turn_progress"].(map[string]any)
	if progress["status"] != "running" || progress["revision"] != float64(1) {
		t.Fatalf("live runtime progress was closed prematurely: %+v", progress)
	}

	unregister()
	reconciled := performParticipantWorkRequest(t, handler, http.MethodPost, stopPath, map[string]any{
		"room_id": "room-1", "request_id": "message-live", "sender_id": "user-worker",
	})
	if reconciled.Code != http.StatusNoContent {
		t.Fatalf("orphaned reconcile status = %d, body=%s", reconciled.Code, reconciled.Body.String())
	}
	room, _ = handler.im.Room("room-1")
	meta, _ = room.Messages[0].Metadata["csgclaw"].(map[string]any)
	progress, _ = meta["turn_progress"].(map[string]any)
	if progress["status"] != "interrupted" {
		t.Fatalf("orphaned progress = %+v", progress)
	}
}

func TestParticipantWorkStopByRequestUnmappedSenderFailsClosed(t *testing.T) {
	handler, registry := newParticipantWorkTestHandlerWithControlSubscriber(t, true, false)
	if _, err := handler.im.DeliverMessage(im.DeliverMessageRequest{
		RoomID: "room-1", SenderID: "user-admin", MessageID: "message-ghost", Content: "partial",
		Metadata: map[string]any{"csgclaw": map[string]any{
			"delivery_kind": "activity",
			"request_id":    "message-ghost",
			"turn_progress": map[string]any{
				"id": "turn", "revision": float64(1), "status": "running",
				"capabilities": []any{"turn_stop_v1"},
				"started_at":   "2026-12-29T11:59:00Z", "updated_at": "2026-12-29T11:59:30Z", "items": []any{},
			},
		}},
	}); err != nil {
		t.Fatal(err)
	}
	stopped := false
	unregister := registry.RegisterTurnController("pt-worker", apiMatchingTurnController{
		room: "room-1", req: "message-ghost",
		stop: func(context.Context, agentruntime.TurnRef) error {
			stopped = true
			return nil
		},
	})
	defer unregister()
	stopPath := "/api/v1/channels/csgclaw/work:stop"
	recorder := performParticipantWorkRequest(t, handler, http.MethodPost, stopPath, map[string]any{
		"room_id": "room-1", "request_id": "message-ghost", "sender_id": "user-admin",
	})
	if recorder.Code != http.StatusNotFound || stopped {
		t.Fatalf("unmapped sender stop status = %d stopped=%v body=%s; want 404 without wildcard controller stop", recorder.Code, stopped, recorder.Body.String())
	}
	if progress := turnProgressStatus(t, handler, "message-ghost"); progress != "running" {
		t.Fatalf("unmapped sender reconciled another participant's progress: %s", progress)
	}
}

type failingRequestStopRegistry struct {
	*worklease.Registry
	errs []error
}

func (r *failingRequestStopRegistry) RequestStop(ctx context.Context, participantID string, request apitypes.ParticipantWorkStopRequest) (apitypes.ParticipantWorkStopResponse, error) {
	if len(r.errs) > 0 {
		err := r.errs[0]
		r.errs = r.errs[1:]
		// Simulate the lease leaving the active view between the snapshot and
		// RequestStop so the request-level fallback sees the real post-race state.
		_ = r.Registry.Stop(context.Background(), participantID, request.LeaseID)
		return apitypes.ParticipantWorkStopResponse{}, err
	}
	return r.Registry.RequestStop(ctx, participantID, request)
}

func deliverRunningTurnProgress(t *testing.T, handler *Handler, messageID, requestID string, capabilities []any) {
	t.Helper()
	metadata := map[string]any{"csgclaw": map[string]any{
		"delivery_kind": "activity",
		"request_id":    requestID,
		"turn_progress": map[string]any{
			"id": "turn", "revision": float64(1), "status": "running",
			"capabilities": capabilities,
			"started_at":   "2026-12-29T11:59:00Z", "updated_at": "2026-12-29T11:59:30Z", "items": []any{},
		},
	}}
	if _, err := handler.im.DeliverMessage(im.DeliverMessageRequest{
		RoomID: "room-1", SenderID: "u-worker", MessageID: messageID,
		Content: "partial", Metadata: metadata,
	}); err != nil {
		t.Fatal(err)
	}
}

func turnProgressStatus(t *testing.T, handler *Handler, messageID string) string {
	t.Helper()
	room, _ := handler.im.Room("room-1")
	for _, message := range room.Messages {
		if message.ID != messageID {
			continue
		}
		meta, _ := message.Metadata["csgclaw"].(map[string]any)
		progress, _ := meta["turn_progress"].(map[string]any)
		status, _ := progress["status"].(string)
		return status
	}
	t.Fatalf("missing message %s", messageID)
	return ""
}

func TestParticipantWorkStopByRequestNoCapabilityUsesRegisteredController(t *testing.T) {
	handler, registry := newParticipantWorkTestHandlerWithControlSubscriber(t, true, false)
	deliverRunningTurnProgress(t, handler, "message-controller-nocap", "message-controller-nocap", []any{})
	var stoppedRefs []agentruntime.TurnRef
	unregister := registry.RegisterTurnController("pt-worker", apiMatchingTurnController{
		room: "room-1", req: "message-controller-nocap",
		stop: func(_ context.Context, ref agentruntime.TurnRef) error {
			stoppedRefs = append(stoppedRefs, ref)
			return nil
		},
	})
	defer unregister()
	rec := performParticipantWorkRequest(t, handler, http.MethodPost, "/api/v1/channels/csgclaw/work:stop", map[string]any{
		"room_id": "room-1", "request_id": "message-controller-nocap",
	})
	if rec.Code != http.StatusAccepted {
		t.Fatalf("stop without capability but live controller status = %d, body=%s", rec.Code, rec.Body.String())
	}
	if len(stoppedRefs) != 1 || stoppedRefs[0].LeaseID != "lease-live" {
		t.Fatalf("stopped refs = %+v, want live controller ref", stoppedRefs)
	}
	if status := turnProgressStatus(t, handler, "message-controller-nocap"); status != "running" {
		t.Fatalf("live controller stop changed progress to %q, want runtime to confirm", status)
	}
}

func TestParticipantWorkStopByRequestFallsBackWhenMatchedLeaseStopsConcurrently(t *testing.T) {
	for _, tc := range []struct {
		name   string
		err    error
		status int
	}{
		{name: "closed", err: worklease.ErrClosed, status: http.StatusAccepted},
		{name: "not_found", err: worklease.ErrLeaseNotFound, status: http.StatusNoContent},
	} {
		t.Run(tc.name, func(t *testing.T) {
			handler, registry := newParticipantWorkTestHandlerWithControlSubscriber(t, true, false)
			requestID := "message-race-" + tc.name
			messageID := "turn-" + requestID
			deliverRunningTurnProgress(t, handler, messageID, requestID, []any{"turn_stop_v1"})
			leaseID := worklease.NewID()
			started := performParticipantWorkRequest(t, handler, http.MethodPut,
				"/api/v1/channels/csgclaw/participants/worker/work-leases/"+leaseID, map[string]any{
					"renew": false, "room_id": "room-1", "request_id": requestID, "kind": "agent_turn",
					"capabilities": []string{"turn_stop_v1"},
				})
			if started.Code != http.StatusOK {
				t.Fatalf("start status = %d, body=%s", started.Code, started.Body.String())
			}
			if tc.status == http.StatusAccepted {
				unregister := registry.RegisterTurnController("pt-worker", apiMatchingTurnController{
					room: "room-1", req: requestID,
				})
				defer unregister()
			}
			wrapped := &failingRequestStopRegistry{Registry: registry, errs: []error{tc.err}}
			handler.participantWork = wrapped
			stopped := performParticipantWorkRequest(t, handler, http.MethodPost, "/api/v1/channels/csgclaw/work:stop", map[string]any{
				"room_id": "room-1", "request_id": requestID,
			})
			if stopped.Code != tc.status {
				t.Fatalf("fallback stop status = %d, body=%s; want %d", stopped.Code, stopped.Body.String(), tc.status)
			}
			wantProgress := "running"
			if tc.status == http.StatusNoContent {
				wantProgress = "interrupted"
			}
			if status := turnProgressStatus(t, handler, messageID); status != wantProgress {
				t.Fatalf("progress status = %q, want %q", status, wantProgress)
			}
		})
	}
}

func TestParticipantWorkStopByRequestDisambiguatesThreadsForSameRequest(t *testing.T) {
	handler, registry := newParticipantWorkTestHandler(t, true)
	stopPath := "/api/v1/channels/csgclaw/work:stop"
	leasePath := func(id string) string {
		return "/api/v1/channels/csgclaw/participants/worker/work-leases/" + id
	}
	leaseA, leaseB := worklease.NewID(), worklease.NewID()
	for _, item := range []struct{ id, thread string }{{leaseA, "thread-a"}, {leaseB, "thread-b"}} {
		rec := performParticipantWorkRequest(t, handler, http.MethodPut, leasePath(item.id), map[string]any{
			"renew": false, "room_id": "room-1", "request_id": "message-shared",
			"thread_root_id": item.thread, "kind": "agent_turn",
			"capabilities": []string{"turn_stop_v1"},
		})
		if rec.Code != http.StatusOK {
			t.Fatalf("start %s status = %d, body=%s", item.thread, rec.Code, rec.Body.String())
		}
	}
	stopped := performParticipantWorkRequest(t, handler, http.MethodPost, stopPath, map[string]any{
		"room_id": "room-1", "request_id": "message-shared", "thread_root_id": "thread-a",
	})
	if stopped.Code != http.StatusAccepted {
		t.Fatalf("stop thread-a status = %d, body=%s", stopped.Code, stopped.Body.String())
	}
	states := map[string]string{}
	for _, work := range registry.ActiveWork("room-1") {
		states[work.LeaseID] = work.StopState
	}
	if states[leaseA] != apitypes.ParticipantWorkStopStateRequested {
		t.Fatalf("thread-a lease stop state = %q, want stop_requested", states[leaseA])
	}
	if states[leaseB] != "" {
		t.Fatalf("thread-b lease stop state = %q, want untouched", states[leaseB])
	}
}

func TestParticipantWorkStopByRequestChecksChannelCapabilityThreadAndAmbiguity(t *testing.T) {
	handler, _ := newParticipantWorkTestHandler(t, true)
	stopPath := "/api/v1/channels/csgclaw/work:stop"
	leasePath := func(id string) string {
		return "/api/v1/channels/csgclaw/participants/worker/work-leases/" + id
	}

	if mismatched := performParticipantWorkRequest(t, handler, http.MethodPost, "/api/v1/channels/codex/work:stop", map[string]any{
		"room_id": "room-1", "request_id": "message-1",
	}); mismatched.Code != http.StatusNotFound {
		t.Fatalf("non-csgclaw channel status = %d, body=%s", mismatched.Code, mismatched.Body.String())
	}

	noCapability := worklease.NewID()
	if started := performParticipantWorkRequest(t, handler, http.MethodPut, leasePath(noCapability), map[string]any{

		"renew": false, "room_id": "room-1", "request_id": "message-no-stop", "kind": "agent_turn",
	}); started.Code != http.StatusOK {
		t.Fatalf("start no-capability status = %d, body=%s", started.Code, started.Body.String())
	}
	if stopped := performParticipantWorkRequest(t, handler, http.MethodPost, stopPath, map[string]any{
		"room_id": "room-1", "request_id": "message-no-stop",
	}); stopped.Code != http.StatusConflict {
		t.Fatalf("stop without capability status = %d, body=%s", stopped.Code, stopped.Body.String())
	}

	threadLease := worklease.NewID()
	if started := performParticipantWorkRequest(t, handler, http.MethodPut, leasePath(threadLease), map[string]any{

		"renew": false, "room_id": "room-1", "request_id": "message-thread", "thread_root_id": "thread-1", "kind": "agent_turn",
	}); started.Code != http.StatusOK {
		t.Fatalf("start thread status = %d, body=%s", started.Code, started.Body.String())
	}
	if patched := performParticipantWorkRequest(t, handler, http.MethodPatch, leasePath(threadLease), map[string]any{
		"capabilities": []string{"turn_stop_v1"}, "sequence": 1, "phase": "working",
	}); patched.Code != http.StatusOK {
		t.Fatalf("patch thread status = %d, body=%s", patched.Code, patched.Body.String())
	}
	if wrongThread := performParticipantWorkRequest(t, handler, http.MethodPost, stopPath, map[string]any{
		"room_id": "room-1", "request_id": "message-thread",
	}); wrongThread.Code != http.StatusNotFound {
		t.Fatalf("missing thread status = %d, body=%s", wrongThread.Code, wrongThread.Body.String())
	}
	if matchedThread := performParticipantWorkRequest(t, handler, http.MethodPost, stopPath, map[string]any{
		"room_id": "room-1", "request_id": "message-thread", "thread_root_id": "thread-1",
	}); matchedThread.Code != http.StatusAccepted {
		t.Fatalf("matching thread status = %d, body=%s", matchedThread.Code, matchedThread.Body.String())
	}

	for i := 0; i < 2; i++ {
		id := worklease.NewID()
		if started := performParticipantWorkRequest(t, handler, http.MethodPut, leasePath(id), map[string]any{

			"renew": false, "room_id": "room-1", "request_id": "message-ambiguous", "kind": "agent_turn",
		}); started.Code != http.StatusOK {
			t.Fatalf("start ambiguous %d status = %d, body=%s", i, started.Code, started.Body.String())
		}
	}
	if ambiguous := performParticipantWorkRequest(t, handler, http.MethodPost, stopPath, map[string]any{
		"room_id": "room-1", "request_id": "message-ambiguous",
	}); ambiguous.Code != http.StatusConflict {
		t.Fatalf("ambiguous leases status = %d, body=%s", ambiguous.Code, ambiguous.Body.String())
	}
	if wrongSender := performParticipantWorkRequest(t, handler, http.MethodPost, stopPath, map[string]any{
		"room_id": "room-1", "request_id": "message-ambiguous", "sender_id": "user-other",
	}); wrongSender.Code != http.StatusNotFound {
		t.Fatalf("wrong sender ambiguous status = %d, body=%s", wrongSender.Code, wrongSender.Body.String())
	}

	// Autonomous progress messages live under the source's deterministic Scion
	// reply topic while the lease keeps the source event's empty thread root.
	topicLease := worklease.NewID()
	topicRequest := "message-topic"
	topicThread := handler.im.ScionReplyTopic("room-1", topicRequest)
	if started := performParticipantWorkRequest(t, handler, http.MethodPut, leasePath(topicLease), map[string]any{

		"renew": false, "room_id": "room-1", "request_id": topicRequest, "kind": "agent_turn",
	}); started.Code != http.StatusOK {
		t.Fatalf("start topic status = %d, body=%s", started.Code, started.Body.String())
	}
	if patched := performParticipantWorkRequest(t, handler, http.MethodPatch, leasePath(topicLease), map[string]any{
		"capabilities": []string{"turn_stop_v1"}, "sequence": 1, "phase": "working",
	}); patched.Code != http.StatusOK {
		t.Fatalf("patch topic status = %d, body=%s", patched.Code, patched.Body.String())
	}
	if unmatchedTopic := performParticipantWorkRequest(t, handler, http.MethodPost, stopPath, map[string]any{
		"room_id": "room-1", "request_id": topicRequest, "thread_root_id": "thread-not-topic",
	}); unmatchedTopic.Code != http.StatusNotFound {
		t.Fatalf("unrelated topic status = %d, body=%s", unmatchedTopic.Code, unmatchedTopic.Body.String())
	}
	if matchedTopic := performParticipantWorkRequest(t, handler, http.MethodPost, stopPath, map[string]any{
		"room_id": "room-1", "request_id": topicRequest, "thread_root_id": topicThread,
	}); matchedTopic.Code != http.StatusAccepted {
		t.Fatalf("matched topic status = %d, body=%s", matchedTopic.Code, matchedTopic.Body.String())
	}

	// A persisted running snapshot that never advertised turn_stop_v1 may not
	// be closed through the stop endpoint; the UI receives the same capability
	// bit from progress and does not render the control at all.
	if _, err := handler.im.DeliverMessage(im.DeliverMessageRequest{
		RoomID: "room-1", SenderID: "user-admin", MessageID: "message-legacy",
		Content: "partial",
		Metadata: map[string]any{"csgclaw": map[string]any{
			"delivery_kind": "activity", "request_id": "message-legacy-no-cap",
			"turn_progress": map[string]any{
				"id": "turn", "revision": float64(1), "status": "running",
				"started_at": "2026-12-29T11:59:00Z", "updated_at": "2026-12-29T11:59:30Z", "items": []any{},
			},
		}},
	}); err != nil {
		t.Fatal(err)
	}
	if noCapability := performParticipantWorkRequest(t, handler, http.MethodPost, stopPath, map[string]any{
		"room_id": "room-1", "request_id": "message-legacy-no-cap",
	}); noCapability.Code != http.StatusConflict {
		t.Fatalf("legacy no-capability progress status = %d, body=%s", noCapability.Code, noCapability.Body.String())
	}
}

func TestParticipantWorkSnapshotReachesPlainEventStream(t *testing.T) {
	handler, _ := newParticipantWorkTestHandler(t, true)
	leaseID := worklease.NewID()
	performParticipantWorkRequest(t, handler, http.MethodPut, "/api/v1/channels/csgclaw/participants/worker/work-leases/"+leaseID, map[string]any{

		"renew": false, "room_id": "room-1",
		"request_id": "message-1",
		"kind":       "agent_turn",
	})

	ctx, cancel := context.WithCancel(context.Background())
	request := httptest.NewRequest(http.MethodGet, "/api/v1/events", nil).WithContext(ctx)
	writer := &participantWorkSSEWriter{header: make(http.Header), flushed: make(chan struct{}, 4)}
	done := make(chan struct{})
	go func() {
		handler.Routes().ServeHTTP(writer, request)
		close(done)
	}()
	waitForParticipantWorkFlush(t, writer.flushed)
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("event stream handler did not stop")
	}
	body := writer.body.String()
	if !strings.Contains(body, `"type":"participant.work.snapshot"`) || !strings.Contains(body, `"lease_id":"`+leaseID+`"`) {
		t.Fatalf("plain event stream body = %s", body)
	}
}

func newParticipantWorkTestHandler(t *testing.T, noAuth bool) (*Handler, *worklease.Registry) {
	return newParticipantWorkTestHandlerWithControlSubscriber(t, noAuth, true)
}

func newParticipantWorkTestHandlerWithControlSubscriber(t *testing.T, noAuth bool, subscribe bool) (*Handler, *worklease.Registry) {
	t.Helper()
	imService := im.NewServiceFromBootstrap(im.Bootstrap{
		CurrentUserID: "user-admin",
		Users: []im.User{
			{ID: "user-admin", Name: "Admin"},
			{ID: "user-worker", Name: "Worker"},
		},
		Rooms: []im.Room{{ID: "room-1", Members: []string{"user-admin", "u-worker"}}},
	})
	participantService := participant.NewService(participant.NewMemoryStore([]apitypes.Participant{{
		ID:              "pt-worker",
		Channel:         participant.ChannelCSGClaw,
		Type:            participant.TypeAgent,
		ChannelUserRef:  "u-worker",
		LifecycleStatus: participant.LifecycleStatusActive,
	}}))
	bus := worklease.NewBus()
	controlBus := worklease.NewControlBus()
	if subscribe {
		_, cancelControl := controlBus.Subscribe("pt-worker")
		t.Cleanup(cancelControl)
	}
	registry := worklease.NewRegistry(
		participantService,
		imService,
		bus,
		worklease.WithEpoch("epoch-api-test"),
		worklease.WithControlBus(controlBus),
	)
	handler := NewHandlerWithAuth(AgentServices{}, nil, imService,
		im.NewBus(),
		im.NewParticipantBridge("secret"),
		nil,
		nil,
		"secret",
		noAuth,
	)
	handler.SetParticipantService(participantService)
	handler.SetParticipantWorkService(registry, bus, controlBus)
	return handler, registry
}

func performParticipantWorkRequest(t *testing.T, handler *Handler, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var requestBody []byte
	if body != nil {
		var err error
		requestBody, err = json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
	}
	request := httptest.NewRequest(method, path, bytes.NewReader(requestBody))
	recorder := httptest.NewRecorder()
	handler.Routes().ServeHTTP(recorder, request)
	return recorder
}

func assertLegacyErrorResponse(t *testing.T, recorder *httptest.ResponseRecorder, wantCode string) {
	t.Helper()
	var payload struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode legacy renew error body=%q: %v", recorder.Body.String(), err)
	}
	message := strings.ToLower(payload.Error.Message)
	if payload.Error.Code != wantCode || !strings.Contains(message, "new lease_id") ||
		strings.Contains(message, "upgrade") || strings.Contains(message, "refresh") {
		t.Fatalf("legacy renew error = %+v, want code %q with new lease_id guidance and no upgrade/refresh hint", payload.Error, wantCode)
	}
}

func waitForParticipantWorkFlush(t *testing.T, flushed <-chan struct{}) {
	t.Helper()
	select {
	case <-flushed:
	case <-time.After(time.Second):
		t.Fatal("SSE event was not flushed")
	}
}
