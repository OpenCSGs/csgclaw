package auth

import (
	"context"
	"flag"
	"fmt"
	"io"

	"csgclaw/cli/command"
	"csgclaw/internal/auth"
)

type cmd struct{}

func NewCmd() command.Command { return cmd{} }
func (cmd) Name() string      { return "auth" }
func (cmd) Summary() string   { return "Manage local OpenCSG authentication." }

func (c cmd) Run(ctx context.Context, run *command.Context, args []string, g command.GlobalOptions) error {
	if len(args) == 0 || command.IsHelpArg(args[0]) {
		run.UsageCommandGroup(c, run.Program+" auth <subcommand> [flags]", []string{
			"login         Sign in with an access token from standard input",
		})
		return flag.ErrHelp
	}
	if args[0] != "login" {
		return fmt.Errorf("unknown auth subcommand")
	}
	fs := run.NewFlagSet("auth login", run.Program+" auth login --token-stdin [flags]", "Verify and save an access token for the current user before starting the server.")
	var opts auth.TokenLoginOptions
	stdin := fs.Bool("token-stdin", false, "read the access token from standard input (required)")
	fs.StringVar(&opts.Username, "username", "", "expected Hub username (required)")
	fs.StringVar(&opts.UserUUID, "user-uuid", "", "expected Hub user UUID (required)")
	fs.StringVar(&opts.CSGHubBaseURL, "hub-url", "", "Hub API base URL (required)")
	fs.StringVar(&opts.AIGatewayBaseURL, "gateway-url", "", "AI gateway base URL (required)")
	fs.StringVar(&opts.OpenCSGBaseURL, "site-url", "", "OpenCSG website URL (required)")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if !*stdin || fs.NArg() != 0 {
		return fmt.Errorf("auth login requires --token-stdin and accepts no positional arguments")
	}
	if opts.Username == "" || opts.UserUUID == "" || opts.CSGHubBaseURL == "" || opts.AIGatewayBaseURL == "" || opts.OpenCSGBaseURL == "" {
		return fmt.Errorf("auth login requires --username, --user-uuid, --hub-url, --gateway-url and --site-url")
	}
	const limit = 64 * 1024
	data, err := io.ReadAll(io.LimitReader(run.Stdin, limit+1))
	if err != nil || len(data) > limit {
		return fmt.Errorf("could not read access token from stdin (maximum 64 KiB)")
	}
	if err := auth.Default().LoginWithToken(ctx, string(data), opts); err != nil {
		return err
	}
	return command.RenderAction(g.Output, run.Stdout, command.ActionResult{
		Command: "auth", Action: "login", Status: "ok", Message: "Signed in to OpenCSG.",
	})
}
