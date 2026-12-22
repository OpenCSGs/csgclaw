package api

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"csgclaw/internal/computeruse"
)

const maxDesktopSteps = 10

type desktopStep struct {
	computeruse.Command
	computeruse.Wait
}

var desktopStepFields = map[string][]string{
	"scroll_until":    {"delta_y", "label"},
	"wait_for":        {"condition", "label", "timeout_ms", "stable_ms", "region"},
	"click":           {"x", "y", "coordinate_space", "ref", "label"},
	"scroll":          {"x", "y", "coordinate_space", "delta_y"},
	"type":            {"text"},
	"key":             {"keys"},
	"observe":         nil,
	"screenshot":      nil,
	"activate_window": nil,
}

func desktopPlanSchema(props map[string]any) {
	props["ref"] = map[string]any{"type": "integer", "minimum": 1, "maximum": 64}
	props["condition"] = map[string]any{"type": "string", "enum": []string{"screen_stable", "screen_changed", "focused", "window_opened", "window_closed", "element_visible", "element_enabled"}}
	props["label"] = map[string]any{"type": "string", "maxLength": 256}
	props["timeout_ms"] = map[string]any{"type": "integer", "minimum": 1, "maximum": 10000}
	props["stable_ms"] = map[string]any{"type": "integer", "minimum": 1, "maximum": 3000}
	props["region"] = map[string]any{"type": "array", "minItems": 4, "maxItems": 4, "items": map[string]any{"type": "integer", "minimum": 0, "maximum": 32768}}
	fields := map[string]any{}
	var actions []string
	for action, keys := range desktopStepFields {
		actions = append(actions, action)
		for _, key := range keys {
			fields[key] = props[key]
		}
	}
	slices.Sort(actions)
	fields["action"] = map[string]any{"type": "string", "enum": actions}
	props["steps"] = map[string]any{"type": "array", "minItems": 1, "maxItems": maxDesktopSteps, "items": map[string]any{"type": "object", "properties": fields, "additionalProperties": false, "required": []string{"action"}}}
}

