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

func (s driveSession) personalDrive() (PersonalDrive, error) {
	parent, err := PersonalMountParent()
	if err != nil {
		return PersonalDrive{}, err
	}
	key := s.accountKey()
	return PersonalDrive{ID: personalIDPrefix + key, User: s.UserID, Point: filepath.Join(parent, key[:24])}, nil
}

const personalIDPrefix = "personal-"

func (s driveSession) driveID() string { return personalIDPrefix + s.accountKey() }

func (s driveSession) accountKey() string {
	identity, _ := json.Marshal([]string{s.BaseURL, s.UserUUID, s.UserID, s.IAM})
	sum := sha256.Sum256(identity)
	return hex.EncodeToString(sum[:])
}

func PersonalTaskDrive() (PersonalDrive, error) {
	session, err := currentSession()
	if err != nil {
		return PersonalDrive{}, err
	}
	return session.personalDrive()
}
