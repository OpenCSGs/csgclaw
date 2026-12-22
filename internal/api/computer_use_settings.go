package api

import (
	"context"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"
)

// Identify common macOS hosts without exposing arbitrary environment values to the browser.
func desktopPermissionHost() string {
	if self, err := os.Executable(); err == nil && strings.Contains(self, ".app/Contents/Resources/backend/") {
		return "CSGClaw"
	}
	switch os.Getenv("TERM_PROGRAM") {
	case "iTerm.app":
		return "iTerm2"
	case "Apple_Terminal":
		return "Terminal"
	case "vscode":
		return "Visual Studio Code"
	case "WarpTerminal":
		return "Warp"
	case "WezTerm":
		return "WezTerm"
	case "ghostty":
		return "Ghostty"
	}
	return ""
}

func desktopSettingsURL(action string) string {
	const privacy = "x-apple.systempreferences:com.apple.preference.security?"
	switch action {
	case "open_screen_settings":
		return privacy + "Privacy_ScreenCapture"
	case "open_input_settings":
		return privacy + "Privacy_Accessibility"
	}
	return ""
}

func (h *Handler) localDesktopOperator(r *http.Request) bool {
	return runtime.GOOS == "darwin" && localWorkspaceClient(r) && h.localManagementRequestAllowed(r) &&
		r.Header.Get("Forwarded") == "" && r.Header.Get("X-Forwarded-For") == "" && r.Header.Get("X-Forwarded-Host") == ""
}

// Settings are a local operator action, never forwarded to the agent or driver.
func (h *Handler) desktopSettings(w http.ResponseWriter, r *http.Request, action string) {
	local := h.localDesktopOperator(r)
	if action == "permission_help" {
		host := ""
		if local {
			host = desktopPermissionHost()
		}
		writeJSON(w, 200, map[string]any{"can_open": local, "host": host})
		return
	}
	url := desktopSettingsURL(action)
	if !local || url == "" {
		writeCodedAPIError(w, 403, "desktop_access_denied", "Open Settings on the Mac running CSGClaw")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	if err := exec.CommandContext(ctx, "/usr/bin/open", url).Run(); err != nil {
		writeCodedAPIError(w, 422, "desktop_settings_failed", "Open Privacy & Security manually")
		return
	}
	writeJSON(w, 200, map[string]bool{"opened": true})
}