// Parse every step before the first side effect. A plan stays in one window.
// Coordinates or element handles from the original observation can only be
// used at the start. Later navigation is bound to fresh observations.
func parseDesktopPlan(args map[string]any, base computeruse.Command, windowOnly bool) ([]desktopStep, error) {
	raw, _ := args["steps"].([]any)
	if len(raw) == 0 || len(raw) > maxDesktopSteps || base.WindowID == 0 {
		return nil, errors.New("run requires window_id and one to ten steps")
	}
	steps := make([]desktopStep, len(raw))
	for i, item := range raw {
		fields, _ := item.(map[string]any)
		b, err := json.Marshal(fields)
		if err != nil {
			return nil, err
		}
		step := &steps[i]
		if err = json.Unmarshal(b, step); err != nil {
			return nil, err
		}
		step.WindowID, step.FrameRevision = base.WindowID, base.FrameRevision
		for field := range fields {
			if field != "action" && !slices.Contains(desktopStepFields[step.Action], field) {
				return nil, errors.New("invalid field for run step: " + field)
			}
		}
		switch step.Action {
		case "wait_for":
			if windowOnly && step.Condition == "window_opened" {
				return nil, computeruse.ErrScope
			}
			check := step.Command
			if step.Condition == "screen_changed" && i > 0 {
				prev := steps[i-1]
				if prev.Condition == "window_opened" || prev.Condition == "window_closed" || prev.Action == "activate_window" && base.FrameRevision == 0 {
					return nil, computeruse.ErrFrame
				}
				// Every other preceding step produces a frame or a comparison baseline.
				check.FrameRevision = 1
			}
			if err := step.Wait.Validate(check); err != nil {
				return nil, err
			}
			continue
		case "observe", "screenshot":
			continue
		case "type":
			if i != 0 || strings.TrimSpace(step.Text) == "" || strings.ContainsAny(step.Text, "\r\n\t") {
				return nil, errors.New("type must be first and single line in run")
			}
		case "scroll_until":
			if strings.TrimSpace(step.Label) == "" || step.DeltaY == nil || *step.DeltaY == 0 || *step.DeltaY < -30 || *step.DeltaY > 30 {
				return nil, computeruse.ErrScope
			}
			step.X, step.Y, step.CoordinateSpace = 500, 500, "normalized"
			continue
		case "scroll":
			if step.DeltaY == nil {
				return nil, computeruse.ErrScope
			}
			if fields["x"] == nil && fields["y"] == nil && step.CoordinateSpace == "" {
				step.X, step.Y, step.CoordinateSpace = 500, 500, "normalized"
				break
			}
			fallthrough
		case "click", "activate_window":
			if step.Action == "click" && step.Label != "" {
				if strings.TrimSpace(step.Label) == "" || fields["x"] != nil || fields["y"] != nil || fields["ref"] != nil || step.CoordinateSpace != "" {
					return nil, computeruse.ErrScope
				}
				continue
			}
			if i != 0 {
				return nil, errors.New("only the first step can target the original frame")
			}
			if step.HasPoint() && (fields["x"] == nil || fields["y"] == nil) {
				return nil, computeruse.ErrFrame
			}
			if step.Ref > 0 && (fields["x"] != nil || fields["y"] != nil) {
				return nil, computeruse.ErrFrame
			}
		case "key":
			if len(step.Keys) != 1 {
				return nil, computeruse.ErrScope
			}
			switch step.Keys[0] {
			case "up", "down", "left", "right", "pageup", "pagedown", "tab":
			default:
				return nil, errors.New("run supports only navigation keys")
			}
		default:
			return nil, computeruse.ErrScope
		}
		if err := step.Command.Validate(); err != nil {
			return nil, err
		}
		// A navigation key or centered scroll has no coordinates tied to
		// the previous image, so the executor can acquire its initial frame.
		localFrame := step.Action == "key" || step.Action == "scroll" && fields["x"] == nil
		if step.RequiresFrameRevision() && i == 0 && base.FrameRevision == 0 && !localFrame {
			return nil, computeruse.ErrFrame
		}
	}
	return steps, nil
}

func waitDesktop(ctx context.Context, exec computeruse.Executor, cmd computeruse.Command, w computeruse.Wait) (any, error) {
	result, matched, err := exec.WaitFor(ctx, cmd, w)
	if err != nil {
		return nil, err
	}
	meta := map[string]any{"matched": matched}
	if !matched {
		meta["reason"] = "timeout"
	}
	if result.MatchedWindow != 0 {
		meta["window_id"] = result.MatchedWindow
	}
	if result.FrameRevision == 0 {
		return meta, nil
	}
	return desktopFrameResult(exec, cmd, result, meta)
}

