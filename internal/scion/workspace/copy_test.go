package workspace

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// Emulate only the process boundary. Assert the exact argv, credentials,
// local pending state and confirmed branch head across separate invocations.
func fixture(t *testing.T) Copy {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX process fixture")
	}
	root := t.TempDir()
	t.Setenv("CSGCLAW_ACCESS_TOKEN", "not-for-scn")
	exe := filepath.Join(root, "scn")
	code := `#!/bin/sh
set -eu
test -z "${CSGCLAW_ACCESS_TOKEN:-}"
test "$SCION_CREDENTIALS_FILE" = "$HOME/credentials.json"
test "$1" = --no-pager
shift
if [ "$1" = --endpoint ]; then
 test "$2" = https://scion.example
 test "$SCION_TOKEN" = delegated
 shift 2
else
 test -z "${SCION_TOKEN:-}"
fi
if [ "$1" = --json ]; then shift; fi
case "$1" in
 clone)
 test "$2" = https://scion.example/acme/demo
 test "$4 $6" = "--ref --base"
 mkdir -p "$3/.scion"
 echo '{"endpoint":"https://scion.example","repo":"user/acme/demo"}' > "$3/.scion/remote"
 echo "{\"ref\":\"$5\",\"base\":\"$7\"}" > "$3/.scion/status";;
 remote) cat .scion/remote;;
 status) cat .scion/status;;
 diff) echo "patch for $SCION_TOKEN";;
 switch)
 test "$2" = --detach
 echo "{\"ref\":\"main\",\"base\":\"$3\",\"detached\":true}" > .scion/status;;
 commit)
 test "$2" = --author
 test "$4" = -m
 test "$5" = 'fix: load records'
 test "$6" = --
 test "$7" = 'src/a file.go'
 test "$#" = 7
 echo '{"ref":"feature","base":"old","pending":"new","ahead":1}' > .scion/status;;
 land)
 test "$2 $3 $4" = "--fast-forward-only --request-id request"
 echo '{"ref":"feature","base":"new"}' > .scion/status
 echo 1 >> .scion/lands;;
 sync) echo "$SCION_TOKEN" >&2; exit 1;;
 *) exit 1;;
esac
`
	if err := os.WriteFile(exe, []byte(code), 0700); err != nil {
		t.Fatal(err)
	}
	return Copy{CLI: CLI{Executable: exe, Endpoint: "https://scion.example", Repository: "acme/demo", Token: "delegated", Author: "agent"}, Directory: filepath.Join(root, "copy"), Branch: "feature"}
}

func TestNativeCopy(t *testing.T) {
	w := fixture(t)
	run := func(r Request, wantErr bool) Result {
		t.Helper()
		result, err := w.Run(t.Context(), r)
		if (err != nil) != wantErr || err != nil && strings.Contains(err.Error(), "delegated") {
			t.Fatalf("operation %s: %v", r.Operation, err)
		}
		return result
	}
	run(Request{Operation: "prepare", Base: "old"}, false)
	status := filepath.Join(w.Directory, ".scion", "status")
	if err := os.WriteFile(status, []byte(`{"ref":"feature","base":"old","added":["src/a file.go","other"]}`), 0600); err != nil {
		t.Fatal(err)
	}
	if got := run(Request{Operation: "diff"}, false); got.Diff != "patch for [redacted]\n" {
		t.Fatal(got.Diff)
	}
	for _, bad := range []string{".", "src", "../other", "absent"} {
		run(Request{Operation: "commit", Paths: []string{bad}, Message: "fix: load records"}, true)
	}
	got := run(Request{Operation: "commit", Paths: []string{"src/a file.go"}, Message: "fix: load records"}, false)
	if got.Pending != "new" || got.Base != "old" || got.Published != "" {
		t.Fatal(got)
	}
	run(Request{Operation: "publish", Expected: "old", RequestID: "request"}, true)
	for range 2 {
		result := run(Request{Operation: "publish", Expected: "new", RequestID: "request"}, false)
		if result.Base != "new" || result.Ahead != 0 {
			t.Fatal(result)
		}
	}
	if b, err := os.ReadFile(filepath.Join(w.Directory, ".scion", "lands")); err != nil || string(b) != "1\n" {
		t.Fatal("duplicate publication", err)
	}
	run(Request{Operation: "sync"}, true)
	if err := os.WriteFile(filepath.Join(w.Directory, ".scion", "remote"), []byte(`{"endpoint":"https://scion.example","repo":"user/other/demo"}`), 0600); err != nil {
		t.Fatal(err)
	}
	run(Request{Operation: "status"}, true)
	if err := os.WriteFile(filepath.Join(w.Directory, ".scion", "remote"), []byte(`{"endpoint":"https://other","repo":"acme/demo"}`), 0600); err != nil {
		t.Fatal(err)
	}
	run(Request{Operation: "diff"}, true)
}

func TestDetachedCopy(t *testing.T) {
	w := fixture(t)
	w.Branch, w.Detached = "main", "verified"
	for range 2 {
		got, err := w.Run(t.Context(), Request{Operation: "prepare", Base: "verified"})
		if err != nil || !got.Detached || got.Head() != "verified" {
			t.Fatal(got, err)
		}
	}
	for _, op := range []string{"commit", "publish", "sync"} {
		if _, err := w.Run(t.Context(), Request{Operation: op, Expected: "verified", RequestID: "request"}); err == nil {
			t.Fatal(op)
		}
	}
	w.Detached = "different"
	if _, err := w.Run(t.Context(), Request{Operation: "prepare", Base: w.Detached}); err == nil {
		t.Fatal("reused the wrong revision")
	}
}

func TestPrepareReusesLocalEditsAtPublishedRevision(t *testing.T) {
	w := fixture(t)
	ctx := t.Context()
	if _, err := w.Run(ctx, Request{Operation: "status"}); err == nil {
		t.Fatal("status implicitly cloned")
	}
	if _, err := os.Stat(w.Directory); !os.IsNotExist(err) {
		t.Fatal("copy created before prepare")
	}
	req := Request{Operation: "prepare", Base: "published"}
	copy, err := w.Run(ctx, req)
	if err != nil || copy.Base != "published" {
		t.Fatal(copy, err)
	}
	// A runtime writes related files directly, outside the credential-bearing CLI.
	paths := []string{"login.go", "login_test.go"}
	for _, path := range paths {
		if err := os.WriteFile(filepath.Join(copy.Directory, path), []byte("local edit"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(copy.Directory, ".scion", "status"), []byte(`{"ref":"feature","base":"published","modified":["login.go","login_test.go"]}`), 0600); err != nil {
		t.Fatal(err)
	}
	reused, err := w.Run(ctx, req)
	if err != nil || reused.Directory != copy.Directory || len(reused.Modified) != 2 {
		t.Fatal(reused, err)
	}
	req.Base = "advanced"
	if _, err := w.Run(ctx, req); err == nil {
		t.Fatal("silently replaced dirty checkout with newer remote base")
	}
	for _, path := range paths {
		if data, err := os.ReadFile(filepath.Join(copy.Directory, path)); err != nil || string(data) != "local edit" {
			t.Fatal(path, err)
		}
	}
}
