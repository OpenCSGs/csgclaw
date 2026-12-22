package computeruse

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"time"
)

// Resolve only the window owner's PID. Never treat a title, app display name
// or a caller-supplied bundle identifier as proof of identity.
func applicationID(ctx context.Context, pid uint32) string {
	if runtime.GOOS != "darwin" || pid == 0 {
		return ""
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	const lookup = `ObjC.import('AppKit')
 function run(argv) {
 const app = $.NSRunningApplication.runningApplicationWithProcessIdentifier(Number(argv[0]))
 return JSON.stringify([ObjC.unwrap(app.bundleIdentifier), ObjC.unwrap(app.executableURL.path)])
 }`
	out, err := exec.CommandContext(ctx, "/usr/bin/osascript", "-l", "JavaScript", "-e", lookup, strconv.FormatUint(uint64(pid), 10)).Output()
	var id [2]string
	if err != nil || json.Unmarshal(out, &id) != nil || !filepath.IsAbs(id[1]) {
		return ""
	}
	path, err := filepath.EvalSymlinks(id[1])
	if err != nil {
		return ""
	}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode()&0111 == 0 {
		return ""
	}
	// Require fresh consent after executable replacement or update.
	return fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("%s\x00%s\x00%d:%d", id[0], path, info.Size(), info.ModTime().UnixNano()))))
}

// Grant is internal to the operator and never decoded from an MCP command.
type Grant struct {
	ExpectedApp string
	verified    bool
	WindowKey   string
	Agent       string
	Remember    bool
	Application string
}

// BindApplication is called by the driver before taking the first screenshot.
// The expected identity alone must never count as a verified match.
func (c Command) BindApplication(name, identity string) error {
	if c.grant == nil || !c.grant.Remember {
		return nil
	}
	if name == "" || identity == "" || (c.grant.Application != "" && c.grant.Application != identity) {
		return ErrWindowGone
	}
	*c.appName = name
	c.grant.Application = identity
	c.grant.verified = true
	return nil
}

// Window titles may contain private document names. Keep only a comparison key.
func WindowKey(title string) string {
	if title == "" {
		return ""
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(title)))
}
