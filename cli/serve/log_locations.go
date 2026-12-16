package serve

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"

	"csgclaw/internal/config"
	"csgclaw/internal/jsonfile"
)

const diagnosticLogsDir = "diagnostic-logs"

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

func writeLogIndex(root string, current logLocations) error {
	path := filepath.Join(root, "logs.json")
	var index logIndex
	info, err := os.Lstat(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		return err
	case !info.Mode().IsRegular():
		return fmt.Errorf("%s is not a regular file", path)
	default:
		if current.daemonLog != "" {
			if logInfo, err := os.Stat(current.daemonLog); err == nil && os.SameFile(info, logInfo) {
				return errors.New("daemon log and index paths coincide")
			}
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if json.Unmarshal(jsonfile.TrimUTF8BOM(data), &index) != nil {
			// The index is derived data. Rebuild it after a truncated or invalid file.
			index = logIndex{}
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
		logPath, err := filepath.Abs(current.daemonLog)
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
