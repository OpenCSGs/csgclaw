package computeruse

import (
	"context"
	"errors"
	"fmt"
	"regexp"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

var (
	ErrProtectedPrompt = errors.New("macOS security prompt: no input sent. Wait for the user to handle it. Do not retry or switch input methods")
	ErrUnconfirmed     = errors.New("desktop action outcome unknown; inspect the desktop before retrying")
	driverCode         = regexp.MustCompile("^[a-z][a-z0-9_]{0,63}$")
)

type cuaStatus struct {
	Code      string
	Status    string
	Effect    string
	Activated *bool
	Success   *bool
	OK        *bool
	Refusal   struct{ Code string }
}

func failedStatus(value string) bool {
	switch value {
	case "refused", "failed", "error", "denied", "blocked", "rejected":
		return true
	}
	return false
}

func readStatus(result *mcp.CallToolResult) (cuaStatus, error) {
	var s cuaStatus
	err := cuaDecode(result, &s)
	if s.Refusal.Code != "" {
		s.Code = s.Refusal.Code
	}
	if result.IsError || s.Refusal.Code != "" || failedStatus(s.Status) || failedStatus(s.Effect) ||
		(s.Success != nil && !*s.Success) || (s.OK != nil && !*s.OK) {
		return s, cuaError(s.Code)
	}
	if err != nil {
		return s, ErrUnconfirmed
	}
	return s, nil
}

func actionEffect(name string, result *mcp.CallToolResult) (string, error) {
	s, err := readStatus(result)
	if err != nil {
		return "", err
	}
	if s.Status == "partial" || s.Effect == "partial" {
		return "partial", nil
	}
	if name == "bring_to_front" && s.Activated != nil {
		if !*s.Activated {
			return "", ErrWindowFocus
		}
		if s.Code == "bring_to_front_exact_window_verified" {
			return "verified", nil
		}
	}
	switch s.Effect {
	case "verified", "confirmed":
		return "verified", nil
	case "unverifiable", "dispatched", "sent", "unverified":
		return "dispatched", nil
	case "":
		if s.Status == "activated" || s.Status == "ok" || s.Status == "success" || s.OK != nil || s.Success != nil || name == "clipboard_write" {
			return "dispatched", nil
		}
	}
	return "", ErrUnconfirmed
}

func unknownDriverError(code string) error {
	if driverCode.MatchString(code) {
		return fmt.Errorf("desktop driver rejected operation (%s)", code)
	}
	return errors.New("desktop driver rejected operation")
}

func (d *CuaDriver) checkPermissions(ctx context.Context) error {
	r, err := d.invoke(ctx, "check_permissions", map[string]any{"prompt": false})
	if err != nil {
		return err
	}
	var state struct {
		Screen *bool `json:"screen_recording"`
		Input  *bool `json:"accessibility"`
	}
	if cuaDecode(r, &state) != nil || state.Screen == nil || state.Input == nil {
		return ErrUnconfirmed
	}
	d.input = state.Input
	if !*state.Screen {
		return ErrScreenPermission
	}
	return nil
}
