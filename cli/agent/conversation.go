package agent

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
	"time"

	"csgclaw/cli/command"
	"csgclaw/internal/apiclient"

	"github.com/google/uuid"
	"golang.org/x/term"
)

var sessionIDPattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._~-]{0,127}$`)

const maxPromptBytes = 1 << 20

type conversationOptions struct {
	agent, session, format, outputFile string
	stream                             bool
	timeout                            time.Duration
}

func (c cmd) runConversation(ctx context.Context, run *command.Context, name string, args []string, globals command.GlobalOptions) error {
	chat := name == "chat"
	resume := !chat && len(args) > 0 && args[0] == "resume"
	usage := " [flags] [PROMPT|-]"
	if resume {
		name += " resume"
		args = args[1:]
		usage = " [flags] SESSION_ID [PROMPT|-]"
	}
	fs := run.NewFlagSet("agent "+name, run.Program+" agent "+name+usage, "Send a prompt to a CSGClaw agent.")
	var opts conversationOptions
	var input apiclient.AgentResponseInput
	fs.StringVar(&opts.agent, "agent", "", "target Agent ID or unique name")
	fs.StringVar(&opts.session, "session-id", "", "continue the specified session")
	fs.StringVar(&input.Model, "model", "", "model override for Codex agents")
	fs.StringVar(&input.Model, "m", "", "shorthand for --model")
	fs.StringVar(&input.ReasoningEffort, "reasoning-effort", "", "reasoning effort override for Codex agents")
	fs.DurationVar(&opts.timeout, "timeout", 0, "maximum duration per turn (0 means no limit)")

	var prompt string
	var fromStdin, jsonEvents bool
	if !chat {
		fs.StringVar(&prompt, "prompt", "", "prompt supplied as an option (for worker integrations)")
		fs.BoolVar(&fromStdin, "stdin", false, "read the prompt from stdin (equivalent to PROMPT=-)")
		fs.BoolVar(&jsonEvents, "json", false, "emit JSONL events to stdout")
		fs.BoolVar(&opts.stream, "stream", false, "stream response text to stdout")
		fs.StringVar(&opts.format, "format", "text", "output format: text, json, or jsonl")
		fs.StringVar(&opts.outputFile, "output-last-message", "", "write the final answer to this file")
		fs.StringVar(&opts.outputFile, "o", "", "shorthand for --output-last-message")
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	opts.agent = strings.TrimSpace(opts.agent)
	if opts.agent == "" {
		return fmt.Errorf("--agent is required")
	}
	if opts.timeout < 0 {
		return fmt.Errorf("--timeout cannot be negative")
	}

	positional := fs.Args()
	if resume {
		if len(positional) == 0 || opts.session != "" {
			return fmt.Errorf("resume requires a positional session ID")
		}
		opts.session, positional = positional[0], positional[1:]
	}
	if opts.session == "" {
		opts.session = uuid.NewString()
	}
	if !sessionIDPattern.MatchString(opts.session) {
		return fmt.Errorf("invalid session ID %q", opts.session)
	}
	client := run.APIClient(globals)
	if chat {
		if len(positional) > 1 {
			return fmt.Errorf("chat accepts at most one initial prompt")
		}
		opts.stream = true
		opts.format = "text"
		return chatWithAgent(ctx, run, client, opts, input, positional)
	}
	if jsonEvents {
		if opts.format != "text" && opts.format != "jsonl" {
			return fmt.Errorf("--json requires the jsonl format")
		}
		opts.format = "jsonl"
	}
	switch opts.format {
	case "text", "json", "jsonl":
	default:
		return fmt.Errorf("unknown output format %q", opts.format)
	}
	if opts.stream && opts.format == "json" {
		return fmt.Errorf("--stream with structured output requires --json or --format jsonl")
	}
	var err error
	input.Input, input.Extra, err = execPrompt(run.Stdin, positional, prompt, fromStdin)
	if err != nil {
		return err
	}
	if input.Extra != "" {
		input.ExtraType = "plain_text"
	}
	return executeAgentTurn(ctx, run, client, opts, input)
}

func execPrompt(stdin io.Reader, args []string, prompt string, fromStdin bool) (string, string, error) {
	if len(args) > 1 || len(args) == 1 && (prompt != "" || fromStdin) || prompt != "" && fromStdin {
		return "", "", fmt.Errorf("specify a single prompt using PROMPT, --prompt, or --stdin")
	}
	if len(args) == 1 {
		prompt = args[0]
		fromStdin = prompt == "-"
	}
	var extra string
	var err error
	switch {
	case fromStdin, prompt == "" && isPipedInput(stdin):
		prompt, err = readPromptInput(stdin, maxPromptBytes)
	case len(args) == 1 && isPipedInput(stdin):
		extra, err = readPromptInput(stdin, 64<<10)
	}
	if err != nil {
		return "", "", err
	}
	if strings.TrimSpace(prompt) == "" {
		return "", "", fmt.Errorf("provide a prompt or use - to read from stdin")
	}
	return prompt, extra, nil
}

func isPipedInput(stdin io.Reader) bool {
	file, ok := stdin.(*os.File)
	return ok && !term.IsTerminal(int(file.Fd()))
}

func readPromptInput(stdin io.Reader, limit int64) (string, error) {
	if stdin == nil {
		return "", fmt.Errorf("stdin is unavailable")
	}
	data, err := io.ReadAll(io.LimitReader(stdin, limit+1))
	if err != nil {
		return "", err
	}
	if int64(len(data)) > limit {
		return "", fmt.Errorf("stdin exceeds %d bytes", limit)
	}
	return string(data), nil
}

func chatWithAgent(ctx context.Context, run *command.Context, client *apiclient.Client, opts conversationOptions, input apiclient.AgentResponseInput, initial []string) error {
	fmt.Fprintf(run.Stderr, "Agent: %s  Session: %s (type /exit or press Ctrl-D to leave)\n", opts.agent, opts.session)
	if len(initial) == 1 && strings.TrimSpace(initial[0]) != "" {
		input.Input = initial[0]
		if err := executeAgentTurn(ctx, run, client, opts, input); err != nil {
			return err
		}
	}
	if run.Stdin == nil {
		return nil
	}
	scanner := bufio.NewScanner(run.Stdin)
	scanner.Buffer(make([]byte, 4096), maxPromptBytes)
	for ctx.Err() == nil {
		fmt.Fprint(run.Stderr, "> ")
		scanned := make(chan bool, 1)
		go func() { scanned <- scanner.Scan() }()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case ok := <-scanned:
			if !ok {
				return scanner.Err()
			}
		}
		input.Input = scanner.Text()
		switch strings.TrimSpace(input.Input) {
		case "/exit", "/quit":
			return nil
		case "":
			continue
		}
		if err := executeAgentTurn(ctx, run, client, opts, input); err != nil {
			if ctx.Err() != nil {
				return err
			}
			fmt.Fprintln(run.Stderr, err)
		}
	}
	return ctx.Err()
}

type execEvent struct {
	Type     string     `json:"type"`
	ThreadID string     `json:"thread_id,omitempty"`
	Item     *execItem  `json:"item,omitempty"`
	Error    *execError `json:"error,omitempty"`
	ItemID   string     `json:"item_id,omitempty"`
	Delta    string     `json:"delta,omitempty"`
}

type execItem struct {
	ID   string `json:"id"`
	Type string `json:"type"`
	Text string `json:"text"`
}

type execError struct {
	Message string `json:"message"`
}

func executeAgentTurn(ctx context.Context, run *command.Context, client *apiclient.Client, opts conversationOptions, input apiclient.AgentResponseInput) error {
	if opts.timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, opts.timeout)
		defer cancel()
	}
	var answer strings.Builder
	jsonl := opts.format == "jsonl"
	encoder := json.NewEncoder(run.Stdout)
	fmt.Fprintf(run.Stderr, "Running agent %s (session %s)\n", opts.agent, opts.session)
	if jsonl {
		if err := encoder.Encode(execEvent{Type: "thread.started", ThreadID: opts.session}); err != nil {
			return err
		}
		if err := encoder.Encode(execEvent{Type: "turn.started"}); err != nil {
			return err
		}
	}
	err := client.StreamAgentResponse(ctx, opts.agent, opts.session, input, func(event apiclient.AgentResponseEvent) error {
		switch {
		case event.Delta.Type == "text_delta":
			answer.WriteString(event.Delta.Text)
			if opts.stream && !jsonl {
				_, err := io.WriteString(run.Stdout, event.Delta.Text)
				return err
			}
			if jsonl && opts.stream && event.Delta.Text != "" {
				return encoder.Encode(execEvent{Type: "item.delta", ItemID: "item_0", Delta: event.Delta.Text})
			}
		case event.ContentBlock.Type == "tool_use":
			fmt.Fprintf(run.Stderr, "Tool: %s\n", event.ContentBlock.Name)
		}
		return nil
	})
	if ctx.Err() != nil {
		err = ctx.Err()
	}
	text := answer.String()
	if err == nil && opts.outputFile != "" {
		err = os.WriteFile(opts.outputFile, []byte(text), 0600)
	}
	if err != nil {
		if jsonl {
			if writeErr := encoder.Encode(execEvent{Type: "turn.failed", Error: &execError{Message: err.Error()}}); writeErr != nil {
				return writeErr
			}
		}
		return err
	}

	switch opts.format {
	case "jsonl":
		if err := encoder.Encode(execEvent{Type: "item.completed", Item: &execItem{ID: "item_0", Type: "agent_message", Text: text}}); err != nil {
			return err
		}
		return encoder.Encode(execEvent{Type: "turn.completed"})
	case "json":
		return encoder.Encode(struct {
			SessionID string `json:"session_id"`
			Text      string `json:"text"`
		}{opts.session, text})
	default:
		if !opts.stream {
			if _, err := io.WriteString(run.Stdout, text); err != nil {
				return err
			}
		}
		if text != "" && !strings.HasSuffix(text, "\n") {
			_, err := fmt.Fprintln(run.Stdout)
			return err
		}
		return nil
	}
}
