package worker

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"csgclaw/internal/agentengine/agents"
	"csgclaw/internal/agentengine/contract"
	"csgclaw/internal/agentsession"
	"csgclaw/internal/llm"
	runtimeworkspace "csgclaw/internal/runtime/workspace"
	"csgclaw/internal/toolpreview"
	"github.com/gorilla/websocket"
)

type agentSpec struct {
	ModelID        string `json:"model_id,omitempty"`
	AutoProfile    string `json:"auto_profile,omitempty"`
	TemplateDigest string `json:"template_sha256,omitempty"`
	ID             string `json:"agent_id"`
	Name           string `json:"name"`
	Adapter        string `json:"adapter"`
	Instructions   string `json:"instructions"`
	Generation     int64  `json:"generation"`
}

type frame struct {
	TemplateDigest string          `json:"template_sha256,omitempty"`
	NativeSession  string          `json:"native_session,omitempty"`
	NativeTurn     string          `json:"native_turn,omitempty"`
	View           string          `json:"view,omitempty"`
	Before         string          `json:"before,omitempty"`
	Limit          int             `json:"limit,omitempty"`
	Type           string          `json:"type"`
	Agent          string          `json:"agent_id,omitempty"`
	Session        string          `json:"session_id,omitempty"`
	Run            string          `json:"response_id,omitempty"`
	Interaction    string          `json:"interaction_id,omitempty"`
	Request        string          `json:"request_id,omitempty"`
	Generation     int64           `json:"generation,omitempty"`
	Sequence       uint64          `json:"sequence,omitempty"`
	Status         string          `json:"status,omitempty"`
	ErrorCode      string          `json:"error_code,omitempty"`
	Deadline       *time.Time      `json:"deadline,omitempty"`
	Files          []string        `json:"attachment_ids,omitempty"`
	Input          string          `json:"input,omitempty"`
	Spec           *agentSpec      `json:"spec,omitempty"`
	Body           json.RawMessage `json:"body,omitempty"`
}

