package modelprovider

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync/atomic"
	"testing"

	"csgclaw/internal/modelpreset"
)

func TestOpenCSGAutoRoutingCatalog(t *testing.T) {
	for _, test := range []struct {
		name, availability, profiles string
		want                         []string
	}{
		{"three tiers", "true", `,"metadata":{"auto_routing":{"default_profile":"balanced","profiles":[{"id":"quality"},{"id":"balanced"},{"id":"custom"},{"id":"economy"}]}}`, []string{"auto", "ordinary", "auto:economy", "auto:balanced", "auto:quality"}},
		{"balanced only", "true", `,"metadata":{"auto_routing":{"default_profile":"balanced","profiles":[{"id":"balanced"}]}}`, []string{"auto", "ordinary", "auto:balanced"}},
		{"legacy", "true", "", []string{"auto", "ordinary"}},
		{"unavailable", "false", `,"metadata":{"auto_routing":{"default_profile":"balanced","profiles":[{"id":"balanced"},{"id":"quality"}]}}`, []string{"ordinary"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				fmt.Fprintf(w, `{"data":[{"id":"auto","context_window":64000,"availability":{"is_available":%s}%s},{"id":"ordinary"}]}`, test.availability, test.profiles)
			}))
			defer server.Close()
			openCSG, err := ListOpenCSGModelDirectoryWithClient(t.Context(), server.Client(), server.URL, "test", nil)
			if err != nil || !slices.Equal(openCSG.Models, test.want) {
				t.Fatalf("OpenCSG models = %v, error = %v, want %v", openCSG.Models, err, test.want)
			}
			generic, err := ListOpenAIModelDirectoryWithClient(t.Context(), server.Client(), server.URL, "test", nil)
			if err != nil || slices.ContainsFunc(generic.Models, func(model string) bool { return OpenCSGAutoProfileForModel(model) != "" }) {
				t.Fatalf("generic models = %v, error = %v", generic.Models, err)
			}
			if slices.Contains(openCSG.Models, "auto:balanced") && openCSG.ModelMetadata["auto:balanced"].ContextWindow != 64000 {
				t.Fatalf("auto:balanced metadata = %+v", openCSG.ModelMetadata["auto:balanced"])
			}
		})
	}
}

func TestOpenCSGConnectionKeepsAutoProfileOnInferenceOnly(t *testing.T) {
	var probed atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		profile := request.Header.Get(OpenCSGAutoProfileHeader)
		if request.Header.Get("X-Test-Connection") != "keep" {
			t.Error("unrelated connection header was dropped")
		}
		w.Header().Set("Content-Type", "application/json")
		switch request.URL.Path {
		case "/models":
			if profile != "" {
				t.Errorf("model catalog received Auto profile %q", profile)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			fmt.Fprint(w, `{"data":[{"id":"gpt-ordinary"},{"id":"auto","metadata":{"auto_routing":{"default_profile":"balanced","profiles":[{"id":"balanced"}]}}}]}`)
		case "/responses":
			probed.Store(true)
			var input struct{ Model string }
			if err := json.NewDecoder(request.Body).Decode(&input); err != nil {
				t.Error(err)
			}
			if input.Model != "auto" || profile != "quality" {
				t.Errorf("connection probe model = %q, profile = %q", input.Model, profile)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			fmt.Fprint(w, `{"id":"resp","object":"response","status":"completed","output":[]}`)
		default:
			http.NotFound(w, request)
		}
	}))
	defer server.Close()
	headers := map[string]string{"csg-router-auto-profile": "quality", "X-Test-Connection": "keep"}
	dir, err := ListOpenCSGModelDirectoryWithClient(t.Context(), server.Client(), server.URL, "test", headers)
	if err != nil || !slices.Contains(dir.Models, "auto:balanced") {
		t.Fatalf("discovery models = %v, error = %v", dir.Models, err)
	}
	out, err := CheckService(t.Context(), ServiceConnection{
		BaseURL: server.URL, APIKey: "test", Protocol: modelpreset.Responses, Headers: headers, OpenCSGGateway: true,
	}, true)
	if err != nil || !probed.Load() || !slices.Contains(out.Models, "auto:balanced") {
		t.Fatalf("connection models = %v, probed = %v, error = %v", out.Models, probed.Load(), err)
	}
	if headers["csg-router-auto-profile"] != "quality" {
		t.Fatal("configured profile was changed")
	}
}
