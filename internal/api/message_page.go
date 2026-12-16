package api

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"csgclaw/internal/channel/csgclaw"
	"csgclaw/internal/im"
)

func (h *Handler) writeMessagePage(w http.ResponseWriter, r *http.Request, channel *csgclaw.Service, roomID string) {
	query := r.URL.Query()
	limit, err := strconv.Atoi(query.Get("limit"))
	if err != nil || limit < 1 || limit > im.MaxMessagePageSize {
		writeAPIError(w, fmt.Errorf("limit must be between 1 and %d", im.MaxMessagePageSize), http.StatusBadRequest)
		return
	}
	refreshIDs := query["refresh_id"]
	if len(refreshIDs) > im.MaxMessagePageSize {
		writeAPIError(w, fmt.Errorf("at most %d refresh IDs are allowed", im.MaxMessagePageSize), http.StatusBadRequest)
		return
	}
	rootID := query.Get("thread_root_id")
	page, err := channel.ListMessagePage(roomID, im.MessagePageOptions{
		Before:               strings.TrimSpace(query.Get("before")),
		Limit:                limit,
		RefreshIDs:           refreshIDs,
		ThreadRootID:         rootID,
		IncludeThreadReplies: rootID != "" || parseBoolQuery(query.Get("include_thread_replies")),
		IncludeSources:       parseBoolQuery(query.Get("include_sources")),
		PublicAutonomousOnly: appRequestAgentID(r) != "",
	})
	if err != nil {
		writeIMError(w, err)
		return
	}
	// Redact before hashing so an account change invalidates the previous ETag.
	viewer := relayViewerFor(r)
	page.Messages = viewer.messages(page.Messages)
	page.Refreshed = viewer.messages(page.Refreshed)
	page.Sources = viewer.messages(page.Sources)
	if query.Get("validate") == "true" {
		// Hash only this requested page. Includes changes to existing messages, thread
		// summaries and attachment removals, even for updates loaded from disk.
		body, err := json.Marshal(page)
		if err != nil {
			writeAPIError(w, err, http.StatusInternalServerError)
			return
		}
		tag := fmt.Sprintf(`"%x"`, sha256.Sum256(body))
		w.Header().Set("ETag", tag)
		w.Header().Set("Cache-Control", "private, no-store")
		if r.Header.Get("If-None-Match") == tag {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(body)
		return
	}
	writeJSON(w, http.StatusOK, page)
}
