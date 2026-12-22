package api

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"
)

type workspaceOpenTarget struct {
	ID      string `json:"id"`
	Label   string `json:"label,omitempty"`
	Default bool   `json:"default,omitempty"`
}

// Use Launch Services' ranked associations, including apps outside /Applications.
// Paths are argv values, never interpolated into executable script text.
const macFileApplications = `ObjC.import('AppKit');
function run(argv) {
 const workspace = $.NSWorkspace.sharedWorkspace;
 const url = $.NSURL.fileURLWithPath(argv[0]);
 const apps = workspace.URLsForApplicationsToOpenURL(url);
 const preferred = ObjC.unwrap(workspace.URLForApplicationToOpenURL(url).path);
 const result = [];
 for (let i = 0; i < apps.count; i++) {
  const path = ObjC.unwrap(apps.objectAtIndex(i).path);
  const label = ObjC.unwrap($.NSFileManager.defaultManager.displayNameAtPath(path)).replace(/\.app$/, '');
  result.push({id: 'app:' + path, label: label, default: path === preferred});
 }
 const editor = workspace.URLForApplicationWithBundleIdentifier("com.microsoft.VSCode");
 if (editor && editor.path) {
  const id = "app:" + ObjC.unwrap(editor.path);
  if (!result.some(item => item.id === id)) result.push({id, label: "Visual Studio Code"});
 }
 return JSON.stringify(result);
}`

func associatedWorkspaceApplications(ctx context.Context, path string) []workspaceOpenTarget {
	if runtime.GOOS != "darwin" {
		targets := platformFileApplications(ctx, path)
		if codeExecutable() != "" {
			targets = append(targets, workspaceOpenTarget{ID: "vscode", Label: "Visual Studio Code"})
		}
		return targets
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	data, err := exec.CommandContext(ctx, "/usr/bin/osascript", "-l", "JavaScript", "-e", macFileApplications, path).Output()
	if err != nil {
		return nil
	}
	var apps []workspaceOpenTarget
	if json.Unmarshal(data, &apps) != nil {
		return nil
	}
	return apps
}

// Only advertise a locally installed editor. The client supplies a target ID,
// never an executable name or command line.
func codeExecutable() string {
	switch runtime.GOOS {
	case "linux":
		if command, err := exec.LookPath("code"); err == nil {
			return command
		}
	case "windows":
		for _, base := range []string{filepath.Join(os.Getenv("LOCALAPPDATA"), "Programs"), os.Getenv("ProgramFiles"), os.Getenv("ProgramFiles(x86)")} {
			if !filepath.IsAbs(base) {
				continue
			}
			file := filepath.Join(base, "Microsoft VS Code", "Code.exe")
			if info, err := os.Stat(file); err == nil && info.Mode().IsRegular() {
				return file
			}
		}
	}
	return ""
}
