package api

import (
	"encoding/json"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"csgclaw/internal/im"
)

// Archive and delete share the same work guard. Neither operation stops a turn.
func (h *Handler) allowRoomManagement(w http.ResponseWriter, roomID string) bool {
	if h.im != nil {
		if room, found := h.im.Room(roomID); found && (room.CloudAgent != nil || len(room.ScionRemoteMembers) > 0) {
			if _, _, pending := cloudTaskPending(room); pending {
				writeCodedAPIError(w, http.StatusConflict, "room_has_active_work", "This cloud task is still executing or awaiting confirmation.")
				return false
			}
		}
	}

	if reader, ok := h.participantWork.(roomWorkReader); ok && len(reader.ActiveWork(roomID)) > 0 {
		writeCodedAPIError(w, http.StatusConflict, "room_has_active_work", "Stop the running task before archiving or deleting this conversation.")
		return false
	}
	if h.roomTaskSvc != nil {
		release, err := h.roomTaskSvc.BeginRoomDeletion(roomID)
		if err != nil {
			writeAPIError(w, err, http.StatusConflict)
			return false
		}
		release()
	}
	return true
}

type taskConversationPage struct {
	Rooms   []taskConversationRoom `json:"rooms"`
	Total   int                    `json:"total"`
	HasMore bool                   `json:"has_more"`
}

type taskConversationRoom struct {
	im.Room
	SearchMatch *im.Message `json:"search_match,omitempty"`
}

func (room *taskConversationRoom) UnmarshalJSON(data []byte) error {
	var stored im.Room
	if err := json.Unmarshal(data, &stored); err != nil {
		return err
	}
	var result struct {
		SearchMatch *im.Message `json:"search_match,omitempty"`
	}
	if err := json.Unmarshal(data, &result); err != nil {
		return err
	}
	room.Room = stored
	room.SearchMatch = result.SearchMatch
	return nil
}

func conversationActivity(room im.Room) time.Time {
	latest := room.CreatedAt
	for _, message := range room.Messages {
		if message.CreatedAt.After(latest) {
			latest = message.CreatedAt
		}
	}
	return latest
}

func conversationMatches(room im.Room, terms []string) bool {
	if len(terms) == 0 {
		return true
	}
	var text strings.Builder
	text.WriteString(strings.ToLower(room.Title))
	for _, message := range room.Messages {
		text.WriteByte('\n')
		text.WriteString(strings.ToLower(message.Content))
	}
	for _, term := range terms {
		if !strings.Contains(text.String(), term) {
			return false
		}
	}
	return true
}

func conversationSearchMatch(room im.Room, terms []string) *im.Message {
	if len(terms) == 0 {
		return nil
	}
	bestIndex, bestScore := -1, 0
	for index := range room.Messages {
		content := strings.ToLower(room.Messages[index].Content)
		score := 0
		for _, term := range terms {
			if strings.Contains(content, term) {
				score++
			}
		}
		if score > bestScore || (score == bestScore && score > 0 && (bestIndex < 0 || room.Messages[index].CreatedAt.After(room.Messages[bestIndex].CreatedAt))) {
			bestIndex, bestScore = index, score
		}
	}
	if bestIndex < 0 {
		return nil
	}
	match := room.Messages[bestIndex]
	return &match
}

// Search reads the stored history before pagination, including unloaded messages.
func (h *Handler) listTaskConversations(w http.ResponseWriter, r *http.Request) {
	_, ok := h.requireLocalChannel(w)
	if !ok {
		return
	}
	if err := h.reloadIM(); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	query := r.URL.Query()
	limit, offset := 20, 0
	for key, dst := range map[string]*int{"limit": &limit, "offset": &offset} {
		if value := query.Get(key); value != "" {
			parsed, err := strconv.Atoi(value)
			if err != nil || parsed < 0 {
				writeCodedAPIError(w, http.StatusBadRequest, "invalid_pagination", "Invalid pagination.")
				return
			}
			*dst = parsed
		}
	}
	if limit < 1 || limit > 100 {
		writeCodedAPIError(w, http.StatusBadRequest, "invalid_pagination", "Limit must be between 1 and 100.")
		return
	}
	archived := query.Get("archived") == "true"
	terms := strings.Fields(strings.ToLower(query.Get("q")))
	owner, directory := query.Get("owner"), query.Get("directory")
	currentUserID := taskConversationLocalUser(h.im.CurrentUserID())
	legacyPeers := make(map[string]bool)
	if directory != "" {
		for _, peer := range query["legacy_peer"] {
			if id := taskConversationLocalUser(peer); id != "" {
				legacyPeers[id] = true
			}
		}
	}
	rooms := make([]im.Room, 0)
	activity := make(map[string]time.Time)
	h.visitTaskConversations(archived, len(terms) > 0, func(room im.Room, latest time.Time) {
		if owner != "" || directory != "" {
			key := taskConversationDimensions(room, currentUserID)
			if owner != "" && owner != key.owner() {
				return
			}
			if directory != "" && !key.matchesDirectory(directory, legacyPeers) {
				return
			}
		}
		if conversationMatches(room, terms) {
			activity[room.ID] = latest
			rooms = append(rooms, room)
		}
	})
	sort.Slice(rooms, func(i, j int) bool {
		if rooms[i].Pinned != rooms[j].Pinned {
			return rooms[i].Pinned
		}
		a, b := activity[rooms[i].ID], activity[rooms[j].ID]
		if !a.Equal(b) {
			return a.After(b)
		}
		return rooms[i].ID < rooms[j].ID
	})
	total := len(rooms)
	if offset > total {
		offset = total
	}
	end := offset + min(limit, total-offset)
	viewer := relayViewerFor(r)
	page := make([]taskConversationRoom, 0, end-offset)
	for _, storedRoom := range rooms[offset:end] {
		room := storedRoom
		match := conversationSearchMatch(room, terms)
		if len(terms) > 0 && len(room.Messages) > 0 {
			room.Messages = []im.Message{im.ConversationSummary(room.Messages[len(room.Messages)-1])}
		}
		if match != nil {
			summary := im.ConversationSummary(*match)
			summary.Content = match.Content
			match = &summary
		}
		room.Threads = nil
		page = append(page, taskConversationRoom{Room: viewer.room(room), SearchMatch: viewer.messagePtr(match)})
	}
	writeJSON(w, http.StatusOK, taskConversationPage{Rooms: page, Total: total, HasMore: end < total})
}

