package connectorcli

import (
	"bytes"
	"context"
	"csgclaw/internal/processgroup"
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode"
)

// OperationError carries a stable error code for clients. Detail is a
// sanitized diagnostic for logs only and is never returned to API callers.
// Message is an explicitly trusted user-facing diagnostic from a structured CLI error.
type OperationError struct {
	Code    string
	Detail  string
	Message string
}

const (
	maxTrustedCLIMessageRunes    = 300
	maxStructuredErrorCandidates = 64
	maxStructuredErrorScanBytes  = 64 << 10
)

// trustedCLIErrorMessages is the allowlist of reviewed CLI messages that may be
// persisted in resource state and returned by the API. CLI output is untrusted,
// so redaction patterns are not enough: any message not listed here fails
// closed and falls back to the generic operation error.
var trustedCLIErrorMessages = map[string]struct{}{
	// Observed from `dws auth login --device --no-browser --yes` (dws 1.0.73)
	// when the DingTalk organization has not enabled CLI data access.
	"device authorization failed: 您暂无 CLI 数据访问权限，请联系管理员开启": {},
}

func (e *OperationError) Error() string { return e.Code }
func OperationFailure(output []byte) error {
	value := strings.ToLower(string(output))
	message := structuredErrorMessage(output)
	// Classify from raw output only, preserving base behavior. A structured
	// message is a display detail, not an input to error-code precedence.
	for _, item := range []struct{ match, code string }{{"access_denied", "authorization_denied"}, {"authorization was denied", "authorization_denied"}, {"authorization denied", "authorization_denied"}, {"user denied", "authorization_denied"}, {"expired_token", "authorization_expired"}, {"device code has expired", "authorization_expired"}, {"device code expired", "authorization_expired"}, {"authorization expired", "authorization_expired"}, {"permission denied", "permission_denied"}, {"insufficient_scope", "permission_denied"}} {
		if strings.Contains(value, item.match) {
			return &OperationError{Code: item.code}
		}
	}
	if message != "" {
		return &OperationError{Code: "cli_command_failed", Message: message}
	}
	return &OperationError{Code: "cli_operation_failed"}
}

// structuredErrorMessage extracts a reviewed error.message from any JSON
// object in the combined CLI output. CLI output may have log lines before the
// JSON and trailing warnings or events after it, so a single whole-output
// decode is not enough. Untrusted messages are ignored so a later trusted
// object can still be found. Candidate count and per-candidate bytes are
// bounded so malformed output cannot force unbounded repeated decoding.
func structuredErrorMessage(output []byte) string {
	for offset, candidates := 0, 0; offset < len(output) && candidates < maxStructuredErrorCandidates; {
		relative := bytes.IndexByte(output[offset:], '{')
		if relative < 0 {
			break
		}
		start := offset + relative
		candidates++
		candidate := output[start:]
		if len(candidate) > maxStructuredErrorScanBytes {
			candidate = candidate[:maxStructuredErrorScanBytes]
		}
		decoder := json.NewDecoder(bytes.NewReader(candidate))
		var object map[string]any
		if err := decoder.Decode(&object); err != nil {
			offset = start + 1
			continue
		}
		if raw, ok := JSONValue(object, "/error/message"); ok {
			if text, ok := raw.(string); ok {
				if message := trustedCLIMessage(text); message != "" {
					return message
				}
			}
		}
		consumed := int(decoder.InputOffset())
		if consumed <= 0 {
			consumed = 1
		}
		offset = start + consumed
	}
	return ""
}

// trustedCLIMessage normalizes whitespace and control characters, then returns
// the message only when it exactly matches the reviewed allowlist. Everything
// else fails closed to the generic operation error.
func trustedCLIMessage(text string) string {
	message := strings.Join(strings.FieldsFunc(text, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r) || unicode.Is(unicode.Cf, r)
	}), " ")
	if len([]rune(message)) > maxTrustedCLIMessageRunes {
		return ""
	}
	if _, ok := trustedCLIErrorMessages[message]; !ok {
		return ""
	}
	return message
}

type ProcessRef struct {
	PID     int    `json:"pid"`
	Started string `json:"started"`
}
type Runner func(context.Context, Client, io.Reader, ...string) ([]byte, error)

