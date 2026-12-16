package serve

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"csgclaw/internal/config"
	"csgclaw/internal/jsonfile"
)

const (
	diagnosticLogsDir = "diagnostic-logs"
	logIndexName      = "logs.json"
)

type logLocations struct {
	desktopDir string
	daemonLog  string
	foreground bool
}

type desktopLogs struct {
	Directory string `json:"directory"`
	Main      string `json:"main"`
	Backend   string `json:"backend"`
}

type logIndex struct {
	Desktop     *desktopLogs `json:"desktop,omitempty"`
	Server      *serverLogs  `json:"server,omitempty"`
	Diagnostics struct {
		Directory string `json:"directory"`
	} `json:"diagnostics"`
}

type serverLogs struct {
	Mode   string `json:"mode"`
	Log    string `json:"log,omitempty"`
	Output string `json:"output,omitempty"`
}

// All entrypoints hold the same application instance lock after store reset.
// Keep the other launcher's last known locations even after it has exited.
func recordLogLocations(current logLocations) {
	root, err := config.DefaultDir()
	if err == nil {
		err = writeLogIndex(root, current)
	}
	if err != nil {
		slog.Warn("could not update logs.json", "error", err)
	}
}

// Check both the launcher (before opening the log) and the daemon (before
// publishing the index or writing a PID that shutdown will later remove).
func prepareDaemonPaths(logPath, pidPath string) error {
	root, err := config.DefaultDir()
	if err != nil {
		return err
	}
	index := filepath.Join(root, logIndexName)
	outputs := []struct{ flag, path string }{{"--log", logPath}, {"--pid", pidPath}}
	// Creating either parent can make a dangling link in the other path
	// resolve to the index. Finish both directories before checking either path.
	for _, output := range outputs {
		if output.path == "" {
			continue
		}
		if err := os.MkdirAll(daemonOutputDir(output.path), 0o755); err != nil {
			return fmt.Errorf("create directory for %s: %w", output.flag, err)
		}
	}
	for _, output := range outputs {
		if output.path != "" && isLogIndexPath(index, output.path) {
			return fmt.Errorf("%s cannot point to the log index %s", output.flag, index)
		}
	}
	return nil
}

// Split preserves symlink/.. for the filesystem to traverse. Dir and Join
// would remove those two components before the filesystem sees the link.
func daemonOutputDir(path string) string {
	dir, _ := filepath.Split(path)
	if dir == "" {
		return "."
	}
	return dir
}

func isLogIndexPath(index, path string) bool {
	// Existing files may be aliases through either hard links or symlinks.
	if info, err := os.Stat(path); err == nil {
		target, err := os.Stat(index)
		return err == nil && os.SameFile(info, target)
	}
	// Before first launch the index may not exist. Resolve dangling links
	// and compare the parent directories by identity, including aliases.
	for range 40 {
		dest, err := os.Readlink(path)
		if err != nil {
			break
		}
		if !filepath.IsAbs(dest) {
			parent, _ := filepath.Split(path)
			dest = parent + dest
		}
		path = dest
	}
	name := filepath.Base(path)
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		name = strings.ToLower(name)
	}
	if name != logIndexName {
		return false
	}
	dir, err := os.Stat(daemonOutputDir(path))
	root, rootErr := os.Stat(daemonOutputDir(index))
	return err == nil && rootErr == nil && os.SameFile(dir, root)
}

func writeLogIndex(root string, current logLocations) error {
	path := filepath.Join(root, logIndexName)
	var index logIndex
	info, err := os.Lstat(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		return err
	case !info.Mode().IsRegular():
		return fmt.Errorf("%s is not a regular file", path)
	default:
		if current.daemonLog != "" && isLogIndexPath(path, current.daemonLog) {
			return errors.New("daemon log and index paths coincide")
		}
		// A historical --log file can be arbitrarily large. A path-only
		// index fits comfortably within this limit even with long paths.
		if info.Size() > 1<<20 {
			return fmt.Errorf("preserving oversized file at %s", path)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		// Every index we publish includes this directory. Never replace
		// unrelated JSON, multiple log records, or a damaged file.
		data = jsonfile.TrimUTF8BOM(data)
		decoder := json.NewDecoder(bytes.NewReader(data))
		decoder.DisallowUnknownFields()
		if !json.Valid(data) || decoder.Decode(&index) != nil || index.Diagnostics.Directory != filepath.Join(root, diagnosticLogsDir) {
			return fmt.Errorf("preserving unrecognized file at %s", path)
		}
	}

	index.Diagnostics.Directory = filepath.Join(root, diagnosticLogsDir)
	switch {
	case filepath.IsAbs(current.desktopDir):
		dir := current.desktopDir
		index.Desktop = &desktopLogs{dir, filepath.Join(dir, "main.log"), filepath.Join(dir, "backend.log")}
	case current.foreground:
		index.Server = &serverLogs{Mode: "foreground", Output: "stdout/stderr"}
	case current.daemonLog != "":
		// The launcher has already opened the log. On Unix, resolve links
		// before Abs can collapse a parent traversal across a symlink.
		logPath := current.daemonLog
		if runtime.GOOS != "windows" && strings.Contains(logPath, "../") {
			logPath, err = filepath.EvalSymlinks(logPath)
			if err != nil {
				return err
			}
		}
		logPath, err = filepath.Abs(logPath)
		if err != nil {
			return err
		}
		index.Server = &serverLogs{Mode: "daemon", Log: logPath}
	}

	data, err := json.MarshalIndent(index, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(root, ".logs-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(append(data, '\n'))
	closeErr := tmp.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(tmp.Name(), path)
}
