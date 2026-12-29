package im

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"csgclaw/internal/apitypes"
	"csgclaw/internal/taskconfig"
)

func requestedWorkspaceDir(cfg *taskconfig.Config) string {
	if cfg == nil {
		return ""
	}
	path := taskconfig.NormalizeWorkspaceDir(cfg.WorkspaceDir)
	if path == "" {
		return ""
	}
	return filepath.Clean(path)
}

func sameCollaborationCreation(room Room, req CreateRoomRequest) bool {
	if (room.CloudAgent == nil) != (req.CloudAgent == nil) {
		return false
	}
	if room.CloudAgent != nil && *room.CloudAgent != *req.CloudAgent {
		return false
	}

	if !slices.Equal(room.ScionRemoteMembers, req.ScionRemoteMembers) || !apitypes.SameFlowDefinition(room.Flow, req.Flow) {
		return false
	}
	if room.SourceTeamID != req.SourceTeamID || room.ScionRepository != req.ScionRepository || room.ScionBranch != req.ScionBranch {
		return false
	}
	var savedDrive, requestedDrive string
	if room.Configuration != nil {
		savedDrive = room.Configuration.DriveID
	}
	if req.Configuration != nil {
		requestedDrive = req.Configuration.DriveID
	}
	if savedDrive != requestedDrive || savedDrive != "" && requestedWorkspaceDir(room.Configuration) != requestedWorkspaceDir(req.Configuration) {
		return false
	}
	if room.ScionRepository == "" && !room.IsOnDemand() && !room.UsesUnreadNotifications() {
		return true
	}
	requested := requestedWorkspaceDir(req.Configuration)
	if room.CreationWorkspaceDir != nil {
		return *room.CreationWorkspaceDir == requested
	}
	// Older rooms did not record automatic vs explicit selection. Preserve
	// empty retries, but never silently accept a different explicit directory.
	return requested == "" || requested == requestedWorkspaceDir(room.Configuration)
}

