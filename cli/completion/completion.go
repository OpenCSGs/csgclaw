package completion

import (
	"context"
	"flag"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"unicode"

	"csgclaw/cli/command"
)

const (
	CommandName       = "completion"
	hiddenCommandName = "__complete"
)

var supportedShells = []string{"bash", "zsh", "fish"}

type FlagSpec struct {
	Name       string
	Short      string
	TakesValue bool
	Values     []string
}

type CommandSpec struct {
	Name     string
	Summary  string
	Hidden   bool
	Flags    []FlagSpec
	Children []CommandSpec
	Values   []string
}

type cmd struct {
	program string
	root    CommandSpec
}

type completeCmd struct {
	program string
	root    CommandSpec
}

func NewCmd(program string, root CommandSpec) command.Command {
	return cmd{program: program, root: root}
}

func NewCompleteCmd(program string, root CommandSpec) command.Command {
	return completeCmd{program: program, root: root}
}

func FullSpec() CommandSpec {
	return CommandSpec{
		Name:  "csgclaw",
		Flags: fullGlobalFlags(),
		Children: []CommandSpec{
			{
				Name:    "serve",
				Summary: "Start the local HTTP server.",
				Flags: []FlagSpec{
					{Name: "daemon", Short: "d"},
					{Name: "browser"},
					{Name: "no-auth-detect"},
					{Name: "no-browser"},
					{Name: "log-level", TakesValue: true, Values: logLevelValues()},
					{Name: "log", TakesValue: true},
					{Name: "pid", TakesValue: true},
				},
			},
			{
				Name:    "stop",
				Summary: "Stop the local HTTP server.",
				Flags:   []FlagSpec{{Name: "pid", TakesValue: true}},
			},
			{
				Name:    "manager-rules",
				Summary: "Migrate or restore a stopped Manager's verified workspace copy",
				Children: []CommandSpec{
					{Name: "confirm-platform-copy", Summary: "Back up and remove the verified workspace copy"},
					{Name: "restore", Summary: "Restore the workspace copy from backup"},
				},
			},
			{
				Name:    "upgrade",
				Summary: "Check for a newer CSGClaw release.",
				Flags: []FlagSpec{
					{Name: "check"},
					{Name: "no-restart"},
				},
			},
			agentSpec(),
			relaySpec(),
			appSpec(),
			templateSpec(),
			skillSpec(),
			modelSpec(),
			participantSpec("participant"),
			participantSpec("pt"),
			userSpec(),
			roomSpec(),
			memberSpec(),
			messageSpec(),
			taskSpec(),
			scheduledTaskSpec(),
			teamSpec(),
			completionSpec(),
		},
	}
}

func relaySpec() CommandSpec {
	flagValue := func(name string) FlagSpec { return FlagSpec{Name: name, TakesValue: true} }
	base := []FlagSpec{flagValue("relay")}
	child := func(name string, flags ...FlagSpec) CommandSpec {
		return CommandSpec{Name: name, Flags: append(append([]FlagSpec{}, base...), flags...)}
	}
	return CommandSpec{Name: "relay", Summary: "Publish and call agents through CSGRelay.", Children: []CommandSpec{
		child("publish", flagValue("agent"), flagValue("name"), flagValue("description"), FlagSpec{Name: "visibility", TakesValue: true, Values: []string{"public", "private"}}, flagValue("key"), flagValue("state")),
		child("list", FlagSpec{Name: "scope", TakesValue: true, Values: []string{"public", "mine", "accessible"}}, FlagSpec{Name: "status", TakesValue: true, Values: []string{"online", "offline", "unhealthy"}}, flagValue("limit"), flagValue("cursor")),
		child("get", flagValue("id")), child("unpublish", flagValue("id")),
		child("call", flagValue("agent"), flagValue("input"), flagValue("previous-response"), flagValue("key"), flagValue("timeout"), FlagSpec{Name: "stream"}),
		child("response", flagValue("id")), child("cancel", flagValue("id")),
	}}
}

func LiteSpec() CommandSpec {
	return CommandSpec{
		Name:  "csgclaw-cli",
		Flags: liteGlobalFlags(),
		Children: []CommandSpec{
			agentSpec(),
			cloudSpec(),
			appSpec(),
			participantSpec("participant"),
			participantSpec("pt"),
			templateSpec(),
			roomSpec(),
			memberSpec(),
			messageSpec(),
			taskSpec(),
			scheduledTaskSpec(),
			teamSpec(),
			skillSpec(),
			completionSpec(),
		},
	}
}

func (cmd) Name() string {
	return CommandName
}

func appSpec() CommandSpec {
	root := CommandSpec{Name: "app", Summary: "List and manage an Agent's Apps."}
	for _, name := range []string{"catalog", "list", "get", "add", "update", "probe", "connect", "disconnect", "remove", "bind", "enable", "disable"} {
		child := CommandSpec{Name: name, Flags: []FlagSpec{{Name: "agent", TakesValue: true}, {Name: "id", TakesValue: true}}}
		if name == "add" || name == "update" || name == "probe" {
			child.Flags = append(child.Flags, FlagSpec{Name: "file", TakesValue: true})
		}
		root.Children = append(root.Children, child)
	}
	return root
}

