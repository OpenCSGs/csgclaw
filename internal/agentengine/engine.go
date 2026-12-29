package agentengine

import (
	"context"
	"csgclaw/internal/activity"
	"csgclaw/internal/agentengine/contract"
	"csgclaw/internal/agentengine/lifecycle"
	"csgclaw/internal/agentmemory"
	"csgclaw/internal/diagnostics"
	agentidentity "csgclaw/internal/identity"
	"csgclaw/internal/modelcap"
	"csgclaw/internal/modelprovider"
	"fmt"
	"log/slog"
	"reflect"
	goruntime "runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const maxCompletedTurns = 1024

type conversationRuntimeResolver interface {
	conversationRuntime(ctx context.Context, agentID string) (conversationRuntimeAdapter, func(), *TurnError)
}

type conversationRuntimeAdapter interface {
	Run(ctx context.Context, request TurnRequest, sink EventSink) TurnResult
	Reset(ctx context.Context, key ConversationKey) *TurnError
	Resolve(ctx context.Context, request InteractionRequest, resolution InteractionResolution) *TurnError
}

// Engine owns normalized Agent operations, conversation admission, active Turn
// identity, pending interactions, replay-safe event delivery, and terminal
// result idempotency.
type Engine struct {
	waitForStartup       func(context.Context, string) error
	lifecycle            *lifecycle.Coordinator
	memory               atomic.Pointer[agentmemory.Store]
	generateImage        imageGenerator
	imageGenerationModes func(*modelprovider.ImageGenerationConfig) modelcap.ImageGeneration
	generateVideo        videoGenerator
	videoCapabilities    func(context.Context, *modelprovider.VideoGenerationConfig, bool) (modelcap.VideoGeneration, error)
	agents               AgentInterface
	runtimes             conversationRuntimeResolver
	files                *FileStore
	extensions           runtimeExtensionScopes
	interactions         InteractionCoordinator

	mu             sync.Mutex
	active         map[conversationIdentity]*activeTurn
	controls       map[conversationIdentity]*conversationControl
	completed      map[turnIdentity]completedTurn
	completedOrder []turnIdentity
}

type conversationIdentity struct {
	agentID string
	key     ConversationKey
}

type turnIdentity struct {
	conversationIdentity
	id TurnID
}

type conversationControl struct {
	cancel context.CancelFunc
	done   chan struct{}
}

type activeTurn struct {
	emitMu              sync.Mutex
	agentID             string
	structuredUserInput *activity.RequestUserInputArgs
	request             TurnRequest
	ctx                 context.Context
	cancel              context.CancelFunc
	done                chan struct{}
	runtime             conversationRuntimeAdapter
	sequence            uint64
	events              []TurnEvent
	result              TurnResult
}

type completedTurn struct {
	request TurnRequest
	events  []TurnEvent
	result  TurnResult
}

func (e *Engine) Agents() AgentInterface {
	if e == nil || e.agents == nil {
		return unavailableAgents{}
	}
	return e.agents
}

func (e *Engine) Conversations(agentID string) ConversationInterface {
	return &conversations{engine: e, agentID: strings.TrimSpace(agentID)}
}

func (e *Engine) RuntimeExtensions(agentID string) RuntimeExtensionInterface {
	if e == nil || e.extensions == nil {
		return unavailableRuntimeExtensions{}
	}
	return e.extensions.Scope(strings.TrimSpace(agentID))
}

func (c *conversations) Files() FileInterface {
	if c == nil || c.engine == nil || c.engine.files == nil {
		return UnavailableFiles{}
	}
	return c.engine.files.Scope(c.agentID)
}

type conversations struct {
	engine  *Engine
	agentID string
}

func (c *conversations) Run(ctx context.Context, request TurnRequest, sink EventSink) TurnResult {
	if ctx == nil {
		ctx = context.Background()
	}
	request.ConversationKey = ConversationKey(strings.TrimSpace(string(request.ConversationKey)))
	request.ID = TurnID(strings.TrimSpace(string(request.ID)))
	request.Admission = normalizedAdmission(request.Admission)
	request.Continuation = normalizedContinuation(request.Continuation)
	request.Interaction = normalizedInteraction(request.Interaction)
	if c == nil || c.engine == nil || c.engine.runtimes == nil || c.agentID == "" || request.ID == "" || request.ConversationKey == "" || len(request.Input) == 0 {
		return failedResult(ErrorInvalidRequest, "agent ID, turn ID, conversation key, and input are required")
	}
	if request.Admission != AdmissionRejectIfBusy && request.Admission != AdmissionWait && request.Admission != AdmissionSupersede {
		return failedResult(ErrorInvalidRequest, fmt.Sprintf("unsupported admission policy %q", request.Admission))
	}
	if request.Continuation != ContinuationCreateOrResume && request.Continuation != ContinuationRequireExisting {
		return failedResult(ErrorInvalidRequest, fmt.Sprintf("unsupported continuation policy %q", request.Continuation))
	}
	if !request.Interaction.Valid() {
		return failedResult(ErrorInvalidRequest, fmt.Sprintf("unsupported interaction policy %q", request.Interaction))
	}
	if err := contract.ValidateInput(request.Input); err != nil {
		return TurnResult{Status: TurnFailed, Error: err}
	}
	if err := ctx.Err(); err != nil {
		return resultFromContext(ctx, err)
	}

	if c.engine.agents != nil {
		if selected, err := c.engine.agents.Get(ctx, c.agentID, AgentGetOptions{}); err == nil && selected.ArchivedAt != nil {
			return failedResult(ErrorAgentUnavailable, "agent is archived")
		}
	}
	videoRetry := request.VideoRetry
	request.VideoRetry = nil
	identity := conversationIdentity{agentID: c.agentID, key: request.ConversationKey}
	if replay, existing, preflightResult := c.engine.preflightTurn(identity, request); replay != nil {
		return replayCompleted(ctx, sink, *replay)
	} else if existing != nil {
		return awaitActiveTurn(ctx, sink, existing)
	} else if preflightResult != nil {
		return *preflightResult
	}
	finishInput := diagnostics.Measure(ctx, "input.resolve", "csgclaw")
	runtimeRequest, releaseInputs, inputErr := c.engine.resolveInputFiles(c.agentID, request)
	finishInput()
	if inputErr != nil {
		return TurnResult{Status: TurnFailed, Error: inputErr}
	}
	defer releaseInputs()

	finishAdmission := diagnostics.Measure(ctx, "engine.queue", "csgclaw")
	turn, replay, existing, admissionResult := c.engine.admit(ctx, identity, request)
	finishAdmission()
	if replay != nil {
		return replayCompleted(ctx, sink, *replay)
	}
	if existing != nil {
		return awaitActiveTurn(ctx, sink, existing)
	}
	if admissionResult != nil {
		return *admissionResult
	}
	turn.ctx = diagnostics.WithRecord(turn.ctx, diagnostics.From(ctx))

	turn.agentID = c.agentID
	// Admit first to preserve ordering, deduplication and cancellation. Do
	// not hold an execution lease while startup needs its mutation lease.
	if c.engine.waitForStartup != nil {
		end := diagnostics.Measure(turn.ctx, "engine.startup_wait", "csgclaw")
		err := c.engine.waitForStartup(turn.ctx, c.agentID)
		end()
		if err != nil {
			result := resultFromContext(turn.ctx, err)
			turn.cancel()
			c.engine.complete(identity, turn, result)
			return result
		}
	}
	if request.Worker != nil && !request.Worker.Current() {
		result := TurnResult{Status: TurnCanceled}
		turn.cancel()
		c.engine.complete(identity, turn, result)
		return result
	}
	diagnostics.From(turn.ctx).Capture("performance.load", map[string]any{"activity": diagnostics.ActivityFor(turn.ctx), "goroutines": goruntime.NumGoroutine()})
	diagnostics.From(turn.ctx).Capture("execution.request", request)
	diagnostics.From(turn.ctx).Capture("execution.room_configuration", request.RoomConfiguration)
	if c.engine.agents != nil && diagnostics.From(turn.ctx) != nil {
		if selected, err := c.engine.agents.Get(turn.ctx, c.agentID, AgentGetOptions{IncludeDocuments: true, IncludeSkillSummaries: true}); err == nil {
			diagnostics.From(turn.ctx).Capture("execution.agent", selected)
		} else {
			diagnostics.From(turn.ctx).Issue("execution_agent_snapshot_unavailable")
		}
	}
	slog.InfoContext(turn.ctx, "agent turn admitted", "agent_id", c.agentID, "conversation_key", request.ConversationKey)

	if (request.ImageGeneration != nil || request.VideoGeneration != nil) && c.engine.lifecycle != nil {
		release, err := c.engine.lifecycle.Execution(turn.ctx, agentidentity.CanonicalAgentID(c.agentID))
		if err == nil {
			defer release()
			if selected, getErr := c.engine.agents.Get(turn.ctx, c.agentID, AgentGetOptions{}); getErr != nil {
				err = getErr
			} else if selected.ArchivedAt != nil {
				err = fmt.Errorf("agent is archived")
			}
		}
		if err != nil {
			result := failedResult(ErrorAgentUnavailable, err.Error())
			turn.cancel()
			c.engine.complete(identity, turn, result)
			return result
		}
	}
	if request.ImageGeneration != nil {
		if request.ImageGeneration.Model == nil && c.engine.agents != nil {
			selected, err := c.engine.agents.Get(turn.ctx, c.agentID, AgentGetOptions{})
			if err == nil {
				task := *request.ImageGeneration
				task.Model = selected.Spec.Model.ImageGeneration
				request.ImageGeneration = &task
			}
		}
		task := *request.ImageGeneration
		var references []modelprovider.ReferenceImage
		var err error
		if task.File == nil && len(task.AttachmentIDs) > 0 {
			indices := make([]int, len(task.AttachmentIDs))
			for i := range indices {
				indices[i] = i + 1
			}
			var ids []string
			references, ids, err = loadReferenceImages(turn.ctx, runtimeRequest.Input, indices, modelprovider.MaxImageEditReferences)
			if err == nil && !slices.Equal(ids, task.AttachmentIDs) {
				err = fmt.Errorf("original image references are unavailable")
			}
		}
		if err == nil {
			err = c.generateImage(turn.ctx, turn, sink, task, references...)
		}
		// Successful image-only turns must enter the replay cache so eviction
		// releases their temporary output snapshots. Failures remain retryable.
		result := TurnResult{Status: TurnSucceeded, Dispatched: true}
		if err != nil {
			result = failedResult(ErrorRuntimeFailed, err.Error())
		}
		turn.cancel()
		c.engine.complete(identity, turn, result)
		return result
	}
	if request.VideoGeneration != nil {
		if request.VideoGeneration.Model == nil && c.engine.agents != nil {
			if selected, err := c.engine.agents.Get(turn.ctx, c.agentID, AgentGetOptions{}); err == nil {
				task := *request.VideoGeneration
				task.Model = selected.Spec.Model.VideoGeneration
				request.VideoGeneration = &task
			}
		}
		err := c.generateVideo(turn.ctx, turn, sink, *request.VideoGeneration, nil)
		result := TurnResult{Status: TurnSucceeded, Dispatched: true}
		if err != nil {
			result = failedResult(ErrorRuntimeFailed, err.Error())
		}
		turn.cancel()
		c.engine.complete(identity, turn, result)
		return result
	}
	if result, handled := c.forgetMemory(turn.ctx, request.MemorySource); handled {
		turn.cancel()
		c.engine.complete(identity, turn, result)
		return result
	}
	if c.engine.agents != nil {
		selected, err := c.engine.agents.Get(turn.ctx, c.agentID, AgentGetOptions{})
		if err == nil {
			imageModel := selected.Spec.Model.ImageGeneration
			imageHandler, imagePreflight := c.imageHandler(turn, sink, imageModel, runtimeRequest.Input)
			turn.ctx = contract.WithImageGenerationHandler(turn.ctx, imageHandler)
			turn.ctx = contract.WithImageGenerationPreflight(turn.ctx, imagePreflight)
			if imageModel != nil && c.engine.imageGenerationModes != nil {
				modes := c.engine.imageGenerationModes(imageModel)
				runtimeRequest.ImageToolGuidance = fmt.Sprintf("Current image tool capabilities: text-to-image=%t, reference-image editing=%t. If the requested operation is unavailable, explain the limitation and ask the user to configure a compatible image model.", modes.TextToImage, modes.ImageToImage)
			}
			videoModel := selected.Spec.Model.VideoGeneration
			videoHandler, videoRetryPreflight := c.videoHandler(turn, sink, videoModel, runtimeRequest.Input, videoRetry)
			turn.ctx = contract.WithVideoGenerationHandler(turn.ctx, videoHandler)
			turn.ctx = contract.WithVideoRetryPreflight(turn.ctx, videoRetryPreflight)
			if c.engine.videoCapabilities != nil {
				turn.ctx, runtimeRequest.VideoToolGuidance = c.prepareVideoTool(turn.ctx, sink, videoModel, videoRetry)
			}
		}
	}
	if err := c.engine.interactions.BeginTurn(c.agentID, request); err != nil {
		result := TurnResult{Status: TurnFailed, Error: err}
		turn.cancel()
		c.engine.complete(identity, turn, result)
		return result
	}
	runtimeAdapter, releaseRuntime, resolveErr := c.engine.runtimes.conversationRuntime(turn.ctx, c.agentID)
	if resolveErr != nil {
		diagnostics.From(turn.ctx).Failure(string(resolveErr.Code), "runtime.prepare", resolveErr.Message)
		result := TurnResult{Status: TurnFailed, Error: resolveErr}
		turn.cancel()
		c.engine.complete(identity, turn, result)
		return result
	}
	if releaseRuntime == nil {
		releaseRuntime = func() {}
	}
	c.engine.setRuntime(identity, turn, runtimeAdapter)

	orderedSink := EventSinkFunc(func(eventCtx context.Context, event TurnEvent) error {
		return c.engine.recordAndEmit(diagnostics.WithRecord(eventCtx, diagnostics.From(turn.ctx)), turn, sink, event)
	})

	if runtimeRequest.Interaction == InteractionTextOnly {
		const guidance = "Question forms (request_user_input) are disabled for this turn. If you need clarification, ask in your reply and wait for the user's next message."
		runtimeRequest.Input = append([]InputPart{{Kind: InputPartText, Text: guidance}}, runtimeRequest.Input...)
	}
	diagnostics.From(turn.ctx).Capture("runtime.input", runtimeRequest)
	captureTurnInputFiles(turn.ctx, runtimeRequest)
	memoryTicket := c.prepareMemory(&runtimeRequest)
	result := runTurn(turn.ctx, runtimeAdapter, runtimeRequest, orderedSink)
	for _, file := range result.RuntimeFiles {
		captureTurnOutputFile(turn.ctx, file)
	}

	if result.Error != nil {
		diagnostics.From(turn.ctx).Failure(string(result.Error.Code), "runtime", result.Error.Message)
	}
	finishResult := diagnostics.Measure(turn.ctx, "result.process", "csgclaw")
	defer finishResult()
	if result.Status != TurnSucceeded {
		cleanupOutputFiles(result.RuntimeFiles)
		result.Files = nil
		result.RuntimeFiles = nil
	} else if len(result.RuntimeFiles) > 0 {
		files, fileErr := c.engine.files.RegisterTurnFiles(c.agentID, request.ConversationKey, request.ID, result.RuntimeFiles)
		if fileErr != nil {
			diagnostics.From(turn.ctx).Failure(string(fileErr.Code), "result.process", fileErr.Message)
			result.Status = TurnFailed
			result.Output = ""
			result.Files = nil
			result.Error = fileErr
		} else {
			result.Files = files
		}
		result.RuntimeFiles = nil
	}
	if result.Status == TurnSucceeded {
		c.engine.interactions.CompleteTurn(c.agentID, request.ConversationKey, request.ID)
	} else {
		c.engine.interactions.Interrupt(c.agentID, request.ConversationKey, request.ID, false)
	}
	if result.Status == TurnSucceeded && request.Interaction.For(InteractionUserInput) == InteractionResolve && turn.structuredUserInput != nil {
		interaction, err := c.engine.interactions.CreateDetached(c.agentID, request.ConversationKey, request.ID, *turn.structuredUserInput, request.Interaction, func(interaction InteractionRequest) {
			c.engine.emitDetached(identity, turn, sink, interaction)
		})
		if err != nil {
			result = failedResult(ErrorRuntimeFailed, err.Error())
			result.Dispatched = true
		} else {
			result.Interactions = []InteractionRequest{interaction}
		}
	}
	c.learnMemory(request, memoryTicket, result)
	turn.cancel()
	releaseRuntime()
	c.engine.complete(identity, turn, result)
	return result
}

func (e *Engine) preflightTurn(identity conversationIdentity, request TurnRequest) (*completedTurn, *activeTurn, *TurnResult) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.ensureState()
	turnKey := turnIdentity{conversationIdentity: identity, id: request.ID}
	if completed, ok := e.completed[turnKey]; ok {
		if !sameTurnRequest(completed.request, request) {
			result := failedResult(ErrorInvalidRequest, "turn ID was already used with a different request")
			return nil, nil, &result
		}
		copy := cloneCompletedTurn(completed)
		return &copy, nil, nil
	}
	if current := e.active[identity]; current != nil && current.request.ID == request.ID {
		if !sameTurnRequest(current.request, request) {
			result := failedResult(ErrorInvalidRequest, "turn ID is active with a different request")
			return nil, nil, &result
		}
		return nil, current, nil
	}
	return nil, nil, nil
}

