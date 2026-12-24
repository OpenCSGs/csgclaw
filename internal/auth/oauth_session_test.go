package auth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func testOAuthGrant(hub string) Record {
	return Record{
		Account: Account{LoginMethod: LoginMethodOAuth, BaseURL: hub, UserID: "alice", UserUUID: "alice-id", LoggedInAt: time.Now().UTC()},
		Tokens:  Tokens{AccessToken: "old-access"},
		OAuth: &OAuthSession{
			ID: "grant", Issuer: hub, ClientID: "claw",
			TokenEndpoint: hub + "/token", RevocationEndpoint: hub + "/revoke",
			RefreshToken: "old-refresh", ExpiresAt: time.Now().Add(15 * time.Second),
		},
	}
}

const testRotatedToken = `{"token_type":"Bearer","access_token":"new-access","refresh_token":"new-refresh","expires_in":1800}`

func TestOAuthSessionRotatesOnceAcrossStoreHandles(t *testing.T) {
	for _, filename := range []string{"state.json", "auth.json"} {
		t.Run(filename, func(t *testing.T) {
			var count atomic.Int32
			hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				count.Add(1)
				if r.Method != "POST" || r.URL.Path != "/token" || r.Header.Get("Authorization") != "" || r.PostFormValue("grant_type") != "refresh_token" ||
					r.PostFormValue("refresh_token") != "old-refresh" || r.PostFormValue("client_id") != "claw" || r.PostForm.Has("client_secret") {
					t.Error("incorrect public client token request")
				}
				w.Header().Set("Content-Type", "application/json")
				fmt.Fprint(w, testRotatedToken)
			}))
			defer hub.Close()
			path := filepath.Join(t.TempDir(), filename)
			store := NewStore(path)
			original := testOAuthGrant(hub.URL)
			if err := store.save(original, &CSGHubProviderCredentials{AIGatewayBaseURL: hub.URL + "/aigateway/v1"}); err != nil {
				t.Fatal(err)
			}
			var wg sync.WaitGroup
			for i := range 10 {
				wg.Go(func() {
					rejected := ""
					if i%2 == 1 {
						rejected = original.Tokens.AccessToken
					}
					record, ok, err := NewStore(path).ValidRecord(t.Context(), hub.Client(), rejected)
					if err != nil || !ok || !record.SameLogin(original) || record.Tokens.AccessToken != "new-access" || record.OAuth.RefreshToken != "new-refresh" ||
						time.Until(record.OAuth.ExpiresAt) < 29*time.Minute {
						t.Errorf("unexpected rotation result, found=%v error=%v", ok, err)
					}
				})
			}
			wg.Wait()
			if count.Load() != 1 {
				t.Fatalf("got %d refreshes", count.Load())
			}
			st, err := store.Status()
			if err != nil || !st.Authenticated || st.AIGatewayBaseURL != hub.URL+"/aigateway/v1" {
				t.Fatalf("status after rotation = %+v, %v", st, err)
			}
			data, err := json.Marshal(st)
			if err != nil || strings.Contains(string(data), "new-") || strings.Contains(string(data), "grant") {
				t.Error("public status exposed OAuth credentials")
			}
			if info, err := os.Stat(path); err != nil || runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0 {
				t.Error("auth state is not private")
			}
		})
	}
}

func TestOAuthRefreshSharesTemporaryFailureAndRetries(t *testing.T) {
	store := newTestStore(t)
	synctest.Test(t, func(t *testing.T) {
		grant := testOAuthGrant("https://drive.example.org")
		grant.OAuth.ExpiresAt = time.Now().Add(-time.Minute)
		if err := store.Save(grant); err != nil {
			t.Fatal(err)
		}
		release := make(chan struct{})
		calls := 0
		offline := true
		client := loginClient(func(w http.ResponseWriter, r *http.Request) {
			calls++
			<-release
			w.Header().Set("Content-Type", "application/json")
			if offline {
				w.WriteHeader(http.StatusServiceUnavailable)
				fmt.Fprint(w, `{"error":"temporarily_unavailable"}`)
				return
			}
			fmt.Fprint(w, testRotatedToken)
		})
		done := make(chan error, 3)
		for _, rejected := range []string{"", grant.Tokens.AccessToken, ""} {
			go func() {
				_, found, err := NewStore(store.path).ValidRecord(t.Context(), client, rejected)
				if found {
					t.Error("returned a credential during the outage")
				}
				done <- err
			}()
		}
		synctest.Wait()
		close(release)
		for range cap(done) {
			if err := <-done; err == nil || !strings.Contains(err.Error(), "503") {
				t.Errorf("expected a temporary refresh failure, got %v", err)
			}
		}
		if calls != 1 {
			t.Fatalf("got %d token requests for one concurrent refresh, want 1", calls)
		}
		offline = false
		current, found, err := store.ValidRecord(t.Context(), client, "")
		if err != nil || !found || current.Tokens.AccessToken != "new-access" || calls != 2 {
			t.Fatalf("next request did not recover: found=%v calls=%d err=%v", found, calls, err)
		}
	})
}