func (cmd) Summary() string {
	return "Generate shell completion scripts."
}

func (c cmd) Run(_ context.Context, run *command.Context, args []string, _ command.GlobalOptions) error {
	if len(args) == 0 || command.IsHelpArg(args[0]) {
		c.usage(run)
		return flag.ErrHelp
	}
	if len(args) != 1 {
		c.usage(run)
		return fmt.Errorf("%s completion requires exactly one shell", c.program)
	}

	shell := strings.ToLower(strings.TrimSpace(args[0]))
	if !isSupportedShell(shell) {
		c.usage(run)
		return fmt.Errorf("unsupported shell %q", args[0])
	}
	return Generate(run.Stdout, c.program, shell)
}

func (c cmd) usage(run *command.Context) {
	fmt.Fprintln(run.Stderr, "Generate shell completion scripts.")
	fmt.Fprintln(run.Stderr)
	fmt.Fprintln(run.Stderr, "Usage:")
	fmt.Fprintf(run.Stderr, "  %s completion <bash|zsh|fish>\n", c.program)
	fmt.Fprintln(run.Stderr)
	fmt.Fprintln(run.Stderr, "Examples:")
	fmt.Fprintf(run.Stderr, "  %s completion bash > /etc/bash_completion.d/%s\n", c.program, c.program)
	fmt.Fprintf(run.Stderr, "  %s completion zsh > \"${fpath[1]}/_%s\"\n", c.program, c.program)
	fmt.Fprintf(run.Stderr, "  %s completion fish > ~/.config/fish/completions/%s.fish\n", c.program, c.program)
}

func (completeCmd) Name() string {
	return hiddenCommandName
}

func (completeCmd) Summary() string {
	return "Complete shell words."
}

func (completeCmd) Hidden() bool {
	return true
}

func (c completeCmd) Run(_ context.Context, run *command.Context, args []string, _ command.GlobalOptions) error {
	for _, suggestion := range Complete(c.root, c.program, args) {
		fmt.Fprintln(run.Stdout, suggestion)
	}
	return nil
}

func Generate(w io.Writer, program, shell string) error {
	switch shell {
	case "bash":
		return generateBash(w, program)
	case "zsh":
		return generateZsh(w, program)
	case "fish":
		return generateFish(w, program)
	default:
		return fmt.Errorf("unsupported shell %q", shell)
	}
}

func Complete(root CommandSpec, program string, rawArgs []string) []string {
	args := stripProgram(rawArgs, program)
	if len(args) == 0 {
		return filterSuggestions(rootSuggestions(root), "")
	}

	current := args[len(args)-1]
	previous := args[:len(args)-1]
	node, valueFlag := resolveNode(root, previous)
	if valueFlag != nil {
		return filterSuggestions(valueFlag.Values, current)
	}
	if flag, prefix, ok := currentFlagValue(node, current); ok {
		return filterSuggestions(formatFlagValues(flag, prefix), current)
	}
	if strings.HasPrefix(current, "-") && current != "-" {
		return filterSuggestions(formatFlags(flagsForNode(node)), current)
	}

	return filterSuggestions(nodeSuggestions(node, current == ""), current)
}

func fullGlobalFlags() []FlagSpec {
	return append(liteGlobalFlags(), FlagSpec{Name: "config", TakesValue: true})
}

func liteGlobalFlags() []FlagSpec {
	return []FlagSpec{
		{Name: "endpoint", TakesValue: true},
		{Name: "token", TakesValue: true},
		{Name: "output", Short: "o", TakesValue: true, Values: []string{"table", "json"}},
		{Name: "version", Short: "V"},
	}
}

func managementFlags(names ...string) []FlagSpec {
	flags := make([]FlagSpec, 0, len(names))
	for _, name := range names {
		flags = append(flags, FlagSpec{Name: name, TakesValue: true})
	}
	return flags
}

func cloudSpec() CommandSpec {
	root := CommandSpec{Name: "cloud", Summary: "Discover and manage cloud agents"}
	for _, action := range []string{"list", "get", "profile", "resources", "recall", "add", "remove", "template", "clone", "publication", "publish", "unpublish"} {
		flags := managementFlags("id", "connection-id")
		switch action {
		case "list":
			flags = []FlagSpec{{Name: "scope", TakesValue: true, Values: []string{"public", "mine", "added", "all"}}}
		case "resources":
			flags = append(flags, FlagSpec{Name: "type", TakesValue: true, Values: []string{"skill", "connector", "knowledge_base"}})
			flags = append(flags, managementFlags("search", "limit", "cursor")...)
		case "clone":
			flags = append(flags, managementFlags("name")...)
		case "publication", "publish":
			flags = managementFlags("agent")
		case "unpublish":
			flags = append(managementFlags("agent", "confirm", "confirmation-id", "confirmation-locale"), FlagSpec{Name: "request-confirmation"})
		}
		root.Children = append(root.Children, CommandSpec{Name: action, Flags: flags})
	}
	return root
}

