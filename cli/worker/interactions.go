package worker

import (
	"context"
	"crypto/sha256"
	"encoding/json"

	"csgclaw/internal/activity"
	"csgclaw/internal/agentengine/agents"
	"csgclaw/internal/agentengine/contract"
)

func publicInteraction(request contract.InteractionRequest) contract.InteractionRequest {
	switch p := request.Payload.(type) {
	case activity.ActivitySnapshot:
		request.Payload = struct {
			Options []activity.ActionOptionSnapshot `json:"options"`
		}{p.Options}
	case activity.UserInputSnapshot:
		request.Payload = struct {
			Questions []activity.UserInputQuestionSnapshot `json:"questions"`
		}{p.Questions}
	default:
		request.Payload = nil
	}
	return request
}

func (s *executor) interaction(ctx context.Context, f frame) frame {
	out := frame{Type: "interaction.result", Agent: f.Agent, Request: f.Request}
	type result struct {
		Data  any    `json:"data,omitempty"`
		Error string `json:"error,omitempty"`
	}
	reply := func(data any, code string) frame {
		out.Body, _ = json.Marshal(result{Data: data, Error: code})
		return out
	}
	key := f.Run + ":" + f.Interaction
	digest := sha256.Sum256(f.Body)
	if f.Type == "interaction.resolve" {
		if previous, ok := s.answers[key]; ok {
			if previous == digest {
				return reply(nil, "")
			}
			return reply(nil, "interaction_already_resolved")
		}
	}
	s.mu.Lock()
	current := s.active != nil && s.active.request.Run == f.Run && s.active.request.Session == f.Session
	s.mu.Unlock()
	if !current {
		if f.Type == "interaction.list" {
			return reply([]contract.InteractionRequest{}, "")
		}
		return reply(nil, "interaction_gone")
	}
	conversation := s.engine.Conversations(f.Agent)
	binding, ok := s.bindings.Lookup(agents.CanonicalID(f.Agent), f.Session)
	if !ok {
		return reply(nil, "interaction_unavailable")
	}
	conversationKey := contract.ConversationKey(binding.ConversationKey)
	if f.Type == "interaction.list" {
		pending, err := conversation.PendingInteractions(ctx, conversationKey)
		if err != nil {
			return reply(nil, "interaction_unavailable")
		}
		items := make([]contract.InteractionRequest, 0, len(pending))
		for _, p := range pending {
			if !p.Detached {
				items = append(items, publicInteraction(p))
			}
		}
		return reply(items, "")
	}
	var input struct {
		Option  string                                     `json:"option_id"`
		Answers map[string]activity.RequestUserInputAnswer `json:"answers"`
	}
	if json.Unmarshal(f.Body, &input) != nil {
		return reply(nil, "invalid_request")
	}
	resolution := contract.InteractionResolution{
		ConversationKey: conversationKey, InteractionID: f.Interaction, OptionID: input.Option, ResponderID: "agent-control-plane",
	}
	if input.Answers != nil {
		resolution.Answers = make(map[string]contract.InteractionAnswer, len(input.Answers))
		for id, a := range input.Answers {
			if a.Answers == nil {
				return reply(nil, "invalid_request")
			}
			resolution.Answers[id] = contract.InteractionAnswer{Values: a.Answers, Skipped: len(a.Answers) == 0}
		}
	}
	if err := conversation.Resolve(ctx, resolution); err != nil {
		code := string(contract.ErrorCodeOf(err))
		if code == "" {
			code = "interaction_unavailable"
		}
		return reply(nil, code)
	}
	if len(s.answers) >= 256 {
		delete(s.answers, s.answerOrder[0])
		s.answerOrder = s.answerOrder[1:]
	}
	if s.answers == nil {
		s.answers = make(map[string][32]byte)
	}
	s.answers[key] = digest
	s.answerOrder = append(s.answerOrder, key)
	return reply(nil, "")
}
