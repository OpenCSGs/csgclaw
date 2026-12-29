package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"csgclaw/internal/apitypes"
	"csgclaw/internal/im"
	"csgclaw/internal/roomtask"
	"csgclaw/internal/worklease"
)

// Only a standalone, affirmative request can authorize cancellation. Never
// extract issue numbers from arbitrary prose, issue bodies or Agent replies.
var (
	scionCancelVerb      = regexp.MustCompile(`^(?:请|麻烦)?(?:帮我|帮忙|给我)?(?:把|将)?(?:直接)?(?:关闭|关掉|关了|取消|放弃|停止|close|cancel|abandon)(.+)$`)
	scionCancelSuffix    = regexp.MustCompile(`^(?:请|麻烦)?(?:帮我|帮忙|给我)?(?:把|将)?(.+?)(全都|全部|都)?(?:关闭|关掉|关了|取消|放弃|停止|不做了)$`)
	scionCancelAll       = regexp.MustCompile(`^(?:(?:这个|当前|本|该)?(仓库|房间|协作空间|话题)(?:里|内)?的?)?(?:(?:全部|所有|全都|都|all)的?(?:未关闭|未完成|打开的|开放的|open)?的?(?:议题|任务|issues?)?都?|(?:议题|任务|issues?)(?:全部|全都|都))(?:in(?:this|the)(repository|repo|room|topic))?$`)
	scionCancelIDs       = regexp.MustCompile(`^(?:(?:议题|任务|issues?)#?|#)[1-9][0-9]*(?:(?:[,，、和及]|and)#?[1-9][0-9]*)*$`)
	scionSeparatedDigits = regexp.MustCompile(`[0-9]\s+[0-9]`)
	scionCancelID        = regexp.MustCompile(`[0-9]+`)
)

type scionCancelScope struct {
	numbers    []int
	repository bool
	topic      string
}

func scionCancellationScope(m apitypes.Message) (scionCancelScope, error) {
	var scope scionCancelScope
	text := strings.ToLower(strings.TrimSpace(m.Content))
	text = strings.TrimRight(text, "。.!！")
	text = strings.TrimSuffix(text, "吧")
	if scionSeparatedDigits.MatchString(text) {
		return scope, errors.New("separate issue numbers explicitly, e.g. 取消 #18、#19")
	}
	text = strings.TrimPrefix(text, "please ")
	text = strings.Join(strings.Fields(text), "")
	verb := scionCancelVerb.FindStringSubmatch(text)
	if verb == nil {
		verb = scionCancelSuffix.FindStringSubmatch(text)
	}
	if verb != nil {
		target := verb[1]
		if scionCancelIDs.MatchString(target) {
			for _, value := range scionCancelID.FindAllString(target, -1) {
				n, err := strconv.Atoi(value)
				if err != nil {
					return scope, errors.New("invalid Scion issue number")
				}
				scope.numbers = append(scope.numbers, n)
			}
			slices.Sort(scope.numbers)
			scope.numbers = slices.Compact(scope.numbers)
			return scope, nil
		}
		if len(verb) == 3 {
			target += verb[2]
		}
		if match := scionCancelAll.FindStringSubmatch(target); match != nil {
			scope.repository = match[1] == "仓库" || match[2] == "repository" || match[2] == "repo"
			if !scope.repository && match[1] != "房间" && match[1] != "协作空间" && match[2] != "room" && m.RelatesTo != nil && m.RelatesTo.RelType == im.RelationTypeThread {
				scope.topic = m.RelatesTo.EventID
			}
			if (match[1] == "话题" || match[2] == "topic") && scope.topic == "" {
				return scope, errors.New("ask the requester for the issue numbers in that topic")
			}
			return scope, nil
		}
	}
	return scope, errors.New("a direct human cancellation request is required. Ask for the scope, e.g. 取消 #18、#19, 关闭本房间所有议题 or 关闭当前仓库全部议题")
}

type scionCancellationResult struct {
	Cancelled       []int          `json:"cancelled"`
	AlreadyClosed   []int          `json:"already_closed,omitempty"`
	Failed          map[int]string `json:"failed,omitempty"`
	OpenChildren    map[int][]int  `json:"open_children,omitempty"`
	StopUnconfirmed []int          `json:"stop_unconfirmed,omitempty"`
}