func agentResourceSpec(group string) CommandSpec {
	root := CommandSpec{Name: group, Summary: "Manage agent " + group}
	for _, action := range []string{"list", "available", "add", "remove", "enable", "disable"} {
		root.Children = append(root.Children, CommandSpec{Name: action, Flags: managementFlags("id", "name", "search")})
	}
	return root
}

func agentSpec() CommandSpec {
	conversationFlags := managementFlags("agent", "session-id", "model", "reasoning-effort", "timeout")
	execFlags := append(managementFlags("prompt", "output-last-message"), conversationFlags...)
	execFlags = append(execFlags, FlagSpec{Name: "stdin"}, FlagSpec{Name: "json"}, FlagSpec{Name: "stream"},
		FlagSpec{Name: "format", TakesValue: true, Values: []string{"text", "json", "jsonl"}})
	return CommandSpec{
		Name:    "agent",
		Summary: "Manage agents.",
		Children: []CommandSpec{
			{Name: "chat", Summary: "Chat with an agent", Flags: conversationFlags},
			{Name: "exec", Summary: "Execute one turn", Flags: execFlags, Children: []CommandSpec{{Name: "resume", Flags: execFlags}}},
			{Name: "run", Summary: "Execute one turn", Flags: execFlags, Children: []CommandSpec{{Name: "resume", Flags: execFlags}}},
			{
				Name:    "list",
				Summary: "List agents",
				Flags: []FlagSpec{
					{Name: "filter", TakesValue: true, Values: []string{"running", "stopped"}},
				},
			},
			{
				Name:    "create",
				Summary: "Create an agent",
				Flags: []FlagSpec{
					{Name: "replace", Short: "r"},
					{Name: "force", Short: "f"},
					{Name: "id", TakesValue: true},
					{Name: "name", TakesValue: true},
					{Name: "description", TakesValue: true},
					{Name: "image", TakesValue: true},
					{Name: "profile", TakesValue: true},
				},
			},
			{Name: "get", Summary: "Show an agent", Flags: managementFlags("id")},
			{Name: "update", Summary: "Update an agent", Flags: managementFlags("id", "name", "description", "runtime", "instructions", "model-id", "provider-id", "env-json")},
			{Name: "archive", Summary: "Archive an agent"},
			{Name: "restore", Summary: "Restore an agent"},
			{Name: "archive-impact", Summary: "Show what archiving affects", Flags: managementFlags("id")},
			{Name: "instructions", Children: []CommandSpec{{Name: "get", Flags: managementFlags("id")}, {Name: "set", Flags: managementFlags("id", "text")}}},
			agentResourceSpec("skill"),
			agentResourceSpec("mcp"),
			agentResourceSpec("knowledge"),
			{Name: "start", Summary: "Start an agent"},
			{Name: "stop", Summary: "Stop an agent"},
			{
				Name:    "delete",
				Summary: "Delete agents",
				Flags: []FlagSpec{
					{Name: "all", Short: "a"},
					{Name: "force", Short: "f"},
				},
			},
			{
				Name:    "logs",
				Summary: "Show agent logs",
				Flags: []FlagSpec{
					{Name: "follow", Short: "f"},
					{Short: "n", TakesValue: true},
				},
			},
		},
	}
}

func templateSpec() CommandSpec {
	return CommandSpec{
		Name:    "template",
		Summary: "Discover agent templates.",
		Children: []CommandSpec{
			{Name: "list", Summary: "List templates", Flags: append(managementFlags("scope"), FlagSpec{Name: "official-and-owned"})},
			{Name: "save", Flags: managementFlags("agent", "name", "display-name", "description", "message")},
			{Name: "delete", Flags: append(managementFlags("id", "confirm", "confirmation-id", "confirmation-locale"), FlagSpec{Name: "request-confirmation"})},
			{Name: "get", Summary: "Show a template"},
			{
				Name:    "publish",
				Summary: "Publish an existing agent or local template",
				Flags: []FlagSpec{
					{Name: "template", TakesValue: true},
					{Name: "display-name", TakesValue: true},
					{Name: "message", TakesValue: true},
					{Name: "agent", TakesValue: true},
					{Name: "registry", TakesValue: true},
					{Name: "name", TakesValue: true},
					{Name: "description", TakesValue: true},
					{Name: "include-memory"},
				},
			},
		},
	}
}

