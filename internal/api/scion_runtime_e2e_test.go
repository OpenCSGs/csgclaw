package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"csgclaw/internal/agentengine/contract"
)

// Exercise both real runtime transports with the same repository conversation.
// Only the model and upstream Scion server are fixtures.
func TestScionRuntimeNativeMCP(t *testing.T) {
	for _, runtime := range []string{"CODEX", "DSH"} {
		t.Run(runtime, func(t *testing.T) {
			key := "CSGCLAW_TEST_" + runtime + "_BINARY"
			binary := os.Getenv(key)
			if binary == "" {
				t.Skip("set " + key + " to run this transport")
			}
			h, room, repo := repositoryTestRoom(t)
			h.appPlatformAgents = make(map[string]string)
			serveNativeRepository(t, h, repo)
			rev := repo.branches["work"]
			repo.files = map[string]string{rev + "/login.go": "func findLogin()", rev + "/login_test.go": "func TestLogin()"}
			head := fmt.Sprintf("%066x", 1)
			files := []map[string]string{{"path": "login.go", "content": "func LoginV2()"}, {"path": "login_test.go", "content": "func TestLoginV2()"}}
			calls := []struct {
				name     string
				args     map[string]any
				contains string
			}{
				{"room_scion_tools", map[string]any{"names": []string{"grep", "read_file"}}, "read_file"},
				{"room_scion_inspect", map[string]any{"operation": "native", "name": "grep", "arguments": map[string]any{"revision": rev, "pattern": "Login"}}, "findLogin"},
				{"room_scion_inspect", map[string]any{"operation": "read", "revision": rev, "requests": []map[string]any{{"path": "login.go"}, {"path": "login_test.go"}}}, "TestLogin"},
				{"room_scion_inspect", map[string]any{"operation": "native", "name": "commit", "arguments": map[string]any{}}, "unavailable for this Agent"},
				{"room_scion_call", map[string]any{"name": "commit", "arguments": map[string]any{"branch": "work", "base": rev, "files": files, "land": true, "fast_forward_only": true, "request_id": "test-v2", "message": "fix: login"}}, head},
				{"room_scion_call", map[string]any{"name": "review_create", "arguments": map[string]any{"source_branch": "work", "target": "trunk", "head": head, "title": "Check login"}}, "source_branch"},
				{"room_scion_call", map[string]any{"name": "review_get", "arguments": map[string]any{"number": 1}}, "requested_reviewers"},
			}
			id := "agent-manager"
			if runtime == "DSH" {
				id = "agent-dev"
				h.registerScionWorkspaceTools(id)
			}
			var requests atomic.Int32
			mux := http.NewServeMux()
			mux.Handle("/api/v1/agents/"+id+"/mcp", h.apps.Handler(id))
			mux.HandleFunc("/v1/", func(w http.ResponseWriter, r *http.Request) {
				var input roomScopeModelRequest
				if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
					t.Error(err)
					return
				}
				i := int(requests.Add(1)) - 1
				history := string(input.Input) + string(input.Messages)
				if i > 0 && i <= len(calls) && !strings.Contains(history, calls[i-1].contains) {
					t.Errorf("%s did not return %q via %s", calls[i-1].name, calls[i-1].contains, runtime)
				}
				var name, args string
				if i < len(calls) {
					name = calls[i].name
					data, _ := json.Marshal(calls[i].args)
					args = string(data)
				}
				w.Header().Set("Content-Type", "text/event-stream")
				emit := func(event any) { b, _ := json.Marshal(event); fmt.Fprintf(w, "data: %s\n\n", b) }
				callID := fmt.Sprintf("step-%d", i)
				if runtime == "CODEX" {
					emit(map[string]any{"type": "response.created", "response": map[string]any{"id": callID}})
					item := map[string]any{"type": "message", "role": "assistant", "id": "done", "content": []map[string]any{{"type": "output_text", "text": "done"}}}
					if name != "" {
						item = map[string]any{"type": "function_call", "call_id": callID, "namespace": "mcp__csgclaw", "name": name, "arguments": args}
					}
					emit(map[string]any{"type": "response.output_item.done", "item": item})
					emit(map[string]any{"type": "response.completed", "response": map[string]any{"id": callID, "usage": map[string]int{"input_tokens": 0, "output_tokens": 0, "total_tokens": 0}}})
					return
				}
				input.replyDSH(t, w, callID, name, args)
			})
			server := httptest.NewServer(mux)
			defer server.Close()
			if runtime == "CODEX" {
				runRoomScopeCodex(t, h, server, binary, room.ID)
			} else {
				result := runRoomScopeDSH(t, h, server, binary, room.ID, "", "Search Login", false)
				if result.Status != contract.TurnSucceeded || result.Output != "done" {
					t.Fatalf("unexpected result: %v", result.Error)
				}
			}
			if repo.commits != 1 || repo.reviews != 1 || repo.claims != 0 || len(repo.issues) != 0 {
				t.Error("unexpected write counts", repo.commits, repo.reviews, repo.claims)
			}
			if requests.Load() != int32(len(calls)+1) {
				t.Fatal("incomplete tool calls", requests.Load())
			}
		})
	}
}
