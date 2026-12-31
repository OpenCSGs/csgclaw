// Package scionworker bridges scn's stdio protocol to the process that
// owns the selected Agent. It never needs a CSGClaw server credential.
package scionworker

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

const MaxInput = 768 << 10
const MaxOutput = 512 << 10

const TaskTokenHeader = "X-Scion-Task-Token"
const IssueAssignment = "csgclaw.issue.v1"

// scn reports a failed stdio worker's stderr as the task error message.
// Only these fixed codes may cross that boundary, even for a local HTTP error.
func FailureCode(code string) string {
	switch code {
	case "scion_config_invalid", "scion_model_missing", "scion_empty_reply",
		"agent_unavailable", "runtime_adapter_unavailable", "session_busy",
		"model_protocol_unsupported", "context_length_exceeded", "response_timeout":
		return code
	}
	return ""
}

type Assignment struct {
	Kind               string   `json:"kind"`
	Repository         string   `json:"repository"`
	Issue              int      `json:"issue"`
	Title              string   `json:"title"`
	Body               string   `json:"body"`
	Acceptance         string   `json:"acceptance"`
	Revision           string   `json:"revision"`
	Paths              []string `json:"paths,omitempty"`
	OutputInstructions string   `json:"output_instructions,omitempty"`
}

type File struct {
	Path    string `json:"path"`
	Content string `json:"content"`
}

type Delivery struct {
	Revision     string `json:"revision"`
	Files        []File `json:"files"`
	Verification string `json:"verification"`
}

type Task struct {
	ID      string `json:"task_id"`
	AgentID string `json:"agent_id"`
	Repo    string `json:"repo"`
	Prompt  string `json:"prompt"`
}

func Run(ctx context.Context, stdin io.Reader, stdout io.Writer) error {
	fail := errors.New("Scion task could not be executed")
	endpoint := os.Getenv("CSGCLAW_SCION_WORKER_URL")
	key := os.Getenv("CSGCLAW_SCION_WORKER_KEY")
	if !strings.HasPrefix(endpoint, "http://127.0.0.1:") || key == "" {
		return fail
	}
	var in struct {
		Prompt string `json:"prompt"`
		Input  struct {
			Prompt string `json:"prompt"`
		} `json:"input"`
	}
	if json.NewDecoder(io.LimitReader(stdin, MaxInput)).Decode(&in) != nil {
		return fail
	}
	if in.Input.Prompt != "" {
		in.Prompt = in.Input.Prompt
	}
	task := Task{ID: os.Getenv("SCION_TASK_ID"), AgentID: os.Getenv("SCION_AGENT_ID"), Repo: os.Getenv("SCION_REPO"), Prompt: in.Prompt}
	if task.ID == "" || task.AgentID == "" || strings.TrimSpace(task.Prompt) == "" {
		return fail
	}
	raw, err := json.Marshal(task)
	if err != nil {
		return fail
	}
	req, err := http.NewRequestWithContext(ctx, "POST", endpoint, bytes.NewReader(raw))
	if err != nil {
		return fail
	}
	req.Header.Set("Authorization", "Bearer "+key)
	if token := os.Getenv("SCION_TASK_TOKEN"); token != "" {
		req.Header.Set(TaskTokenHeader, token)
	}
	client := http.Client{Timeout: time.Hour, Transport: &http.Transport{}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return fail
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		if resp.StatusCode == http.StatusInternalServerError {
			body, err := io.ReadAll(io.LimitReader(resp.Body, 128))
			if code := FailureCode(strings.TrimSpace(string(body))); err == nil && code != "" {
				return errors.New(code)
			}
		}
		return fail
	}
	result, err := io.ReadAll(io.LimitReader(resp.Body, MaxOutput+1))
	if err != nil || len(result) > MaxOutput || len(result) == 0 {
		return fail
	}
	_, err = stdout.Write(result)
	return err
}