func (e *Engine) resolveInputFiles(agentID string, request TurnRequest) (TurnRequest, func(), *TurnError) {
	resolved := cloneTurnRequest(request)
	var releases []func()
	release := func() {
		for _, releaseFile := range releases {
			releaseFile()
		}
	}
	for index := range resolved.Input {
		part := &resolved.Input[index]
		if part.Kind != InputPartFile {
			continue
		}
		file, releaseFile, err := e.files.Resolve(agentID, part.File.ID)
		if err != nil {
			release()
			return TurnRequest{}, func() {}, err
		}
		releases = append(releases, releaseFile)
		part.File.Resolved = file
	}
	return resolved, release, nil
}

func cleanupOutputFiles(files []*OutputFile) {
	for _, file := range files {
		file.Cleanup()
	}
}

func (c *conversations) Cancel(ctx context.Context, key ConversationKey, turnID TurnID) error {
	if ctx == nil {
		ctx = context.Background()
	}
	key = ConversationKey(strings.TrimSpace(string(key)))
	turnID = TurnID(strings.TrimSpace(string(turnID)))
	if c == nil || c.engine == nil || c.agentID == "" || key == "" || turnID == "" {
		return &TurnError{Code: ErrorInvalidRequest, Message: "agent ID, conversation key, and turn ID are required"}
	}
	identity := conversationIdentity{agentID: c.agentID, key: key}
	c.engine.interactions.Interrupt(c.agentID, key, turnID, true)
	c.engine.mu.Lock()
	turn := c.engine.active[identity]
	if turn == nil || turn.request.ID != turnID {
		c.engine.mu.Unlock()
		return nil
	}
	turn.cancel()
	done := turn.done
	c.engine.mu.Unlock()
	if err := waitForCompletion(ctx, done); err != nil {
		return err
	}
	if turn.result.StopUnconfirmed {
		return &TurnError{Code: contract.ErrorRuntimeInterrupted, Message: "runtime did not confirm the turn stopped"}
	}
	return nil
}

