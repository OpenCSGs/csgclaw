package identity

import (
	"crypto/rand"
	"encoding/hex"
)

// NewID keeps the domain prefix and generates an opaque, path-safe suffix.
// Wall clocks can repeat across concurrent operations and process restarts.
// Callers replaying an external ID must keep that ID instead.
func NewID(prefix string) string {
	var b [12]byte
	rand.Read(b[:])
	return prefix + hex.EncodeToString(b[:])
}
