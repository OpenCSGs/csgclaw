package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"csgclaw/cli/command"
	"csgclaw/internal/apiclient"
)

type conversationReadFunc func([]byte) (int, error)

func (f conversationReadFunc) Read(p []byte) (int, error) { return f(p) }

type conversationDoFunc func(*http.Request) (*http.Response, error)

func (f conversationDoFunc) Do(req *http.Request) (*http.Response, error) { return f(req) }

const agentTextEvent = ": heartbeat\r\n\r\ndata: {\"type\":\"content_block_delta\",\r\ndata: \"delta\":{\"type\":\"text_delta\",\"text\":\"你好\"}}\r\n\r\n"
const agentTurnEnd = "data: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"}}\n\ndata: {\"type\":\"message_stop\"}\n\n"

func TestConversationExecModes(t *testing.T) {
	for _, tt := range []struct {
		name   string
		flags  []string
		stdout string
		events []string
	}{
		{name: "plain", stdout: "你好\n"},
		{name: "stream", flags: []string{"--stream"}, stdout: "你好\n"},
		{name: "codex JSONL", flags: []string{"--json"}, events: []string{"thread.started", "turn.started", "item.completed", "turn.completed"}},
		{name: "stream JSONL", flags: []string{"--stream", "--json"}, events: []string{"thread.started", "turn.started", "item.delta", "item.completed", "turn.completed"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			path := filepath.Join(t.TempDir(), "answer.txt")
			run := &command.Context{
				Stdin: strings.NewReader("第一行\n第二行\n"), Stdout: &stdout, Stderr: &stderr,
				HTTPClient: conversationDoFunc(func(req *http.Request) (*http.Response, error) {
					if req.Method != "POST" || req.URL.Path != "/api/v1/agents/reviewer/sessions/follow-up/responses" {
						t.Fatalf("request = %s %s", req.Method, req.URL.Path)
					}
					if req.Header.Get("Authorization") != "Bearer test-credential" {
						t.Fatal("expected Authorization header")
					}
					var input apiclient.AgentResponseInput
					if err := json.NewDecoder(req.Body).Decode(&input); err != nil || !input.Stream || input.Input != "第一行\n第二行\n" {
						t.Fatalf("input = %+v, err = %v", input, err)
					}
					return conversationResponse(agentTextEvent + agentTurnEnd), nil
				}),
			}
			args := append([]string{"exec", "resume", "--agent", "reviewer", "-o", path}, tt.flags...)
			args = append(args, "follow-up", "-")
			if err := NewCmd().Run(context.Background(), run, args, command.GlobalOptions{Token: "test-credential"}); err != nil {
				t.Fatal(err)
			}
			data, err := os.ReadFile(path)
			if err != nil || string(data) != "你好" {
				t.Fatalf("output file = %q, err = %v", data, err)
			}
			if tt.events == nil {
				if stdout.String() != tt.stdout {
					t.Fatalf("stdout = %q", stdout.String())
				}
				return
			}
			if events := conversationEventTypes(t, &stdout); !reflect.DeepEqual(events, tt.events) {
				t.Fatalf("event types = %v, want %v", events, tt.events)
			}
		})
	}
}

func TestConversationStreamWritesBeforeTurnCompletes(t *testing.T) {
	var stdout bytes.Buffer
	end := strings.NewReader(agentTurnEnd)
	run := &command.Context{
		Stdout: &stdout, Stderr: io.Discard,
		HTTPClient: conversationDoFunc(func(req *http.Request) (*http.Response, error) {
			response := conversationResponse("")
			response.Body = io.NopCloser(io.MultiReader(strings.NewReader(agentTextEvent), conversationReadFunc(func(p []byte) (int, error) {
				if stdout.String() != "你好" {
					t.Fatalf("stdout before completion = %q, want text delta", stdout.String())
				}
				return end.Read(p)
			})))
			return response, nil
		}),
	}
	if err := NewCmd().Run(context.Background(), run, []string{"exec", "--agent", "reviewer", "--stream", "prompt"}, command.GlobalOptions{}); err != nil {
		t.Fatal(err)
	}
}

func TestConversationExecFailsAfterPartialStream(t *testing.T) {
	for _, end := range []string{"", "data: {\"type\":\"error\",\"error\":{\"message\":\"runtime failed\"}}\n\n"} {
		var stdout bytes.Buffer
		run := &command.Context{
			Stdout: &stdout, Stderr: io.Discard,
			HTTPClient: conversationDoFunc(func(req *http.Request) (*http.Response, error) {
				return conversationResponse(agentTextEvent + end), nil
			}),
		}
		err := NewCmd().Run(context.Background(), run, []string{"run", "--agent", "reviewer", "--json", "--prompt", "-leading dash"}, command.GlobalOptions{})
		if err == nil {
			t.Fatal("expected failed turn")
		}
		want := []string{"thread.started", "turn.started", "turn.failed"}
		if events := conversationEventTypes(t, &stdout); !reflect.DeepEqual(events, want) {
			t.Fatalf("event types = %v, want %v", events, want)
		}
	}
}

func TestConversationChatReusesSession(t *testing.T) {
	var stdout bytes.Buffer
	var paths, prompts []string
	run := &command.Context{
		Stdin: strings.NewReader("first\nsecond\n/exit\n"), Stdout: &stdout, Stderr: io.Discard,
		HTTPClient: conversationDoFunc(func(req *http.Request) (*http.Response, error) {
			var request apiclient.AgentResponseInput
			if err := json.NewDecoder(req.Body).Decode(&request); err != nil {
				return nil, err
			}
			paths = append(paths, req.URL.Path)
			prompts = append(prompts, request.Input)
			return conversationResponse(agentTextEvent + agentTurnEnd), nil
		}),
	}
	if err := NewCmd().Run(context.Background(), run, []string{"chat", "--agent", "reviewer"}, command.GlobalOptions{}); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(prompts, []string{"first", "second"}) || paths[0] != paths[1] || stdout.String() != "你好\n你好\n" {
		t.Fatalf("prompts = %v, paths = %v, stdout = %q", prompts, paths, stdout.String())
	}
}

func TestConversationTimeoutCancelsRequest(t *testing.T) {
	run := &command.Context{
		Stdout: io.Discard, Stderr: io.Discard,
		HTTPClient: conversationDoFunc(func(req *http.Request) (*http.Response, error) {
			<-req.Context().Done()
			return nil, req.Context().Err()
		}),
	}
	err := NewCmd().Run(context.Background(), run, []string{"exec", "--agent", "reviewer", "--timeout", "10ms", "prompt"}, command.GlobalOptions{})
	if err != context.DeadlineExceeded {
		t.Fatalf("error = %v, want deadline exceeded", err)
	}
}

func conversationResponse(body string) *http.Response {
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": {"text/event-stream"}},
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}

func conversationEventTypes(t *testing.T, stdout io.Reader) []string {
	t.Helper()
	var types []string
	decoder := json.NewDecoder(stdout)
	for {
		var event execEvent
		err := decoder.Decode(&event)
		if err == io.EOF {
			return types
		}
		if err != nil {
			t.Fatal(fmt.Errorf("decode JSONL: %w", err))
		}
		types = append(types, event.Type)
	}
}
