package im

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"csgclaw/internal/migrations/retiredclaws"
)

// Read-only references valid for the duration of one locked read. A single
// pass groups replies regardless of whether a reply precedes its root on disk.
// Only the requested views copy message bodies, attachments and contexts.
type roomThreads map[string]*roomThread
type roomThread struct {
	state   *ThreadState
	root    *Message
	replies []*Message
}

func indexThreads(room Room, publicOnly bool) roomThreads {
	if len(room.Threads) == 0 {
		return nil
	}
	index := make(roomThreads, len(room.Threads))
	groups := make([]roomThread, len(room.Threads))
	for i := range room.Threads {
		state := &room.Threads[i]
		groups[i].state = state
		id := strings.TrimSpace(state.RootMessageID)
		if id != "" && index[id] == nil {
			index[id] = &groups[i]
		}
	}
	index.collect(room.Messages, publicOnly)
	return index
}

func (index roomThreads) collect(messages []Message, publicOnly bool) {
	for i := range messages {
		m := &messages[i]
		if m.Pending {
			continue
		}
		if id := threadRootID(*m); id != "" {
			if t := index[id]; t != nil {
				// Workspace previews filter before sorting. Detail views sort
				// the complete transcript first. Preserve both orders on ties.
				if publicOnly && !publicThreadReply(*m) {
					continue
				}
				if t.replies == nil {
					t.replies = make([]*Message, 0, 4)
				}
				t.replies = append(t.replies, m)
			}
		} else if t := index[m.ID]; t != nil && t.root == nil {
			t.root = m
		}
	}
	for _, t := range index {
		if t == nil {
			continue
		}
		slices.SortFunc(t.replies, func(a, b *Message) int { return a.CreatedAt.Compare(b.CreatedAt) })
	}
}

func publicThreadReply(m Message) bool {
	m.Metadata = retiredclaws.MessageMetadata(m.Metadata)
	return publicAutonomousMessage(m) && !IsAutonomousCoordinationNotice(m)
}

func (t *roomThread) visibleReplies(autonomous bool) []*Message {
	if !autonomous {
		return t.replies
	}
	var visible []*Message
	for _, m := range t.replies {
		if publicThreadReply(*m) {
			visible = append(visible, m)
		}
	}
	return visible
}

func (t *roomThread) summary(s *Service, replies []*Message, preview bool) ThreadSummary {
	summary := ThreadSummary{RootID: t.root.ID, ReplyCount: len(replies), Context: t.state.Summary}
	if len(replies) > 0 {
		last := replies[len(replies)-1]
		var msg Message
		if preview {
			msg = workspaceMessagePreview(*last)
		} else {
			msg = s.presentMessageBodyLocked(*last, "")
		}
		summary.LatestReply = &msg
	}
	current := s.resolveRoomUserIDLocked(s.currentUserID)
	seen := make(map[string]bool)
	add := func(sender string) {
		if current != "" && sender == current {
			summary.CurrentUserParticipated = true
		}
		id := strings.TrimSpace(sender)
		if id == "" || seen[id] {
			return
		}
		seen[id] = true
		mention := Mention{ID: id}
		if u, ok := s.userForLocalIDLocked(id); ok {
			mention.Name = s.userMentionName(u)
		}
		summary.Participants = append(summary.Participants, mention)
	}
	summary.Participants = make([]Mention, 0, min(4, len(replies)+1))
	add(t.root.SenderID)
	for _, m := range replies {
		add(m.SenderID)
	}
	return summary
}

func (t *roomThread) view(s *Service, room Room, includeContext bool) ThreadView {
	summary := t.summary(s, t.visibleReplies(room.UsesUnreadNotifications()), false)
	root := s.presentMessageBodyLocked(*t.root, "")
	root.Thread = &summary
	view := ThreadView{RoomID: room.ID, Root: root, Summary: summary, Replies: make([]Message, 0, len(t.replies))}
	for _, m := range t.replies {
		reply := s.presentMessageBodyLocked(*m, "")
		view.Replies = append(view.Replies, reply)
	}
	if includeContext {
		view.Context = cloneMessages(t.state.Context)
	}
	return view
}

func (s *Service) threadViewLocked(room Room, id string, includeContext bool) (ThreadView, error) {
	i := messageIndexByID(room.Messages, id)
	if i < 0 || room.Messages[i].Pending {
		return ThreadView{}, fmt.Errorf("thread root message not found")
	}
	if isThreadReply(room.Messages[i]) {
		return ThreadView{}, fmt.Errorf("thread root message is a thread reply")
	}
	j := threadIndexByRoot(room.Threads, id)
	if j < 0 {
		return ThreadView{}, fmt.Errorf("thread not found")
	}
	t := &roomThread{state: &room.Threads[j], root: &room.Messages[i]}
	roomThreads{id: t}.collect(room.Messages, false)
	return t.view(s, room, includeContext), nil
}

type threadCandidate struct {
	thread *roomThread
	latest time.Time
}

// Rank and filter lightweight candidates before materializing a page.
func (s *Service) threadCandidatesLocked(room Room, participated bool) []threadCandidate {
	index := indexThreads(room, false)
	current := s.resolveRoomUserIDLocked(s.currentUserID)
	candidates := make([]threadCandidate, 0, len(index))
	for _, state := range room.Threads {
		t := index[strings.TrimSpace(state.RootMessageID)]
		if t == nil || t.root == nil {
			continue
		}
		replies := t.visibleReplies(room.UsesUnreadNotifications())
		if participated && (current == "" || t.root.SenderID != current && !slices.ContainsFunc(replies, func(m *Message) bool { return m.SenderID == current })) {
			continue
		}
		latest := t.root.CreatedAt
		if n := len(replies); n > 0 && !replies[n-1].CreatedAt.IsZero() {
			latest = replies[n-1].CreatedAt
		}
		candidates = append(candidates, threadCandidate{t, latest})
	}
	slices.SortFunc(candidates, func(a, b threadCandidate) int { return b.latest.Compare(a.latest) })
	return candidates
}