func (c *conversations) Reset(ctx context.Context, key ConversationKey) error {
	if ctx == nil {
		ctx = context.Background()
	}
	key = ConversationKey(strings.TrimSpace(string(key)))
	if c == nil || c.engine == nil || c.engine.runtimes == nil || c.agentID == "" || key == "" {
		return &TurnError{Code: ErrorInvalidRequest, Message: "agent ID and conversation key are required"}
	}
	identity := conversationIdentity{agentID: c.agentID, key: key}
	control, active, ok := c.engine.beginControl(identity, true)
	if !ok {
		return &TurnError{Code: ErrorConversationBusy, Message: "conversation already has a control operation"}
	}
	defer c.engine.endControl(identity, control)
	if active != nil {
		if err := waitForCompletion(ctx, active.done); err != nil {
			return err
		}
	}
	runtimeAdapter, releaseRuntime, resolveErr := c.engine.runtimes.conversationRuntime(ctx, c.agentID)
	if resolveErr != nil {
		return resolveErr
	}
	if releaseRuntime != nil {
		defer releaseRuntime()
	}
	c.engine.interactions.Interrupt(c.agentID, key, "", false)
	if err := runtimeAdapter.Reset(ctx, key); err != nil {
		return err
	}
	return nil
}

func (c *conversations) PendingInteractions(ctx context.Context, key ConversationKey) ([]InteractionRequest, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
	if c == nil || c.engine == nil || c.agentID == "" || key == "" {
		return nil, &TurnError{Code: ErrorInvalidRequest, Message: "agent and conversation are required"}
	}
	return c.engine.interactions.Pending(c.agentID, key), nil
}