// Process a standalone human command before starting the coordinator's model.
// Mixed inbox batches keep the normal turn so unrelated work is not consumed.
func (h *Handler) handleScionCancellationMessage(request roomtask.TurnContextRequest, room apitypes.Room, notice apitypes.UnreadNotification) (bool, error) {
	source, ok := h.im.ScionCoordinatorRequest(room.ID, room.CoordinatorID, request.SourceID)
	if !ok || source.RoomSequence != notice.Through {
		return false, nil
	}
	scope, err := scionCancellationScope(source)
	if err != nil || len(scope.numbers) == 0 {
		return false, nil
	}
	page, err := h.im.PrepareUnread(room.ID, request.ParticipantID, notice.ThreadRootID, 1, false)
	if err != nil || len(page.Messages) != 1 || page.Messages[0].ID != source.ID || page.Through != notice.Through {
		return false, err
	}
	ctx := request.Context
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	// The same tool path rechecks the current human message, coordinator,
	// repository and scope under the room lock before any remote mutation.
	out, err := h.scionConversation(ctx, room.ID, room.CoordinatorID, scionWorkInput{
		Operation: "close", CloseReason: "not_planned", SourceID: source.ID, All: true,
	}, false)
	zh := strings.HasPrefix(room.Locale, "zh") || strings.ContainsAny(source.Content, "取消关闭停止放弃做")
	body := "Could not confirm cancellation. Check the issue states before retrying."
	if zh {
		body = "无法确认取消结果，请先核对议题状态再重试。"
	}
	if err == nil {
		body = out.(scionCancellationResult).summary(zh, scope.numbers)
	}
	_, err = h.im.DeliverMessage(im.DeliverMessageRequest{
		RoomID: room.ID, SenderID: room.CoordinatorID, MentionID: source.SenderID,
		MessageID: scionKey(room.ID, "cancellation/"+source.ID, 0), Content: body,
	})
	if err != nil {
		return true, err
	}
	return true, h.im.AcknowledgeUnread(apitypes.UnreadAck{
		RoomID: room.ID, ParticipantID: request.ParticipantID, ThreadRootID: notice.ThreadRootID, Token: page.Token,
	})
}

func scionIssueNumbers(numbers []int) string {
	ids := make([]string, len(numbers))
	for i, number := range numbers {
		ids[i] = "#" + strconv.Itoa(number)
	}
	return strings.Join(ids, ", ")
}

func (r scionCancellationResult) summary(zh bool, requested []int) string {
	var lines []string
	add := func(numbers []int, english, chinese string) {
		if len(numbers) != 0 {
			if zh {
				english = chinese
			}
			lines = append(lines, english+scionIssueNumbers(numbers))
		}
	}
	add(r.Cancelled, "Cancelled ", "已取消 ")
	add(r.AlreadyClosed, "Already closed ", "此前已关闭 ")
	add(r.StopUnconfirmed, "Stop unconfirmed for ", "尚未确认停止 ")
	var failed []int
	for n := range r.Failed {
		failed = append(failed, n)
	}
	slices.Sort(failed)
	for _, n := range failed {
		children := r.OpenChildren[n]
		if len(children) == 0 {
			add([]int{n}, "Cancellation failed for ", "取消失败 ")
			continue
		}
		ids := scionIssueNumbers(children)
		if zh {
			lines = append(lines, fmt.Sprintf("#%d 未取消，子议题 %s 仍未关闭。", n, ids))
		} else {
			lines = append(lines, fmt.Sprintf("#%d remains open because %s are still open.", n, ids))
		}
		if len(requested) == 1 {
			group := scionIssueNumbers(append([]int{n}, children...))
			if zh {
				lines = append(lines, "如需取消整组，请回复「取消 "+group+"」。")
			} else {
				lines = append(lines, "To cancel the group, reply “Cancel "+group+"”.")
			}
		}
	}
	return strings.Join(lines, "\n")
}

