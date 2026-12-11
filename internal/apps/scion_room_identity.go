package apps

import "time"

// ScionRoomIdentity belongs to the private Scion account resource. Room
// membership may change while the identity and its attribution are retained.
type ScionRoomIdentity struct {
	Subject    string    `json:"subject"`
	Owner      string    `json:"owner"`
	AgentID    string    `json:"agent_id"`
	Repository string    `json:"repository"`
	MaxAction  string    `json:"max_action,omitempty"`
	ExpiresAt  time.Time `json:"expires_at"`
	Token      string    `json:"token,omitempty"`
	Revoked    bool      `json:"revoked,omitempty"`
}

func (ScionRoomIdentity) String() string { return "[redacted]" }

func (s *Service) ScionRoomIdentities(resourceID string) []ScionRoomIdentity {
	s.mu.Lock()
	defer s.mu.Unlock()
	e := s.entries[resourceID]
	if e == nil {
		return nil
	}
	identities := make([]ScionRoomIdentity, 0, len(e.record.ScionRoomIdentities))
	for _, identity := range e.record.ScionRoomIdentities {
		identities = append(identities, identity)
	}
	return identities
}

func (s *Service) SaveScionRoomIdentity(resourceID string, identity ScionRoomIdentity) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, err := s.findLocked("", resourceID)
	if err != nil || e.record.AppID != scionAppID || e.record.Kind != KindCLI || e.record.ScionAgent != "" {
		return ErrNotFound
	}
	next := copyJSON(e.record)
	if next.ScionRoomIdentities == nil {
		next.ScionRoomIdentities = make(map[string]ScionRoomIdentity)
	}
	next.ScionRoomIdentities[identity.Subject] = identity
	if err := s.persistLocked(resourceID, &next); err != nil {
		return err
	}
	e.record = next
	return nil
}