func (c *conversations) GetInteraction(ctx context.Context, key ConversationKey, id string) (InteractionRequest, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return InteractionRequest{}, err
		}
	}
	if c == nil || c.engine == nil || c.agentID == "" || key == "" || strings.TrimSpace(id) == "" {
		return InteractionRequest{}, &TurnError{Code: ErrorInvalidRequest, Message: "agent, conversation and interaction are required"}
	}
	return c.engine.interactions.Get(c.agentID, key, id)
}

func (c *conversations) Resolve(ctx context.Context, resolution InteractionResolution) error {
	resolution.ConversationKey = ConversationKey(strings.TrimSpace(string(resolution.ConversationKey)))
	resolution.InteractionID = strings.TrimSpace(resolution.InteractionID)
	resolution.ResponderID = strings.TrimSpace(resolution.ResponderID)
	if c == nil || c.engine == nil || c.agentID == "" || resolution.ConversationKey == "" || resolution.InteractionID == "" {
		return &TurnError{Code: ErrorInvalidRequest, Message: "agent, conversation and interaction are required"}
	}
	return c.engine.interactions.Resolve(ctx, c.agentID, resolution)
}

func (e *Engine) admit(ctx context.Context, identity conversationIdentity, request TurnRequest) (*activeTurn, *completedTurn, *activeTurn, *TurnResult) {
	for {
		e.mu.Lock()
		e.ensureState()
		turnKey := turnIdentity{conversationIdentity: identity, id: request.ID}
		if completed, ok := e.completed[turnKey]; ok {
			if !sameTurnRequest(completed.request, request) {
				e.mu.Unlock()
				result := failedResult(ErrorInvalidRequest, "turn ID was already used with a different request")
				return nil, nil, nil, &result
			}
			copy := cloneCompletedTurn(completed)
			e.mu.Unlock()
			return nil, &copy, nil, nil
		}
		if current := e.active[identity]; current != nil && current.request.ID == request.ID {
			if !sameTurnRequest(current.request, request) {
				e.mu.Unlock()
				result := failedResult(ErrorInvalidRequest, "turn ID is active with a different request")
				return nil, nil, nil, &result
			}
			e.mu.Unlock()
			return nil, nil, current, nil
		}
		control := e.controls[identity]
		current := e.active[identity]
		if control == nil && current == nil {
			turn := newActiveTurn(ctx, request)
			e.active[identity] = turn
			e.mu.Unlock()
			return turn, nil, nil, nil
		}
		switch request.Admission {
		case AdmissionRejectIfBusy:
			e.mu.Unlock()
			result := failedResult(ErrorConversationBusy, "conversation already has an active turn or control operation")
			return nil, nil, nil, &result
		case AdmissionWait:
			done := controlDone(control, current)
			e.mu.Unlock()
			if err := waitForCompletion(ctx, done); err != nil {
				result := resultFromContext(ctx, err)
				return nil, nil, nil, &result
			}
		case AdmissionSupersede:
			if control != nil {
				done := control.done
				e.mu.Unlock()
				if err := waitForCompletion(ctx, done); err != nil {
					result := resultFromContext(ctx, err)
					return nil, nil, nil, &result
				}
				continue
			}
			owned := &conversationControl{done: make(chan struct{})}
			e.controls[identity] = owned
			current.cancel()
			done := current.done
			e.mu.Unlock()
			if err := waitForCompletion(ctx, done); err != nil {
				e.endControl(identity, owned)
				result := resultFromContext(ctx, err)
				return nil, nil, nil, &result
			}
			turn := newActiveTurn(ctx, request)
			if !e.promoteControl(identity, owned, turn) {
				turn.cancel()
				result := failedResult(ErrorConversationBusy, "conversation admission changed while superseding")
				return nil, nil, nil, &result
			}
			return turn, nil, nil, nil
		}
	}
}

