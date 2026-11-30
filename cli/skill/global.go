package skill

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"

	"csgclaw/cli/command"
)

func (c cmd) runGlobal(ctx context.Context, run *command.Context, action string, args []string, globals command.GlobalOptions) error {
	fs := run.NewFlagSet("skill "+action, run.Program+" skill "+action+" [flags]", "Add a skill to the shared CSGClaw skill library.")
	file := fs.String("file", "", "ZIP archive containing SKILL.md")
	remote := fs.String("remote-path", "", "Hub skill repository (owner/name)")
	ref := fs.String("ref", "", "Hub skill version or git ref")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("unexpected positional arguments")
	}
	client := run.APIClient(globals)
	var result json.RawMessage
	if action == "install-global" {
		if *remote == "" {
			return fmt.Errorf("skill install-global requires --remote-path")
		}
		if err := client.DoJSON(ctx, http.MethodPost, "/api/v1/skills:install", map[string]string{"remote_path": *remote, "ref": *ref}, &result); err != nil {
			return err
		}
	} else {
		if *file == "" {
			return fmt.Errorf("skill upload requires --file")
		}
		input, err := os.Open(*file)
		if err != nil {
			return err
		}
		defer input.Close()
		const maxArchiveSize = 32 << 20
		data, err := io.ReadAll(io.LimitReader(input, maxArchiveSize+1))
		if err != nil {
			return err
		}
		if len(data) > maxArchiveSize {
			return fmt.Errorf("skill archive exceeds 32 MiB")
		}
		if err := client.PostFile(ctx, "/api/v1/skills:upload", filepath.Base(*file), data, &result); err != nil {
			return err
		}
	}
	return command.WriteJSON(run.Stdout, result)
}
