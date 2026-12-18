package instructions

import (
	"csgclaw/internal/identity"
	"csgclaw/internal/roomtask"
	"strings"
)

// StandingInstructions combines platform identity with the conversation
// policies selected by the server's current room context.
func StandingInstructions(agentID, name, cliPath string) string {
	role := roomtask.TurnRoleWorker
	if identity.CanonicalAgentID(agentID) == identity.ManagerAgentID {
		role = roomtask.TurnRoleManager
	}
	return AgentIdentity(agentID, name) + "\n\n" + roomtask.ConversationInstructions(role, companionCLICommand(cliPath)) + "\n\nUse tools from the current tool list or authorized discovery results. If a tool is unavailable, continue with available tools or briefly report the limitation. Do not call it from history, try to enable or repair it, or use a workaround to invoke it."
}

func companionCLICommand(path string) string {
	if path = strings.TrimSpace(path); path != "" {
		return "'" + strings.ReplaceAll(path, "'", "'\"'\"'") + "'"
	}
	return `"$CSGCLAW_CLI"`
}