var (
	safeID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,96}$`)
	// Server Template IDs may include a registry prefix such as builtin.
	safeAgentID = regexp.MustCompile(`^[A-Za-z0-9_-][A-Za-z0-9_.-]{0,95}$`)
)

type executor struct {
	gateway  *llm.WorkerGateway
	bindings *agentsession.Store
	history  func(context.Context, string, string, string) (contract.NativeHistory, error)
	engine   contract.Interface
	start    func(context.Context, string) error
	state    string
	files    *attachmentTransport
	mcp      map[string]contract.MCPServerConfig
	model    contract.ModelSpec
	ready    atomic.Bool
	mu       sync.Mutex
	// The connection loop alone owns admission, ACKs and interaction replies.
	maxRuns     int
	active      map[string]*runningTurn
	releaseEnv  map[string]string // immutable after publication under mu
	assigned    string
	needsApply  bool
	adapter     string
	generation  int64
	digest      string
	answers     map[string][32]byte
	answerOrder []string
}

// Run receipts reference the native turn. Only history responses contain message text.
type receiptFields struct {
	NativeSession string       `json:"native_session,omitempty"`
	NativeTurn    string       `json:"native_turn,omitempty"`
	InputFiles    []string     `json:"attachment_ids,omitempty"`
	Created       time.Time    `json:"created_at"`
	Run           string       `json:"response_id"`
	Files         []attachment `json:"files,omitempty"`
	Status        string       `json:"status"`
}

type runReceipt struct {
	receiptFields
	ErrorCode string `json:"error_code,omitempty"`
}

type historyItem struct {
	receiptFields
	Source  string                `json:"source"`
	Tools   []contract.NativeTool `json:"tools,omitempty"`
	Input   string                `json:"input,omitempty"`
	Output  string                `json:"output,omitempty"`
	Omitted bool                  `json:"omitted,omitempty"`
}

func (s *executor) receiptDir(agent, session string) string {
	return filepath.Join(s.state, "worker-history", agents.CanonicalID(agent), session)
}

var errWorkerAdapterChange = errors.New("Worker cannot change the runtime adapter of an existing Agent")

func (s *executor) apply(ctx context.Context, spec agentSpec) error {
	if !safeAgentID.MatchString(spec.ID) || agents.CanonicalID(spec.ID) == agents.ManagerUserID || (spec.Adapter != "codex" && spec.Adapter != "dsh") {
		return errors.New("invalid assigned Agent")
	}
	if spec.TemplateDigest != "" {
		return s.applyTemplate(ctx, spec)
	}
	collection := s.engine.Agents()
	existing, err := collection.Get(ctx, spec.ID, contract.AgentGetOptions{})
	if err != nil {
		var failure *contract.TurnError
		if !errors.As(err, &failure) || failure.Code != contract.ErrorAgentNotFound {
			return err
		}
		_, err = collection.Create(ctx, contract.AgentCreateRequest{ID: spec.ID, Spec: contract.AgentSpec{
			Name: spec.ID, DisplayName: spec.Name, Role: contract.AgentRoleWorker, Instructions: spec.Instructions,
			Runtime: contract.RuntimeSpec{Adapter: spec.Adapter}, MCPServers: s.mcp, Model: s.model,
		}})
		return err
	}
	// Get also accepts a name. A matching local name must never
	// authorize a control-plane assignment to a different Agent.
	if existing.ID != agents.CanonicalID(spec.ID) || existing.Spec.Role != contract.AgentRoleWorker {
		return errors.New("Worker assignment conflicts with a local Agent")
	}
	if existing.Spec.Runtime.Adapter != spec.Adapter {
		return errWorkerAdapterChange
	}
	update := contract.AgentUpdateRequest{}
	if existing.Spec.Instructions != spec.Instructions {
		update.Spec.Instructions = spec.Instructions
		update.FieldMask = append(update.FieldMask, "instructions")
	}
	if s.mcp != nil && !reflect.DeepEqual(existing.Spec.MCPServers, s.mcp) {
		update.Spec.MCPServers = s.mcp
		update.FieldMask = append(update.FieldMask, "mcp_servers")
	}
	if len(update.FieldMask) == 0 {
		return nil
	}
	_, err = collection.Update(ctx, spec.ID, update)
	return err
}

// A running turn belongs to the Worker process, not to a socket. Frames
// remain pending until the control plane acknowledges them.
type runningTurn struct {
	request      frame
	cancel       context.CancelFunc
	mu           sync.Mutex // protects pending against the producing goroutine
	pending      []frame
	resumed      bool
	sent         int
	terminalSent bool
}

func (s *executor) startTurn(ctx context.Context, request frame) error {
	if t := s.active[request.Run]; t != nil {
		if t.request.Session != request.Session || t.request.Agent != request.Agent {
			return errors.New("Worker run does not match its session")
		}
		t.resumed = true
		return nil
	}
	if len(s.active) >= s.maxRuns {
		return errors.New("Worker concurrent run limit reached")
	}
	for _, t := range s.active {
		if t.request.Session == request.Session {
			return errors.New("Worker session already has an active run")
		}
	}
	if s.active == nil {
		s.active = make(map[string]*runningTurn)
	}
	runCtx, cancel := context.WithDeadline(ctx, *request.Deadline)
	turn := &runningTurn{request: request, cancel: cancel, resumed: true}
	s.active[request.Run] = turn
	go func() {
		defer cancel()
		s.run(runCtx, request, func(out frame) error {
			turn.mu.Lock()
			defer turn.mu.Unlock()
			if len(turn.pending) >= 4096 && out.Type != "completed" {
				return errors.New("unacknowledged Worker event limit")
			}
			turn.pending = append(turn.pending, out)
			return nil
		})
	}()
	return nil
}

func (s *executor) sendPending(send func(frame) error) error {
	for _, t := range s.active {
		if !t.resumed || t.terminalSent {
			continue
		}
		// The producer only appends. Bound each batch so a noisy run cannot
		// monopolize the socket, and never hold a lock during network I/O.
		t.mu.Lock()
		batch := t.pending[t.sent:min(len(t.pending), t.sent+32)]
		t.mu.Unlock()
		for _, f := range batch {
			// Commit only after this run's progress has been acknowledged.
			if f.Type == "completed" && t.sent > 0 {
				break
			}
			if err := send(f); err != nil {
				return err
			}
			if f.Type == "completed" {
				t.terminalSent = true
				break
			}
			t.sent++
		}
	}
	return nil
}

func (s *executor) acknowledge(f frame) {
	t := s.active[f.Run]
	if t == nil || f.Session != "" && t.request.Session != f.Session {
		return
	}
	switch f.Type {
	case "run.cancel":
		t.cancel()
	case "run.ack":
		t.cancel()
		delete(s.active, f.Run)
	case "event.ack":
		t.mu.Lock()
		defer t.mu.Unlock()
		for t.sent > 0 && t.pending[0].Sequence <= f.Sequence {
			t.pending[0] = frame{}
			t.pending = t.pending[1:]
			t.sent--
		}
	}
}

// The same generation can be replayed after reconnect, but a different
// digest must never be acknowledged against the previously installed files.
func (s *executor) applyAssignment(ctx context.Context, spec agentSpec) error {
	if !safeID.MatchString(spec.ID) {
		return errors.New("invalid assigned Agent")
	}
	// A failed refresh can leave live files newer than the cached generation.
	// Only a complete template can reconcile them, even after reconnect.
	_, err := os.Lstat(s.templateIndexPath(spec.ID) + ".pending")
	if err != nil && !os.IsNotExist(err) {
		return errors.New("cannot inspect pending template")
	}
	pending := err == nil
	if pending && spec.TemplateDigest == "" {
		return errors.New("pending template requires a release")
	}
	if s.assigned != "" && s.assigned == spec.ID && s.generation == spec.Generation {
		if s.digest != spec.TemplateDigest {
			return errors.New("template digest changed within the same generation")
		}
		if !pending && !s.needsApply && s.adapter == spec.Adapter {
			return nil
		}
	}
	if spec.TemplateDigest != "" {
		ctx = runtimeworkspace.WithManagedInstructions(ctx)
	}
	// Applying a release can replace live files before startup fails. Keep the
	// Agent identity pinned, but require a full replay until startup succeeds.
	s.needsApply = true
	if err := s.apply(ctx, spec); err != nil {
		if errors.Is(err, errWorkerAdapterChange) {
			return err
		}
		return errors.New("Agent configuration could not be applied")
	}
	if s.gateway != nil {
		if err := s.gateway.Assign(spec.ID, spec.ModelID, spec.AutoProfile); err != nil {
			return err
		}
	}
	if err := s.start(ctx, spec.ID); err != nil {
		return errors.New("Assigned Agent runtime could not start")
	}
	s.needsApply = false
	s.assigned, s.adapter, s.generation, s.digest = spec.ID, spec.Adapter, spec.Generation, spec.TemplateDigest
	return nil
}

func (s *executor) connect(ctx context.Context, conn *websocket.Conn, readTimeout time.Duration) error {
	linkCtx, stop := context.WithCancel(ctx)
	defer stop()
	defer conn.Close()
	defer s.ready.Store(false)
	conn.SetReadLimit(256 << 10)
	refreshReadDeadline := func() error { return conn.SetReadDeadline(time.Now().Add(readTimeout)) }
	if err := refreshReadDeadline(); err != nil {
		return err
	}
	replyToPing := conn.PingHandler()
	conn.SetPingHandler(func(payload string) error {
		if err := refreshReadDeadline(); err != nil {
			return err
		}
		return replyToPing(payload)
	})
	incoming := make(chan frame, 32)
	receiveErr := make(chan error, 1)
	const maxHistoryReads = 2
	historyReplies := make(chan frame, maxHistoryReads)
	historyInFlight := 0
	go func() {
		defer stop()
		for {
			var f frame
			if err := conn.ReadJSON(&f); err != nil {
				receiveErr <- err
				return
			}
			if err := refreshReadDeadline(); err != nil {
				receiveErr <- err
				return
			}
			select {
			case incoming <- f:
			case <-linkCtx.Done():
				return
			}
		}
	}()
	send := func(message frame) error {
		if err := conn.SetWriteDeadline(time.Now().Add(5 * time.Second)); err != nil {
			return err
		}
		return conn.WriteJSON(message)
	}
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	// A new owner must confirm each run independently. Some may already
	// have committed and receive only a terminal ACK on this connection.
	for _, t := range s.active {
		t.resumed, t.sent, t.terminalSent = false, 0, false
	}
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case err := <-receiveErr:
			return err
		case reply := <-historyReplies:
			historyInFlight--
			if err := send(reply); err != nil {
				return err
			}
		case <-ticker.C:
			if err := s.sendPending(send); err != nil {
				return err
			}
		case f := <-incoming:
			if s.assigned != "" && f.Agent != s.assigned {
				return errors.New("operation does not match the assigned Agent")
			}
			if s.needsApply && f.Type != "agent.apply" {
				return errors.New("Worker requires a successful Agent assignment")
			}
			switch f.Type {
			case "agent.apply":
				if f.Spec == nil || f.Spec.ID != f.Agent || len(s.active) != 0 {
					return errors.New("invalid Agent configuration")
				}
				if err := s.applyAssignment(ctx, *f.Spec); err != nil {
					return err
				}
				if err := send(frame{Type: "applied", Agent: s.assigned, Generation: s.generation, TemplateDigest: s.digest}); err != nil {
					return err
				}
				s.ready.Store(true)
			case "run.start":
				if s.assigned == "" || f.Deadline == nil || !safeID.MatchString(f.Session) || !safeID.MatchString(f.Run) {
					return errors.New("invalid Worker operation")
				}
				if err := s.startTurn(ctx, f); err != nil {
					return err
				}
				s.ready.Store(true)
			case "run.cancel", "run.ack", "event.ack":
				s.acknowledge(f)
			case "interaction.list", "interaction.resolve":
				if err := send(s.interaction(linkCtx, f)); err != nil {
					return err
				}
			case "history.read":
				if !safeID.MatchString(f.Session) || s.assigned == "" {
					return errors.New("invalid history operation")
				}
				reply := frame{Type: "history.result", Agent: s.assigned, Request: f.Request}
				if historyInFlight == maxHistoryReads {
					reply.Body = json.RawMessage(`{"error":{"code":"history_busy"}}`)
					if err := send(reply); err != nil {
						return err
					}
					continue
				}
				historyInFlight++
				go func(request, reply frame) {
					ctx, cancel := context.WithTimeout(linkCtx, 5*time.Second)
					defer cancel()
					reply.Body = s.readHistory(ctx, request)
					select {
					case historyReplies <- reply:
					case <-linkCtx.Done():
					}
				}(f, reply)
			default:
				return errors.New("unknown Worker operation")
			}
		}
	}
}

// A command can print a configured credential without a recognizable key.
func (s *executor) visibleTool(tool contract.NativeTool) contract.NativeTool {
	s.mu.Lock()
	env := s.releaseEnv
	s.mu.Unlock()
	for _, field := range []*string{&tool.Input, &tool.Output, &tool.Name, &tool.Title} {
		if *field == "" {
			continue
		}
		if s.model.APIKey != "" && strings.Contains(*field, s.model.APIKey) {
			*field = "[redacted]"
			continue
		}
		for _, values := range []map[string]string{env, s.model.Headers, s.model.Env} {
			for _, value := range values {
				if value != "" && strings.Contains(*field, value) {
					*field = "[redacted]"
					break
				}
			}
		}
	}
	return tool
}

func (s *executor) progress(event contract.TurnEvent) json.RawMessage {
	public := map[string]any{"kind": event.Kind, "text": event.Text, "item_id": event.ItemID}
	if event.Interaction != nil && !event.Interaction.Detached {
		public["interaction"] = publicInteraction(*event.Interaction)
	}
	if event.Tool != nil {
		public["tool"] = s.visibleTool(toolpreview.Project(*event.Tool))
		delete(public, "text")
	}
	body, _ := json.Marshal(public)
	return body
}

func (s *executor) run(ctx context.Context, f frame, send func(frame) error) {
	out := frame{Type: "completed", Agent: f.Agent, Run: f.Run, Status: "failed"}
	created := time.Now().UTC()
	path := s.receiptDir(f.Agent, f.Session)
	if err := os.MkdirAll(path, 0o700); err != nil {
		out.ErrorCode = "private_state_unavailable"
		_ = send(out)
		return
	}
	// A repeated Run ID may have already performed external actions. Never
	// execute it again when a previous process left the receipt unfinished.
	receipt := filepath.Join(path, f.Run+".started")
	fd, err := os.OpenFile(receipt, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			s.replayReceipt(ctx, f, path, &out)
		} else {
			out.ErrorCode = "private_state_unavailable"
		}
		_ = send(out)
		return
	}
	if err := errors.Join(fd.Sync(), fd.Close()); err != nil {
		out.ErrorCode = "private_state_unavailable"
		_ = send(out)
		return
	}
	stored := runReceipt{receiptFields: receiptFields{
		Created: created, Run: f.Run, InputFiles: f.Files,
	}}
	conversation := s.engine.Conversations(f.Agent)
	files := conversation.Files()
	input := make([]contract.InputPart, 0, len(f.Files)+1)
	defer func() {
		stored.Status, stored.ErrorCode = out.Status, out.ErrorCode
		body, _ := json.Marshal(stored)
		if err := writeHistory(path, f.Run, body); err != nil {
			out.Status, out.ErrorCode, out.Body = "failed", "history_write_failed", nil
		}
		_ = send(out)
		for _, part := range input {
			if part.File != nil {
				_ = files.Delete(context.Background(), part.File.ID)
			}
		}
	}()
	if strings.TrimSpace(f.Input) != "" {
		input = append(input, contract.InputPart{Kind: contract.InputPartText, Text: f.Input})
	}
	for _, id := range f.Files {
		part, err := s.files.input(ctx, f.Run, id, files)
		if err != nil {
			out.ErrorCode = "attachment_unavailable"
			return
		}
		input = append(input, part)
	}
	binding, err := s.bindings.GetOrCreate(agents.CanonicalID(f.Agent), f.Session)
	if err != nil {
		out.ErrorCode = "private_state_unavailable"
		return
	}
	before, err := s.history(ctx, f.Agent, f.Session, "")
	if err != nil {
		out.ErrorCode = "native_history_unavailable"
		return
	}
	seq := uint64(0)
	result := conversation.Run(ctx, contract.TurnRequest{
		ID: contract.TurnID(f.Run), ConversationKey: contract.ConversationKey(binding.ConversationKey),
		Input:     input,
		Admission: contract.AdmissionRejectIfBusy, Interaction: contract.InteractionResolve,
	}, contract.EventSinkFunc(func(_ context.Context, event contract.TurnEvent) error {
		// Forward display-safe fields only. Runtime payloads can contain private
		// values and must not be serialized on the control-plane connection.
		if event.Kind == contract.TurnEventThoughtDelta || event.Phase == "commentary" {
			return nil
		}
		body := s.progress(event)
		seq++
		return send(frame{Type: "event", Agent: f.Agent, Run: f.Run, Sequence: seq, Body: body})
	}))
	switch {
	case ctx.Err() != nil:
		out.Status = "cancelled"
	case result.Status == contract.TurnSucceeded:
		out.Status = "completed"
	default:
		out.ErrorCode = "engine_turn_failed"
		if result.Error != nil && safeID.MatchString(string(result.Error.Code)) {
			out.ErrorCode = string(result.Error.Code)
		}
	}
	var outputs []attachment
	if ctx.Err() == nil {
		for _, file := range result.Files {
			content, err := files.Get(ctx, file.ID)
			if err == nil {
				var delivered attachment
				delivered, err = s.files.output(ctx, f.Run, content)
				if err == nil {
					outputs = append(outputs, delivered)
				}
			}
			if err != nil {
				out.Status, out.ErrorCode = "failed", "attachment_delivery_failed"
				break
			}
		}
	}
	stored.Files = outputs
	// Record only identifiers and attachment references. A later read
	// obtains the message text from the original harness thread or log.
	if result.Dispatched || result.Status == contract.TurnSucceeded {
		stored.NativeSession, stored.NativeTurn = s.waitForNativeTurn(context.WithoutCancel(ctx), f, before)
	}
	out.NativeSession, out.NativeTurn = stored.NativeSession, stored.NativeTurn
	out.Body = terminalResult(result.Output, outputs)
}

func (s *executor) replayReceipt(ctx context.Context, request frame, dir string, out *frame) {
	out.Status, out.ErrorCode = "interrupted", "worker_receipt_unavailable"
	raw, err := os.ReadFile(filepath.Join(dir, request.Run+".json"))
	if err != nil {
		return
	}
	var stored runReceipt
	if json.Unmarshal(raw, &stored) != nil || stored.Run != request.Run {
		return
	}
	switch stored.Status {
	case "completed", "failed", "interrupted", "cancelled":
	default:
		return
	}
	out.NativeSession, out.NativeTurn = stored.NativeSession, stored.NativeTurn
	out.Status, out.ErrorCode = stored.Status, stored.ErrorCode
	var output string
	var recovered bool
	if stored.NativeSession != "" && stored.NativeTurn != "" {
		readCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		snapshot, err := s.history(readCtx, request.Agent, request.Session, stored.NativeSession)
		cancel()
		if err == nil && snapshot.Session == stored.NativeSession {
			if turn, ok := nativeTurn(snapshot, stored.NativeTurn); ok {
				output, recovered = turn.Output, true
			}
		}
	}
	if !recovered {
		// The receipt is authoritative for the outcome. Native history can
		// become readable again after the control plane accepts the receipt.
		out.Body, _ = json.Marshal(map[string]any{"output_unavailable": true, "files": stored.Files})
		return
	}
	out.Body = terminalResult(output, stored.Files)
}

func terminalResult(output string, files []attachment) json.RawMessage {
	body, _ := json.Marshal(map[string]any{"output_text": output, "files": files})
	return body
}

func nativeTurn(snapshot contract.NativeHistory, id string) (contract.NativeTurn, bool) {
	for _, turn := range snapshot.Turns {
		if turn.ID == id {
			return turn, true
		}
	}
	return contract.NativeTurn{}, false
}

func (s *executor) waitForNativeTurn(ctx context.Context, f frame, before contract.NativeHistory) (string, string) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	previous := ""
	if len(before.Turns) > 0 {
		previous = before.Turns[len(before.Turns)-1].ID
	}
	// DSH can report the response before flushing the last native log frame.
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		after, err := s.history(ctx, f.Agent, f.Session, "")
		if err == nil && len(after.Turns) > 0 {
			latest := after.Turns[len(after.Turns)-1].ID
			if before.Session != after.Session || previous != latest {
				return after.Session, latest
			}
		}
		select {
		case <-ctx.Done():
			return "", ""
		case <-ticker.C:
		}
	}
}

func writeHistory(dir, id string, data []byte) error {
	file, err := os.CreateTemp(dir, ".item-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, err = file.Write(data)
	if err := errors.Join(err, file.Sync(), file.Close()); err != nil {
		return err
	}
	return os.Rename(file.Name(), filepath.Join(dir, id+".json"))
}

func (s *executor) readHistory(ctx context.Context, req frame) json.RawMessage {
	result := make([]historyItem, 0)
	dir := s.receiptDir(req.Agent, req.Session)
	files, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return json.RawMessage(`{"error":{"code":"private_state_unavailable"}}`)
	}
	for _, f := range files {
		if ctx.Err() != nil {
			return json.RawMessage(`{"error":{"code":"native_history_unavailable"}}`)
		}
		if !strings.HasSuffix(f.Name(), ".json") || f.Type() != 0 {
			continue
		}
		file, err := os.Open(filepath.Join(dir, f.Name()))
		if err != nil {
			continue
		}
		var receipt receiptFields
		err = json.NewDecoder(io.LimitReader(file, 256<<10)).Decode(&receipt)
		file.Close()
		if err == nil {
			result = append(result, historyItem{receiptFields: receipt, Source: "native"})
		}
	}
	sort.Slice(result, func(i, j int) bool {
		if result[i].Created.Equal(result[j].Created) {
			return result[i].Run < result[j].Run
		}
		return result[i].Created.Before(result[j].Created)
	})
	end := len(result)
	if req.Before != "" {
		index := len(result)
		for i, x := range result {
			if x.Run == req.Before {
				index = i
				break
			}
		}
		if index == len(result) {
			return json.RawMessage(`{"error":{"code":"history_cursor_not_found"}}`)
		}
		end = index
	}
	limit := req.Limit
	if limit <= 0 || limit > 20 {
		limit = 20
	}
	start := max(0, end-limit)
	var page []historyItem
	if start < end {
		page = result[start:end]
	} else {
		page = make([]historyItem, 0)
	}
	snapshots := make(map[string]contract.NativeHistory)
	for i := range page {
		if ctx.Err() != nil {
			return json.RawMessage(`{"error":{"code":"native_history_unavailable"}}`)
		}
		item := &page[i]
		if item.NativeSession != "" {
			snapshot, ok := snapshots[item.NativeSession]
			if !ok {
				var err error
				snapshot, err = s.history(ctx, req.Agent, req.Session, item.NativeSession)
				if err != nil {
					return json.RawMessage(`{"error":{"code":"native_history_unavailable"}}`)
				}
				snapshots[item.NativeSession] = snapshot
			}
			if turn, ok := nativeTurn(snapshot, item.NativeTurn); ok {
				item.Input, item.Output = turn.Input, turn.Output
				if req.View != "final" {
					for _, tool := range turn.Tools[:min(16, len(turn.Tools))] {
						item.Tools = append(item.Tools, s.visibleTool(tool))
					}
				}
			}
		}
		if req.View == "final" {
			item.Input = ""
			item.Tools = nil
			item.InputFiles = nil
		}
		// Keep the reply under the WebSocket and NATS frame limits.
		item.Input = boundedText(item.Input, 6144)
		item.Output = boundedText(item.Output, 6144)
	}
	for {
		next := ""
		if start > 0 {
			next = page[0].Run
		}
		b, _ := json.Marshal(map[string]any{"data": page, "next_before": next})
		if len(b) <= 224<<10 {
			return b
		}
		if len(page) == 1 {
			item := page[0]
			omission := historyItem{receiptFields: receiptFields{Run: item.Run, Created: item.Created, Status: item.Status}, Source: item.Source, Omitted: true}
			b, _ := json.Marshal(map[string]any{"data": []historyItem{omission}, "next_before": next})
			return b
		}
		// Keep the most recent items. The cursor points at the first item
		// returned so the next request starts with the items trimmed here.
		page = page[1:]
		start++
	}
}

func boundedText(text string, budget int) string {
	if len(text) <= budget {
		return text
	}
	for budget > 0 && (text[budget]&0xc0) == 0x80 {
		budget--
	}
	return text[:budget]
}
