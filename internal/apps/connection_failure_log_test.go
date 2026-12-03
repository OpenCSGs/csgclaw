package apps

import (
	"bytes"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"
)

func TestMCPConnectionFailureLogRepeatsAtIntervalWithCount(t *testing.T) {
	now := time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC)
	previousLimiter := mcpFailureLogs
	mcpFailureLogs = newFailureLogLimiter(10*time.Minute, func() time.Time { return now })
	var output bytes.Buffer
	previousLogger := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&output, nil)))
	t.Cleanup(func() {
		mcpFailureLogs = previousLimiter
		slog.SetDefault(previousLogger)
	})
	config := Config{URL: "https://mcp.example/mcp", Transport: "http"}
	fail := func(agentID, stage string) {
		logMCPConnectionFailure(stage, agentID, "gitlab", config, Credentials{}, errors.New("dial failed"), nil)
	}
	lines := func() []string {
		return strings.FieldsFunc(output.String(), func(r rune) bool { return r == '\n' })
	}

	fail("agent-a", "build_transport")
	fail("agent-a", "build_transport")
	fail("agent-a", "build_transport")
	fail("agent-b", "build_transport")
	fail("agent-a", "platform_auth")
	if got := lines(); len(got) != 3 || strings.Contains(output.String(), "repeated=") {
		t.Fatalf("first failures per Agent and stage should log once each, got:\n%s", output.String())
	}

	now = now.Add(10 * time.Minute)
	output.Reset()
	fail("agent-a", "build_transport")
	if got := lines(); len(got) != 1 || !strings.Contains(got[0], "repeated=2") {
		t.Fatalf("interval log should report skipped failures, got:\n%s", output.String())
	}

	output.Reset()
	mcpFailureLogs.reset(mcpFailureLogOwner("agent-a", "gitlab"))
	fail("agent-a", "build_transport")
	if got := lines(); len(got) != 1 || strings.Contains(got[0], "repeated=") {
		t.Fatalf("failure after recovery should log immediately, got:\n%s", output.String())
	}
}