func skillSpec() CommandSpec {
	return CommandSpec{
		Name:    "skill",
		Summary: "Discover and install ClawHub skills.",
		Children: []CommandSpec{
			{
				Name:    "search",
				Summary: "Search skills on ClawHub",
				Flags:   []FlagSpec{{Name: "limit", TakesValue: true}},
			},
			{Name: "get", Summary: "Show one ClawHub skill", Flags: []FlagSpec{{Name: "version", TakesValue: true}, {Name: "registry", TakesValue: true}}},
			{Name: "versions", Summary: "List published skill versions", Flags: []FlagSpec{{Name: "limit", TakesValue: true}, {Name: "registry", TakesValue: true}}},
			{Name: "upload", Flags: managementFlags("file")},
			{Name: "install-global", Flags: managementFlags("remote-path", "ref")},
			{Name: "import", Summary: "Import a skill directory into this worker", Flags: []FlagSpec{{Name: "force"}, {Name: "source-url", TakesValue: true}, {Name: "confirmation", TakesValue: true}}},
			{
				Name:    "install",
				Summary: "Install a skill into the local workspace skills directory",
				Flags: []FlagSpec{
					{Name: "skills-dir", TakesValue: true},
					{Name: "confirmation", TakesValue: true},
					{Name: "version", TakesValue: true},
					{Name: "registry", TakesValue: true},
					{Name: "force"},
				},
			},
		},
	}
}

func modelSpec() CommandSpec {
	return CommandSpec{
		Name:    "model",
		Summary: "Manage model providers.",
		Children: []CommandSpec{
			{
				Name:    "auth",
				Summary: "Manage local model provider authentication",
				Children: []CommandSpec{
					{
						Name:    "login",
						Summary: "Login to codex or claude-code",
						Flags:   []FlagSpec{{Name: "no-browser"}},
						Values:  []string{"codex", "claude-code"},
					},
				},
			},
		},
	}
}

func userSpec() CommandSpec {
	return CommandSpec{
		Name:    "user",
		Summary: "Manage IM users.",
		Children: []CommandSpec{
			{Name: "list", Summary: "List users", Flags: channelFlags()},
			{
				Name:    "create",
				Summary: "Create a user",
				Flags: append(channelFlags(),
					FlagSpec{Name: "id", TakesValue: true},
					FlagSpec{Name: "name", TakesValue: true},
					FlagSpec{Name: "role", TakesValue: true},
					FlagSpec{Name: "avatar", TakesValue: true},
				),
			},
			{Name: "delete", Summary: "Remove a user", Flags: channelFlags()},
		},
	}
}

func participantSpec(name string) CommandSpec {
	return CommandSpec{
		Name:    name,
		Summary: "Manage channel participants.",
		Children: []CommandSpec{
			{
				Name:    "list",
				Summary: "List participants",
				Flags: append(channelFlags(),
					FlagSpec{Name: "type", TakesValue: true, Values: []string{"human", "agent", "notification"}},
					FlagSpec{Name: "agent-id", TakesValue: true},
				),
			},
			{
				Name:    "create",
				Summary: "Create a participant",
				Flags: append(channelFlags(),
					FlagSpec{Name: "id", TakesValue: true},
					FlagSpec{Name: "name", TakesValue: true},
					FlagSpec{Name: "description", TakesValue: true},
					FlagSpec{Name: "type", TakesValue: true, Values: []string{"human", "agent", "notification"}},
					FlagSpec{Name: "channel-user-ref", TakesValue: true},
					FlagSpec{Name: "channel-user-kind", TakesValue: true, Values: []string{"local_user_id", "open_id"}},
					FlagSpec{Name: "channel-app-ref", TakesValue: true},
					FlagSpec{Name: "auto-publish"},
					FlagSpec{Name: "bind", TakesValue: true, Values: []string{"create", "reuse", "none"}},
					FlagSpec{Name: "agent-id", TakesValue: true},
					FlagSpec{Name: "role", TakesValue: true, Values: roleValues()},
					FlagSpec{Name: "runtime", TakesValue: true},
					FlagSpec{Name: "image", TakesValue: true},
					FlagSpec{Name: "from-template", TakesValue: true},
					FlagSpec{Name: "model-id", TakesValue: true},
					FlagSpec{Name: "provider-id", TakesValue: true},
					FlagSpec{Name: "instructions", TakesValue: true},
					FlagSpec{Name: "skills", TakesValue: true},
					FlagSpec{Name: "env", TakesValue: true},
				),
			},
			{
				Name:    "delete",
				Summary: "Delete a participant",
				Flags: append(channelFlags(),
					FlagSpec{Name: "delete-agent", TakesValue: true, Values: []string{"if_unreferenced"}},
				),
			},
			{
				Name:    "bind",
				Summary: "Bind external identity to participant",
				Flags: append(feishuChannelFlags(),
					FlagSpec{Name: "feishu-kind", TakesValue: true, Values: []string{"human", "bot"}},
					FlagSpec{Name: "agent", TakesValue: true},
					FlagSpec{Name: "name", TakesValue: true},
					FlagSpec{Name: "admin"},
					FlagSpec{Name: "open-id", TakesValue: true},
					FlagSpec{Name: "app-id", TakesValue: true},
					FlagSpec{Name: "app-secret-file", TakesValue: true},
					FlagSpec{Name: "app-secret-env", TakesValue: true},
					FlagSpec{Name: "app-secret-stdin"},
					FlagSpec{Name: "restart"},
				),
			},
			{
				Name:    "app-info",
				Summary: "Read Feishu bot app info",
				Flags: append(feishuChannelFlags(),
					FlagSpec{Name: "agent-id", TakesValue: true},
					FlagSpec{Name: "exec-provider"},
				),
			},
		},
	}
}

