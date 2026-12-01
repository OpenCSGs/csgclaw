package system

import (
	"bufio"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"csgclaw/internal/processgroup"
)

func TestInstallerDownloaderOnPath(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fixtures use POSIX executable scripts")
	}
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is required to run the embedded installer")
	}
	const install = `/bin/mkdir -p .agents/skills/demo && echo '# demo' >.agents/skills/demo/SKILL.md`
	for _, tc := range []struct {
		name, skills, want string
		success            bool
	}{
		{"installed", install, "skills add org/repo --skill demo --agent codex --copy -y\nimport\n", true},
		{"missing", "", "npx --yes skills@1.9.0 add org/repo --skill demo --agent codex --copy -y\nimport\n", true},
		{"download failed", "exit 42", "skills add org/repo --skill demo --agent codex --copy -y\n", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			log := filepath.Join(dir, "calls")
			write := func(name, body string) {
				t.Helper()
				if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+body+"\n"), 0755); err != nil {
					t.Fatal(err)
				}
			}
			if tc.skills != "" {
				write("skills", `echo "skills $*" >>"$CALL_LOG"`+"\n"+tc.skills)
			}
			write("npx", `echo "npx $*" >>"$CALL_LOG"`+"\n"+install)
			write("csgclaw-cli", `test -s "$5/SKILL.md" && echo import >>"$CALL_LOG"`)
			t.Setenv("PATH", dir)
			t.Setenv("CALL_LOG", log)
			t.Setenv("CSGCLAW_CLI", filepath.Join(dir, "csgclaw-cli"))
			t.Setenv("CSGCLAW_CALLER_AGENT_ID", "agent-test")
			t.Setenv("CODEX_HOME", dir)
			t.Setenv("CSGCLAW_DISABLE_PUBLIC_SKILLS", "")
			args := []string{"embed/skill-installer/scripts/install-skills-sh.mjs"}
			if tc.name == "installed" {
				args = append(args, "https://skills.sh/org/repo/demo")
			} else {
				args = append(args, "org/repo", "--skill", "demo")
			}
			cmd := exec.Command(node, args...)
			output, err := cmd.CombinedOutput()
			if tc.name == "download failed" && cmd.ProcessState.ExitCode() != 42 {
				t.Fatalf("installer did not preserve exit code 42: %v: %s", err, output)
			}
			if (err == nil) != tc.success {
				t.Fatalf("installer: %v: %s", err, output)
			}
			b, err := os.ReadFile(log)
			if err != nil || strings.TrimSpace(string(b)) != strings.TrimSpace(tc.want) {
				t.Fatalf("calls = %q, want %q (%v)", b, tc.want, err)
			}
		})
	}
}

func TestInstallerStopsDownloadTree(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is required to run the embedded installer")
	}
	dir := t.TempDir()
	// Each descendant inherits the tool output pipe. A surviving process keeps
	// CombinedOutput waiting and prints "survived" after the deadline.
	const fixture = `
const { spawn } = require('node:child_process');
const depth = Number(process.argv[2]);
if (depth > 0) {
  spawn(process.execPath, [__filename, String(depth - 1)], { stdio: 'inherit' });
} else {
  console.log('download progress');
  setTimeout(() => console.log('survived'), 5000);
}
`
	if err := os.WriteFile(filepath.Join(dir, "download.cjs"), []byte(fixture), 0600); err != nil {
		t.Fatal(err)
	}
	const driver = `
import { runDownload } from './embed/skill-installer/scripts/run-download.mjs';
await runDownload(process.execPath, ['download.cjs', '2'], process.argv[1], Number(process.argv[2]));
`
	t.Run("timeout", func(t *testing.T) {
		cmd := exec.CommandContext(t.Context(), node, "--input-type=module", "-e", driver, dir, "1500")
		output, err := cmd.CombinedOutput()
		result := string(output)
		if err == nil || !strings.Contains(result, "download progress") ||
			!strings.Contains(result, "Download timed out") || strings.Contains(result, "survived") {
			t.Fatalf("installer timeout: %v: %s", err, output)
		}
	})
	t.Run("forced worker stop", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("Unix worker process group")
		}
		cmd := exec.CommandContext(t.Context(), node, "--input-type=module", "-e", driver, dir, "120000")
		stdout, err := cmd.StdoutPipe()
		if err != nil {
			t.Fatal(err)
		}
		if err := processgroup.Start(cmd); err != nil {
			t.Fatal(err)
		}
		defer cmd.Wait()
		reader := bufio.NewReader(stdout)
		if line, err := reader.ReadString('\n'); err != nil || strings.TrimSpace(line) != "download progress" {
			t.Fatalf("download did not start: %q (%v)", line, err)
		}
		if err := processgroup.Stop(cmd.Process.Pid, true); err != nil {
			t.Fatal(err)
		}
		if output, err := io.ReadAll(reader); err != nil || len(output) != 0 {
			t.Fatalf("download continued after forced stop: %q (%v)", output, err)
		}
	})
}