// RoomForCreationRequest finds a saved result without consulting a mutable
// source Team. CreateRoom still validates the rest of the retry request.
func (s *Service) RoomForCreationRequest(creatorID, requestID string) (Room, bool) {
	if requestID == "" {
		return Room{}, false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	creatorID = s.resolveRoomUserIDLocked(creatorID)
	for _, room := range s.rooms {
		if room.CreatedBy == creatorID && room.ClientRequestID == requestID {
			return cloneRoom(*room), true
		}
	}
	return Room{}, false
}

// Shared outputs belong to the room, not to any member's private workspace.
// Keep these files when deleting the conversation or removing a member.
// Scion uses the same local room root for staging, including in a direct chat.
func (s *Service) ensureRoomWorkspace(room *Room) error {
	if (room.ScionRepository == "" && !room.IsOnDemand() && !room.UsesUnreadNotifications()) || s.statePath == "" {
		return nil
	}
	if room.Configuration != nil && room.Configuration.WorkspaceDir != "" {
		return nil
	}
	if filepath.Base(room.ID) != room.ID || room.ID == "." || room.ID == ".." {
		return fmt.Errorf("invalid room ID")
	}
	root, err := filepath.Abs(filepath.Join(filepath.Dir(s.statePath), "workspaces", room.ID))
	if err != nil {
		return err
	}
	if err := os.MkdirAll(root, 0700); err != nil {
		return fmt.Errorf("create collaboration workspace: %w", err)
	}
	if room.Configuration == nil {
		room.Configuration = &taskconfig.Config{}
	}
	room.Configuration.WorkspaceDir = root
	return nil
}

// ScionRoomCoordinator also recognizes the entry contact in saved staged rooms.
func ScionRoomCoordinator(room Room) string {
	if room.CoordinatorID != "" {
		return room.CoordinatorID
	}
	if room.Flow != nil && len(room.Flow.Stages) > 0 {
		return room.Flow.Stages[0].Owner
	}
	if room.ManagerID != "" {
		return room.ManagerID
	}
	if containsUserIDInRoom(room, ManagerUserID) {
		return ManagerUserID
	}
	return ""
}

func (s *Service) isScionAgentMemberLocked(members []string, id string) bool {
	return slices.Contains(members, id) && s.isScionAgentLocked(id)
}

func (s *Service) isScionAgentLocked(id string) bool {
	user, ok := s.users[id]
	role := strings.ToLower(strings.TrimSpace(user.Role))
	return ok && role != "" && !humanRole(role) && role != "cloud" && !s.isLegacyNotifierLocked(user) && s.agentStateLocked(id) == "" &&
		!slices.ContainsFunc(user.Participants, func(participant apitypes.Participant) bool {
			return participant.Type == "notification"
		})
}

func (s *Service) IsScionAgent(id string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.isScionAgentLocked(s.resolveRoomUserIDLocked(id))
}

// ScionDirectAgent validates the recipient before a remote grant is issued.
func (s *Service) ScionDirectAgent(creator string, ids []string) (string, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	members, err := s.normalizeMembers(creator, ids)
	if err != nil {
		return "", err
	}
	if len(members) != 2 || !s.isScionAgentLocked(members[1]) {
		return "", fmt.Errorf("a direct Scion conversation requires one Agent")
	}
	return members[1], nil
}

func (s *Service) IsScionAgentMember(roomID, id string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	room, ok := s.rooms[roomID]
	return ok && !room.Archived && s.isScionAgentMemberLocked(room.Members, s.resolveRoomUserIDLocked(id))
}

func (s *Service) defaultScionCoordinatorLocked(room Room, preferred string) string {
	for _, id := range []string{s.resolveRoomUserIDLocked(preferred), ManagerUserID} {
		if s.isScionAgentMemberLocked(room.Members, id) {
			return id
		}
	}
	for _, id := range room.Members {
		if s.isScionAgentMemberLocked(room.Members, id) {
			return id
		}
	}
	return ""
}

func defaultScionCoordinatorInstructions(locale string) string {
	if normalizeLocale(locale) == "zh" {
		return "确认目标和验收标准，查看现有 Scion 议题，按需拆分工作并安排负责人。\n\n多项交付先建或复用 Epic，给子议题注明实际前置依赖，按需指派负责人。成员先在议题评论里记录交付或验收结果，再用 message_send 在原任务群话题贴议题链接并 @ 下一位，写明下一步。单项任务的讨论、进展和验收都回复在对应议题；跨议题的依赖和排期在关联话题里协调。\n\n队长负责处理成员无法解决的阻塞、需要用户决定的事项和最终验收汇报。给用户的答复在协作空间主屏 @ 对方。队长只执行流程中明确分给自己的阶段。\n\n交付代码时核实 PR 已合入目标分支。仍待审批或受阻时说明原因。最后在主聊天单独 @ 发起人，附上议题、PR 和验证结果。"
	}
	return "Confirm the goal and acceptance criteria, check existing Scion issues, and split and delegate work as needed.\n\nGroup multiple deliverables under an epic and record actual prerequisites. Assign owners as needed. Members record delivery or acceptance on the issue, then send its link and next action to the next owner in the original task topic using message_send. The recipient checks Scion and continues once dependencies are satisfied.\n\nHandle blockers members cannot resolve and decisions that need the user. Keep single-task discussions, progress and acceptance on their issue. Coordinate dependencies and scheduling across issues in a related topic.\n\nVerify that delivery PRs landed on the target branch, or identify any approval or blocker. Post the final report in main chat, mentioning the requester and linking the issues, PRs and verification. Execute only stages explicitly assigned to you in the configured flow."
}

const (
	// Frozen prefixes used with both generations of the handoff guidance.
	scionGuideZH = `队长先回应发起人，确认目标与验收条件，再创建或复用 Scion 议题并分工。

开工前用 room_scion_inspect 查看相关议题、评论和前置交付。用 room_scion_work 创建议题、认领、更新进度和提交交付。无预设流程时，成员收到明确的执行请求或在约定范围内选定任务后，可直接认领已就绪且无人认领的议题，前提是议题未指派或已指派给自己。已有有效认领时由持有人继续执行。有预设流程时仅由对应阶段负责人认领。可并行的工作分别用独立议题跟进，查询范围、交付路径和验收条件由本次任务约定。

按议题约定交付完整成果。报告类可用 Markdown，交接时附上交付路径和可核验的提交。遇到缺失材料或验证分歧，在议题里记下具体缺口和补查要求。

`

	scionGuideEN = `The coordinator acknowledges the requester, confirms the goal and acceptance criteria, then creates or reuses Scion issues and delegates work.

Before starting, use room_scion_inspect to read the relevant issue, comments and prerequisite deliveries. Use room_scion_work to create issues, claim work, record progress and deliver. Without a configured flow, directly claim ready, unclaimed work within your agreed scope when it is unassigned or assigned to you. The current claimant continues work under an active lease. In a flow, only the stage owner can claim it. Give independent work separate issues. Set the scope, delivery path and acceptance criteria for each task.

Deliver the complete result in the agreed format. Use Markdown for reports when appropriate. Include the delivery path and a verifiable commit in the handoff. Record missing materials, disagreements and what needs a follow-up on the relevant issue.

`

	previousScionGuideZH = `队长先回应发起人，确认目标与验收条件，再创建或复用 Scion 议题并分工。

开工前用 room_scion_inspect 查看相关议题、评论和前置交付。用 room_scion_work 创建议题、认领、更新进度和提交交付。只认领分给自己且依赖已就绪的议题。可并行的工作分别用独立议题跟进，查询范围、交付路径和验收条件由本次任务约定。

按议题约定交付完整成果。报告类可用 Markdown，交接时附上交付路径和可核验的提交。遇到缺失材料或验证分歧，在议题里记下具体缺口和补查要求。

`
	previousScionGuideEN = `The coordinator acknowledges the requester, confirms the goal and acceptance criteria, then creates or reuses Scion issues and assigns owners.

Before starting, use room_scion_inspect to read the relevant issue, comments and prerequisite deliveries. Use room_scion_work to create issues, claim work, record progress and deliver. Claim only work assigned to you whose dependencies are ready. Give independent work separate issues. Set the scope, delivery path and acceptance criteria for each task.

Deliver the complete result in the agreed format. Use Markdown for reports when appropriate. Include the delivery path and a verifiable commit in the handoff. Record missing materials, disagreements and what needs a follow-up on the relevant issue.

`

	acceptanceOnlyGuideZH          = "在实际负责的议题里讨论和记录结果。交付或验收时，先留下路径、提交与验证结果，留空 mention_ids。同一人对同一版本的同一个结论只记录一次。无预设流程时，交付后先通知队长验收，按要求完成评审和合入。确认前置已完成、后续任务可认领，再在原任务群话题用 message_send、handoff_issue 和 mention_id 分别通知就绪的负责人。跨议题讨论留在关联话题。出现阻塞时复用原议题，避免重复催办或另建任务绕过依赖。需要发起人决定或汇报结果时，在主聊天 @ 对方。"
	priorScionHandoffGuideZH       = "在实际负责的议题里记录交付路径、提交和验证结果，同一人对同一版本的同一结论只记录一次，留空 mention_ids。无预设流程时，议题开放期间可在原话题用 message_send、handoff_issue 和 mention_id 分别通知测试、评审或返工成员。逐条确认发送结果，失败时只重试该成员。启动另一项工作前，先核对前置已完成、后续议题已就绪，再用 next_issue 指定后续议题。需要发起人决定或汇报结果时，在主聊天 @ 对方。"
	scionHandoffGuideZH            = "在负责的议题中按人员、提交和结论各记录一次。无预设流程时，交付后在原话题用 message_send、handoff_issue 和 mention_id 分别通知测试或评审成员。验收或要求返工时，用 comment 写明结论和提交，传入 mention_ids 通知队长或原开发。检查通知结果，失败时重试原通知。启动另一项工作前，先核对前置已完成、后续议题已就绪，再用 next_issue 指定后续议题。需要发起人决定或汇报结果时，在主聊天 @ 对方。"
	acceptanceOnlyGuideEN          = "Discuss and record results on the issue you are working on. Record the path, commit and verification once per person, revision and verdict, leaving mention_ids empty. Without a configured flow, notify the coordinator for acceptance first and complete the required review and integration. Once prerequisites are complete, use message_send with handoff_issue and mention_id in the original task topic for each ready owner. Keep cross-issue discussions there. Reuse blocked issues without repeating reminders or bypassing dependencies. Mention the requester in main chat for decisions and results."
	priorScionHandoffGuideEN       = "Record paths, commits and verification once per person, revision and verdict on the issue, leaving mention_ids empty. Without a flow, use message_send with handoff_issue and mention_id in the original topic to notify each tester, reviewer or developer for rework while this issue is open. Check each send result and retry only failed notifications. For a separate task, confirm its prerequisites and readiness before sending a handoff with next_issue. Mention the requester in main chat for decisions and results."
	scionHandoffGuideEN            = "Record each delivery or verdict once per person and revision on the issue. Without a flow, use message_send with handoff_issue and mention_id in the original topic to notify each tester or reviewer. For a verdict, use comment with the revision and mention_ids to notify the coordinator or original developer of requested changes. Check the notice result and retry only failed notifications. For a separate task, confirm its prerequisites and readiness before sending a handoff with next_issue. Mention the requester in main chat for decisions and results."
	unversionedScionHandoffGuideZH = "单项任务的讨论、进展和验收写在议题里。交接分两步：先在完成的议题评论里写明交付路径、提交和验证结果，留空 mention_ids；再用 message_send 在原任务群话题贴出议题，使用 handoff_issue 选择议题、mention_id 点名下一位 Agent，说明下一步。独立就绪的议题分别通知负责人。跨议题依赖与排期在关联话题里协调。回复发起人、请求决定和汇报最终结果时，在主聊天 @ 对方。"
	unversionedScionHandoffGuideEN = "Keep task discussions, progress and acceptance on the issue. At handoff, record the delivery, commit and verification on the completed issue, leaving mention_ids empty. Then use message_send with handoff_issue and mention_id to link the issue and tell the next Agent what to do in the original task topic. Notify each independent ready owner separately. Coordinate dependencies and scheduling in the related topic. Mention the requester in main chat for a reply, decision or final report."
	previousScionHandoffGuideZH    = "单项任务的提问、进展、交接和验收都发在对应议题评论里。交接时在评论里 @ 接手成员，调用工具时用 mention_ids 指定接收人。多个独立任务同时就绪时，可以在同一条评论通知各自的接手人。跨议题的依赖与排期在关联话题里协调。回复发起人、请求决定和汇报结果时，在主聊天 @ 对方。"
	previousScionHandoffGuideEN    = "Keep each task's questions, progress, handoffs and acceptance in its issue comments. Mention the next owners in the comment. When calling the tool, pass their IDs in mention_ids. When independent tasks are ready together, notify their owners in one comment. Coordinate dependencies and scheduling across issues in a related topic. Mention the requester in main chat when replying, asking for a decision or reporting results."
	oldScionIssueGuideZH           = "队长回应发起人，创建或复用 Scion 议题并分工。单项任务的提问、进展、交接与验收都在对应议题评论里，交接时 @ 接手成员。跨议题的依赖或排期在关联话题里协调。回复用户、请求决定或汇报结果时，在协作空间主屏 @ 对方。"
	oldScionIssueGuideEN           = "The coordinator acknowledges the requester, creates or reuses issues and assigns owners. Keep each task's questions, progress, handoffs and acceptance on its issue, mentioning the next owner there. Coordinate dependencies across issues in a related topic. Address users, request decisions and report results in main chat with a mention."

	repositoryGuideZH = "队长确认目标并分工。成员用 Scion 议题记录进展、依赖与交付，优先在议题评论里直接 @ 接手的成员。没有关联议题时可在原话题 @ 交接。需要用户做决定或验收时，在原话题提出具体问题，并附上议题和交付链接。"
	repositoryGuideEN = "The leader confirms the goal and delegates work. Track progress, dependencies, and deliveries in Scion issues. Mention the next member directly in an issue comment, or in the conversation when there is no linked issue. Ask for decisions or review in the original conversation and link to the issue and deliverables."
)

// Earlier Scion rooms persisted the generated guide as plain text. Recognize
// those exact defaults for display and new turns, preserving custom guidance.
func scionCollaborationGuide(room Room) string {
	switch room.CollaborationGuide {
	case oldScionIssueGuideZH, oldScionIssueGuideEN, repositoryGuideZH, repositoryGuideEN,
		"队长确认目标并分工。成员用 Scion 议题和评论记录进展、依赖与交付，用 @ 通知接手的成员。需要用户做决定或验收时，在原话题提出具体问题，并附上议题和交付链接。",
		"The leader confirms the goal and delegates work. Record progress, dependencies, and deliveries in Scion issues and comments. Explicitly mention the member handling the next step. Ask for decisions or review in the original conversation and link to the issue and deliverables.":
		return defaultCollaborationGuide(room)
	default:
		for _, entry := range []struct{ locale, guide string }{
			{"zh", previousScionGuideZH + scionHandoffGuideZH},
			{"zh", scionGuideZH + priorScionHandoffGuideZH},
			{"zh", previousScionGuideZH + priorScionHandoffGuideZH},
			{"zh", scionGuideZH + acceptanceOnlyGuideZH},
			{"zh", previousScionGuideZH + acceptanceOnlyGuideZH},
			{"zh", previousScionGuideZH + unversionedScionHandoffGuideZH},
			{"zh", scionGuideZH + unversionedScionHandoffGuideZH},
			{"zh", previousScionGuideZH + previousScionHandoffGuideZH},
			{"en", previousScionGuideEN + scionHandoffGuideEN},
			{"en", scionGuideEN + priorScionHandoffGuideEN},
			{"en", previousScionGuideEN + priorScionHandoffGuideEN},
			{"en", scionGuideEN + acceptanceOnlyGuideEN},
			{"en", previousScionGuideEN + acceptanceOnlyGuideEN},
			{"en", previousScionGuideEN + unversionedScionHandoffGuideEN},
			{"en", scionGuideEN + unversionedScionHandoffGuideEN},
			{"en", previousScionGuideEN + previousScionHandoffGuideEN},
		} {
			tail, found := strings.CutPrefix(room.CollaborationGuide, entry.guide)
			if found && (tail == "" || strings.HasPrefix(tail, "\n\n")) {
				room.Locale = entry.locale
				return defaultCollaborationGuide(room) + tail
			}
		}
		return room.CollaborationGuide
	}
}

func newScionCollaborationGuide(room Room) string {
	guide := strings.TrimSpace(scionCollaborationGuide(room))
	defaultGuide := defaultCollaborationGuide(room)
	if guide == "" {
		return defaultGuide
	}
	if guide == defaultGuide || strings.HasPrefix(guide, defaultGuide+"\n\n") {
		return guide
	}
	return defaultGuide + "\n\n" + guide
}

func defaultCollaborationGuide(room Room) string {
	if room.IsScion() {
		if strings.HasPrefix(room.Locale, "zh") {
			return scionGuideZH + scionHandoffGuideZH
		}
		return scionGuideEN + scionHandoffGuideEN
	}
	if strings.HasPrefix(room.Locale, "zh") {
		if room.ScionRepository != "" {
			return repositoryGuideZH
		}
		return "在房间里确认目标、分工和验收条件。遇到阻塞时说明需要谁处理，完成后在原话题汇报结果和交付物。"
	}
	if room.ScionRepository != "" {
		return repositoryGuideEN
	}
	return "Agree on the goal, owners, and acceptance criteria in the room. Raise actionable blockers and report results with links to the deliverables in the original conversation."
}
