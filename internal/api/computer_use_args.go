package api

import "errors"

// Normalize only unambiguous aliases before the strict tool schema runs.
// A desktop observation never publishes an attachment to the chat.
func normalizeDesktopArgs(args map[string]any) error {
	if v, ok := args["send_to_chat"]; ok {
		if (args["action"] != "screenshot" && args["action"] != "observe") || (v != false && v != "false") {
			return errors.New("computer_use cannot send images to chat; omit send_to_chat for private observation")
		}
		delete(args, "send_to_chat")
	}
	if err := normalizeDesktopStep(args); err != nil {
		return err
	}
	if steps, ok := args["steps"].([]any); ok {
		for _, raw := range steps {
			step, _ := raw.(map[string]any)
			if err := normalizeDesktopStep(step); err != nil {
				return err
			}
		}
	}
	return nil
}

func normalizeDesktopStep(args map[string]any) error {
	if v, ok := args["key"]; ok {
		key, valid := v.(string)
		_, both := args["keys"]
		if args["action"] != "key" || both || !valid || key == "" {
			return errors.New("use keys as an array of key names, without key")
		}
		args["keys"] = []any{key}
		delete(args, "key")
	}
	if ms, ok := args["timeout_ms"].(float64); ok && (ms < 1 || ms > 10000) {
		return errors.New("timeout_ms must be between 1 and 10000")
	}
	return nil
}