func runDesktopPlan(ctx context.Context, exec computeruse.Executor, steps []desktopStep) (any, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	var frame computeruse.Result
	var err error
	var effects []string
	var followUp computeruse.Command
	meta := map[string]any{"completed_steps": 0}
	for i, step := range steps {
		cmd := step.Command
		switch cmd.Action {
		case "scroll_until":
			cmd.Action = "scroll"
			var reason string
			var scrolls []string
			frame, scrolls, reason, err = exec.ScrollUntil(ctx, cmd, step.Label, frame, maxDesktopSteps-len(effects)-(len(steps)-i-1))
			effects = append(effects, scrolls...)
			if len(effects) > 0 {
				meta["effects"] = effects
			}
			if err == nil {
				followUp = computeruse.Command{}
				meta["matched"] = reason == ""
				if reason != "" {
					meta["reason"], meta["stopped"] = reason, true
					if frame.FrameRevision == 0 {
						return meta, nil
					}
					frame.Unchanged = false
					return desktopFrameResult(exec, cmd, frame, meta)
				}
			}
		case "wait_for":
			if frame.FrameRevision != 0 {
				cmd.FrameRevision = frame.FrameRevision
			}
			if step.Condition == "screen_changed" && followUp.Action != "" && frame.FrameRevision == 0 {
				cmd = followUp
			}
			var matched bool
			frame, matched, err = exec.WaitFor(ctx, cmd, step.Wait)
			followUp = computeruse.Command{}
			if err == nil {
				meta["matched"] = matched
			}
			if err == nil && !matched {
				meta["reason"], meta["stopped"] = "timeout", true
				if frame.FrameRevision != 0 {
					frame.Unchanged = false
					return desktopFrameResult(exec, cmd, frame, meta)
				}
				return meta, nil
			}
		case "observe", "screenshot":
			wantControls := cmd.Action == "observe"
			if frame.FrameRevision != 0 && wantControls == (len(frame.Elements) > 0) {
				break
			}
			if followUp.Action != "" && frame.FrameRevision == 0 {
				followUp.Observe = wantControls
				frame, err = exec.CaptureAfter(ctx, followUp)
			} else {
				cmd.Observe = wantControls
				cmd.Action = "screenshot"
				frame, err = exec.Do(ctx, cmd)
			}
		default:
			if step.Label != "" {
				if len(frame.Elements) == 0 {
					frame, err = exec.Do(ctx, computeruse.Command{Action: "screenshot", WindowID: cmd.WindowID, Observe: true})
					if err != nil {
						break
					}
				}
				cmd.Ref = desktopNavigationRef(frame.Elements, step.Label)
				if cmd.Ref == 0 {
					meta["stopped"], meta["reason"] = true, "no_unique_navigation_control"
					frame.Unchanged = false
					return desktopFrameResult(exec, cmd, frame, meta)
				}
				cmd.FrameRevision = frame.FrameRevision
			} else if i > 0 || cmd.FrameRevision == 0 && cmd.RequiresFrameRevision() {
				if frame.FrameRevision == 0 {
					frame, err = exec.Do(ctx, computeruse.Command{Action: "screenshot", WindowID: cmd.WindowID})
					if err != nil {
						break
					}
				}
				cmd.FrameRevision = frame.FrameRevision
			}
			var action computeruse.Result
			action, err = exec.Do(ctx, cmd)
			if err != nil {
				break
			}
			effect := desktopEffect(action)
			effects = append(effects, effect)
			meta["effects"] = effects
			meta["completed_steps"] = i + 1
			if effect == "partial" {
				meta["stopped"] = true
				meta["next"] = "Inspect partial input before continuing."
				return meta, nil
			}
			followUp = action.FollowUpCapture(cmd)
			followUp.FrameRevision = cmd.FrameRevision
			frame = computeruse.Result{}
			next := ""
			if i+1 < len(steps) {
				next = steps[i+1].Action
			}
			switch next {
			case "", "key", "scroll", "scroll_until", "click":
				followUp.Observe = next == "" || next == "click" || next == "scroll_until"
				frame, err = exec.CaptureAfter(ctx, followUp)
			}
		}
		if err != nil {
			if len(effects) == 0 {
				return nil, err
			}
			meta["stopped"] = true
			meta["next"] = "Inspect the target. Do not replay the plan."
			return meta, nil
		}
		meta["completed_steps"] = i + 1
	}
	if frame.FrameRevision == 0 {
		return meta, nil
	}
	// Intermediate observations stay local. Deliver the final state even when the last two samples matched.
	frame.Unchanged = false
	return desktopFrameResult(exec, steps[0].Command, frame, meta)
}

func desktopEffect(result computeruse.Result) string {
	if result.Effect == "" {
		return "dispatched"
	}
	return result.Effect
}

// After the initial observation only re-resolve unambiguous navigation
// controls. Never infer a submit button, link or arbitrary coordinate.
func desktopNavigationRef(elements []computeruse.Element, label string) int {
	ref := 0
	for _, e := range elements {
		if e.Label != label {
			continue
		}
		if ref != 0 || e.Enabled == nil || !*e.Enabled {
			return 0
		}
		switch strings.TrimPrefix(e.Role, "AX") {
		case "Tab", "TextField", "SearchField", "TextArea", "ComboBox":
			ref = e.Ref
		default:
			return 0
		}
	}
	return ref
}