func scionCancellationGraph(ctx context.Context, c scionClient, repository string) ([]scionIssue, error) {
	var graph struct {
		Nodes     []scionIssue `json:"nodes"`
		Truncated bool         `json:"truncated"`
	}
	if err := c.Call(ctx, "issue_graph", map[string]any{"all": true}, &graph); err != nil {
		return nil, err
	}
	if graph.Truncated {
		return nil, errors.New("the repository listing is incomplete. Request specific issue numbers")
	}
	return slices.DeleteFunc(graph.Nodes, func(node scionIssue) bool {
		return node.Number <= 0 || node.Repository != "" && scionIdentityRepoKey(node.Repository) != scionIdentityRepoKey(repository)
	}), nil
}

// Cancellation does not count as completed work in the epic's Done counter.
func checkScionEpicCancellation(ctx context.Context, c scionClient, repo string, epic scionIssue) ([]int, error) {
	nodes, err := scionCancellationGraph(ctx, c, repo)
	if err != nil {
		return nil, err
	}
	count := 0
	var open []int
	for _, child := range nodes {
		if child.Parent != epic.Number || child.ParentRepo != "" && scionIdentityRepoKey(child.ParentRepo) != scionIdentityRepoKey(repo) {
			continue
		}
		if child.State != "closed" {
			open = append(open, child.Number)
		}
		count++
	}
	if epic.ChildSummary != nil && count < epic.ChildSummary.Total {
		return nil, errors.New("could not verify all children of this epic")
	}
	slices.Sort(open)
	if len(open) > 0 {
		return open, fmt.Errorf("open children: %s", scionIssueNumbers(open))
	}
	return nil, nil
}

func (h *Handler) scionRoomCancellationTargets(room apitypes.Room, topic string) []int {
	var numbers []int
	for n := range room.ScionIssueLinks {
		if root := h.im.ScionIssueTopic(room.ID, n); root != "" && (topic == "" || topic == root) {
			numbers = append(numbers, n)
		}
	}
	for _, item := range room.ScionWork {
		if topic == "" || item.ThreadRootID == topic {
			numbers = append(numbers, item.Number)
		}
	}
	// Older rooms stored epic creation as a passive event only. Do not use
	// arbitrary issue mentions or comments as proof of room ownership.
	if topic == "" {
		for _, m := range room.Messages {
			if m.Event == nil || m.Event.Key != "scion_issue_changed" || m.Metadata["scion_action"] != "created" {
				continue
			}
			n, err := strconv.Atoi(strings.TrimPrefix(m.Event.Title, "#"))
			if err == nil && n > 0 && m.ID == scionKey(room.ID, "event/created/", n) {
				numbers = append(numbers, n)
			}
		}
	}
	return numbers
}

// The model can narrow a set to one number, but cannot turn a room request
// into a repository-wide edit.
func (h *Handler) scionCancellationTargets(ctx context.Context, c scionClient, room apitypes.Room, scope scionCancelScope, in scionWorkInput) ([]int, error) {
	numbers := scope.numbers
	if scope.repository {
		if room.Flow != nil {
			return nil, errors.New("a configured flow can cancel only its own issues. Specify the issue numbers or the current room")
		}
		nodes, err := scionCancellationGraph(ctx, c, room.ScionRepository)
		if err != nil {
			return nil, err
		}
		for _, node := range nodes {
			numbers = append(numbers, node.Number)
		}
	} else if len(numbers) == 0 {
		numbers = h.scionRoomCancellationTargets(room, scope.topic)
		if len(numbers) == 0 {
			return nil, errors.New("no issues linked to this discussion. Ask for specific numbers or an explicit request such as 关闭当前仓库全部议题. Do not assume repository scope")
		}
	}
	if room.Flow != nil {
		for _, n := range numbers {
			if !slices.ContainsFunc(room.ScionWork, func(w apitypes.ScionWorkItem) bool { return w.Number == n }) {
				return nil, fmt.Errorf("issue #%d is outside this collaboration flow", n)
			}
		}
	}
	if !in.All {
		if !slices.Contains(numbers, in.Number) {
			return nil, errors.New("this issue is outside the requested cancellation")
		}
		return []int{in.Number}, nil
	}
	slices.Sort(numbers)
	return slices.Compact(numbers), nil
}

