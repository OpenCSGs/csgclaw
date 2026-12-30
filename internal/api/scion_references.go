package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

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
	Kind       string `json:"kind,omitempty"`
	Title      string `json:"title,omitempty"`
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
	numericQuery := query != "" && strings.Trim(query, "0123456789") == ""
	var issues struct {
		Issues []struct {
			Number       int    `json:"number"`
			Title        string `json:"title"`
			Kind         string `json:"kind"`
			State        string `json:"state"`
			Branch       string `json:"branch"`
			SourceBranch string `json:"source_branch"`
			TargetBranch string `json:"target_branch"`
		} `json:"issues"`
	}
	args := map[string]any{"state": "all", "limit": 100}
	if query != "" {
		args["query"] = query
	}
	if err := c.Call(ctx, "issue_list", args, &issues); err != nil {
		return nil, err
	}
	exactNumber, numberErr := strconv.Atoi(query)
	if numericQuery && numberErr == nil && exactNumber > 0 && strconv.Itoa(exactNumber) == query && branch == "" {
		found := false
		for _, issue := range issues.Issues {
			if issue.Number == exactNumber {
				found = true
				break
			}
		}
		if !found {
			lookupCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
			issue, err := scionGet(lookupCtx, c, exactNumber)
			cancel()
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if err == nil {
				items = append(items, scionReference{room.ScionRepository, "issue", query, "", fmt.Sprintf("议题 · #%s · %s", query, issue.Title), issue.State, fmt.Sprintf("%s/%s/issues/%s", scionOrigin, strings.TrimPrefix(room.ScionRepository, "user/"), query), issue.Kind, issue.Title})
			}
		}
	}
	for _, issue := range issues.Issues {
		id := fmt.Sprint(issue.Number)
		if issue.Number <= 0 || (numericQuery && !strings.HasPrefix(id, query)) {
			continue
		}
		if branch != "" && !scionReferenceMatchesBranch(map[string]any{
			"branch": issue.Branch, "source_branch": issue.SourceBranch, "target_branch": issue.TargetBranch,
		}, branch) {
			continue
		}
		items = append(items, scionReference{room.ScionRepository, "issue", id, "", fmt.Sprintf("%s · #%s · %s", "议题", id, issue.Title), issue.State, fmt.Sprintf("%s/%s/issues/%s", scionOrigin, strings.TrimPrefix(room.ScionRepository, "user/"), id), issue.Kind, issue.Title})
	}
	tools, ok := c.(scionToolDiscoverer)
	if !ok {
		prioritizeExactScionReferences(items, query, numericQuery)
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
		if kind.object == "review" && branch != "" {
			// A source-branch-only server filter would exclude reviews whose
			// target is the requested branch. Match both locally instead.
			input = scionReferenceToolArgs(tool, query, "")
			schema, _ := tool.InputSchema.(map[string]any)
			properties, _ := schema["properties"].(map[string]any)
			if _, ok := properties["limit"]; ok {
				input["limit"] = 2000
			}
		}
		var result map[string]any
		if err := c.Call(ctx, tool.Name, input, &result); err != nil {
			return nil, err
		}
		rows := scionReferenceRows(result)
		if kind.object == "review" && numericQuery && numberErr == nil && exactNumber > 0 && strconv.Itoa(exactNumber) == query && branch == "" {
			found := false
			for _, row := range rows {
				if scionReferenceString(row, "number", "iid", "id") == query {
					found = true
					break
				}
			}
			if !found {
				var detail map[string]any
				lookupCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
				err := c.Call(lookupCtx, "review_get", map[string]any{"number": exactNumber}, &detail)
				cancel()
				if ctx.Err() != nil {
					return nil, ctx.Err()
				}
				if err == nil && scionReferenceString(detail, "number", "iid", "id") == query {
					rows = append([]map[string]any{detail}, rows...)
				}
			}
		}
		for _, row := range rows {
			if branch != "" && !scionReferenceMatchesBranch(row, branch) {
				continue
			}
			if query != "" && !numericQuery && !scionReferenceHasTextQuery(input) && !scionReferenceMatchesText(row, query) {
				continue
			}
			id := scionReferenceString(row, "number", "iid", "id", "pipeline_id")
			if id == "" || (numericQuery && !strings.HasPrefix(id, query)) {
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
						items = append(items, scionReference{room.ScionRepository, kind.object, id, selected, label, state, fmt.Sprintf("%s/%s/%s/%s?revision=%s", scionOrigin, strings.TrimPrefix(room.ScionRepository, "user/"), kind.path, id, selected), "", ""})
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
			items = append(items, scionReference{room.ScionRepository, kind.object, id, revision, label, state, fmt.Sprintf("%s/%s/%s/%s", scionOrigin, strings.TrimPrefix(room.ScionRepository, "user/"), kind.path, id), "", ""})
		}
	}
	prioritizeExactScionReferences(items, query, numericQuery)
	return items, nil
}

func prioritizeExactScionReferences(items []scionReference, query string, numeric bool) {
	if numeric {
		sort.SliceStable(items, func(i, j int) bool {
			return items[i].ObjectID == query && items[j].ObjectID != query
		})
	}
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
		property, ok := properties[key]
		if !ok || query == "" {
			continue
		}
		definition, _ := property.(map[string]any)
		if key == "number" {
			number, err := strconv.Atoi(query)
			if err != nil || number < 1 {
				continue
			}
			if definition["type"] == "integer" || definition["type"] == "number" {
				args[key] = number
			} else {
				args[key] = query
			}
		} else {
			args[key] = query
		}
		break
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

func scionReferenceHasTextQuery(args map[string]any) bool {
	for _, key := range []string{"query", "search", "text", "q"} {
		if _, ok := args[key]; ok {
			return true
		}
	}
	return false
}

func scionReferenceMatchesText(row map[string]any, query string) bool {
	query = strings.ToLower(query)
	for _, key := range []string{"title", "name", "ref", "branch", "source_branch", "target_branch", "target"} {
		if strings.Contains(strings.ToLower(scionReferenceString(row, key)), query) {
			return true
		}
	}
	return false
}

func scionReferenceMatchesBranch(row map[string]any, branch string) bool {
	branch = strings.ToLower(branch)
	for _, key := range []string{"branch", "ref", "source_branch", "target_branch", "head_branch", "base_branch", "target"} {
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
