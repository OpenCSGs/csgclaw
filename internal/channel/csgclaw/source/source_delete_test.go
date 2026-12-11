package source

import (
	"context"
	"strings"
	"testing"
	"time"

	"csgclaw/internal/agentengine"
	"csgclaw/internal/apitypes"
	"csgclaw/internal/channel"
	"csgclaw/internal/channel/csgclaw/ingress"
	"csgclaw/internal/im"
	"csgclaw/internal/participant"
)

type fakeMessageDeleter struct {
	checkErr  error
	deleteErr error
	checked   []string
	deleted   []string
	message   im.Message
}

func (f *fakeMessageDeleter) CheckMessageDeletable(roomID, messageID, actorID string) error {
	f.checked = append(f.checked, roomID+"/"+messageID+"/"+actorID)
	return f.checkErr
}

func (f *fakeMessageDeleter) DeleteMessage(roomID, messageID, actorID string) (im.Room, im.Message, error) {
	if f.deleteErr != nil {
		return im.Room{}, im.Message{}, f.deleteErr
	}
	f.deleted = append(f.deleted, roomID+"/"+messageID+"/"+actorID)
	return im.Room{ID: roomID}, f.message, nil
}

func newDeleteTestSource(t *testing.T, workers *fakeWorkers) *Source {
	t.Helper()
	bridge := im.NewParticipantBridge("")
	source, err := newSource(
		bridge,
		im.NewBus(),
		fakeParticipants{items: []apitypes.Participant{{
			ID: "pt-worker", Channel: participant.ChannelCSGClaw, Type: participant.TypeAgent,
			ChannelUserRef: "user-worker", AgentID: "agent-worker",
		}}},
		fakeAgents{items: map[string]agentengine.Agent{
			"agent-worker": {ID: "agent-worker", Spec: agentengine.AgentSpec{Runtime: agentengine.RuntimeSpec{Adapter: "codex"}}},
		}},
		workers,
	)
	if err != nil {
		t.Fatalf("newSource() error = %v", err)
	}
	if err := source.Start(context.Background()); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	t.Cleanup(source.Close)
	// Start ensures the binding through workers; the subscription is what
	// bindingForParticipant resolves, so wait for it.
	select {
	case <-workers.ensured:
	case <-time.After(time.Second):
		t.Fatal("binding was not ensured")
	}
	return source
}

func newDeleteTestWorkers(queueItems ...apitypes.ParticipantQueueItem) *fakeWorkers {
	return &fakeWorkers{
		ensured:    make(chan channel.Binding, 2),
		submits:    make(chan submittedEvent, 1),
		queueOps:   make(chan string, 4),
		queueItems: queueItems,
	}
}

func queuedItem() apitypes.ParticipantQueueItem {
	return apitypes.ParticipantQueueItem{
		MessageID: "message-1", RoomID: "room-1", State: apitypes.ParticipantQueueStateQueued, Position: 1,
	}
}

func TestDeleteParticipantMessageRemovesQueueEntryAndTranscriptEntry(t *testing.T) {
	workers := newDeleteTestWorkers(queuedItem())
	source := newDeleteTestSource(t, workers)
	deleter := &fakeMessageDeleter{message: im.Message{ID: "message-1", Content: "已经发出去的那句"}}
	source.SetMessageDeleter(deleter)

	message, err := source.DeleteParticipantMessage("pt-worker", "message-1")
	if err != nil {
		t.Fatalf("delete: %v", err)
	}
	if message.ID != "message-1" || message.Content != "已经发出去的那句" {
		t.Fatalf("message = %+v", message)
	}
	// Room comes from the queue snapshot, not from the caller.
	if len(deleter.checked) != 1 || deleter.checked[0] != "room-1/message-1/pt-worker" {
		t.Fatalf("checked = %v", deleter.checked)
	}
	if len(deleter.deleted) != 1 || deleter.deleted[0] != "room-1/message-1/pt-worker" {
		t.Fatalf("deleted = %v", deleter.deleted)
	}
	select {
	case op := <-workers.queueOps:
		if !strings.HasPrefix(op, "withdraw:") || !strings.HasSuffix(op, ":message-1") {
			t.Fatalf("queue op = %q", op)
		}
	default:
		t.Fatal("message was deleted from the transcript without leaving the queue")
	}
}

func TestDeleteParticipantMessageChecksReferencesBeforeLeavingTheQueue(t *testing.T) {
	workers := newDeleteTestWorkers(queuedItem())
	source := newDeleteTestSource(t, workers)
	deleter := &fakeMessageDeleter{checkErr: &im.MessageReferencedError{Reason: "it is a thread root with replies"}}
	source.SetMessageDeleter(deleter)

	_, err := source.DeleteParticipantMessage("pt-worker", "message-1")
	if err == nil {
		t.Fatal("referenced message was deleted")
	}
	if len(deleter.deleted) != 0 {
		t.Fatalf("deleted = %v", deleter.deleted)
	}
	select {
	case op := <-workers.queueOps:
		t.Fatalf("a refused delete still took the message out of the queue: %q", op)
	default:
	}
}

func TestDeleteParticipantMessageRefusesMessageThatAlreadyStarted(t *testing.T) {
	workers := newDeleteTestWorkers(queuedItem())
	workers.queueErr = ingress.ErrAlreadyDispatched
	source := newDeleteTestSource(t, workers)
	deleter := &fakeMessageDeleter{message: im.Message{ID: "message-1"}}
	source.SetMessageDeleter(deleter)

	if _, err := source.DeleteParticipantMessage("pt-worker", "message-1"); err == nil {
		t.Fatal("dispatched message was deleted")
	}
	if len(deleter.deleted) != 0 {
		t.Fatalf("transcript delete ran after a refused withdraw: %v", deleter.deleted)
	}
}

func TestDeleteParticipantMessageReportsTranscriptFailureAfterWithdraw(t *testing.T) {
	workers := newDeleteTestWorkers(queuedItem())
	source := newDeleteTestSource(t, workers)
	deleter := &fakeMessageDeleter{deleteErr: im.ErrMessageNotFound}
	source.SetMessageDeleter(deleter)

	if _, err := source.DeleteParticipantMessage("pt-worker", "message-1"); err == nil {
		t.Fatal("transcript failure was swallowed")
	}
	// The message already left the queue, so this degraded to the old withdraw
	// behaviour and the caller has to report it rather than pretend it worked.
	select {
	case <-workers.queueOps:
	default:
		t.Fatal("withdraw did not run before the transcript delete")
	}
}

func TestDeleteParticipantMessageRejectsUnknownMessage(t *testing.T) {
	workers := newDeleteTestWorkers()
	source := newDeleteTestSource(t, workers)
	deleter := &fakeMessageDeleter{}
	source.SetMessageDeleter(deleter)

	if _, err := source.DeleteParticipantMessage("pt-worker", "message-unknown"); err != ingress.ErrNotQueued {
		t.Fatalf("err = %v", err)
	}
	if len(deleter.checked) != 0 || len(deleter.deleted) != 0 {
		t.Fatalf("checked=%v deleted=%v", deleter.checked, deleter.deleted)
	}
}

func TestDeleteParticipantMessageWithoutDeleterFailsLoudly(t *testing.T) {
	workers := newDeleteTestWorkers(queuedItem())
	source := newDeleteTestSource(t, workers)

	if _, err := source.DeleteParticipantMessage("pt-worker", "message-1"); err == nil {
		t.Fatal("delete without a transcript store was accepted")
	}
}