// Called with the room write lock. Complete individual writes independently,
// leaving an epic open when one of its children could not be cancelled.
func (h *Handler) cancelScionIssues(ctx context.Context, room apitypes.Room, actor string, in scionWorkInput) (scionCancellationResult, error) {
	result := scionCancellationResult{Cancelled: []int{}, Failed: map[int]string{}}
	if !room.IsScion() || room.CoordinatorID == "" || !h.participantBridgeTargetForRoomMember(actor).matches(room.CoordinatorID) {
		return result, errors.New("only the current Scion room coordinator can cancel issues")
	}
	if in.All && in.Number != 0 || !in.All && in.Number <= 0 {
		return result, errors.New("provide either number for one cancellation or all=true for the requested set")
	}
	source, ok := h.im.ScionCoordinatorRequest(room.ID, room.CoordinatorID, in.SourceID)
	if !ok {
		return result, errors.New("cancellation requires the current human request addressed to the coordinator")
	}
	scope, err := scionCancellationScope(source)
	if err != nil {
		return result, err
	}
	c, err := h.connectScionAsAgent(ctx, room, actor)
	if err != nil {
		return result, err
	}
	defer c.Close()
	numbers, err := h.scionCancellationTargets(ctx, c, room, scope, in)
	if err != nil {
		return result, err
	}
	initialCount := len(numbers)
	for i := 0; i < len(numbers); i++ {
		n := numbers[i]
		if err := ctx.Err(); err != nil {
			for _, pending := range numbers[i:] {
				result.Failed[pending] = "not attempted. Inspect the issue before retrying"
			}
			break
		}
		issue, err := scionGet(ctx, c, n)
		if err != nil {
			result.Failed[n] = err.Error()
			continue
		}
		if issue.State == "closed" {
			if issue.Reason == "not_planned" {
				// A previous attempt may have lost the update and the readback.
				if _, active := h.scionRooms.leases.Load(scionKey(room.ID, "issue", n)); active && !h.stopCancelledScionWork(ctx, room, issue) {
					result.StopUnconfirmed = append(result.StopUnconfirmed, n)
				}
			}
			result.AlreadyClosed = append(result.AlreadyClosed, n)
			continue
		}
		if issue.Kind == "epic" && i < initialCount {
			numbers = append(numbers, n)
			continue
		}
		if issue.State != "open" || issue.Repository != "" && scionIdentityRepoKey(issue.Repository) != scionIdentityRepoKey(room.ScionRepository) || issue.Created > source.CreatedAt.UnixMilli() ||
			slices.ContainsFunc(issue.Timeline, func(e scionIssueEvent) bool { return e.Kind == "reopened" && e.Created > source.CreatedAt.UnixMilli() }) {
			result.Failed[n] = "issue changed after the request. Inspect the current state"
			continue
		}
		if issue.Kind == "epic" {
			children, err := checkScionEpicCancellation(ctx, c, room.ScionRepository, issue)
			if err != nil {
				if len(children) > 0 {
					if result.OpenChildren == nil {
						result.OpenChildren = map[int][]int{}
					}
					result.OpenChildren[n] = children
				}
				result.Failed[n] = err.Error()
				continue
			}
		}
		if latest, ok := h.im.ScionCoordinatorRequest(room.ID, room.CoordinatorID, in.SourceID); !ok || latest.Content != source.Content {
			result.Failed[n] = "request or coordinator changed. Check the latest message"
			continue
		}
		updated, err := cancelScionIssue(ctx, c, n)
		if err != nil {
			result.Failed[n] = err.Error()
			continue
		}
		result.Cancelled = append(result.Cancelled, n)
		if !h.stopCancelledScionWork(ctx, room, issue) {
			result.StopUnconfirmed = append(result.StopUnconfirmed, n)
		}
		h.scionClosedEvent(room, actor, updated)
	}
	return result, nil
}

func cancelScionIssue(ctx context.Context, c scionClient, n int) (scionIssue, error) {
	var updated scionIssue
	err := c.Call(ctx, "issue_update", map[string]any{"number": n, "state": "closed", "close_reason": "not_planned"}, &updated)
	if err != nil || updated.Number != n || updated.State != "closed" || updated.Reason != "not_planned" {
		// Reconcile a lost reply without writing twice.
		current, readErr := scionGet(ctx, c, n)
		if readErr == nil && current.State == "closed" && current.Reason == "not_planned" {
			return current, nil
		}
		if err == nil {
			err = fmt.Errorf("Scion did not confirm cancellation of #%d", n)
		}
		return scionIssue{}, err
	}
	return updated, nil
}

