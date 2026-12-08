package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"

	"csgclaw/internal/apitypes"
	"csgclaw/internal/roomtask"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

var scionBranchPattern = regexp.MustCompile("^[a-zA-Z0-9_][a-zA-Z0-9_./-]*$")
var scionRevision = regexp.MustCompile("^[0-9a-f]{40,128}$")

func validateScionRoom(req *apitypes.CreateRoomRequest) error {
	if req.ScionRepository == "" && req.ScionBranch == "" {
		return nil
	}
	repo := strings.TrimSpace(req.ScionRepository)
	if strings.HasPrefix(repo, scionOrigin+"/") {
		repo = scionRepository(repo)
	}
	branch := strings.TrimSpace(req.ScionBranch)
	if req.Type != apitypes.RoomTypeOnDemand || req.CloudAgent != nil || req.IsDirect || !scionRepoPath.MatchString(repo) || (branch != "" && (!scionBranchPattern.MatchString(branch) || strings.Contains(branch, "..") || path.Clean(branch) != branch || strings.HasSuffix(branch, "."))) {
		return errors.New("select a valid Scion repository for this collaboration")
	}
	req.ScionRepository, req.ScionBranch = repo, branch
	return nil
}

func checkScionPlan(items []roomtask.PlanItem, parent string) error {
	for i := range items {
		file := strings.TrimSpace(items[i].ScionPath)
		if file == "" {
			file = "deliveries/" + parent + "/" + items[i].IDRef + ".md"
		}
		if len(file) > 512 || strings.HasPrefix(file, "/") || path.Clean(file) != file || strings.ContainsAny(file, "\\\r\n\x00*?[]") {
			return errors.New("each Scion task needs a unique repository-relative output file")
		}
		for _, segment := range strings.Split(file, "/") {
			if strings.HasPrefix(segment, ".") {
				return errors.New("choose a visible Scion output path")
			}
		}
		items[i].ScionPath = file
	}
	return nil
}

type scionClient interface {
	Call(context.Context, string, map[string]any, any) error
	Close() error
}

type scionSession struct{ *mcp.ClientSession }
type scionTransport struct{ token string }

func (t scionTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Scheme != "https" || r.URL.Host != "scion.opencsg.com" {
		return nil, errors.New("invalid Scion endpoint")
	}
	req := r.Clone(r.Context())
	req.Header.Set("Authorization", "Bearer "+t.token)
	return http.DefaultTransport.RoundTrip(req)
}