func newActiveTurn(ctx context.Context, request TurnRequest) *activeTurn {
	runCtx, cancel := context.WithCancel(ctx)
	return &activeTurn{
		request: cloneTurnRequest(request),
		ctx:     runCtx,
		cancel:  cancel,
		done:    make(chan struct{}),
	}
}

func (e *Engine) ensureState() {
	if e.active == nil {
		e.active = make(map[conversationIdentity]*activeTurn)
	}
	if e.controls == nil {
		e.controls = make(map[conversationIdentity]*conversationControl)
	}
	if e.completed == nil {
		e.completed = make(map[turnIdentity]completedTurn)
	}
	if e.files == nil {
		e.files = NewFileStore()
	}
}

func (e *Engine) setRuntime(identity conversationIdentity, turn *activeTurn, runtimeAdapter conversationRuntimeAdapter) {
	e.mu.Lock()
	if e.active[identity] == turn {
		turn.runtime = runtimeAdapter
	}
	e.mu.Unlock()
}

func (e *Engine) beginControl(identity conversationIdentity, cancelActive bool) (*conversationControl, *activeTurn, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.ensureState()
	if e.controls[identity] != nil {
		return nil, nil, false
	}
	control := &conversationControl{done: make(chan struct{})}
	e.controls[identity] = control
	active := e.active[identity]
	if cancelActive && active != nil {
		active.cancel()
	}
	return control, active, true
}