func roomSpec() CommandSpec {
	return CommandSpec{
		Name:    "room",
		Summary: "Manage conversations and collaboration spaces.",
		Children: []CommandSpec{
			{Name: "attachments", Summary: "Manage published room files", Children: []CommandSpec{
				{Name: "list", Summary: "List room attachments", Flags: []FlagSpec{{Name: "room-id", TakesValue: true}, {Name: "query", TakesValue: true}, {Name: "message-id", TakesValue: true}, {Name: "from", TakesValue: true}, {Name: "limit", TakesValue: true}}},
				{Name: "delete", Summary: "Delete a room attachment", Flags: []FlagSpec{{Name: "room-id", TakesValue: true}, {Name: "attachment-id", TakesValue: true}}},
				{Name: "download", Summary: "Download a room attachment", Flags: []FlagSpec{{Name: "room-id", TakesValue: true}, {Name: "attachment-id", TakesValue: true}, {Name: "output", TakesValue: true}}},
			}},
			{Name: "list", Summary: "List conversations and collaboration spaces", Flags: channelFlags()},
			{
				Name:    "create",
				Summary: "Create a collaboration space or Feishu group",
				Flags: append(channelFlags(),
					FlagSpec{Name: "title", TakesValue: true},
					FlagSpec{Name: "description", TakesValue: true},
					FlagSpec{Name: "agent", TakesValue: true},
					FlagSpec{Name: "team", TakesValue: true},
					FlagSpec{Name: "cloud-agent", TakesValue: true},
					FlagSpec{Name: "connection-id", TakesValue: true},
					FlagSpec{Name: "input", TakesValue: true},
					FlagSpec{Name: "request-id", TakesValue: true},
					FlagSpec{Name: "creator-id", TakesValue: true},
					FlagSpec{Name: "member-ids", TakesValue: true},
					FlagSpec{Name: "locale", TakesValue: true},
					FlagSpec{Name: "type", TakesValue: true, Values: []string{"on_demand", "autonomous"}},
				),
			},
			{Name: "delete", Summary: "Delete a room", Flags: channelFlags()},
		},
	}
}

func memberSpec() CommandSpec {
	return CommandSpec{
		Name:    "member",
		Summary: "Manage IM room members.",
		Children: []CommandSpec{
			{
				Name:    "list",
				Summary: "List room members",
				Flags:   append(channelFlags(), FlagSpec{Name: "room-id", TakesValue: true}),
			},
			{
				Name:    "create",
				Summary: "Add a member to a room",
				Flags: append(channelFlags(),
					FlagSpec{Name: "room-id", TakesValue: true},
					FlagSpec{Name: "user-id", TakesValue: true},
					FlagSpec{Name: "inviter-id", TakesValue: true},
					FlagSpec{Name: "locale", TakesValue: true},
				),
			},
		},
	}
}

func messageSpec() CommandSpec {
	return CommandSpec{
		Name:    "message",
		Summary: "Manage IM messages.",
		Children: []CommandSpec{
			{
				Name:    "list",
				Summary: "List messages",
				Flags:   append(channelFlags(), FlagSpec{Name: "room-id", TakesValue: true}),
			},
			{
				Name:    "create",
				Summary: "Create a message",
				Flags: append(channelFlags(),
					FlagSpec{Name: "room-id", TakesValue: true},
					FlagSpec{Name: "sender-id", TakesValue: true},
					FlagSpec{Name: "content", TakesValue: true},
					FlagSpec{Name: "mention-id", TakesValue: true},
				),
			},
		},
	}
}

