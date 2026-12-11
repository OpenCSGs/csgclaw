package driveworkspace

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
)

var (
	ErrLoginRequired  = errors.New("drive_login_required")
	ErrAccountChanged = errors.New("drive_account_changed")
	ErrDriveDenied    = errors.New("drive_access_denied")
)

type PersonalDrive struct {
	ID    string `json:"drive_id"`
	User  string `json:"user_id"`
	Point string `json:"mount_point"`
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
	key := s.accountKey()
	return PersonalDrive{ID: personalIDPrefix + key, User: s.account.UserID, Point: filepath.Join(parent, key[:24])}, nil
}

const personalIDPrefix = "personal-"

func (s Session) driveID() string { return personalIDPrefix + s.accountKey() }

func (s Session) accountKey() string {
	identity, _ := json.Marshal([]string{s.account.BaseURL, s.account.UserUUID, s.account.UserID, s.endpoints.IAM})
	sum := sha256.Sum256(identity)
	return hex.EncodeToString(sum[:])
}

func PersonalTaskDrive() (PersonalDrive, error) {
	session, err := CurrentSession()
	if err != nil {
		return PersonalDrive{}, err
	}
	return session.PersonalDrive()
}
