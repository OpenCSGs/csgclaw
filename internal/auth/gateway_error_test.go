package auth

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBuiltinKeyExpiredLogin(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Error(w, "sensitive response", 401) }))
	defer srv.Close()
	_, err := FetchBuiltinAPIKey(t.Context(), srv.Client(), srv.URL, "fixture", "user", "ns")
	if !errors.Is(err, ErrGatewayLoginRequired) || strings.Contains(err.Error(), "sensitive") {
		t.Fatal(err)
	}
}