func TestOAuthSessionHandlesTokenErrors(t *testing.T) {
	for _, test := range []struct {
		name  string
		code  int
		body  string
		clear bool
	}{
		{"expired", 400, `{"error":"invalid_grant","error_description":"old-refresh"}`, true},
		{"retry", 503, `{"error":"temporarily_unavailable","error_description":"old-refresh"}`, false},
		{"missing rotation", 200, `{"token_type":"Bearer","access_token":"new-access","expires_in":1800}`, false},
		{"redirect", 307, "", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			var calls atomic.Int32
			hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if r.URL.Path != "/token" {
					t.Error("unexpected redirect")
					return
				}
				w.Header().Set("Content-Type", "application/json")
				w.Header().Set("Location", "/other")
				w.WriteHeader(test.code)
				fmt.Fprint(w, test.body)
			}))
			defer hub.Close()
			store := NewStore(filepath.Join(t.TempDir(), "state.json"))
			rec := testOAuthGrant(hub.URL)
			rec.OAuth.ExpiresAt = time.Now().Add(time.Hour)
			if err := store.Save(rec); err != nil {
				t.Fatal(err)
			}
			if _, ok, err := store.ValidRecord(t.Context(), hub.Client(), ""); err != nil || !ok {
				t.Fatal("unexpired credential triggered a request")
			}
			_, ok, err := store.ValidRecord(t.Context(), hub.Client(), rec.Tokens.AccessToken)
			if calls.Load() != 1 {
				t.Fatalf("unexpected token requests: %d", calls.Load())
			}
			if ok || (err == nil) != test.clear || err != nil && strings.Contains(err.Error(), "old-refresh") {
				t.Fatal("unexpected OAuth error or exposed response body")
			}
			saved, found, err := store.Load()
			if err != nil || found == test.clear || found && !saved.SameLogin(rec) {
				t.Fatal("unexpected stored session after failure")
			}
		})
	}
}

func TestOAuthSessionRefreshCannotRestoreReplacedLogin(t *testing.T) {
	for _, success := range []bool{true, false} {
		t.Run(fmt.Sprintf("response_success=%t", success), func(t *testing.T) {
			store := NewStore(filepath.Join(t.TempDir(), "state.json"))
			replacement := Record{Account: Account{BaseURL: "https://other.example", UserID: "bob"}, Tokens: Tokens{AccessToken: "second-user"}}
			hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/revoke" {
					return
				}
				if err := store.Save(replacement); err != nil {
					t.Error(err)
				}
				w.Header().Set("Content-Type", "application/json")
				if !success {
					w.WriteHeader(400)
					fmt.Fprint(w, `{"error":"invalid_grant"}`)
					return
				}
				fmt.Fprint(w, testRotatedToken)
			}))
			defer hub.Close()
			if err := store.Save(testOAuthGrant(hub.URL)); err != nil {
				t.Fatal(err)
			}
			if _, ok, err := store.ValidRecord(t.Context(), hub.Client(), ""); err != nil || ok {
				t.Fatalf("unexpected result for replaced grant: %v, %v", ok, err)
			}
			if current, found, err := store.Load(); err != nil || !found || !current.SameLogin(replacement) {
				t.Error("old refresh changed the new login")
			}
		})
	}
}

func TestOAuthSessionLogoutRevokesOnlyAfterCommit(t *testing.T) {
	store := NewStore(filepath.Join(t.TempDir(), "state.json"))
	var count atomic.Int32
	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		count.Add(1)
		if r.URL.Path != "/revoke" || r.Method != "POST" || r.PostFormValue("token") != "old-refresh" || r.PostFormValue("token_type_hint") != "refresh_token" ||
			r.PostFormValue("client_id") != "claw" {
			t.Error("incorrect revocation request")
		}
		if _, ok, err := store.Load(); err != nil || ok {
			t.Error("account still stored during revocation")
		}
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer hub.Close()
	if err := store.Save(testOAuthGrant(hub.URL)); err != nil {
		t.Fatal(err)
	}
	svc := Service{Store: store, HTTPClient: hub.Client(), ChangeAccount: func(context.Context, Account, func() error) error { return errors.New("unavailable") }}
	if _, err := svc.Logout(t.Context()); err == nil || count.Load() != 0 {
		t.Fatal("blocked logout must preserve grant")
	}
	svc.ChangeAccount = nil
	if _, err := svc.Logout(t.Context()); err != nil || count.Load() != 1 {
		t.Fatal("logout failed to revoke")
	}
	if _, found, err := store.Load(); err != nil || found {
		t.Fatal("revocation failure restored local grant")
	}
}

func TestOAuthSessionRejectsMismatchedEndpoints(t *testing.T) {
	rec := testOAuthGrant("https://qa.opencsg.com")
	rec.OAuth.TokenEndpoint = "https://opencsg-stg.com/api/v1/oauth/token"
	store := NewStore(filepath.Join(t.TempDir(), "state.json"))
	if err := store.Save(rec); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := store.ValidRecord(t.Context(), nil, ""); ok || err == nil {
		t.Fatal("accepted endpoint for other site")
	}
}