func (e *Engine) promoteControl(identity conversationIdentity, control *conversationControl, turn *activeTurn) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.controls[identity] != control || e.active[identity] != nil {
		return false
	}
	e.active[identity] = turn
	delete(e.controls, identity)
	close(control.done)
	return true
}

func (e *Engine) endControl(identity conversationIdentity, control *conversationControl) {
	e.mu.Lock()
	if e.controls[identity] == control {
		delete(e.controls, identity)
		close(control.done)
	}
	e.mu.Unlock()
}

func (e *Engine) recordAndEmit(ctx context.Context, turn *activeTurn, sink EventSink, event TurnEvent) error {
	turn.emitMu.Lock()
	defer turn.emitMu.Unlock()
	e.mu.Lock()
	turn.sequence++
	event.TurnID = turn.request.ID
	event.Sequence = turn.sequence
	if event.Output != nil && event.Output.Kind == OutputItemRequestUserInput {
		if args, ok := event.Output.Payload.(activity.RequestUserInputArgs); ok {
			turn.structuredUserInput = &args
		}
	}
	if event.Activity != nil {
		e.interactions.Observe(turn.agentID, turn.request.ConversationKey, event)
	}
	if event.Interaction != nil {
		interaction := *event.Interaction
		interaction.ID = strings.TrimSpace(interaction.ID)
		if interaction.ID != "" {
			runtimeAdapter := turn.runtime
			e.interactions.Register(turn.agentID, turn.request.ConversationKey, turn.request.ID, interaction, runtimeAdapter.Resolve, nil)
			event.Interaction = &interaction
		}
	}
	turn.events = append(turn.events, cloneTurnEvent(event))
	e.mu.Unlock()
	diagnostics.From(ctx).Capture("execution.event", event)
	return emitTurnEvent(ctx, sink, cloneTurnEvent(event))
}

