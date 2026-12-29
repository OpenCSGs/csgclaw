package api

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"csgclaw/internal/apitypes"
	"csgclaw/internal/im"
)

type scionStopResult struct {
	// Stopped includes every issue successfully put on hold. Distinguish
	// prior stops and idle issues from work interrupted by this request.
	Stopped           []int             `json:"stopped"`
	AlreadyStopped    []int             `json:"already_stopped,omitempty"`
	NoActiveExecution []int             `json:"no_active_execution,omitempty"`
	Released          []int             `json:"released,omitempty"`
	StopUnconfirmed   []int             `json:"stop_unconfirmed,omitempty"`
	Failed            map[int]string    `json:"failed,omitempty"`
	NoticeFailed      map[string]string `json:"notice_failed,omitempty"`
}

// The coordinator interprets conversational requests. The tool checks the
// human source and never expands an implicit reference to the whole room.
var scionStopIntent = regexp.MustCompile(`(?i)取消|停止|停下|停一停|先停|暂停|别做|不做了|别继续|不要继续|不用做|\b(?:stop|cancel|pause|halt)\b`)
var scionStopQuestion = regexp.MustCompile(`(?i)(?:不|不要|不用|别|无需)(?:停|取消|暂停)|如果|假如|如何|怎么|为什么|是否|[?？]|\b(?:if|how|why|don't|do not)\b`)

func (h *Handler) scionStopTargets(ctx context.Context, c scionClient, room apitypes.Room, source im.Message, in scionWorkInput) ([]int, error) {
	// The composer can supply a structured issue reference instead of #N.
	source.Content = scionReferenceMarkup.ReplaceAllStringFunc(source.Content, func(raw string) string {
		refs := scionReferencesForTurn(raw)
		if len(refs) == 1 && refs[0]["type"] == "issue" && scionIdentityRepoKey(refs[0]["repository"]) == scionIdentityRepoKey(room.ScionRepository) {
			return "#" + refs[0]["id"]
		}
		return raw
	})
	scope, err := scionCancellationScope(source)
	if err != nil {
		// The model can resolve a reference such as "刚才那个先别做了"
		// to one room issue. Only an explicit scope permits a batch.
		if !scionStopIntent.MatchString(source.Content) || scionStopQuestion.MatchString(source.Content) {
			return nil, err
		}
		scope = scionCancelScope{topic: h.im.ScionReplyTopic(room.ID, source.ID)}
		ids := scionCancelID.FindAllString(source.Content, -1)
		if len(ids) == 1 && ids[0] == fmt.Sprint(in.Number) {
			// A named epic authorizes only its own room-linked children.
			scope.numbers = []int{in.Number}
		} else if in.All || len(ids) != 0 {
			return nil, errors.New("the requested issue does not match the human message")
		} else if !slices.Contains(h.scionRoomCancellationTargets(room, scope.topic), in.Number) {
			return nil, errors.New("the requested work is not linked to this discussion")
		}
	}
	if scope.repository {
		return nil, errors.New("execution cancellation is limited to this room")
	}
	if scope.close {
		return nil, errors.New("the user requested issue closure. Use close with close_reason=not_planned")
	}
	if !in.All || in.Number == 0 {
		return h.scionCancellationTargets(ctx, c, room, scope, in)
	}
	// A parent is a scope, not an instruction to abandon its children.
	if len(scope.numbers) != 1 || scope.numbers[0] != in.Number {
		return nil, errors.New("a group stop requires the epic number from the current request")
	}
	epic, err := scionGet(ctx, c, in.Number)
	if err != nil {
		return nil, err
	}
	if epic.Kind != "epic" {
		return nil, errors.New("use number alone for one execution issue")
	}
	nodes, err := scionCancellationGraph(ctx, c, room.ScionRepository)
	if err != nil {
		return nil, err
	}
	linked := h.scionRoomCancellationTargets(room, "")
	var numbers []int
	for _, node := range nodes {
		if node.Parent == epic.Number && node.State == "open" && slices.Contains(linked, node.Number) &&
			(node.ParentRepo == "" || scionIdentityRepoKey(node.ParentRepo) == scionIdentityRepoKey(room.ScionRepository)) {
			numbers = append(numbers, node.Number)
		}
	}
	slices.Sort(numbers)
	return slices.Compact(numbers), nil
}

