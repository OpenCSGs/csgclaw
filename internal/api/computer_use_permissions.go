package api

import (
	"context"
	"encoding/json"
	"errors"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"slices"

	"csgclaw/internal/computeruse"
)

// All reads and writes, including grant creation and revocation, are serialized
// by computerUseApprovals.mu. The share generation is never persisted.
type desktopPermission struct {
	User         string
	Room         string
	Agent        string
	App          string
	Identity     string
	MatchWindows bool   `json:",omitempty"`
	WindowKey    string `json:",omitempty"`
	share        string
}

func (h *Handler) desktopPermissionsLocked() ([]desktopPermission, error) {
	path, err := h.resolveConfigPath()
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(path + ".desktop-permissions.json")
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var entries []desktopPermission
	err = json.Unmarshal(data, &entries)
	return entries, err
}

func (h *Handler) writeDesktopPermissionsLocked(entries []desktopPermission) error {
	path, err := h.resolveConfigPath()
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".desktop-permissions-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(entries)
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), path+".desktop-permissions.json")
}

func (h *Handler) saveDesktopPermissionLocked(p *desktopPermission) error {
	p.User = h.im.CurrentUserID()
	if p.User == "" || p.Agent == "" || p.Room == "" || p.Identity == "" || p.App == "" {
		return computeruse.ErrScope
	}
	entries, err := h.desktopPermissionsLocked()
	if err != nil {
		return err
	}
	entries = slices.DeleteFunc(entries, func(old desktopPermission) bool {
		return p.User == old.User && p.Agent == old.Agent && p.Room == old.Room && p.App == old.App
	})
	return h.writeDesktopPermissionsLocked(append(entries, *p))
}

func (h *Handler) restoreDesktopLocked(ctx context.Context, room, agent, app, title string, turn *desktopLease) (string, error) {
	entries, err := h.desktopPermissionsLocked()
	if err != nil {
		return "", nil
	}
	var selected desktopPermission
	for _, p := range entries {
		if p.User != h.im.CurrentUserID() || p.User == "" || p.Room != room || p.Agent != agent || p.Identity == "" || p.App == "" || (app != "" && app != p.App) {
			continue
		}
		if selected.Identity != "" {
			return "", nil
		}
		selected = p
	}
	if selected.Identity == "" {
		return "", nil
	}
	session := h.computerUse()
	store := &h.computerUseApprovals
	var data []byte
	err = store.driverLocked(ctx, room, &selected, func(ctx context.Context) error {
		var err error
		data, err = session.ListWindows(ctx)
		return err
	})
	if err != nil {
		return "", err
	}
	var windows []desktopCandidate
	if err := json.Unmarshal(data, &windows); err != nil {
		return "", err
	}
	target, key := selectDesktopWindow(windows, selected, title)
	if target.ID == 0 {
		return "", nil
	}
	if !turn.active() {
		return "", errDesktopStopped
	}
	if err := h.requireComputerUseAgent(agent, room); err != nil {
		return "", err
	}
	var share string
	err = store.driverLocked(ctx, room, &selected, func(ctx context.Context) error {
		var err error
		share, err = session.ShareGrant(ctx, room, target.ID, target.Selection, &computeruse.Grant{Agent: agent, ExpectedApp: app, Remember: true, Application: selected.Identity, WindowKey: key})
		return err
	})
	if err != nil && share != "" {
		_ = session.Stop(room, share)
	}
	if errors.Is(err, computeruse.ErrWindowGone) || errors.Is(err, computeruse.ErrScope) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if err := store.bindLocked(session, room, share, turn); err != nil {
		_ = session.Stop(room, share)
		return "", err
	}
	selected.share = share
	store.activePermission = selected
	return share, nil
}

func (h *Handler) canManageDesktopPermissions(r *http.Request) bool {
	site := r.Header.Get("Sec-Fetch-Site")
	return h.im != nil && h.localDesktopOperator(r) && h.validateServerAccessToken(r.Header.Get("Authorization")) &&
		(site == "" || site == "same-origin" || site == "none")
}

func (h *Handler) handleDesktopPermissions(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !h.canManageDesktopPermissions(r) {
		writeCodedAPIError(w, 403, "desktop_permissions_unavailable", "Saved app permissions can only be managed on the Mac running CSGClaw")
		return
	}
	agent, user := pathValue(r, "id"), h.im.CurrentUserID()
	store := &h.computerUseApprovals
	store.mu.Lock()
	defer store.mu.Unlock()
	entries, err := h.desktopPermissionsLocked()
	if err != nil {
		writeCodedAPIError(w, 500, "desktop_permissions_failed", "Could not read saved permissions")
		return
	}
	if r.Method == http.MethodPost {
		var remove struct{ Room, App string }
		typ, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if typ != "application/json" || json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&remove) != nil || remove.Room == "" || remove.App == "" {
			writeCodedAPIError(w, 400, "invalid_request", "Choose an application permission")
			return
		}
		matches := func(p desktopPermission) bool {
			return p.Agent == agent && p.User == user && p.Room == remove.Room && p.App == remove.App
		}
		entries = slices.DeleteFunc(entries, matches)
		if err := h.writeDesktopPermissionsLocked(entries); err != nil {
			writeCodedAPIError(w, 500, "desktop_permissions_failed", "Could not revoke permission")
			return
		}
		if op := store.opening; op != nil && op.permission != nil && matches(*op.permission) {
			op.cancel()
		}
		if p := store.activePermission; matches(p) && p.share != "" {
			if session := h.computerUse(); session != nil {
				_ = store.stopLocked(session, p.Room, p.share)
			}
		}
	}
	type summary struct {
		App          string `json:"app"`
		Room         string `json:"room"`
		Title        string `json:"title"`
		MatchWindows bool   `json:"match_windows,omitempty"`
	}
	result := []summary{}
	for _, p := range entries {
		if p.User == user && p.Agent == agent {
			title := p.Room
			if room, ok := h.im.Room(p.Room); ok && room.Title != "" {
				title = room.Title
			}
			result = append(result, summary{p.App, p.Room, title, p.MatchWindows})
		}
	}
	writeJSON(w, 200, result)
}

type desktopCandidate struct {
	ID                    uint32
	App, Title, Selection string
}

// Legacy grants only allow a single visible window. An explicit title never
// falls back to another document, even when only one window remains.
func selectDesktopWindow(windows []desktopCandidate, p desktopPermission, title string) (desktopCandidate, string) {
	var matches []desktopCandidate
	for _, w := range windows {
		if w.App == p.App {
			matches = append(matches, w)
		}
	}
	if len(matches) == 1 && (title == "" || title == matches[0].Title) && matches[0].Selection != "" {
		return matches[0], ""
	}
	if len(matches) < 2 || !p.MatchWindows {
		return desktopCandidate{}, ""
	}
	key := p.WindowKey
	if title != "" {
		key = computeruse.WindowKey(title)
	}
	if key == "" {
		return desktopCandidate{}, ""
	}
	var target desktopCandidate
	for _, w := range matches {
		if computeruse.WindowKey(w.Title) == key {
			if target.ID != 0 || w.ID == 0 || w.Selection == "" {
				return desktopCandidate{}, ""
			}
			target = w
		}
	}
	return target, key
}
