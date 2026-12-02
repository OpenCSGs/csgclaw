package remote

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestSkillUpdateTargetCachesCompletedHistory(t *testing.T) {
	firstHead, nextHead := strings.Repeat("a", 40), strings.Repeat("c", 40)
	release, otherRelease := strings.Repeat("b", 40), strings.Repeat("d", 40)
	var moved atomic.Bool
	var historyCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		head := firstHead
		if moved.Load() {
			head = nextHead
		}
		if strings.HasSuffix(r.URL.Path, "/last_commit") {
			writeSkillHead(t, w, head)
			return
		}
		if !strings.HasSuffix(r.URL.Path, "/commits") || r.URL.Query().Get("ref") != head {
			http.Error(w, "unexpected commit history request", http.StatusBadRequest)
			return
		}
		historyCalls.Add(1)
		id := head
		if r.URL.Query().Get("page") == "2" && moved.Load() {
			id = release
		}
		writeSkillHistory(t, w, id, 2)
	}))
	defer server.Close()

	for _, check := range []struct {
		path, published, want string
		moved                 bool
		calls                 int32
	}{
		{"team/writer", release, release, false, 2},
		{"team/writer", release, release, false, 2},
		{"team/writer", release, nextHead, true, 4},
		{"team/writer", release, nextHead, true, 4},
		{"team/writer", otherRelease, otherRelease, true, 6},
		{"team/other", otherRelease, otherRelease, true, 8},
	} {
		moved.Store(check.moved)
		releases := publishedSkillForTest(check.published)
		target, err := releases.UpdateTarget(context.Background(), server.URL, "token", check.path)
		if err != nil || target.Commit != check.want {
			t.Fatalf("target for %s = %q, want %q (%v)", check.path, target.Commit, check.want, err)
		}
		if got := historyCalls.Load(); got != check.calls {
			t.Fatalf("history requests = %d, want %d", got, check.calls)
		}
	}
}

func TestSkillUpdateTargetKeepsPublishedReleaseOnHistoryTimeout(t *testing.T) {
	head, release := strings.Repeat("a", 40), strings.Repeat("b", 40)
	var historyCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/last_commit") {
			writeSkillHead(t, w, head)
			return
		}
		if historyCalls.Add(1) == 1 {
			<-r.Context().Done()
			return
		}
		writeSkillHistory(t, w, release, 1)
	}))
	defer server.Close()

	releases := publishedSkillForTest(release)
	for i, want := range []string{release, head, head} {
		target, err := releases.UpdateTarget(context.Background(), server.URL, "token", "team/writer")
		if err != nil || target.Commit != want || target.BranchHistoryUnknown != (i == 0) {
			t.Fatalf("target = %+v, want commit %q and unknown history %v (%v)", target, want, i == 0, err)
		}
	}
	if got := historyCalls.Load(); got != 2 {
		t.Fatalf("history requests = %d, want 2", got)
	}
}

func publishedSkillForTest(commit string) SkillReleases {
	return SkillReleases{
		DefaultBranch: "main", LatestVersion: "1.0.0",
		Versions: []SkillRelease{{Version: "1.0.0", Commit: commit}},
	}
}

func writeSkillHead(t *testing.T, w http.ResponseWriter, head string) {
	t.Helper()
	if err := json.NewEncoder(w).Encode(map[string]any{"data": map[string]string{"id": head}}); err != nil {
		t.Error(err)
	}
}

func writeSkillHistory(t *testing.T, w http.ResponseWriter, id string, pages int) {
	t.Helper()
	if err := json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{
		"commits": []map[string]string{{"id": id}}, "page_count": pages,
	}}); err != nil {
		t.Error(err)
	}
}