type Client struct {
	Runner               Runner
	Executable           string
	ConfigDir            string
	OperationID          string
	Process              func(ProcessRef) error
	URL                  func(string)
	GitHubUserCode       func(string)
	Env                  map[string]string
	ExcludeEnv           func(string) bool
	AuthorizationDomains []string
}

func (c Client) Environment() []string {
	result := make([]string, 0, len(os.Environ())+len(c.Env)+1)
	for _, item := range os.Environ() {
		key, _, ok := strings.Cut(item, "=")
		_, overridden := c.Env[key]
		if ok && !overridden && (c.ExcludeEnv == nil || !c.ExcludeEnv(key)) && key != "CSGCLAW_CLI_OPERATION" {
			result = append(result, item)
		}
	}
	for key, value := range c.Env {
		result = append(result, key+"="+value)
	}
	return append(result, "CSGCLAW_CLI_OPERATION="+c.OperationID)
}

var urlPattern = regexp.MustCompile(`https://[^\s<>"'\x1b]+`)

func AllowedAuthorizationURL(raw string, domains []string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Port() != "" {
		return false
	}
	host := strings.ToLower(u.Hostname())
	for _, domain := range domains {
		if host == domain || strings.HasSuffix(host, "."+domain) {
			return true
		}
	}
	return false
}

var githubCodePattern = regexp.MustCompile(`(?m)^! First copy your one-time code: ([A-Z0-9]{4}-[A-Z0-9]{4})\r?$`)

type commandOutput struct {
	githubUserCode func(string)
	mu             sync.Mutex
	data           bytes.Buffer
	domains        []string
	notify         func(string)
	seen           map[string]bool
}

func (w *commandOutput) Write(data []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.data.Len()+len(data) > 1<<20 {
		return 0, errors.New("CLI output exceeded limit")
	}
	_, _ = w.data.Write(data)
	if w.githubUserCode != nil {
		if match := githubCodePattern.FindSubmatch(w.data.Bytes()); match != nil {
			w.githubUserCode(string(match[1]))
			w.githubUserCode = nil
		}
	}
	if w.notify != nil {
		for _, raw := range urlPattern.FindAllString(w.data.String(), -1) {
			raw = strings.TrimRight(raw, ".,);]")
			if AllowedAuthorizationURL(raw, w.domains) && !w.seen[raw] {
				if w.seen == nil {
					w.seen = make(map[string]bool)
				}
				w.seen[raw] = true
				w.notify(raw)
			}
		}
	}
	return len(data), nil
}
func (c Client) Run(ctx context.Context, input io.Reader, args ...string) ([]byte, error) {
	if c.Runner != nil {
		return c.Runner(ctx, c, input, args...)
	}
	if err := os.MkdirAll(c.ConfigDir, 0700); err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, c.Executable, args...)
	cmd.Env = c.Environment()
	cmd.Dir = c.ConfigDir
	cmd.Stdin = input
	configureCommand(cmd)
	output := &commandOutput{githubUserCode: c.GitHubUserCode, notify: c.URL, domains: c.AuthorizationDomains}
	cmd.Stdout = output
	cmd.Stderr = output
	cmd.WaitDelay = 2 * time.Second
	cmd.Cancel = func() error { return stopCommand(cmd.Process.Pid) }
	if err := processgroup.Start(cmd); err != nil {
		return nil, errors.New("could not start CLI")
	}
	ref := ProcessRef{PID: cmd.Process.Pid, Started: processStarted(cmd.Process.Pid)}
	if c.Process != nil {
		if err := c.Process(ref); err != nil {
			_ = stopCommand(ref.PID)
			_ = cmd.Wait()
			return nil, err
		}
	}
	err := cmd.Wait()
	cleanupErr := stopCommand(ref.PID)
	if cleanupErr != nil {
		return nil, cleanupErr
	}
	if c.Process != nil {
		if saveErr := c.Process(ProcessRef{}); saveErr != nil {
			return nil, saveErr
		}
	}
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return output.data.Bytes(), OperationFailure(output.data.Bytes())
	}
	return output.data.Bytes(), nil
}
func AtomicWrite(filename string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(filename), 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(filename), ".cli-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err := f.Chmod(0600); err != nil {
		f.Close()
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), filename)
}