func teamSpec() CommandSpec {
	return CommandSpec{
		Name:    "team",
		Summary: "Manage agent teams.",
		Children: []CommandSpec{
			{Name: "list", Summary: "List teams"},
			{Name: "get", Flags: managementFlags("id")},
			{Name: "update", Flags: managementFlags("id", "title", "description", "guide", "lead-agent-id", "member-agent-ids")},
			{Name: "delete", Flags: append(managementFlags("id", "confirm", "confirmation-id", "confirmation-locale"), FlagSpec{Name: "request-confirmation"})},
			{
				Name:    "create",
				Summary: "Create a team",
				Flags: []FlagSpec{
					{Name: "channel", TakesValue: true, Values: []string{"csgclaw"}},
					{Name: "description", TakesValue: true},
					{Name: "guide", TakesValue: true},
					{Name: "title", TakesValue: true},
					{Name: "lead-agent-id", TakesValue: true},
					{Name: "lead-participant-id", TakesValue: true},
					{Name: "member-agent-ids", TakesValue: true},
					{Name: "member-participant-ids", TakesValue: true},
				},
			},
			{
				Name:    "task",
				Summary: "Manage team tasks",
				Children: []CommandSpec{
					{
						Name:    "list",
						Summary: "List tasks for a team",
						Flags:   []FlagSpec{{Name: "team", TakesValue: true}},
					},
					{
						Name:    "create-batch",
						Summary: "Create tasks from a JSON file",
						Flags: []FlagSpec{
							{Name: "team", TakesValue: true},
							{Name: "created-by", TakesValue: true},
							{Name: "file", TakesValue: true},
						},
					},
					{
						Name:    "plan",
						Summary: "Plan child tasks for a parent task",
						Flags: []FlagSpec{
							{Name: "team", TakesValue: true},
							{Name: "task", TakesValue: true},
							{Name: "start"},
						},
					},
					{
						Name:    "start",
						Summary: "Start a parent task and dispatch ready subtasks",
						Flags: []FlagSpec{
							{Name: "team", TakesValue: true},
							{Name: "task", TakesValue: true},
						},
					},
					{
						Name:    "assign",
						Summary: "Reassign a task to a worker",
						Flags: []FlagSpec{
							{Name: "team", TakesValue: true},
							{Name: "task", TakesValue: true},
							{Name: "participant-id", TakesValue: true},
							{Name: "actor-id", TakesValue: true},
						},
					},
					{
						Name:    "claim-next",
						Summary: "Claim the next available task",
						Flags: []FlagSpec{
							{Name: "team", TakesValue: true},
							{Name: "participant-id", TakesValue: true},
						},
					},
					{
						Name:    "claim",
						Summary: "Claim a specific task",
						Flags: []FlagSpec{
							{Name: "team", TakesValue: true},
							{Name: "task", TakesValue: true},
							{Name: "participant-id", TakesValue: true},
						},
					},
					{
						Name:    "update",
						Summary: "Update a task status",
						Flags: []FlagSpec{
							{Name: "team", TakesValue: true},
							{Name: "task", TakesValue: true},
							{Name: "actor-id", TakesValue: true},
							{Name: "status", TakesValue: true, Values: []string{"blocked", "completed", "failed"}},
							{Name: "result", TakesValue: true},
							{Name: "error", TakesValue: true},
							{Name: "reason", TakesValue: true},
						},
					},
				},
			},
			{
				Name:    "approval",
				Summary: "Manage team approvals",
				Children: []CommandSpec{
					{
						Name:    "list",
						Summary: "List approvals",
						Flags:   []FlagSpec{{Name: "team", TakesValue: true}},
					},
					{
						Name:    "create",
						Summary: "Create an approval request",
						Flags: []FlagSpec{
							{Name: "team", TakesValue: true},
							{Name: "task-id", TakesValue: true},
							{Name: "requested-by", TakesValue: true},
							{Name: "approver-id", TakesValue: true},
							{Name: "kind", TakesValue: true},
							{Name: "summary", TakesValue: true},
							{Name: "payload", TakesValue: true},
						},
					},
					{
						Name:    "resolve",
						Summary: "Resolve an approval request",
						Flags: []FlagSpec{
							{Name: "team", TakesValue: true},
							{Name: "approval", TakesValue: true},
							{Name: "approver-id", TakesValue: true},
							{Name: "status", TakesValue: true, Values: []string{"approved", "rejected", "cancelled"}},
							{Name: "reason", TakesValue: true},
						},
					},
				},
			},
		},
	}
}