// Group history by the dimensions the filter needs. A nil directory allows the
// client to apply the current Agent directory to rooms predating task configuration.
type taskConversationFilterGroup struct {
	Direct       bool    `json:"is_direct"`
	Peer         string  `json:"peer,omitempty"`
	CloudUser    *string `json:"cloud_user,omitempty"`
	WorkspaceDir *string `json:"workspace_dir,omitempty"`
	Count        int     `json:"count"`
}

func (h *Handler) listTaskConversationFilters(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireLocalChannel(w); !ok {
		return
	}
	if err := h.reloadIM(); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	currentUserID := taskConversationLocalUser(h.im.CurrentUserID())
	query := r.URL.Query()
	terms := strings.Fields(strings.ToLower(query.Get("q")))
	counts := make(map[taskConversationFilterKey]int)
	h.visitTaskConversations(query.Get("archived") == "true", len(terms) > 0, func(room im.Room, _ time.Time) {
		if conversationMatches(room, terms) {
			counts[taskConversationDimensions(room, currentUserID)]++
		}
	})
	groups := make([]taskConversationFilterGroup, 0, len(counts))
	for key, count := range counts {
		group := taskConversationFilterGroup{Direct: key.direct, Peer: key.peer, Count: count}
		if key.cloud {
			group.CloudUser = &key.cloudUser
		}
		if key.configured {
			group.WorkspaceDir = &key.directory
		}
		groups = append(groups, group)
	}
	writeJSON(w, http.StatusOK, groups)
}

type taskConversationFilterKey struct {
	direct, cloud, configured  bool
	peer, cloudUser, directory string
}

func taskConversationDimensions(room im.Room, currentUserID string) taskConversationFilterKey {
	key := taskConversationFilterKey{direct: room.IsDirect}
	if room.CloudAgent != nil {
		key.cloud, key.cloudUser = true, room.CloudAgent.UserID
	} else if room.IsDirect {
		for _, member := range room.Members {
			if id := taskConversationLocalUser(member); id != "" && id != currentUserID {
				key.peer = member
				break
			}
		}
	}
	if room.Configuration != nil {
		key.configured, key.directory = true, room.Configuration.WorkspaceDir
	}
	return key
}

func (key taskConversationFilterKey) owner() string {
	switch {
	case key.cloud && key.cloudUser != "":
		return "cloud:" + key.cloudUser
	case key.cloud:
		return ""
	case !key.direct:
		return "collaboration"
	case key.peer != "":
		return "direct:" + taskConversationLocalUser(key.peer)
	default:
		return ""
	}
}

func (key taskConversationFilterKey) matchesDirectory(directory string, legacyPeers map[string]bool) bool {
	if key.configured {
		return key.directory == directory
	}
	// The sidebar resolves legacy directories from the current Agent catalog.
	return !key.cloud && legacyPeers[taskConversationLocalUser(key.peer)]
}

// Keep local owner IDs aligned with the sidebar's legacy identity aliases.
func taskConversationLocalUser(id string) string {
	id = localIdentitySuffix(id)
	for {
		index := strings.LastIndexByte(id, '-')
		if index <= 0 || len(id)-index-1 != 8 || strings.Trim(id[index+1:], "0123456789abcdef") != "" {
			break
		}
		id = localIdentitySuffix(id[:index])
	}
	if id == "" {
		return ""
	}
	return "user-" + id
}

func (h *Handler) visitTaskConversations(archived, search bool, visit func(im.Room, time.Time)) {
	if !search {
		for _, preview := range h.im.ConversationPreviews(archived) {
			visit(preview.Room, preview.Activity)
		}
		return
	}
	currentUserID := h.im.CurrentUserID()
	for _, room := range h.im.ListUnsortedRooms(im.ListMessagesOptions{IncludeThreadReplies: true}) {
		if room.Archived != archived || !slices.Contains(room.Members, currentUserID) {
			continue
		}
		if room.UsesUnreadNotifications() {
			messages := make([]im.Message, 0, len(room.Messages))
			for _, message := range room.Messages {
				if !im.IsAutonomousCoordinationNotice(message) {
					messages = append(messages, message)
				}
			}
			room.Messages = messages
		}
		// Automatically provisioned agent DMs are preparation, not task history.
		if room.IsDirect && !room.TaskSession && !room.CustomTitle && !room.Pinned && !room.Archived && !im.HasConversationHistory(room) {
			continue
		}
		visit(room, conversationActivity(room))
	}
}
