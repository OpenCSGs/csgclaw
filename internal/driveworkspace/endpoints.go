package driveworkspace

import (
	"errors"
	"strings"

	"csgclaw/internal/auth"
)

var ErrServiceUnavailable = errors.New("drive_service_unavailable")

type endpoints struct {
	IAM string
	S3  string
}

var endpointsBySite = map[string]endpoints{
	auth.StageCSGHubBaseURL: {IAM: "http://39.96.215.211:82", S3: "http://39.96.215.211:81"},
}

type driveSession struct {
	auth.Account
	accessKey string
	endpoints
}

func currentSession() (driveSession, error) {
	store, err := auth.DefaultStore()
	if err != nil {
		return driveSession{}, err
	}
	record, found, err := store.Load()
	if err != nil {
		return driveSession{}, err
	}
	if !found || !record.Status().Authenticated || record.Account.UserUUID == "" {
		return driveSession{}, ErrLoginRequired
	}
	session, err := sessionForAccount(record.Account)
	if err != nil {
		return session, err
	}
	session.accessKey = record.Tokens.AccessToken
	return session, nil
}

func sessionForAccount(account auth.Account) (driveSession, error) {
	service, ok := endpointsBySite[strings.TrimRight(account.BaseURL, "/")]
	if !ok {
		return driveSession{}, ErrServiceUnavailable
	}
	return driveSession{Account: account, endpoints: service}, nil
}

func CheckAvailability() error {
	_, err := currentSession()
	return err
}