func taskSpec() CommandSpec {
	taskID := FlagSpec{Name: "task", TakesValue: true}
	roomID := FlagSpec{Name: "room", TakesValue: true}
	return CommandSpec{
		Name:    "task",
		Summary: "Manage tasks across rooms, teams, and agents.",
		Children: []CommandSpec{
			{Name: "list", Summary: "List global or room tasks", Flags: []FlagSpec{roomID}},
			{
				Name:    "create",
				Summary: "Create an agent task",
				Flags: []FlagSpec{
					{Name: "agent-id", TakesValue: true},
					{Name: "title", TakesValue: true},
					{Name: "body", TakesValue: true},
					{Name: "created-by", TakesValue: true},
				},
			},
			{
				Name:    "claim",
				Summary: "Claim a task",
				Flags: []FlagSpec{
					taskID,
					{Name: "actor-id", TakesValue: true},
					{Name: "attempt", TakesValue: true},
				},
			},
			{
				Name:    "update",
				Summary: "Update an agent task status",
				Flags: []FlagSpec{
					taskID,
					{Name: "actor-id", TakesValue: true},
					{Name: "attempt", TakesValue: true},
					{Name: "status", TakesValue: true, Values: []string{"blocked", "completed", "failed"}},
					{Name: "result", TakesValue: true},
					{Name: "error", TakesValue: true},
					{Name: "reason", TakesValue: true},
				},
			},
			{Name: "context", Summary: "Inspect room task context", Flags: []FlagSpec{roomID}},
			{
				Name:    "submit",
				Summary: "Create a parent task in a room",
				Flags:   []FlagSpec{roomID, {Name: "source-message", TakesValue: true}, {Name: "title", TakesValue: true}, {Name: "body", TakesValue: true}},
			},
			{Name: "get", Summary: "Get assignment-specific task details", Flags: []FlagSpec{taskID}},
			{
				Name:    "plan",
				Summary: "Plan room task children",
				Flags:   []FlagSpec{taskID, {Name: "plan-file", TakesValue: true}, {Name: "plan-json", TakesValue: true}, {Name: "append"}, {Name: "request-id", TakesValue: true}},
			},
			{Name: "start", Summary: "Start a room parent task", Flags: []FlagSpec{taskID}},
			{Name: "dispatch", Summary: "Dispatch a room child task", Flags: []FlagSpec{taskID, {Name: "target", TakesValue: true}}},
			{Name: "review", Summary: "Review a room child task", Flags: []FlagSpec{taskID, {Name: "attempt", TakesValue: true}, {Name: "accept"}, {Name: "result", TakesValue: true}}},
			{Name: "message", Summary: "Send a task-scoped message", Flags: []FlagSpec{taskID, {Name: "message-id", TakesValue: true}, {Name: "body", TakesValue: true}}},
			{Name: "stop", Summary: "Stop a room task", Flags: []FlagSpec{taskID}},
			{Name: "recover", Summary: "Recover a room task", Flags: []FlagSpec{taskID, {Name: "attempt", TakesValue: true}, {Name: "result", TakesValue: true}}},
			{Name: "report", Summary: "Report a room task outcome", Flags: []FlagSpec{taskID, {Name: "outcome", TakesValue: true}, {Name: "result", TakesValue: true}}},
			{Name: "retry-delivery", Summary: "Retry room task message delivery", Flags: []FlagSpec{roomID}},
		},
	}
}

func completionSpec() CommandSpec {
	return CommandSpec{
		Name:    CommandName,
		Summary: "Generate shell completion scripts.",
		Values:  supportedShells,
	}
}

func channelFlags() []FlagSpec {
	return []FlagSpec{{Name: "channel", TakesValue: true, Values: []string{"csgclaw", "feishu"}}}
}

func feishuChannelFlags() []FlagSpec {
	return []FlagSpec{{Name: "channel", TakesValue: true, Values: []string{"feishu"}}}
}

func logLevelValues() []string {
	return []string{"debug", "info", "warn", "error"}
}

func roleValues() []string {
	return []string{"manager", "worker"}
}

func isSupportedShell(shell string) bool {
	for _, supported := range supportedShells {
		if shell == supported {
			return true
		}
	}
	return false
}

func generateBash(w io.Writer, program string) error {
	name := safeFunctionName(program)
	_, err := fmt.Fprintf(w, `# bash completion for %[1]s

_%[2]s_completion() {
    COMPREPLY=()
    local suggestion
    while IFS= read -r suggestion; do
        COMPREPLY+=("$suggestion")
    done < <("${COMP_WORDS[0]}" __complete "${COMP_WORDS[@]}")
}

complete -F _%[2]s_completion %[1]s
`, program, name)
	return err
}

func generateZsh(w io.Writer, program string) error {
	name := safeFunctionName(program)
	_, err := fmt.Fprintf(w, `#compdef %[1]s
# zsh completion for %[1]s

_%[2]s_completion() {
    local -a completions
    local cmd="${words[1]}"
    completions=("${(@f)$("${cmd}" __complete "${words[@]}")}")
    compadd -- "${completions[@]}"
}

compdef _%[2]s_completion %[1]s
`, program, name)
	return err
}

func generateFish(w io.Writer, program string) error {
	name := safeFunctionName(program)
	_, err := fmt.Fprintf(w, `# fish completion for %[1]s

function __%[2]s_completion
    set -l tokens (commandline -opc)
    set -l current (commandline -ct)
    if test -z "$current"; or test (count $tokens) -eq 0; or test "$tokens[-1]" != "$current"
        set -a tokens "$current"
    end
    command %[1]s __complete $tokens
end

complete -c %[1]s -f -a "(__%[2]s_completion)"
`, program, name)
	return err
}

func stripProgram(args []string, program string) []string {
	if len(args) == 0 {
		return args
	}
	if isProgramToken(args[0], program) {
		return args[1:]
	}
	return args
}

func isProgramToken(token, program string) bool {
	token = strings.TrimSpace(token)
	if token == "" {
		return false
	}
	return token == program || filepath.Base(token) == program
}

