package driveworkspace

import (
	"errors"
	"net"
	"net/url"
	"os"
	"strings"

	"csgclaw/internal/auth"

	"golang.org/x/net/idna"
)

var ErrServiceUnavailable = errors.New("drive_service_unavailable")

type endpoints struct {
	HubName string
	IAM     string
	S3      string
}

// Keep existing workspace paths. New sites use the full hostname so sites
// with the same first DNS label have separate mount directories.
var legacyMountNames = map[string]string{
	auth.DefaultOpenCSGBaseURL: "hub",
	auth.StageOpenCSGBaseURL:   "opencsg-stg",
	auth.QACSGHubBaseURL:       "qa",
}

var driveURLs = func(host string) (iam, s3 string) {
	return "https://drive-iam." + host, "https://drive." + host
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
	if owner := strings.TrimSpace(os.Getenv("CSGHUB_USER_UUID")); owner != "" && owner != record.Account.UserUUID {
		return Session{}, ErrDriveDenied
	}
	session, err := sessionForAccount(record.Account)
	if err != nil {
		return session, err
	}
	session.accessKey = record.Tokens.AccessToken
	return session, nil
}

func sessionForAccount(account auth.Account) (Session, error) {
	site := strings.TrimRight(strings.TrimSpace(account.OpenCSGBaseURL), "/")
	hub := strings.TrimRight(strings.TrimSpace(account.BaseURL), "/")
	if site == "" && hub != "" {
		// Older logins only recorded the Hub. Recover the public site for
		// accounts that already supported Drive.
		site = auth.EnvironmentForHubBaseURL(hub).OpenCSGBaseURL
		if legacyMountNames[site] == "" {
			return Session{}, ErrServiceUnavailable
		}
	}
	u, err := url.Parse(site)
	if err != nil || u.Scheme != "https" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return Session{}, ErrServiceUnavailable
	}
	host, err := idna.Registration.ToASCII(strings.ToLower(strings.TrimSuffix(u.Hostname(), ".")))
	if err != nil || !strings.Contains(host, ".") || net.ParseIP(host) != nil {
		return Session{}, ErrServiceUnavailable
	}
	// The personal access key belongs to the signed-in Hub. Only a managed
	// token login can supply a separate internal Hub address.
	if hub != "" && account.LoginMethod != auth.LoginMethodToken && !strings.EqualFold(hub, auth.EnvironmentForOpenCSGBaseURL(site).CSGHubBaseURL) {
		return Session{}, ErrServiceUnavailable
	}
	name := legacyMountNames["https://"+host]
	if name == "" {
		name = host
	}
	iam, s3 := driveURLs(host)
	return Session{account: account, endpoints: endpoints{HubName: name, IAM: iam, S3: s3}}, nil
}
