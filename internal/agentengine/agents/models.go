package agents

import (
	"csgclaw/internal/config"
	"sync"
)

// ModelConfiguration resolves desired model profiles and provider credentials.
// It reads Repository snapshots but never starts or controls a Runtime.
type ModelConfiguration struct {
	*Repository
	model            config.ModelConfig
	llm              config.LLMConfig
	catalogMu        sync.RWMutex
	onMetadataChange func([]string)
}

// catalog returns the current LLM catalog. Writers publish a fresh config whose
// maps are never mutated afterwards, so the returned value and its maps stay
// readable after the lock is released. Reads that can overlap a provider
// refresh must use this snapshot instead of touching s.llm directly.
func (s *ModelConfiguration) catalog() config.LLMConfig {
	if s == nil {
		return config.LLMConfig{}
	}
	s.catalogMu.RLock()
	defer s.catalogMu.RUnlock()
	return s.llm
}

func (s *Controller) Models() *ModelConfiguration {
	if s == nil {
		return nil
	}
	s.bindResources()
	return &s.ModelConfiguration
}
