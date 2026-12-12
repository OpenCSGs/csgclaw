package api

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type scionRepositoryTransport func(*http.Request) (*http.Response, error)

func (f scionRepositoryTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestListScionRepositoriesUsesAccountAndReturnsCanonicalRepositoryNames(t *testing.T) {
	client := &http.Client{Transport: scionRepositoryTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "scion.opencsg.com" || r.URL.Path != "/api/v1/repos" ||
			r.URL.Query().Get("pageToken") != "next/+&" || r.Header.Get("Authorization") != "Bearer scn_pat_fixture" {
			t.Fatal("unexpected Scion repository listing request")
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{
			"repos":[{"name":"OpenCSG/agentichub/csgclaw","defaultBranch":"main"},{"name":"owner/../repo"},{"name":"owner/repo@main"}],
			"nextPageToken":"another"
		}`))}, nil
	})}
	page, err := listScionRepositories(t.Context(), client, "scn_pat_fixture", "next/+&")
	if err != nil || page.NextPageToken != "another" || len(page.Items) != 1 ||
		page.Items[0].URL != scionOrigin+"/OpenCSG/agentichub/csgclaw" {
		t.Fatalf("repository listing = %+v, error = %v", page, err)
	}
}

func TestScionRepositoryUnauthorizedRequiresReconnect(t *testing.T) {
	for _, upstream := range []int{http.StatusUnauthorized, http.StatusServiceUnavailable} {
		t.Run(http.StatusText(upstream), func(t *testing.T) {
			client := &http.Client{Transport: scionRepositoryTransport(func(*http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: upstream, Body: io.NopCloser(strings.NewReader(""))}, nil
			})}
			_, err := listScionRepositories(t.Context(), client, "scn_pat_fixture", "")
			response := httptest.NewRecorder()
			writeScionRepositoryError(response, err)
			want := http.StatusBadGateway
			if upstream == http.StatusUnauthorized {
				want = http.StatusUnauthorized
			}
			if response.Code != want {
				t.Fatalf("got %d, want %d", response.Code, want)
			}
		})
	}
}