func TestOAuthSessionRefreshLockAcrossProcesses(t *testing.T) {
	const env = "CSGCLAW_TEST_OAUTH_LOCK"
	// The child process only attempts to lock the temporary store.
	if path := os.Getenv(env); path != "" {
		ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
		defer cancel()
		lock, err := NewStore(path).lockAuth(ctx, ".refresh.lock")
		if lock != nil {
			lock.Close()
		}
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("other process bypassed the refresh lock: %v", err)
		}
		return
	}
	path := filepath.Join(t.TempDir(), "state.json")
	lock, err := NewStore(path).lockAuth(t.Context(), ".refresh.lock")
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestOAuthSessionRefreshLockAcrossProcesses$")
	cmd.Env = append(os.Environ(), env+"="+path)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("refresh lock check failed: %v %s", err, output)
	}
}

func TestOAuthSessionStartupKeepsRefreshableLogin(t *testing.T) {
	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/token" {
			t.Error("startup token was used instead of the existing login")
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, testRotatedToken)
	}))
	defer hub.Close()
	store := NewStore(filepath.Join(t.TempDir(), "state.json"))
	initial := testOAuthGrant(hub.URL)
	initial.OAuth.ExpiresAt = time.Now().Add(-time.Hour)
	if err := store.Save(initial); err != nil {
		t.Fatal(err)
	}
	service := Service{Store: store, HTTPClient: hub.Client()}
	status, err := service.EnsureTokenLogin(t.Context(), "static", Environment{CSGHubBaseURL: hub.URL})
	if err != nil || status.Authenticated {
		t.Fatalf("startup replaced the previous account: %v", err)
	}
	current, found, err := store.Load()
	if err != nil || !found || !current.SameLogin(initial) || current.Tokens.AccessToken != "new-access" {
		t.Fatal("previous grant was not renewed")
	}
}

func TestOAuthSessionExpiryUsesAccountChange(t *testing.T) {
	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		fmt.Fprint(w, `{"error":"invalid_grant"}`)
	}))
	defer hub.Close()
	s := Service{Store: newTestStore(t)}
	if err := s.Store.Save(testOAuthGrant(hub.URL)); err != nil {
		t.Fatal(err)
	}
	blocked := errors.New("account change blocked")
	calls := 0
	s.ChangeAccount = func(ctx context.Context, a Account, commit func() error) error {
		calls++
		if a != (Account{}) {
			t.Error("expected signed-out account")
		}
		if calls == 1 {
			return blocked
		}
		return commit()
	}
	if _, err := s.Status(t.Context()); !errors.Is(err, blocked) {
		t.Fatalf("change error = %v", err)
	}
	if _, ok, err := s.Store.Load(); err != nil || !ok {
		t.Fatal("removed grant before commit", err)
	}
	status, err := s.Status(t.Context())
	if err != nil || status.Authenticated || calls != 2 {
		t.Fatalf("authenticated=%v calls=%d error=%v", status.Authenticated, calls, err)
	}
	if _, ok, err := s.Store.Load(); err != nil || ok {
		t.Fatal("unexpected grant after commit", err)
	}
}

func TestOAuthRefreshSurvivesCallerCancellation(t *testing.T) {
	received, release := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			close(received)
		}
		<-release
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, testRotatedToken)
	}))
	defer hub.Close()
	unblock := sync.OnceFunc(func() { close(release) })
	defer unblock()
	s := newTestStore(t)
	if err := s.Save(testOAuthGrant(hub.URL)); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { _, _, err := s.ValidRecord(ctx, hub.Client(), ""); done <- err }()
	select {
	case <-received:
	case <-time.After(3 * time.Second):
		t.Fatal("no refresh request")
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("refresh error = %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("caller blocked on refresh")
	}
	unblock()
	lock, err := s.lockAuth(t.Context(), ".refresh.lock")
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	rec, ok, err := s.Load()
	if err != nil || !ok || rec.OAuth == nil || rec.OAuth.RefreshToken != "new-refresh" || rec.Tokens.AccessToken != "new-access" || calls.Load() != 1 {
		t.Fatalf("rotation not saved, calls=%d error=%v", calls.Load(), err)
	}
}

func TestOAuthRefreshRecoversLostResponse(t *testing.T) {
	var calls atomic.Int32
	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.PostFormValue("refresh_token") != "old-refresh" {
			t.Error("unexpected refresh token")
		}
		w.Header().Set("Content-Type", "application/json")
		if calls.Add(1) == 1 {
			w.Header().Set("Content-Length", "2048")
			fmt.Fprint(w, "{")
			return
		}
		fmt.Fprint(w, testRotatedToken)
	}))
	defer hub.Close()
	s := newTestStore(t)
	if err := s.Save(testOAuthGrant(hub.URL)); err != nil {
		t.Fatal(err)
	}
	rec, ok, err := s.ValidRecord(t.Context(), hub.Client(), "")
	if err != nil || !ok || rec.OAuth == nil || rec.OAuth.RefreshToken != "new-refresh" || calls.Load() != 2 {
		t.Fatalf("rotation not recovered, calls=%d error=%v", calls.Load(), err)
	}
}
