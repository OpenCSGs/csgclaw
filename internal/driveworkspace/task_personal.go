package driveworkspace

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"csgclaw/internal/auth"
)

const personalPrefix = "personal-"

func IsPersonalDrive(id string) bool { return strings.HasPrefix(id, personalPrefix) }

func PersonalMountParent() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, "CSGClawDrive"), nil
}

// Personal mounts are stable across sessions and isolated by account and IAM endpoint.
func personalDescriptor(session auth.Record) (SavedResource, error) {
	address, err := DefaultAddress()
	if err != nil {
		return SavedResource{}, err
	}
	parent, err := PersonalMountParent()
	if err != nil {
		return SavedResource{}, err
	}
	acct := session.Account
	identity, _ := json.Marshal([]string{acct.BaseURL, acct.UserUUID, acct.UserID, address})
	sum := sha256.Sum256(identity)
	key := hex.EncodeToString(sum[:])
	return SavedResource{ID: personalPrefix + key, Resource: Resource{
		Site:        acct.BaseURL,
		AccountUUID: acct.UserUUID,
		Connection:  Connection{Address: address, User: acct.UserID, Workspace: acct.UserID},
		Point:       filepath.Join(parent, key[:24]),
	}}, nil
}

func PersonalTaskDrive() (SavedResource, error) {
	session, err := currentSession()
	if err != nil {
		return SavedResource{}, err
	}
	return personalDescriptor(session)
}

func ResolvePersonalTaskDrive(ctx context.Context, id string) (SavedResource, error) {
	session, err := currentSession()
	if err != nil {
		return SavedResource{}, err
	}
	drive, err := personalDescriptor(session)
	if err != nil {
		return SavedResource{}, err
	}
	if drive.ID != id {
		return SavedResource{}, ErrAccountChanged
	}
	a, err := loadIAM(ctx, drive.Address, drive.User, session)
	if err != nil {
		return SavedResource{}, err
	}
	drive.Bucket = a.Bucket
	return drive, nil
}