func resolveNode(root CommandSpec, args []string) (CommandSpec, *FlagSpec) {
	node := root
	var expecting *FlagSpec
	for _, arg := range args {
		if expecting != nil {
			expecting = nil
			continue
		}
		if isFlagToken(arg) {
			flag, hasValue := findFlag(node, arg)
			if flag != nil && flag.TakesValue && !hasValue {
				expecting = flag
			}
			continue
		}
		if child, ok := childByName(node, arg); ok {
			node = child
		}
	}
	return node, expecting
}

func currentFlagValue(node CommandSpec, current string) (*FlagSpec, string, bool) {
	if !isFlagToken(current) || !strings.Contains(current, "=") {
		return nil, "", false
	}
	flag, _ := findFlag(node, current)
	if flag == nil || !flag.TakesValue || len(flag.Values) == 0 {
		return nil, "", false
	}
	_, value, _ := strings.Cut(current, "=")
	return flag, value, true
}

func findFlag(node CommandSpec, token string) (*FlagSpec, bool) {
	name, hasValue, ok := flagName(token)
	if !ok {
		return nil, false
	}
	flags := flagsForNode(node)
	for i := range flags {
		flag := &flags[i]
		if flag.Name == name || flag.Short == name {
			return flag, hasValue
		}
	}
	return nil, hasValue
}

func flagName(token string) (string, bool, bool) {
	if !isFlagToken(token) {
		return "", false, false
	}
	name := strings.TrimLeft(token, "-")
	if name == "" {
		return "", false, false
	}
	name, _, hasValue := strings.Cut(name, "=")
	return name, hasValue, true
}

func isFlagToken(token string) bool {
	return strings.HasPrefix(token, "-") && token != "-"
}

func childByName(node CommandSpec, name string) (CommandSpec, bool) {
	for _, child := range node.Children {
		if child.Name == name {
			return child, true
		}
	}
	return CommandSpec{}, false
}

func rootSuggestions(root CommandSpec) []string {
	return nodeSuggestions(root, true)
}

func nodeSuggestions(node CommandSpec, includeFlags bool) []string {
	out := make([]string, 0, len(node.Children)+len(node.Values)+len(node.Flags)+2)
	for _, child := range node.Children {
		if child.Hidden {
			continue
		}
		out = append(out, child.Name)
	}
	out = append(out, node.Values...)
	if includeFlags {
		out = append(out, formatFlags(flagsForNode(node))...)
	}
	return out
}

func flagsForNode(node CommandSpec) []FlagSpec {
	flags := make([]FlagSpec, 0, len(node.Flags)+1)
	flags = append(flags, node.Flags...)
	flags = append(flags, FlagSpec{Name: "help", Short: "h"})
	return flags
}

func formatFlags(flags []FlagSpec) []string {
	out := make([]string, 0, len(flags)*2)
	for _, flag := range flags {
		if flag.Name != "" {
			out = append(out, "--"+flag.Name)
		}
		if flag.Short != "" {
			out = append(out, "-"+flag.Short)
		}
	}
	return out
}

func formatFlagValues(flag *FlagSpec, prefix string) []string {
	name := flag.Name
	if name == "" {
		name = flag.Short
	}
	marker := "--" + name + "="
	if flag.Name == "" {
		marker = "-" + name + "="
	}
	values := make([]string, 0, len(flag.Values))
	for _, value := range flag.Values {
		if strings.HasPrefix(value, prefix) {
			values = append(values, marker+value)
		}
	}
	return values
}

func filterSuggestions(suggestions []string, prefix string) []string {
	seen := make(map[string]bool, len(suggestions))
	out := make([]string, 0, len(suggestions))
	for _, suggestion := range suggestions {
		if seen[suggestion] || !strings.HasPrefix(suggestion, prefix) {
			continue
		}
		seen[suggestion] = true
		out = append(out, suggestion)
	}
	return out
}

func safeFunctionName(program string) string {
	program = strings.TrimSpace(program)
	if program == "" {
		return "csgclaw"
	}
	var b strings.Builder
	for _, r := range program {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
			continue
		}
		b.WriteByte('_')
	}
	name := strings.Trim(b.String(), "_")
	if name == "" {
		return "csgclaw"
	}
	return name
}

func scheduledTaskSpec() CommandSpec {
	fields := []FlagSpec{{Name: "title", TakesValue: true}, {Name: "agent-id", TakesValue: true}, {Name: "prompt", TakesValue: true}, {Name: "recurrence", TakesValue: true}, {Name: "first-run-at", TakesValue: true}, {Name: "expires-at", TakesValue: true}, {Name: "schedule-detail", TakesValue: true}, {Name: "enabled"}}
	return CommandSpec{Name: "scheduled-task", Summary: "Manage scheduled agent tasks", Children: []CommandSpec{
		{Name: "context", Summary: "Read scheduling context"},
		{Name: "list", Summary: "List saved schedules"},
		{Name: "create", Summary: "Save a schedule", Flags: fields},
		{Name: "update", Summary: "Update a schedule", Flags: append([]FlagSpec{{Name: "id", TakesValue: true}}, fields...)},
	}}
}
