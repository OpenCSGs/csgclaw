package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"csgclaw/internal/apitypes"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type scionReference struct {
	Repository string `json:"repository"`
	ObjectType string `json:"object_type"`
	ObjectID   string `json:"object_id"`
	Revision   string `json:"revision,omitempty"`
	Label      string `json:"label"`
	State      string `json:"state,omitempty"`
	URL        string `json:"url"`
}

type scionToolDiscoverer interface {
	ListTools(context.Context, *mcp.ListToolsParams) (*mcp.ListToolsResult, error)
}

func (h *Handler) handleScionReferenceSearch(w http.ResponseWriter, r *http.Request) {
	setNoStoreHeaders(w)
	if r.Header.Get("X-CSGClaw-Caller-Agent") != "" {
		writeCodedAPIError(w, http.StatusForbidden, "user_access_required", "Scion reference search requires user access")
		return
	}
	repository := strings.TrimSpace(r.URL.Query().Get("repository"))
	query := strings.TrimSpace(r.URL.Query().Get("query"))
	branch := strings.TrimSpace(r.URL.Query().Get("branch"))
	if !scionRepoPath.MatchString(repository) || len(query) > 200 || len(branch) > 200 {
		writeCodedAPIError(w, http.StatusBadRequest, "invalid_scion_reference_query", "Choose a valid Scion repository and a shorter search")
		return
	}
	c, err := h.connectScion(r.Context(), apitypes.Room{ScionRepository: repository})
	if err != nil {
		roomTaskError(w, err)
		return
	}
	defer c.Close()
	room := apitypes.Room{ScionRepository: repository}
	items, err := h.searchScionReferences(r.Context(), c, room, query, branch)
	if err != nil {
		roomTaskError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"references": items})
}

func (h *Handler) searchScionReferences(ctx context.Context, c scionClient, room apitypes.Room, query, branch string) ([]scionReference, error) {
	items := make([]scionReference, 0, 24)
	var issues struct {
		Issues []struct {
			Number int    `json:"number"`
			Title  string `json:"title"`
			State  string `json:"state"`
		} `json:"issues"`
	}
	args := map[string]any{"state": "all", "limit": 100}
	if query != "" {
		args["query"] = query
	}
	if err := c.Call(ctx, "issue_list", args, &issues); err != nil {
		return nil, err
	}
	for _, issue := range issues.Issues {
		id := fmt.Sprint(issue.Number)
		if issue.Number <= 0 {
			continue
		}
		items = append(items, scionReference{room.ScionRepository, "issue", id, "", fmt.Sprintf("%s · #%s · %s", "议题", id, issue.Title), issue.State, fmt.Sprintf("%s/%s/issues/%s", scionOrigin, strings.TrimPrefix(room.ScionRepository, "user/"), id)})
	}
	tools, ok := c.(scionToolDiscoverer)
	if !ok {
		return items, nil
	}
	listed, err := tools.ListTools(ctx, &mcp.ListToolsParams{})
	if err != nil {
		return nil, err
	}
	for _, kind := range []struct{ object, path string }{{"review", "reviews"}, {"pipeline", "pipelines"}} {
		tool := findScionReferenceTool(listed.Tools, kind.object)
		if tool == nil {
			continue
		}
		input := scionReferenceToolArgs(tool, query, branch)
		var result map[string]any
		if err := c.Call(ctx, tool.Name, input, &result); err != nil {
			return nil, err
		}
		for _, row := range scionReferenceRows(result) {
			if branch != "" && !scionReferenceMatchesBranch(row, branch) {
				continue
			}
			id := scionReferenceString(row, "number", "iid", "id", "pipeline_id")
			if id == "" {
				continue
			}
			title := scionReferenceString(row, "title", "name", "ref", "branch", "source_branch")
			state := scionReferenceString(row, "state", "status", "result", "conclusion")
			revision := scionReferenceString(row, "revision", "version", "head", "head_sha", "commit")
			if kind.object == "review" {
				if versions, ok := row["revisions"].([]any); ok && len(versions) > 0 {
					for _, value := range versions {
						version, ok := value.(map[string]any)
						if !ok {
							continue
						}
						selected := scionReferenceString(version, "number", "version", "revision", "id", "head", "commit")
						if selected == "" {
							continue
						}
						label := fmt.Sprintf("review · #%s · v%s", id, selected)
						if title != "" {
							label += " · " + title
						}
						if state != "" {
							label += " · " + state
						}
						items = append(items, scionReference{room.ScionRepository, kind.object, id, selected, label, state, fmt.Sprintf("%s/%s/%s/%s?revision=%s", scionOrigin, strings.TrimPrefix(room.ScionRepository, "user/"), kind.path, id, selected)})
					}
					continue
				}
			}
			label := fmt.Sprintf("%s · #%s", kind.object, id)
			if kind.object == "review" && revision != "" {
				label += " · " + revision
			}
			if title != "" {
				label += " · " + title
			}
			if state != "" {
				label += " · " + state
			}
			items = append(items, scionReference{room.ScionRepository, kind.object, id, revision, label, state, fmt.Sprintf("%s/%s/%s/%s", scionOrigin, strings.TrimPrefix(room.ScionRepository, "user/"), kind.path, id)})
		}
	}
	return items, nil
}

func findScionReferenceTool(tools []*mcp.Tool, kind string) *mcp.Tool {
	for _, tool := range tools {
		name := strings.ToLower(tool.Name)
		if strings.Contains(name, kind) && (strings.Contains(name, "list") || strings.Contains(name, "search")) {
			return tool
		}
	}
	return nil
}

func scionReferenceToolArgs(tool *mcp.Tool, query, branch string) map[string]any {
	args := map[string]any{}
	schema, _ := tool.InputSchema.(map[string]any)
	properties, _ := schema["properties"].(map[string]any)
	for _, key := range []string{"query", "search", "text", "q", "number"} {
		if _, ok := properties[key]; ok && query != "" {
			args[key] = query
			break
		}
	}
	if branch != "" {
		for _, key := range []string{"branch", "ref", "source_branch", "target_branch"} {
			if _, ok := properties[key]; ok {
				args[key] = branch
				break
			}
		}
	}
	for key, value := range map[string]any{"limit": 100, "page_size": 100, "state": "all"} {
		if _, ok := properties[key]; ok {
			args[key] = value
		}
	}
	return args
}

func scionReferenceMatchesBranch(row map[string]any, branch string) bool {
	branch = strings.ToLower(branch)
	for _, key := range []string{"branch", "ref", "source_branch", "target_branch", "head_branch", "base_branch"} {
		value := strings.ToLower(scionReferenceString(row, key))
		if value != "" && strings.Contains(value, branch) {
			return true
		}
	}
	return false
}

func scionReferenceRows(result map[string]any) []map[string]any {
	for _, key := range []string{"reviews", "pipelines", "items", "results", "data"} {
		if rows, ok := result[key].([]any); ok {
			out := make([]map[string]any, 0, len(rows))
			for _, row := range rows {
				if item, ok := row.(map[string]any); ok {
					out = append(out, item)
				}
			}
			return out
		}
	}
	return nil
}

func scionReferenceString(row map[string]any, keys ...string) string {
	for _, key := range keys {
		if value, ok := row[key]; ok {
			switch v := value.(type) {
			case string:
				if v != "" {
					return v
				}
			case float64:
				if v != 0 {
					return fmt.Sprintf("%.0f", v)
				}
			case json.Number:
				return v.String()
			}
		}
	}
	return ""
}
