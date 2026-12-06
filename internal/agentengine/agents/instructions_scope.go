package agents

import (
	"fmt"
	"regexp"
)

// Task-scoped hypotheses belong to the room task body, not to an agent's
// standing instructions. Persisting them here makes every later turn inherit
// assumptions from a task that may already be finished.
var taskScopedInstructionHeading = regexp.MustCompile(`(?mi)^[ \t]*#{1,6}[ \t]*(?:指定假设|任务假设|task[ -]?specific[ \t]+assumptions?|task[ \t]+hypotheses?)[ \t]*$`)

func validatePersistentInstructions(instructions string) error {
	if taskScopedInstructionHeading.MatchString(instructions) {
		return fmt.Errorf("agent instructions describe the standing role only; move task-specific hypotheses into the room task body")
	}
	return nil
}
