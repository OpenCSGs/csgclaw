package driveworkspace

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"csgclaw/internal/auth"
)

var (
	ErrLoginRequired  = errors.New("drive_login_required")
	ErrAccountChanged = errors.New("drive_account_changed")
	ErrDriveDenied    = errors.New("drive_access_denied")
)

type PersonalDrive struct {
	ID        string   `json:"drive_id"`
	LegacyIDs []string `json:"legacy_drive_ids,omitempty"`
	User      string   `json:"user_id"`
	Point     string   `json:"mount_point"`
	owner     string   // identifies the connection even when multiple sites share a Drive ID
}

// MatchesID accepts saved task bindings for this account from earlier releases.
func (d PersonalDrive) MatchesID(id string) bool {
	return id != "" && (d.ID == id || slices.Contains(d.LegacyIDs, id))
}

func PersonalMountParent() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, "CSGDrive"), nil
}

// PersonalDrive returns the local mount identity and path for this account.
func (s Session) PersonalDrive() (PersonalDrive, error) {
	parent, err := PersonalMountParent()
	if err != nil {
		return PersonalDrive{}, err
	}
	user := s.account.UserID
	if !ValidFilePath(user) || strings.ContainsAny(user, `/:*?"<>|`) || !filepath.IsLocal(user) || strings.HasSuffix(user, ".") || strings.HasSuffix(user, " ") {
		return PersonalDrive{}, ErrFilePath
	}
	if s.endpoints.HubName == "" {
		return PersonalDrive{}, ErrServiceUnavailable
	}
	return PersonalDrive{
		ID:        s.DriveID(),
		owner:     s.accountKey(),
		LegacyIDs: s.legacyDriveIDs(),
		User:      user,
		Point:     filepath.Join(parent, s.endpoints.HubName, user),
	}, nil
}

const personalIDPrefix = "personal-"

// DriveID identifies the user across endpoint changes.
func (s Session) DriveID() string {
	return personalIDPrefix + identityHash(s.account.UserUUID, s.account.UserID)
}

func (s Session) legacyDriveIDs() []string {
	// Earlier tasks included the Hub and IAM URLs. Production used both Hub addresses.
	const previousHub = "https://hub.opencsg.com"
	legacyIAM := "https://drive-iam." + s.endpoints.SiteHost
	legacyID := func(hub string) string {
		return personalIDPrefix + identityHash(hub, s.account.UserUUID, s.account.UserID, legacyIAM)
	}
	if s.account.BaseURL == previousHub || s.account.BaseURL == auth.DefaultOpenCSGBaseURL {
		return []string{legacyID(previousHub), legacyID(auth.DefaultOpenCSGBaseURL)}
	}
	return []string{legacyID(s.account.BaseURL)}
}

// Mounts and temporary credentials are bound to a specific connection.
func (s Session) accountKey() string {
	return identityHash(s.endpoints.HubURL, s.account.UserUUID, s.account.UserID, s.endpoints.SiteHost)
}

func identityHash(fields ...string) string {
	identity, _ := json.Marshal(fields)
	sum := sha256.Sum256(identity)
	return hex.EncodeToString(sum[:])
}

func PersonalTaskDrive() (PersonalDrive, error) {
	return TaskDriveForRequest(context.Background())
}

func TaskDriveForRequest(ctx context.Context) (PersonalDrive, error) {
	session, err := SessionForRequest(ctx)
	if err != nil {
		return PersonalDrive{}, err
	}
	return session.PersonalDrive()
}
