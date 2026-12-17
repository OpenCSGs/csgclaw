package api

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"csgclaw/internal/apitypes"
	"csgclaw/internal/im"
	"csgclaw/internal/taskconfig"
)

func TestScionWorkspaceFilesReview(t *testing.T) {
	h, _, remote := repositoryTestRoom(t)
	root := t.TempDir()
	room, err := h.im.CreateRoom(im.CreateRoomRequest{
		Title: "Portal", Type: apitypes.RoomTypeScion, CreatorID: "admin",
		CoordinatorID: "manager", MemberIDs: []string{"manager", "dev", "qa"}, ScionRepository: "acme/demo",
		Configuration: &taskconfig.Config{WorkspaceDir: root},
	})
	if err != nil {
		t.Fatal(err)
	}
	remote.files = map[string]string{}
	remote.issues[38] = scionIssue{Number: 38, State: "open", Lane: "ready"}
	remote.issues[40] = scionIssue{Number: 40, State: "open", Lane: "ready"}
	remote.deps[40] = []int{38}
	if err := os.MkdirAll(filepath.Join(root, "draft", "src"), 0700); err != nil {
		t.Fatal(err)
	}
	write := func(name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, "draft", name), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("src/index.ts", "export const title = '门户'")
	write("README.md", "build instructions")
	write("unrelated.txt", "unrelated")
	write(".gitignore", "node_modules/\ndist/\n")
	inspect := func(branch string) string {
		t.Helper()
		res, err := h.scionConversation(t.Context(), room.ID, "dev", scionWorkInput{Operation: "repository", Branch: branch}, true)
		if err != nil {
			t.Fatal(err)
		}
		return res.(map[string]string)["revision"]
	}
	base := inspect("")
	input := scionWorkInput{Operation: "deliver", Number: 38, WorkspaceSubdir: "draft", WorkspaceFiles: []string{"src/index.ts", "README.md", ".gitignore"}, Revision: base}
	deliver := func(actor string) (any, error) { return h.scionConversation(t.Context(), room.ID, actor, input, false) }
	if _, err := deliver("dev"); err == nil {
		t.Fatal("published without a claim")
	}
	if _, err := h.scionConversation(t.Context(), room.ID, "dev", scionWorkInput{Operation: "claim", Number: 38}, false); err != nil {
		t.Fatal(err)
	}
	if _, err := deliver("qa"); err == nil {
		t.Fatal("another Agent used the claim")
	}
	input.Revision = remote.branches["work"]
	if _, err := deliver("dev"); err == nil || remote.commits != 0 || len(remote.branches) != 2 {
		t.Fatal("accepted a stale baseline")
	}
	input.Revision = base
	remote.loseCommitReply = true
	if _, err := deliver("dev"); err == nil || remote.commits != 1 || remote.reviews != 0 {
		t.Fatalf("unexpected lost reply: %v", err)
	}
	remote.loseCommitReply = false
	write("README.md", "changed")
	if _, err := deliver("dev"); err == nil {
		t.Fatal("silently republished changed files")
	}
	write("README.md", "build instructions")
	remote.mismatch = true
	if _, err := deliver("dev"); err == nil || remote.reviews != 0 || len(remote.issues[38].Progress) != 0 {
		t.Fatal("unverified files reached review")
	}
	remote.mismatch = false
	input.WorkspaceFiles = []string{".gitignore", "README.md", "src/index.ts"}
	for range 2 {
		res, err := deliver("dev")
		if err != nil {
			t.Fatal(err)
		}
		got := res.(scionIssue)
		if got.WorkspaceReview != 1 || got.WorkspaceCommit == "" || got.WorkspaceCommit != inspect(got.Progress[0].Branch) || got.Lane != "verifying" {
			t.Fatalf("missing verified review: %+v", got)
		}
	}
	if _, err := deliver("qa"); err == nil {
		t.Fatal("another Agent retried this delivery")
	}
	input.WorkspaceFiles = []string{"README.md"}
	if _, err := deliver("dev"); err == nil {
		t.Fatal("accepted a subset of the delivered files")
	}
	input.WorkspaceFiles = []string{".gitignore", "README.md", "src/index.ts"}
	input.Revision = remote.branches["work"]
	if _, err := deliver("dev"); err == nil {
		t.Fatal("accepted a retry with a different parent")
	}
	head := remote.review.Head
	if remote.branches["trunk"] != base || remote.commits != 1 || remote.reviews != 1 || len(remote.files) != 3 || remote.files[head+"/.gitignore"] != "node_modules/\ndist/\n" || remote.files[head+"/src/index.ts"] != "export const title = '门户'" || remote.files[head+"/README.md"] != "build instructions" {
		t.Fatal("files, branch or retry count mismatch")
	}
	if _, err := h.scionConversation(t.Context(), room.ID, "manager", scionWorkInput{Operation: "merge_review", Number: 38, ReviewNumber: 1}, false); err != nil {
		t.Fatal(err)
	}
	if _, err := h.scionConversation(t.Context(), room.ID, "manager", scionWorkInput{Operation: "close", Number: 38}, false); err != nil {
		t.Fatal(err)
	}
	if _, err := h.scionConversation(t.Context(), room.ID, "qa", scionWorkInput{Operation: "claim", Number: 40}, false); err != nil {
		t.Fatal(err)
	}
}

func TestScionWorkspaceFilesStayInScope(t *testing.T) {
	root := t.TempDir()
	room := apitypes.Room{Configuration: &taskconfig.Config{WorkspaceDir: root}}
	for name, content := range map[string]string{".env": "secret", ".gitignore": "dist/", "file": "text", "other": "not in scope", "binary": "a\x00b", "invalid": "\xff", "oversized": strings.Repeat("a", scionWorkspaceReadLimit+1)} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	var escaped []map[string]string
	for _, path := range []string{"a", "b", "c"} {
		escaped = append(escaped, map[string]string{"path": path, "content": strings.Repeat("<", scionWorkspaceReadLimit)})
	}
	if _, err := scionWorkspaceDigest(escaped); err == nil {
		t.Fatal("accepted a payload that exceeds the encoded request limit")
	}
	if err := os.Symlink(filepath.Join(root, "file"), filepath.Join(root, "link")); err == nil {
		if _, err := readScionWorkspaceFiles(room, scionIssue{}, scionWorkInput{WorkspaceFiles: []string{"link"}}); err == nil {
			t.Fatal("followed symlink")
		}
	}
	for _, file := range []string{"../file", "/file", "file/../file", ".env", ".git/config", "file ", "binary", "invalid", "oversized", ""} {
		if _, err := readScionWorkspaceFiles(room, scionIssue{}, scionWorkInput{WorkspaceFiles: []string{file}}); err == nil {
			t.Errorf("accepted %q", file)
		}
	}
	for _, input := range []scionWorkInput{
		{WorkspaceFiles: []string{"file", "file"}},
		{WorkspaceFiles: []string{"file", "other"}},
		{WorkspaceFiles: []string{".gitignore"}},
		{WorkspaceFiles: []string{"file"}, WorkspaceSubdir: "../" + filepath.Base(root)},
		{WorkspaceFiles: make([]string, scionWorkspaceFileLimit+1)},
	} {
		if _, err := readScionWorkspaceFiles(room, scionIssue{Paths: []string{"file"}}, input); err == nil {
			t.Errorf("accepted %+v", input)
		}
	}
}