func (e *Engine) complete(identity conversationIdentity, turn *activeTurn, result TurnResult) {
	diagnostics.From(turn.ctx).Capture("execution.result", result)
	slog.InfoContext(turn.ctx, "agent turn completed", "agent_id", turn.agentID, "status", result.Status)

	e.mu.Lock()
	defer e.mu.Unlock()
	turn.result = cloneTurnResult(result)
	if e.active[identity] == turn {
		delete(e.active, identity)
	}
	if result.Dispatched {
		e.ensureState()
		key := turnIdentity{conversationIdentity: identity, id: turn.request.ID}
		e.completed[key] = completedTurn{request: cloneTurnRequest(turn.request), events: cloneTurnEvents(turn.events), result: cloneTurnResult(result)}
		e.completedOrder = append(e.completedOrder, key)
		if len(e.completedOrder) > maxCompletedTurns {
			oldest := e.completedOrder[0]
			e.completedOrder = e.completedOrder[1:]
			delete(e.completed, oldest)
			e.files.DeleteTurn(oldest.agentID, oldest.key, oldest.id)
		}
	}
	close(turn.done)
}

func awaitActiveTurn(ctx context.Context, sink EventSink, turn *activeTurn) TurnResult {
	if err := waitForCompletion(ctx, turn.done); err != nil {
		return resultFromContext(ctx, err)
	}
	events := cloneTurnEvents(turn.events)
	result := cloneTurnResult(turn.result)
	return replayEvents(ctx, sink, events, result)
}

func replayCompleted(ctx context.Context, sink EventSink, completed completedTurn) TurnResult {
	return replayEvents(ctx, sink, completed.events, completed.result)
}

func replayEvents(ctx context.Context, sink EventSink, events []TurnEvent, result TurnResult) TurnResult {
	for _, event := range events {
		if err := emitTurnEvent(ctx, sink, cloneTurnEvent(event)); err != nil {
			failed := failedResult(ErrorRuntimeFailed, err.Error())
			failed.Dispatched = result.Dispatched
			return failed
		}
	}
	return cloneTurnResult(result)
}

