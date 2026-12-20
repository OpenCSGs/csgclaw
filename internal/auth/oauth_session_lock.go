package auth

import (
	"context"
	"os"

	"csgclaw/internal/localstore"
)

// Session changes and token rotation may span several root state operations.
// Keep their locks separate from the short read-modify-write lock in localstore.
func (s Store) lockAuth(ctx context.Context, suffix string) (*os.File, error) {
	path, err := s.Path()
	if err != nil {
		return nil, err
	}
	if err := guardLiveStateWrite(path); err != nil {
		return nil, err
	}
	return localstore.LockFile(ctx, path+suffix)
}
