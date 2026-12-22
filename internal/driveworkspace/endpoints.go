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
	HubName  string
	HubURL   string
	SiteHost string
}

// Keep existing workspace paths. New sites use the full hostname so sites
// with the same first DNS label have separate mount directories.
var legacyMountNames = map[string]string{
	auth.DefaultOpenCSGBaseURL: "hub",
	auth.StageOpenCSGBaseURL:   "opencsg-stg",
	auth.QACSGHubBaseURL:       "qa",
}

func validDriveURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Hostname() != "" &&
		u.User == nil && !u.ForceQuery && u.RawQuery == "" && u.Fragment == ""
}

// Session holds the Drive account and endpoints verified for one operation.
type Session struct {
	account     auth.Account
	accessToken string
	endpoints   endpoints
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
	session.accessToken = record.Tokens.AccessToken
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
	// Managed token logins can use a separate internal Hub API.
	expected := auth.EnvironmentForOpenCSGBaseURL(site).CSGHubBaseURL
	if hub == "" {
		hub = expected
	}
	if !validDriveURL(hub) || (account.LoginMethod != auth.LoginMethodToken && !strings.EqualFold(hub, expected)) {
		return Session{}, ErrServiceUnavailable
	}
	name := legacyMountNames["https://"+host]
	if name == "" {
		name = host
	}
	return Session{account: account, endpoints: endpoints{HubName: name, HubURL: hub, SiteHost: host}}, nil
}
