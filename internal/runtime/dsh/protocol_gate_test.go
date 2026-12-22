package dsh

import (
	"strings"
	"testing"

	"csgclaw/internal/modelpreset"
	agentruntime "csgclaw/internal/runtime"
)

func TestEnsureModelProtocolSupportedRejectsUnresolvableVersion(t *testing.T) {
	profile := agentruntime.RuntimeProfileConfig{ModelID: "mock-model", APIProtocol: modelpreset.Responses}
	for _, version := range []string{"", "not-a-version", "unknown"} {
		if err := ensureModelProtocolSupported(profile, version); err == nil {
			t.Fatalf("version %q with responses protocol was accepted", version)
		} else if !strings.Contains(err.Error(), "cannot determine the installed DeepSeek Harness version") {
			t.Fatalf("error = %v; want readable version diagnostics", err)
		}
	}
}

func TestEnsureModelProtocolSupportedKeepsLegacyAndOtherProtocols(t *testing.T) {
	legacy := agentruntime.RuntimeProfileConfig{ModelID: "mock-model", APIProtocol: modelpreset.Responses}
	if err := ensureModelProtocolSupported(legacy, "0.1.6"); err != nil {
		t.Fatalf("legacy generation rejected: %v", err)
	}
	for _, protocol := range []string{modelpreset.ChatCompletions, modelpreset.AnthropicMessages, ""} {
		if err := ensureModelProtocolSupported(agentruntime.RuntimeProfileConfig{ModelID: "mock-model", APIProtocol: protocol}, "0.3.0"); err != nil {
			t.Fatalf("protocol %q rejected: %v", protocol, err)
		}
	}
}

func TestEnsureModelProtocolSupportedRejectsResponsesForModernGeneration(t *testing.T) {
	err := ensureModelProtocolSupported(agentruntime.RuntimeProfileConfig{ModelID: "mock-model", APIProtocol: modelpreset.Responses}, "0.3.0-rc.1")
	if err == nil || !strings.Contains(err.Error(), "cannot use the \"responses\" protocol") {
		t.Fatalf("error = %v", err)
	}
}
