package driveworkspace

import (
	"context"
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
	auth.StageCSGHubBaseURL: {
		IAM: "https://drive-iam.opencsg-stg.com",
		S3:  "https://drive.opencsg-stg.com",
	},
}

// Session holds the Drive account and endpoints verified for one operation.
type Session struct {
	account   auth.Account
	accessKey string
	endpoints endpoints
}

// CurrentSession loads the signed-in account for a supported Drive environment.
func CurrentSession() (Session, error) {
	store, err := auth.DefaultStore()
	if err != nil {
		return Session{}, err
	}
	record, found, err := store.Load()
	if err != nil {
		return Session{}, err
	}
	if !found || !record.Status().Authenticated || record.Account.UserUUID == "" {
		return Session{}, ErrLoginRequired
	}
	session, err := sessionForAccount(record.Account)
	if err != nil {
		return session, err
	}
	session.accessKey = record.Tokens.AccessToken
	return session, nil
}

// MatchesHubCaller verifies the visitor against both the provisioned owner and the signed-in Drive account.
func (s Session) MatchesHubCaller(ctx context.Context, ownerUUID, token string) bool {
	return ownerUUID != "" && ownerUUID == s.account.UserUUID && auth.Default().AccountTokenMatches(ctx, s.account, token)
}

func sessionForAccount(account auth.Account) (Session, error) {
	service, ok := endpointsBySite[strings.TrimRight(account.BaseURL, "/")]
	if !ok {
		return Session{}, ErrServiceUnavailable
	}
	return Session{account: account, endpoints: service}, nil
}
