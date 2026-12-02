package modelprovider

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
)

func TestOpenCSGAutoRoutingCatalog(t *testing.T) {
	for _, test := range []struct {
		name, availability, profiles string
		want                         []string
	}{
		{"three tiers", "true", `,"metadata":{"auto_routing":{"default_profile":"balanced","profiles":[{"id":"quality"},{"id":"balanced"},{"id":"custom"},{"id":"economy"}]}}`, []string{"auto", "ordinary", "auto:economy", "auto:quality"}},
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
			if err != nil || slices.Contains(generic.Models, "auto:quality") || slices.Contains(generic.Models, "auto:economy") {
				t.Fatalf("generic models = %v, error = %v", generic.Models, err)
			}
			if slices.Contains(openCSG.Models, "auto:quality") && openCSG.ModelMetadata["auto:quality"].ContextWindow != 64000 {
				t.Fatalf("auto:quality metadata = %+v", openCSG.ModelMetadata["auto:quality"])
			}
		})
	}
}
