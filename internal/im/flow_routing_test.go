package im

import (
	"testing"

	"csgclaw/internal/apitypes"
)

func TestFlowParticipantNotificationRouting(t *testing.T) {
	admin := User{ID: "admin", Name: "Admin", Role: "admin"}
	dev := User{ID: "dev", Name: "Dev", Role: "worker"}
	qa := User{ID: "qa", Name: "QA", Role: "worker"}

	baseRoom := Room{
		ID:              "room-flow",
		Type:            apitypes.RoomTypeScion,
		ScionRepository: "acme/demo",
		Members:         []string{"admin", "dev", "qa"},
		Flow: &apitypes.CollaborationFlow{
			Kind: apitypes.FlowKindLinear,
			Stages: []apitypes.FlowStage{
				{ID: "draft", Title: "Draft", Owner: "dev", HumanReview: true},
				{ID: "check", Title: "Check", Owner: "qa", DependsOn: []string{"draft"}},
			},
		},
	}

	// Human message without @mention wakes only the entry stage owner.
	humanPlain := Message{ID: "m1", SenderID: "admin", Kind: MessageKindMessage, Content: "Start the task"}
	if !shouldNotifyParticipant(baseRoom, admin, humanPlain, "dev") {
		t.Fatal("entry owner should be notified of plain human message")
	}
	if shouldNotifyParticipant(baseRoom, admin, humanPlain, "qa") {
		t.Fatal("non-entry member should not wake on plain human message in a flow room")
	}

	// Human message explicitly mentioning qa wakes only qa.
	humanMentionQA := Message{
		ID: "m2", SenderID: "admin", Kind: MessageKindMessage,
		Content:  `<at user_id="qa">QA</at> please check`,
		Mentions: []Mention{{ID: "qa", Name: "QA"}},
	}
	if !shouldNotifyParticipant(baseRoom, admin, humanMentionQA, "qa") {
		t.Fatal("explicitly mentioned member should wake")
	}
	if shouldNotifyParticipant(baseRoom, admin, humanMentionQA, "dev") {
		t.Fatal("unmentioned entry owner should not wake when human targets another member")
	}

	// While draft is awaiting human review, dev's chat update does not wake qa.
	reviewRoom := cloneRoom(baseRoom)
	reviewRoom.ScionWork = []apitypes.ScionWorkItem{{Number: 1, Stage: "draft", Path: "a.md", Commit: "abc"}}
	devNotice := Message{ID: "m3", SenderID: "dev", Kind: MessageKindMessage, Content: "Delivered #1, awaiting approval."}
	if shouldNotifyParticipant(reviewRoom, dev, devNotice, "qa") {
		t.Fatal("downstream owner should not wake while upstream stage awaits review")
	}

	// Stage readiness is visible in the flow, and handoffs still require an @.
	readyRoom := cloneRoom(reviewRoom)
	readyRoom.Flow.Stages[0].Approved = true
	if shouldNotifyParticipant(readyRoom, dev, devNotice, "qa") {
		t.Fatal("stage readiness woke an unmentioned downstream owner")
	}
	devNotice.Mentions = []Mention{{ID: "qa", Name: "QA"}}
	if !shouldNotifyParticipant(readyRoom, dev, devNotice, "qa") {
		t.Fatal("addressed handoff did not notify the downstream owner")
	}

	// An ordinary roundtable outside Scion keeps its existing broadcast policy.
	roundtable := cloneRoom(baseRoom)
	roundtable.Type = apitypes.RoomTypeAutonomous
	roundtable.Flow = nil
	roundtable.ScionRepository = ""
	if !shouldNotifyParticipant(roundtable, admin, humanPlain, "dev") || !shouldNotifyParticipant(roundtable, admin, humanPlain, "qa") {
		t.Fatal("roundtable room must continue waking all members")
	}
	_ = qa
}
