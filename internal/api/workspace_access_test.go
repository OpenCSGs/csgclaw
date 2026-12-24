package api

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"csgclaw/internal/agentengine"
	agent "csgclaw/internal/agentengine/agents"
	"csgclaw/internal/agentworkspace"
	"csgclaw/internal/driveworkspace"
	"csgclaw/internal/im"
	agentruntime "csgclaw/internal/runtime"
	"csgclaw/internal/runtime/workspace"
	"csgclaw/internal/taskconfig"
)

func TestSessionWorkspaceAccessUsesConfiguredRootAndCredentials(t *testing.T) {
	h, _, agentID, defaultRoot, _ := referenceTestHandler(t)
	custom := t.TempDir()
	svc := h.svc.(*agent.Controller)
	options := map[string]any{"local_workspace_dir": custom}
	if _, err := svc.UpdateRecord(t.Context(), agentID, agent.UpdateRequest{RuntimeOptions: &options}); err != nil {
		t.Fatal(err)
	}
	selected, err := agentengine.New(svc).Agents().Get(t.Context(), agentID, agentengine.AgentGetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	const contents = "private session contents"
	source := im.AttachmentSource{Name: "private.txt", MediaType: "text/plain", SizeBytes: int64(len(contents)), Reader: io.NopCloser(strings.NewReader(contents))}
	files, err := h.saveSessionAttachmentSources(t.Context(), selected, "session-x", "batch-x", []im.AttachmentSource{source})
	if err != nil {
		t.Fatal(err)
	}
	att := files[0]
	local := filepath.Join(custom, filepath.FromSlash(att.WorkspacePath))
	if _, err := os.Stat(local); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(defaultRoot, filepath.FromSlash(att.WorkspacePath))); !os.IsNotExist(err) {
		t.Fatalf("unexpected default workspace attachment: %v", err)
	}
	h.serverNoAuth = false
	h.serverAccessToken = "workspace-test-server"
	h.SetDesktopSessionToken("workspace-test-desktop")
	if err := h.EnableConnectors(filepath.Join(t.TempDir(), "apps.json")); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = h.CloseConnectors() })
	routes := h.Routes()
	base := "/api/v1/agents/" + agentID + "/workspace"
	fileQuery := "?path=" + url.QueryEscape(att.WorkspacePath)
	parentQuery := "?path=" + url.QueryEscape(filepath.ToSlash(filepath.Dir(filepath.FromSlash(att.WorkspacePath))))
	skills := "/api/v1/agents/" + agentID + "/skills"
	for _, target := range []string{
		base, base + "?depth=1", base + parentQuery,
		base + "/file" + fileQuery, base + "/content" + fileQuery, base + "/location" + fileQuery,
		skills, skills + "/file?path=secret.md",
	} {
		req := httptest.NewRequest("GET", target, nil)
		rec := httptest.NewRecorder()
		routes.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized || strings.Contains(rec.Body.String(), "private.txt") {
			t.Fatalf("anonymous %s: %d %s", target, rec.Code, rec.Body.String())
		}
		var response struct {
			Error struct {
				Code string `json:"code"`
			} `json:"error"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil || response.Error.Code != "workspace_unauthorized" {
			t.Fatalf("anonymous %s: expected workspace authentication error, got %s (%v)", target, rec.Body.String(), err)
		}
	}
	for _, token := range []string{h.serverAccessToken, h.desktopSessionToken} {
		req := httptest.NewRequest("GET", base+"/content"+fileQuery, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		routes.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK || rec.Body.String() != contents {
			t.Fatalf("authorized preview: %d %s", rec.Code, rec.Body.String())
		}
	}
	capability, err := url.Parse(att.DownloadURL)
	if err != nil || capability.Query().Get("token") == "" {
		t.Fatalf("missing download token: %v", err)
	}
	capURL := base + "/content" + fileQuery + "&token=" + url.QueryEscape(capability.Query().Get("token"))
	req := httptest.NewRequest("GET", capURL, nil)
	rec := httptest.NewRecorder()
	routes.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("attachment capability authorized workspace: %d", rec.Code)
	}

	// The alternate room root is outside the Agent's configured workspace.
	// A hard link gives the saved file a second name under that root.
	aliasRoot := t.TempDir()
	aliasDir := filepath.Join(aliasRoot, "shared")
	if err := os.Mkdir(aliasDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(local, filepath.Join(aliasDir, "ordinary.txt")); err != nil {
		t.Fatal(err)
	}
	room, err := h.im.CreateRoom(im.CreateRoomRequest{Title: "Explicit workspace", CreatorID: im.AdminUserID, MemberIDs: []string{agentID}, Configuration: &taskconfig.Config{WorkspaceDir: aliasRoot}})
	if err != nil {
		t.Fatal(err)
	}
	roomQuery := url.Values{"room_id": {room.ID}, "path": {"shared/ordinary.txt"}}
	rec = httptest.NewRecorder()
	routes.ServeHTTP(rec, httptest.NewRequest("GET", base+"/content?"+roomQuery.Encode(), nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("hard-link preview: %d", rec.Code)
	}
	for _, relative := range []string{"shared/ordinary.txt", "shared"} {
		body, _ := json.Marshal(map[string]any{"room_id": room.ID, "sender_id": im.AdminUserID, "content": "share", "file_references": []FileReference{{Source: "workspace", AgentID: agentID, Path: relative}}})
		for _, token := range []string{"", h.serverAccessToken} {
			req := httptest.NewRequest("POST", "/api/v1/messages", bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			if token != "" {
				req.Header.Set("Authorization", "Bearer "+token)
			}
			rec := httptest.NewRecorder()
			routes.ServeHTTP(rec, req)
			want := http.StatusUnauthorized
			if token != "" {
				want = http.StatusCreated
			}
			if rec.Code != want {
				t.Fatalf("share %s: %d, want %d: %s", relative, rec.Code, want, rec.Body.String())
			}
		}
	}
	actor, _ := svc.Agent(agentID)
	profile, err := svc.RuntimeHost().ResolveRuntimeProfile(agentruntime.Handle{RuntimeID: actor.RuntimeID})
	if err != nil {
		t.Fatal(err)
	}
	post := map[string]any{"room_id": room.ID, "content": "share", "file_references": []FileReference{{Source: "workspace", AgentID: agentID, Path: "shared/ordinary.txt"}}}
	encoded, err := json.Marshal(post)
	if err != nil {
		t.Fatal(err)
	}
	app := appAuthRequest(t, h, "POST", "/api/v1/messages", string(encoded), profile.APIKey, nil)
	if app.Code != http.StatusCreated {
		t.Fatalf("owning room Agent reference = %d %s", app.Code, app.Body.String())
	}
	app = appAuthRequest(t, h, "GET", base+"/content"+fileQuery, "", profile.APIKey, nil)
	if app.Code != http.StatusForbidden {
		t.Fatalf("room credential authorized general workspace browsing: %d", app.Code)
	}
}

func TestDriveWorkspaceRoutesIndependentOfNoAuth(t *testing.T) {
	h, localRoom, agentID, localRoot, _ := referenceTestHandler(t)
	saveDriveTestAccount(t)
	drive, err := driveworkspace.PersonalTaskDrive()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(drive.Point, 0700); err != nil {
		t.Fatal(err)
	}
	for dir, content := range map[string]string{drive.Point: "Drive", localRoot: "Local"} {
		if err := os.WriteFile(filepath.Join(dir, "file.md"), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	h.workspace = taskDriveWorkspace{AgentWorkspace: h.workspace}
	routes := h.Routes()
	for _, id := range []string{drive.ID, ""} {
		room, err := h.im.CreateRoom(im.CreateRoomRequest{
			Title: "Drive task", CreatorID: "admin", MemberIDs: []string{agentID},
			Configuration: &taskconfig.Config{DriveID: id, WorkspaceDir: drive.Point},
		})
		if err != nil {
			t.Fatal(err)
		}
		testDriveAuthModes(t, func(t *testing.T, noAuth bool) {
			h.serverNoAuth = noAuth
			send := func(route, body string, local bool, want int) string {
				t.Helper()
				method := http.MethodGet
				if body != "" {
					method = http.MethodPost
				}
				r := httptest.NewRequest(method, "http://localhost/api/v1/"+route, strings.NewReader(body))
				if local {
					r.RemoteAddr = "127.0.0.1:1234"
				}
				r.Header.Set("Origin", "http://localhost")
				r.Header.Set("Content-Type", "application/json")
				w := httptest.NewRecorder()
				routes.ServeHTTP(w, r)
				if w.Code != want {
					t.Fatalf("%s: %d, want %d: %s", route, w.Code, want, w.Body)
				}
				return w.Body.String()
			}
			base := "agents/" + agentID
			var listing struct {
				DriveRoot string `json:"drive_root"`
			}
			body := send(base+"/workspace?depth=1&room_id="+room.ID, "", true, 200)
			if err := json.Unmarshal([]byte(body), &listing); err != nil || listing.DriveRoot != drive.Point {
				t.Fatalf("Drive root = %q, %v", listing.DriveRoot, err)
			}
			for _, route := range []string{
				base + "/workspace/content?path=file.md&room_id=" + room.ID,
				base + "/draft-workspace/content?path=file.md&dir=" + url.QueryEscape(drive.Point),
			} {
				if got := send(route, "", true, 200); got != "Drive" {
					t.Fatalf("wrong preview: %q", got)
				}
				send(route, "", false, 401)
			}
			payload, _ := json.Marshal(map[string]any{"room_id": room.ID, "sender_id": "admin", "content": "share", "file_references": []FileReference{{Source: "workspace", AgentID: agentID, Path: "file.md"}}})
			send("messages", string(payload), false, 401)
			send("messages", string(payload), true, 201)
			localStatus := http.StatusUnauthorized
			if noAuth {
				localStatus = http.StatusOK
			}
			send(base+"/workspace/content?path=file.md&room_id="+localRoom+"&drive_id="+drive.ID, "", true, localStatus)
		})
	}
}

func TestDriveWorkspacePreservesSelectedPaths(t *testing.T) {
	signInDriveTestAccount(t)
	drive, err := driveworkspace.PersonalTaskDrive()
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(drive.Point, "Draft")
	if runtime.GOOS != "windows" {
		// The two directories differ only by the last space.
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		dir += " "
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	const selected = " report.txt"
	for name, content := range map[string]string{selected: "selected", "report.txt": "other"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	h := &Handler{svc: taskRecordsFixture{}, workspace: taskDriveWorkspace{}}
	req := httptest.NewRequest(http.MethodGet, "http://localhost/?dir="+url.QueryEscape(dir)+"&path="+url.QueryEscape(selected)+"&depth=1", nil)
	req.RemoteAddr = "127.0.0.1:1234"
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	got, err := h.requestWorkspaceRoot(req, "agent-manager")
	if err != nil || got.path != dir {
		t.Fatalf("draft directory = %q, %v, want %q", got.path, err, dir)
	}
	listing, err := agentworkspace.ListDirectory(got.path, "")
	if err != nil || len(listing.Entries) != 2 || listing.Entries[0].Path != selected {
		t.Fatalf("listing = %+v, %v", listing, err)
	}
	w := httptest.NewRecorder()
	h.handleAgentWorkspaceContent(w, req, got)
	if w.Code != http.StatusOK || w.Body.String() != "selected" {
		t.Fatalf("preview: %d %q", w.Code, w.Body.String())
	}
	dst, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer dst.Close()
	turn := workspace.Turn{Context: t.Context(), Directory: got.path}
	target, err := uploadDriveFile(t.Context(), turn, driveworkspace.MountedFiles{Root: dst}, selected, "")
	if err != nil || target.Path != selected {
		t.Fatalf("upload = %+v, %v", target, err)
	}
	if body, err := dst.ReadFile(target.Path); err != nil || string(body) != "selected" {
		t.Fatalf("uploaded contents: %q, %v", body, err)
	}
}