func waitForCompletion(ctx context.Context, done <-chan struct{}) error {
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func controlDone(control *conversationControl, turn *activeTurn) <-chan struct{} {
	if control != nil {
		return control.done
	}
	return turn.done
}

func sameTurnRequest(left, right TurnRequest) bool {
	// Compare dispatch identity, never the callback closures or mutable counters.
	if left.Worker != nil && right.Worker != nil {
		if left.Worker.TaskID != right.Worker.TaskID || left.Worker.Attempt != right.Worker.Attempt {
			return false
		}
		left.Worker, right.Worker = nil, nil
	}
	left.Admission = ""
	right.Admission = ""
	return reflect.DeepEqual(left, right)
}

func cloneCompletedTurn(input completedTurn) completedTurn {
	input.request = cloneTurnRequest(input.request)
	input.events = cloneTurnEvents(input.events)
	input.result = cloneTurnResult(input.result)
	return input
}

func cloneTurnRequest(input TurnRequest) TurnRequest {
	if input.Model != nil {
		model := *input.Model
		input.Model = &model
	}
	if input.RoomConfiguration != nil {
		configuration := *input.RoomConfiguration
		input.RoomConfiguration = &configuration
	}
	if input.ImageGeneration != nil {
		task := contract.CloneImageGenerationTask(*input.ImageGeneration)
		input.ImageGeneration = &task
	}
	if input.VideoGeneration != nil {
		task := contract.CloneVideoGenerationTask(*input.VideoGeneration)
		input.VideoGeneration = &task
	}
	input.Input = contract.CloneInput(input.Input)
	return input
}

func cloneTurnEvents(input []TurnEvent) []TurnEvent {
	output := make([]TurnEvent, len(input))
	for index, event := range input {
		output[index] = cloneTurnEvent(event)
	}
	return output
}

func cloneTurnEvent(input TurnEvent) TurnEvent {
	input.RecoveredText = slices.Clone(input.RecoveredText)
	if input.Tool != nil {
		copy := *input.Tool
		input.Tool = &copy
	}
	if input.Activity != nil {
		copy := *input.Activity
		input.Activity = &copy
	}
	if input.Interaction != nil {
		copy := *input.Interaction
		input.Interaction = &copy
	}
	if input.Output != nil {
		copy := *input.Output
		if task, ok := copy.Payload.(contract.ImageGenerationTask); ok {
			copy.Payload = contract.CloneImageGenerationTask(task)
		}
		if task, ok := copy.Payload.(contract.VideoGenerationTask); ok {
			copy.Payload = contract.CloneVideoGenerationTask(task)
		}
		input.Output = &copy
	}
	return input
}

func cloneTurnResult(input TurnResult) TurnResult {
	input.Files = cloneOutputFiles(input.Files)
	input.WorkspacePaths = slices.Clone(input.WorkspacePaths)
	if input.RuntimeText != nil {
		input.RuntimeText = cloneTurnEvents(input.RuntimeText)
	}
	if input.Interactions != nil {
		interactions := make([]InteractionRequest, len(input.Interactions))
		for i, item := range input.Interactions {
			interactions[i] = cloneInteraction(item)
		}
		input.Interactions = interactions
	}
	input.RuntimeFiles = nil
	if input.Error != nil {
		errorCopy := *input.Error
		input.Error = &errorCopy
	}
	return input
}

func cloneOutputFiles(input []OutputFile) []OutputFile {
	if input == nil {
		return nil
	}
	output := make([]OutputFile, len(input))
	for index, file := range input {
		output[index] = file.Metadata()
	}
	return output
}

func normalizedAdmission(policy AdmissionPolicy) AdmissionPolicy {
	if strings.TrimSpace(string(policy)) == "" {
		return AdmissionRejectIfBusy
	}
	return AdmissionPolicy(strings.TrimSpace(strings.ToLower(string(policy))))
}

func normalizedContinuation(policy ContinuationPolicy) ContinuationPolicy {
	if strings.TrimSpace(string(policy)) == "" {
		return ContinuationCreateOrResume
	}
	return ContinuationPolicy(strings.TrimSpace(strings.ToLower(string(policy))))
}

func normalizedInteraction(policy InteractionPolicy) InteractionPolicy {
	if strings.TrimSpace(string(policy)) == "" {
		return InteractionResolve
	}
	return InteractionPolicy(strings.TrimSpace(strings.ToLower(string(policy))))
}

func failedResult(code ErrorCode, message string) TurnResult {
	return TurnResult{Status: TurnFailed, Error: &TurnError{Code: code, Message: message}}
}

func (e *Engine) emitDetached(identity conversationIdentity, turn *activeTurn, sink EventSink, interaction InteractionRequest) {
	event := TurnEvent{Kind: TurnEventActivityUpdate, Activity: &ActivityUpdate{ID: interaction.ID, Kind: string(activity.RuntimeEventUserInputResolved), Payload: interaction.Payload}}
	if snapshot, ok := interaction.Payload.(activity.UserInputSnapshot); ok {
		event.Activity.Status = string(snapshot.Status)
	}
	e.mu.Lock()
	turn.sequence++
	event.TurnID = turn.request.ID
	event.Sequence = turn.sequence
	key := turnIdentity{conversationIdentity: identity, id: turn.request.ID}
	if completed, ok := e.completed[key]; ok {
		completed.events = append(completed.events, cloneTurnEvent(event))
		e.completed[key] = completed
	}
	e.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	_ = emitTurnEvent(ctx, sink, event)
}

// interruptAgent cancels every active conversation, including image/video generation.
func (e *Engine) interruptAgent(agentID string) {
	e.mu.Lock()
	for identity, control := range e.controls {
		if agentidentity.CanonicalAgentID(identity.agentID) == agentID && control.cancel != nil {
			control.cancel()
		}
	}
	for identity, turn := range e.active {
		if agentidentity.CanonicalAgentID(identity.agentID) == agentID {
			turn.cancel()
		}
	}
	e.mu.Unlock()
	e.interactions.Interrupt(agentID, "", "", true)
}