// Called under the room write lock. An execution stop never changes the issue's
// state or assignees. The worker's private claim handle stays in the service.
func (h *Handler) cancelScionExecution(ctx context.Context, room apitypes.Room, actor string, in scionWorkInput) (scionStopResult, error) {
	result := scionStopResult{Stopped: []int{}, Failed: map[int]string{}}
	if room.CoordinatorID == "" || !h.participantBridgeTargetForRoomMember(actor).matches(room.CoordinatorID) {
		return result, errors.New("only the current coordinator can stop the room's executions")
	}
	source, ok := h.im.ScionCoordinatorRequest(room.ID, room.CoordinatorID, in.SourceID)
	if !ok {
		return result, errors.New("Use the latest human request in this discussion. Read and acknowledge new messages, then pass its ID as source_message_id. Do not repeat a superseded request")
	}
	c, err := h.connectScionAsAgent(ctx, room, actor)
	if err != nil {
		return result, err
	}
	defer c.Close()
	numbers, err := h.scionStopTargets(ctx, c, room, source, in)
	if err != nil {
		return result, err
	}
	if len(numbers) == 0 {
		return result, errors.New("no execution issues are linked to this group in this room")
	}
	topics := map[string][]int{}
	for _, n := range numbers {
		issue, err := scionGet(ctx, c, n)
		if err != nil {
			result.Failed[n] = err.Error()
			continue
		}
		if in.All && in.Number == 0 && (issue.State == "closed" || issue.Kind == "epic") {
			continue
		}
		if issue.Kind == "epic" {
			result.Failed[n] = "This is an epic. If the user requested a group stop, use the same number with all=true"
			continue
		}
		if issue.State != "open" || issue.Created > source.CreatedAt.UnixMilli() ||
			slices.ContainsFunc(issue.Timeline, func(e scionIssueEvent) bool { return e.Kind == "reopened" && e.Created > source.CreatedAt.UnixMilli() }) ||
			issue.Repository != "" && scionIdentityRepoKey(issue.Repository) != scionIdentityRepoKey(room.ScionRepository) {
			result.Failed[n] = "no open execution issue in the requested scope"
			continue
		}
		if latest, ok := h.im.ScionCoordinatorRequest(room.ID, room.CoordinatorID, in.SourceID); !ok || latest.Content != source.Content {
			result.Failed[n] = "the human request or coordinator changed"
			continue
		}
		if room.ScionRemoteTasks[n].Active() {
			result.Failed[n] = "Remote work is still active. Use room_scion_remote cancel for this issue"
			continue
		}
		previousStop := room.ScionIssueLinks[n].StopSourceID
		key := scionKey(room.ID, "issue", n)
		value, _ := h.scionRooms.leases.Load(key)
		held, _ := value.(*conversationLease)
		// Refresh the stop watermark for the whole topic, even for an issue
		// stopped by an earlier request. Only new stops need another notice.
		if err := h.im.RecordScionStop(room.ID, n, source.ID); err != nil {
			result.Failed[n] = err.Error()
			continue
		}
		if previousStop != "" && held == nil && issue.Claim == nil {
			result.Stopped = append(result.Stopped, n)
			result.AlreadyStopped = append(result.AlreadyStopped, n)
			continue
		}
		if previousStop == source.ID {
			result.Failed[n] = "this stop was already requested. Check the current claim"
			if held == nil || !held.turnStopped {
				result.StopUnconfirmed = append(result.StopUnconfirmed, n)
			}
			continue
		}
		topic := h.im.ScionIssueTopic(room.ID, n)
		topics[topic] = append(topics[topic], n)
		_, err = h.stopAndReleaseScionWork(ctx, c, room, issue, "", numbers)
		unconfirmed := err != nil && (held == nil || !held.turnStopped)
		if err != nil {
			result.Failed[n] = err.Error()
		}
		if unconfirmed {
			result.StopUnconfirmed = append(result.StopUnconfirmed, n)
		} else {
			result.Stopped = append(result.Stopped, n)
			if held == nil {
				result.NoActiveExecution = append(result.NoActiveExecution, n)
			} else if issue.Claim != nil && err == nil {
				result.Released = append(result.Released, n)
			}
		}
		h.recordScionIssueEvent(room, actor, n, "user_stopped", source.ID, issue.Title, "", unconfirmed)
	}
	for topic, issues := range topics {
		h.notifyScionStop(room, actor, source, topic, issues, &result)
	}
	return result, nil
}

func (h *Handler) notifyScionStop(room apitypes.Room, actor string, source im.Message, topic string, issues []int, result *scionStopResult) {
	ids := scionIssueNumbers(issues)
	body := "The user asked to stop work on " + ids + ". Stop this work and wait for new instructions."
	if strings.HasPrefix(room.Locale, "zh") || strings.ContainsAny(source.Content, "停止取消做") {
		body = "用户已要求停止 " + ids + "。请停止相关工作，等待新的安排。"
	}
	for _, member := range room.Members {
		if !h.im.IsScionAgent(member) || h.participantBridgeTargetForRoomMember(actor).matches(member) {
			continue
		}
		if err := h.sendScionTaskNotice(room, actor, member, topic, source.ID, issues[0], body, true, false); err != nil {
			if result.NoticeFailed == nil {
				result.NoticeFailed = map[string]string{}
			}
			result.NoticeFailed[member] = err.Error()
		}
	}
}
