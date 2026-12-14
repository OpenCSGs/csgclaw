package cli

import (
	"context"
	"fmt"

	"csgclaw/cli/command"
	"csgclaw/internal/runtime/codex"
)

type managerInstructionsCmd struct{}

func (managerInstructionsCmd) Name() string { return "manager-rules" }
func (managerInstructionsCmd) Summary() string {
	return "Migrate or restore a stopped Manager's verified workspace copy"
}
func (cmd managerInstructionsCmd) Run(ctx context.Context, c *command.Context, args []string, opts command.GlobalOptions) error {
	fs := c.NewFlagSet(cmd.Name(), c.Program+" "+cmd.Name()+" (confirm-platform-copy|restore) MANAGER_HOME", cmd.Summary())
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 2 || (fs.Arg(0) != "confirm-platform-copy" && fs.Arg(0) != "restore") {
		fs.Usage()
		return fmt.Errorf("expected confirm-platform-copy or restore and an absolute Manager home")
	}
	backup, err := codex.MoveLegacyManagerInstructions(ctx, fs.Arg(1), fs.Arg(0) == "restore")
	if err != nil {
		return err
	}
	return command.RenderAction(opts.Output, c.Stdout, command.ActionResult{Command: cmd.Name(), Action: fs.Arg(0), Status: "ok", Message: fmt.Sprintf("%s completed (backup location %q)", fs.Arg(0), backup)})
}
