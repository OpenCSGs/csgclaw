package im

import (
	"csgclaw/internal/apitypes"
	"csgclaw/internal/taskconfig"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

func requestedWorkspaceDir(cfg *taskconfig.Config) string {
	if cfg == nil || strings.TrimSpace(cfg.WorkspaceDir) == "" {
		return ""
	}
	return filepath.Clean(strings.TrimSpace(cfg.WorkspaceDir))
}

func sameCollaborationCreation(room Room, req CreateRoomRequest) bool {
	if (room.CloudAgent == nil) != (req.CloudAgent == nil) {
		return false
	}
	if room.CloudAgent != nil && *room.CloudAgent != *req.CloudAgent {
		return false
	}

	if !apitypes.SameFlowDefinition(room.Flow, req.Flow) {
		return false
	}
	if room.SourceTeamID != req.SourceTeamID || room.ScionRepository != req.ScionRepository || room.ScionBranch != req.ScionBranch {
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
		return "确认目标和验收标准，查看现有 Scion 议题，按需拆分工作并安排负责人。\n\n优先在议题评论里 @ 接手的成员，说明目标、依赖和验收条件。成员交付后直接 @ 下一位，由接手成员检查 Scion 状态并在依赖满足后继续。单项任务的讨论、进展和验收都回复在对应议题；跨议题的依赖和排期在关联话题里协调。\n\n队长负责处理成员无法解决的阻塞、需要用户决定的事项和最终验收汇报。给用户的答复在协作空间主屏 @ 对方。队长只执行流程中明确分给自己的阶段。\n\n交付代码时核实 PR 已合入目标分支。仍待审批或受阻时说明原因。最后在主聊天单独 @ 发起人，附上议题、PR 和验证结果。"
	}
	return "Confirm the goal and acceptance criteria, check existing Scion issues, and split and delegate work as needed.\n\nPrefer mentioning the next owner in an issue comment with the goal, dependencies, and acceptance criteria. Members hand off directly to each other. The recipient checks Scion and continues once dependencies are satisfied.\n\nHandle blockers members cannot resolve and decisions that need the user. Keep single-task discussions, progress and acceptance on their issue. Coordinate dependencies and scheduling across issues in a related topic.\n\nVerify that delivery PRs landed on the target branch, or identify any approval or blocker. Post the final report in main chat, mentioning the requester and linking the issues, PRs and verification. Execute only stages explicitly assigned to you in the configured flow."
}

const (
	repositoryGuideZH = "队长确认目标并分工。成员用 Scion 议题记录进展、依赖与交付，优先在议题评论里直接 @ 接手的成员。没有关联议题时可在原话题 @ 交接。需要用户做决定或验收时，在原话题提出具体问题，并附上议题和交付链接。"
	repositoryGuideEN = "The leader confirms the goal and delegates work. Track progress, dependencies, and deliveries in Scion issues. Mention the next member directly in an issue comment, or in the conversation when there is no linked issue. Ask for decisions or review in the original conversation and link to the issue and deliverables."
)

// Earlier Scion rooms persisted the generated guide as plain text. Recognize
// those exact defaults for display and new turns, preserving custom guidance.
func scionCollaborationGuide(room Room) string {
	switch room.CollaborationGuide {
	case repositoryGuideZH, repositoryGuideEN,
		"队长确认目标并分工。成员用 Scion 议题和评论记录进展、依赖与交付，用 @ 通知接手的成员。需要用户做决定或验收时，在原话题提出具体问题，并附上议题和交付链接。",
		"The leader confirms the goal and delegates work. Record progress, dependencies, and deliveries in Scion issues and comments. Explicitly mention the member handling the next step. Ask for decisions or review in the original conversation and link to the issue and deliverables.":
		return defaultCollaborationGuide(room)
	default:
		return room.CollaborationGuide
	}
}

func defaultCollaborationGuide(room Room) string {
	if room.IsScion() {
		if strings.HasPrefix(room.Locale, "zh") {
			return "队长回应发起人，创建或复用 Scion 议题并分工。单项任务的提问、进展、交接与验收都在对应议题评论里，交接时 @ 接手成员。跨议题的依赖或排期在关联话题里协调。回复用户、请求决定或汇报结果时，在协作空间主屏 @ 对方。"
		}
		return "The coordinator acknowledges the requester, creates or reuses issues and assigns owners. Keep each task's questions, progress, handoffs and acceptance on its issue, mentioning the next owner there. Coordinate dependencies across issues in a related topic. Address users, request decisions and report results in main chat with a mention."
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