// A closed issue cannot renew its claim. Keep an unconfirmed stop visible on
// retries even if the local turn has disappeared from the activity list.
func (h *Handler) stopCancelledScionWork(ctx context.Context, room apitypes.Room, issue scionIssue) bool {
	if task := room.ScionRemoteTasks[issue.Number]; task.Active() {
		_, err := h.cancelScionRemoteTask(ctx, room, issue.Number)
		return err == nil
	}
	key := scionKey(room.ID, "issue", issue.Number)
	v, _ := h.scionRooms.leases.Load(key)
	held, ok := v.(*conversationLease)
	if !ok {
		return issue.Claim == nil
	}
	held.lease.finished = true
	if usesRepositoryScionIssues(room) {
		if err := h.im.RetireScionExecution(room.ID, issue.Number, held.owner, ""); err != nil {
			slog.Warn("could not retire cancelled Scion messages", "room", room.ID, "issue", issue.Number, "error", err)
		}
	}
	if held.stopUnconfirmed || !h.stopScionTurn(ctx, room, held) {
		held.stopUnconfirmed = true
		return false
	}
	h.scionRooms.leases.Delete(key)
	return true
}

// The claim may have started in an earlier turn. Match a supplemental turn
// only in the same worker's task topic, with no other claim sharing that turn.
func (h *Handler) stopScionTurn(ctx context.Context, room apitypes.Room, held *conversationLease) bool {
	reader, readable := h.participantWork.(roomWorkReader)
	controller, controllable := h.participantWork.(worklease.ParticipantWorkController)
	if !readable || !controllable || held.sourceID == "" {
		return false
	}
	owner := h.participantBridgeTargetForRoomMember(held.owner)
	topic := h.im.ScionIssueTopic(room.ID, held.lease.Number)
	var match *apitypes.ParticipantWorkUpdate
	for _, work := range reader.ActiveWork(room.ID) {
		if work.RoomID != room.ID || !owner.matches(work.ParticipantID) {
			continue
		}
		if work.RequestID != held.sourceID && (topic == "" || work.ThreadRootID != topic) {
			continue
		}
		if match != nil {
			return false
		}
		match = &work
	}
	if match == nil {
		return false
	}
	shared := false
	h.scionRooms.leases.Range(func(key, value any) bool {
		other, ok := value.(*conversationLease)
		if !ok || other == held || other.lease.finished || key != scionKey(room.ID, "issue", other.lease.Number) || !owner.matches(other.owner) {
			return true
		}
		shared = other.sourceID == match.RequestID || other.sourceID == held.sourceID ||
			topic != "" && h.im.ScionIssueTopic(room.ID, other.lease.Number) == topic
		return !shared
	})
	if shared {
		return false
	}
	stopCtx, cancel := context.WithTimeout(ctx, participantTurnStopTimeout)
	defer cancel()
	request := apitypes.ParticipantWorkStopRequest{RoomID: room.ID, LeaseID: match.LeaseID, RequestID: match.RequestID}
	if waiter, ok := controller.(interface {
		StopAndWait(context.Context, string, apitypes.ParticipantWorkStopRequest) error
	}); ok {
		return waiter.StopAndWait(stopCtx, match.ParticipantID, request) == nil
	}
	res, err := controller.RequestStop(stopCtx, match.ParticipantID, request)
	return err == nil && res.Accepted && res.State == apitypes.ParticipantWorkStopStateStopped
}

// Configured flows retain their local work item even after a remote cancellation.
func checkScionWorkNotCancelled(ctx context.Context, c scionClient, number int) error {
	issue, err := scionGet(ctx, c, number)
	if err != nil {
		return err
	}
	if issue.State == "closed" && issue.Reason == "not_planned" {
		return fmt.Errorf("issue #%d was cancelled. Stop work and do not hand it off", number)
	}
	return nil
}