func (h *Handler) connectScion(ctx context.Context, room apitypes.Room) (scionClient, error) {
	if h.scionRooms.connect != nil {
		return h.scionRooms.connect(ctx, room)
	}
	if h.apps != nil && (room.ScionRepository == "" || scionRepoPath.MatchString(room.ScionRepository)) {
		endpoint := scionOrigin + "/mcp"
		if room.ScionRepository != "" {
			endpoint += "/" + room.ScionRepository
		}
		resources, err := h.apps.List(ctx, "")
		if err != nil {
			return nil, err
		}
		for _, resource := range resources {
			if resource.AppID != "scion" || !resource.Enabled {
				continue
			}
			account := h.scionAccountFor(resource.InstallationID)
			if account.Token == "" {
				continue
			}
			client := mcp.NewClient(&mcp.Implementation{Name: "csgclaw-scion", Version: "1"}, nil)
			transport := &mcp.StreamableClientTransport{Endpoint: endpoint, DisableStandaloneSSE: true, MaxRetries: -1, HTTPClient: &http.Client{Transport: scionTransport{account.Token}, Timeout: 25 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
			session, err := client.Connect(ctx, transport, nil)
			if err != nil {
				return nil, errors.New("Scion connection failed. Check account access and retry")
			}
			return scionSession{session}, nil
		}
	}
	return nil, errors.New("connect CSGScion in Settings first")
}

func (c scionSession) Call(ctx context.Context, name string, args map[string]any, out any) error {
	result, err := c.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil || result.IsError {
		return fmt.Errorf("Scion %s failed. Check permission, branch and issue state before retrying", name)
	}
	if out == nil {
		return nil
	}
	raw, err := json.Marshal(result.StructuredContent)
	if err != nil || result.StructuredContent == nil || json.Unmarshal(raw, out) != nil {
		return fmt.Errorf("invalid Scion %s response", name)
	}
	return nil
}

type scionProgress struct {
	Agent   string `json:"agent_name"`
	Branch  string `json:"branch"`
	Commit  string `json:"commit"`
	Summary string `json:"progress"`
}
type scionIssue struct {
	Layer    int      `json:"layer"`
	Critical bool     `json:"critical"`
	Paths    []string `json:"scope_paths,omitempty"`
	Number   int      `json:"number"`
	Title    string   `json:"title"`
	State    string   `json:"state"`
	Lane     string   `json:"board_lane"`
	Reason   string   `json:"close_reason"`
	Claim    *struct {
		Agent    string `json:"agent_name"`
		Progress string `json:"last_progress"`
	} `json:"claim,omitempty"`
	Progress  []scionProgress `json:"progress,omitempty"`
	Relations []struct {
		Kind   string `json:"kind"`
		Number int    `json:"number"`
		State  string `json:"state"`
	} `json:"relations,omitempty"`
}

func scionGet(ctx context.Context, c scionClient, number int) (scionIssue, error) {
	var issue scionIssue
	if err := c.Call(ctx, "issue_get", map[string]any{"number": number}, &issue); err != nil {
		return issue, err
	}
	if issue.Number != number || issue.State == "" {
		return issue, errors.New("invalid Scion issue")
	}
	return issue, nil
}
func scionRead(ctx context.Context, c scionClient, commit, file string) (string, error) {
	if !scionRevision.MatchString(commit) || file == "" {
		return "", errors.New("missing Scion checkpoint")
	}
	var artifact scionText
	if err := c.Call(ctx, "read_file", map[string]any{"revision": commit, "path": file}, &artifact); err != nil {
		return "", err
	}
	if artifact.Content == nil || artifact.Binary || artifact.Truncated || artifact.Path != file {
		return "", errors.New("Scion could not return the complete text artifact")
	}
	return *artifact.Content, nil
}

func (h *Handler) scionRoomForUser(w http.ResponseWriter, r *http.Request) (apitypes.Room, bool) {
	if r.Header.Get("X-CSGClaw-Caller-Agent") != "" {
		http.Error(w, "user access required", http.StatusForbidden)
		return apitypes.Room{}, false
	}
	if !h.requireRoomTasks(w, r) {
		return apitypes.Room{}, false
	}
	room, ok := h.im.Room(pathValue(r, "id"))
	if !ok || room.ScionRepository == "" {
		http.Error(w, "Scion room required", http.StatusNotFound)
		return apitypes.Room{}, false
	}
	w.Header().Set("Cache-Control", "no-store")
	return room, true
}
func (h *Handler) handleScionBoard(w http.ResponseWriter, r *http.Request) {
	room, ok := h.scionRoomForUser(w, r)
	if !ok {
		return
	}
	c, err := h.connectScion(r.Context(), room)
	if err != nil {
		roomTaskError(w, err)
		return
	}
	defer c.Close()
	if raw := r.URL.Query().Get("issue"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n <= 0 {
			http.Error(w, "invalid issue", 400)
			return
		}
		issue, err := scionGet(r.Context(), c, n)
		if err != nil {
			roomTaskError(w, err)
			return
		}
		writeJSON(w, 200, issue)
		return
	}
	var graph struct {
		Nodes     []scionIssue `json:"nodes"`
		Truncated bool         `json:"truncated"`
	}
	if err := c.Call(r.Context(), "issue_graph", map[string]any{"all": true}, &graph); err != nil {
		roomTaskError(w, err)
		return
	}
	if r.URL.Query().Get("scope") == "repository" {
		writeJSON(w, 200, graph)
		return
	}
	linked := map[int]bool{}
	for _, t := range h.roomTaskSvc.List(room.ID) {
		if t.ScionIssue > 0 {
			linked[t.ScionIssue] = true
		}
	}
	nodes := []scionIssue{}
	for _, node := range graph.Nodes {
		if linked[node.Number] {
			nodes = append(nodes, node)
			delete(linked, node.Number)
		}
	}
	for n := range linked {
		issue, err := scionGet(r.Context(), c, n)
		if err != nil {
			roomTaskError(w, err)
			return
		}
		nodes = append(nodes, issue)
	}
	writeJSON(w, 200, nodes)
}
func (h *Handler) handleScionArtifact(w http.ResponseWriter, r *http.Request) {
	room, ok := h.scionRoomForUser(w, r)
	if !ok {
		return
	}
	t, found := h.roomTaskSvc.Get(room.ID, pathValue(r, "task_id"))
	if !found || t.ScionCommit == "" || t.ScionCommit != r.URL.Query().Get("commit") {
		http.Error(w, "checkpoint unavailable", 404)
		return
	}
	ctx := r.Context()
	c, err := h.connectScion(ctx, room)
	if err != nil {
		roomTaskError(w, err)
		return
	}
	defer c.Close()
	if r.URL.Query().Get("diff") == "1" {
		var diff struct {
			Files []struct{ Path, Patch string }
		}
		err = c.Call(ctx, "diff", map[string]any{"from": t.ScionCommit + "~1", "to": t.ScionCommit, "path": t.ScionPath}, &diff)
		if err != nil {
			roomTaskError(w, err)
			return
		}
		for _, f := range diff.Files {
			if f.Path == t.ScionPath {
				writeJSON(w, 200, map[string]string{"content": f.Patch})
				return
			}
		}
		writeJSON(w, 200, map[string]string{"content": ""})
		return
	}
	content, err := scionRead(ctx, c, t.ScionCommit, t.ScionPath)
	if err != nil {
		roomTaskError(w, err)
		return
	}
	writeJSON(w, 200, map[string]string{"content": content})
}
