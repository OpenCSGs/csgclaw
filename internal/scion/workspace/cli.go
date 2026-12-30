// Package workspace owns native Scion working copies. Callers supply a
// repository capability. No room, issue, or reviewer state is stored here.
package workspace

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

type CLI struct {
	Executable, Endpoint, Repository, Author string
	Token                                    string `json:"-"`
}

func (CLI) GoString() string { return "Scion CLI [redacted]" }
func (CLI) String() string   { return "Scion CLI [redacted]" }

// Limit tool output without stopping the child midway through a write.
type output struct {
	bytes.Buffer
	truncated bool
}

func (o *output) Write(p []byte) (int, error) {
	n := len(p)
	if room := (256 << 10) - o.Len(); n > room {
		p = p[:room]
		o.truncated = true
	}
	_, _ = o.Buffer.Write(p)
	return n, nil
}

func (c CLI) run(ctx context.Context, dir string, auth bool, result any, args ...string) error {
	if c.Token == "" || !filepath.IsAbs(c.Executable) {
		return errors.New("missing managed Scion CLI or delegated identity")
	}
	home, err := os.MkdirTemp("", "csgclaw-scn-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(home)
	options := []string{"--no-pager"}
	if auth {
		options = append(options, "--endpoint", c.Endpoint)
	}
	raw, plain := result.(*string)
	if !plain {
		options = append(options, "--json")
	}
	cmd := exec.CommandContext(ctx, c.Executable, append(options, args...)...)
	cmd.Dir = dir
	if cmd.Dir == "" {
		cmd.Dir = home
	}
	cmd.Env = []string{"HOME=" + home, "USERPROFILE=" + home, "SCION_CREDENTIALS_FILE=" + filepath.Join(home, "credentials.json")}
	if auth {
		cmd.Env = append(cmd.Env, "SCION_TOKEN="+c.Token)
	}
	for _, key := range []string{"PATH", "SYSTEMROOT", "HTTPS_PROXY", "HTTP_PROXY", "NO_PROXY", "https_proxy", "http_proxy", "no_proxy", "SSL_CERT_FILE", "SSL_CERT_DIR"} {
		if v, ok := os.LookupEnv(key); ok {
			cmd.Env = append(cmd.Env, key+"="+v)
		}
	}
	var out output
	cmd.Stdout = &out
	if err = cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		// Never echo stderr, command arguments, or credentials into a conversation.
		return fmt.Errorf("scn %s failed. Inspect status and the remote branch before retrying", args[0])
	}
	if result == nil {
		return nil
	}
	if plain {
		*raw = strings.ReplaceAll(out.String(), c.Token, "[redacted]")
		if out.truncated {
			*raw += "\n[truncated]"
		}
		return nil
	}
	if out.truncated || json.Unmarshal(out.Bytes(), result) != nil {
		return fmt.Errorf("cannot read scn %s response", args[0])
	}
	return nil
}
