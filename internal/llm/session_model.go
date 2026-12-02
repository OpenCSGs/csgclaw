package llm

import (
	"context"
	"net/http"
	"os"
	"strings"

	agent "csgclaw/internal/agentengine/agents"
	"csgclaw/internal/agentengine/contract"
	"csgclaw/internal/config"
	"csgclaw/internal/modelprovider"
)

type sessionModelKey struct{}

type sessionProfileReader interface {
	ResolvedSessionProfile(string, string, string) (agent.AgentProfile, error)
}

// WithSessionModel carries the verified selection for the active native turn.
func WithSessionModel(ctx context.Context, selection contract.TurnModel) context.Context {
	return context.WithValue(ctx, sessionModelKey{}, selection)
}

// Resolve the header on the outgoing request so stored provider headers stay reusable across models.
func routedAutoProfile(agentID string, profile agent.AgentProfile, override string) (agent.AgentProfile, error) {
	id := override
	if id == "" {
		id = profile.AutoProfile
		// A dedicated instance without a template is served by its Manager.
		if agent.CanonicalID(agentID) == agent.ManagerUserID && profile.ModelProviderID == "remote" &&
			os.Getenv("OPENCSG_SANDBOX_TYPE") == "csgclaw" && os.Getenv("TEMPLATE_ID") == "" {
			if provisioned, ok := os.LookupEnv(config.AutoRoutingProfileEnv); ok {
				if provisioned == "" {
					return profile, nil
				}
				id = provisioned
			}
		}
	}
	if profile.ModelID != modelprovider.OpenCSGAutoModel || !profile.UsesOpenCSGAIGateway() {
		if override != "" {
			return agent.AgentProfile{}, &HTTPError{Status: http.StatusConflict, Message: "Auto routing profile requires the OpenCSG Auto model"}
		}
		return profile, nil
	}
	if id == "" {
		id = "balanced"
	}
	if !config.ValidAutoRoutingProfileID(id) {
		return agent.AgentProfile{}, &HTTPError{Status: http.StatusConflict, Message: "invalid Auto routing profile ID"}
	}
	profile.Headers = autoProfileHeaders(profile.Headers, id)
	return profile, nil
}

func autoProfileHeaders(base map[string]string, profileID string) map[string]string {
	const header = modelprovider.OpenCSGAutoProfileHeader
	headers := make(map[string]string, len(base)+1)
	for key, value := range base {
		if !strings.EqualFold(strings.TrimSpace(key), header) {
			headers[key] = value
		}
	}
	headers[header] = profileID
	return headers
}

func upstreamModelProfile(profile agent.AgentProfile) agent.AgentProfile {
	if tier := modelprovider.OpenCSGAutoProfileForModel(profile.ModelID); tier != "" && profile.UsesOpenCSGAIGateway() {
		profile.ModelID = modelprovider.OpenCSGAutoModel
		profile.Headers = autoProfileHeaders(profile.Headers, tier)
	}
	return profile
}

func applySessionReasoningEffort(ctx context.Context, payload map[string]any, responses bool) {
	selection, ok := ctx.Value(sessionModelKey{}).(contract.TurnModel)
	if !ok {
		return
	}
	if _, task := ctx.Value(taskProfileKey{}).(agent.AgentProfile); task {
		return
	}
	effort := config.NormalizeReasoningEffort(selection.ReasoningEffort)
	delete(payload, "reasoning_effort")
	if !responses {
		if !config.UsesModelReasoningDefault(effort) {
			payload["reasoning_effort"] = effort
		}
		return
	}
	reasoning, _ := payload["reasoning"].(map[string]any)
	if reasoning == nil {
		reasoning = make(map[string]any)
	}
	delete(reasoning, "effort")
	if !config.UsesModelReasoningDefault(effort) {
		reasoning["effort"] = effort
	}
	if len(reasoning) == 0 {
		delete(payload, "reasoning")
	} else {
		payload["reasoning"] = reasoning
	}
}
