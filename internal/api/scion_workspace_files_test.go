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
	// An existing issue may list only the implementation, even when tests
	// and other files are required for acceptance.
	remote.issues[38] = scionIssue{Number: 38, State: "open", Lane: "ready", Paths: []string{"src/index.ts"}}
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

func TestScionWorkspaceFilesValidatePaths(t *testing.T) {
	root := t.TempDir()
	room := apitypes.Room{Configuration: &taskconfig.Config{WorkspaceDir: root}}
	for name, content := range map[string]string{".env": "secret", ".gitignore": "dist/", "file": "text", "other": "not in scope", "binary": "a\x00b", "invalid": "\xff"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"binary", "invalid"} {
		snapshot, err := readScionWorkspaceFiles(room, scionIssue{}, scionWorkInput{WorkspaceFiles: []string{name}})
		if err != nil || len(snapshot.blobs) != 1 || snapshot.text != nil {
			t.Fatalf("%q should use the binary channel: %v", name, err)
		}
	}
	if err := os.Symlink(filepath.Join(root, "file"), filepath.Join(root, "link")); err == nil {
		if _, err := readScionWorkspaceFiles(room, scionIssue{}, scionWorkInput{WorkspaceFiles: []string{"link"}}); err == nil {
			t.Fatal("followed symlink")
		}
	}
	for _, file := range []string{"../file", "/file", "file/../file", ".env", ".git/config", "file ", ""} {
		if _, err := readScionWorkspaceFiles(room, scionIssue{}, scionWorkInput{WorkspaceFiles: []string{file}}); err == nil {
			t.Errorf("accepted %q", file)
		}
	}
	for _, input := range []scionWorkInput{
		{WorkspaceFiles: []string{"file", "file"}},
		{WorkspaceFiles: []string{"file", ".env"}},
		{WorkspaceFiles: []string{"file", "../other"}},
		{WorkspaceFiles: []string{"file"}, WorkspaceSubdir: "../" + filepath.Base(root)},
		{WorkspaceFiles: make([]string, scionWorkspaceFileLimit+1)},
	} {
		if _, err := readScionWorkspaceFiles(room, scionIssue{Paths: []string{"file"}}, input); err == nil {
			t.Errorf("accepted %+v", input)
		}
	}
}

func TestScionWorkspaceFilesUseSelectedTarget(t *testing.T) {
	h, _, remote := repositoryTestRoom(t)
	root := t.TempDir()
	room, err := h.im.CreateRoom(im.CreateRoomRequest{
		Title: "Maintenance", Type: apitypes.RoomTypeScion, CreatorID: "admin",
		CoordinatorID: "manager", MemberIDs: []string{"manager", "dev"}, ScionRepository: "acme/demo",
		Configuration: &taskconfig.Config{WorkspaceDir: root},
	})
	if err != nil {
		t.Fatal(err)
	}
	remote.files = map[string]string{}
	remote.issues[516] = scionIssue{Number: 516, State: "open", Lane: "ready"}
	if err := os.MkdirAll(filepath.Join(root, "draft"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "draft", "change.txt"), []byte("maintenance fix"), 0600); err != nil {
		t.Fatal(err)
	}
	claimed, err := h.scionConversation(t.Context(), room.ID, "dev", scionWorkInput{Operation: "claim", Number: 516, Target: "work"}, false)
	if err != nil {
		t.Fatal(err)
	}
	claim := claimed.(scionIssue)
	if claim.Repository != "acme/demo" || claim.TargetBranch != "work" || claim.TargetRevision != remote.branches["work"] || claim.TargetSource != "explicit" {
		t.Fatalf("claim did not expose its pinned target context: %+v", claim)
	}
	remote.branches["trunk"] = strings.Repeat("c", 66)
	_, err = h.scionConversation(t.Context(), room.ID, "dev", scionWorkInput{
		Operation: "deliver", Number: 516, Revision: remote.branches["work"],
		WorkspaceSubdir: "draft", WorkspaceFiles: []string{"change.txt"},
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	saved, _ := h.im.Room(room.ID)
	if remote.review.Target != "work" || remote.reviews != 1 || saved.ScionIssueLinks[516].TargetBranch != "work" {
		t.Fatalf("target was not preserved: review=%+v link=%+v", remote.review, saved.ScionIssueLinks[516])
	}
	if remote.branches["trunk"] != strings.Repeat("c", 66) {
		t.Fatal("delivery changed the advanced default branch")
	}
}

func TestScionWorkspaceFilesRejectTargetAdvanceBeforeCommit(t *testing.T) {
	h, _, remote := repositoryTestRoom(t)
	root := t.TempDir()
	room, err := h.im.CreateRoom(im.CreateRoomRequest{
		Title: "Release", Type: apitypes.RoomTypeScion, CreatorID: "admin",
		CoordinatorID: "manager", MemberIDs: []string{"manager", "dev"}, ScionRepository: "acme/demo",
		Configuration: &taskconfig.Config{WorkspaceDir: root},
	})
	if err != nil {
		t.Fatal(err)
	}
	remote.files = map[string]string{}
	remote.issues[517] = scionIssue{Number: 517, State: "open", Lane: "ready"}
	if err := os.WriteFile(filepath.Join(root, "change.txt"), []byte("release fix"), 0600); err != nil {
		t.Fatal(err)
	}
	base := remote.branches["work"]
	if _, err := h.scionConversation(t.Context(), room.ID, "dev", scionWorkInput{Operation: "claim", Number: 517, Target: "work"}, false); err != nil {
		t.Fatal(err)
	}
	remote.branches["work"] = strings.Repeat("d", 66)
	_, err = h.scionConversation(t.Context(), room.ID, "dev", scionWorkInput{
		Operation: "deliver", Number: 517, Revision: base, WorkspaceFiles: []string{"change.txt"},
	}, false)
	if err == nil || remote.commits != 0 || remote.reviews != 0 {
		t.Fatalf("accepted advanced target or published before rejecting it: err=%v commits=%d reviews=%d", err, remote.commits, remote.reviews)
	}
}

func TestScionWorkspaceFilesKeepExplicitTargetWhenRefsMatch(t *testing.T) {
	h, _, remote := repositoryTestRoom(t)
	root := t.TempDir()
	room, err := h.im.CreateRoom(im.CreateRoomRequest{
		Title: "Same base", Type: apitypes.RoomTypeScion, CreatorID: "admin",
		CoordinatorID: "manager", MemberIDs: []string{"manager", "dev"}, ScionRepository: "acme/demo",
		Configuration: &taskconfig.Config{WorkspaceDir: root},
	})
	if err != nil {
		t.Fatal(err)
	}
	remote.files = map[string]string{}
	remote.branches["work"] = remote.branches["trunk"]
	remote.issues[518] = scionIssue{Number: 518, State: "open", Lane: "ready"}
	if err := os.WriteFile(filepath.Join(root, "same.txt"), []byte("same base delivery"), 0600); err != nil {
		t.Fatal(err)
	}
	base := remote.branches["trunk"]
	if _, err := h.scionConversation(t.Context(), room.ID, "dev", scionWorkInput{Operation: "claim", Number: 518, Target: "work"}, false); err != nil {
		t.Fatal(err)
	}
	got, err := h.scionConversation(t.Context(), room.ID, "dev", scionWorkInput{
		Operation: "deliver", Number: 518, Revision: base, WorkspaceFiles: []string{"same.txt"},
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	issue := got.(scionIssue)
	if remote.reviews != 1 || remote.review.Target != "work" || issue.WorkspaceReview != remote.review.Number {
		t.Fatalf("same revision caused target inference or duplicate review: issue=%+v review=%+v count=%d", issue, remote.review, remote.reviews)
	}
	status, err := h.scionConversation(t.Context(), room.ID, "manager", scionWorkInput{
		Operation: "review_status", Number: 518, ReviewNumber: remote.review.Number,
	}, false)
	if err != nil || status.(scionDeliveryReview).Target != "work" {
		t.Fatalf("review result did not retain the explicit target: %v %v", status, err)
	}
}

func TestScionClaimRefreshesMovedTarget(t *testing.T) {
	h, _, remote := repositoryTestRoom(t)
	root := t.TempDir()
	room, err := h.im.CreateRoom(im.CreateRoomRequest{
		Title: "Refresh target", Type: apitypes.RoomTypeScion, CreatorID: "admin",
		CoordinatorID: "manager", MemberIDs: []string{"manager", "dev"}, ScionRepository: "acme/demo",
		Configuration: &taskconfig.Config{WorkspaceDir: root},
	})
	if err != nil {
		t.Fatal(err)
	}
	remote.files = map[string]string{}
	remote.issues[519] = scionIssue{Number: 519, State: "open", Lane: "ready"}
	if err := os.WriteFile(filepath.Join(root, "change.txt"), []byte("refreshed baseline"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := h.scionConversation(t.Context(), room.ID, "dev", scionWorkInput{Operation: "claim", Number: 519, Target: "work"}, false); err != nil {
		t.Fatal(err)
	}
	remote.branches["work"] = strings.Repeat("e", 66)
	if _, err := h.scionConversation(t.Context(), room.ID, "dev", scionWorkInput{Operation: "claim", Number: 519, Target: "work"}, false); err == nil {
		t.Fatal("claim silently kept an outdated target pin")
	}
	claim, err := h.scionConversation(t.Context(), room.ID, "dev", scionWorkInput{Operation: "claim", Number: 519, Target: "work", Revision: remote.branches["work"]}, false)
	if err != nil || claim.(scionIssue).TargetRevision != remote.branches["work"] {
		t.Fatalf("claim did not refresh to the current target tip: %+v %v", claim, err)
	}
	if _, err := h.scionConversation(t.Context(), room.ID, "dev", scionWorkInput{Operation: "deliver", Number: 519, Revision: remote.branches["work"], WorkspaceFiles: []string{"change.txt"}}, false); err != nil {
		t.Fatal("delivery on refreshed baseline failed:", err)
	}
}

func TestScionResumedWorkspaceFilesAcceptExistingReviewBranch(t *testing.T) {
	h, _, remote := repositoryTestRoom(t)
	root := t.TempDir()
	room, err := h.im.CreateRoom(im.CreateRoomRequest{
		Title: "Resume review", Type: apitypes.RoomTypeScion, CreatorID: "admin",
		CoordinatorID: "manager", MemberIDs: []string{"manager", "dev"}, ScionRepository: "acme/demo",
		Configuration: &taskconfig.Config{WorkspaceDir: root},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "change.txt"), []byte("follow-up"), 0600); err != nil {
		t.Fatal(err)
	}
	base := remote.branches["work"]
	remote.branches["feature"] = base
	remote.issues[516] = scionIssue{Number: 516, State: "open", Lane: "ready"}
	remote.nativeClaims = true
	if _, err := h.scionConversation(t.Context(), room.ID, "dev", scionWorkInput{Operation: "claim", Number: 516, Target: "work"}, false); err != nil {
		t.Fatal(err)
	}
	remote.review = scionDeliveryReview{Number: 1, Head: base, SourceBranch: "feature", Target: "work", State: "open"}
	value, ok := h.scionRooms.leases.Load(scionKey(room.ID, "issue", 516))
	if !ok {
		t.Fatal("claim lease missing")
	}
	held := value.(*conversationLease)
	held.branch, held.target, held.targetRevision, held.review, held.base = "feature", "work", base, 1, base
	issue := scionIssue{Number: 516, State: "open", Lane: "ready"}
	refs, err := scionBranches(t.Context(), remote)
	if err != nil {
		t.Fatal(err)
	}
	err = h.publishScionWorkspaceFiles(t.Context(), remote, room, issue, held, refs, scionWorkInput{
		Revision: base, WorkspaceFiles: []string{"change.txt"},
	})
	if err != nil {
		t.Fatalf("resumed workspace_files failed on the existing review branch: %v", err)
	}
	if held.branch != "feature" || remote.branches["feature"] == base || remote.review.Head != base || remote.commits != 1 {
		t.Fatalf("resume did not stay on the existing review branch: held=%+v branches=%v", held, remote.branches)
	}
}

func TestScionWorkspaceTransport(t *testing.T) {
	root := t.TempDir()
	room := apitypes.Room{Configuration: &taskconfig.Config{WorkspaceDir: root}}
	for _, tc := range []struct {
		name, content string
		files         []string
		text          bool
	}{
		{"small text", strings.Repeat("a", scionTextFileBytes), []string{"a"}, true},
		{"large text", strings.Repeat("a", scionTextFileBytes+1), []string{"a"}, false},
		{"JSON expansion", strings.Repeat("<", scionTextFileBytes), []string{"a", "b", "c"}, false},
		{"raw total exceeds MCP", strings.Repeat("a", scionTextFileBytes), strings.Fields("a b c d e f g h i j k l m n o p"), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, name := range tc.files {
				if err := os.WriteFile(filepath.Join(root, name), []byte(tc.content), 0600); err != nil {
					t.Fatal(err)
				}
			}
			files, err := readScionWorkspaceFiles(room, scionIssue{}, scionWorkInput{WorkspaceFiles: tc.files})
			if err != nil {
				t.Fatal(err)
			}
			defer files.close()
			if (files.text != nil) != tc.text || len(files.blobs)+len(files.text) != len(tc.files) {
				t.Fatal("unexpected workspace transport or batch size")
			}
		})
	}
}

func TestScionWorkspaceBinarySizeLimits(t *testing.T) {
	root := t.TempDir()
	f, err := os.Create(filepath.Join(root, "file"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	for _, tc := range []struct {
		size, prior int64
		want        string
	}{
		{100<<20 + 1, 0, "100 MiB per file"},
		{1, 256 << 20, "256 MiB total"},
		{1, (256 << 20) - 1, ""},
	} {
		if err := f.Truncate(tc.size); err != nil {
			t.Fatal(err)
		}
		if _, err := f.Seek(0, 0); err != nil {
			t.Fatal(err)
		}
		var files scionWorkspaceSnapshot
		_, _, err := files.captureFile(f, "file", tc.prior)
		files.close()
		if tc.want == "" && err != nil || tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
			t.Fatalf("size %d, prior %d: got %v, want %q", tc.size, tc.prior, err, tc.want)
		}
	}
}

func TestScionReviewLocalPublicationGuards(t *testing.T) {
	for _, scenario := range []string{"stale refresh", "default source", "reclaim"} {
		t.Run(scenario, func(t *testing.T) {
			h, _, remote := repositoryTestRoom(t)
			root := t.TempDir()
			room, err := h.im.CreateRoom(im.CreateRoomRequest{
				Title: "Review guard", Type: apitypes.RoomTypeScion, CreatorID: "admin",
				CoordinatorID: "manager", MemberIDs: []string{"manager", "dev"}, ScionRepository: "acme/demo",
				Configuration: &taskconfig.Config{WorkspaceDir: root},
			})
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(root, "change.txt"), []byte("follow-up"), 0600); err != nil {
				t.Fatal(err)
			}
			remote.issues[516] = scionIssue{Number: 516, State: "open", Lane: "ready"}
			branch := "feature"
			remote.branches[branch] = strings.Repeat("c", 66)
			if scenario == "default source" {
				branch = "trunk"
			}
			head, base := remote.branches[branch], remote.branches["work"]
			do := func(in scionWorkInput) (any, error) {
				in.Number = 516
				return h.scionConversation(t.Context(), room.ID, "dev", in, false)
			}
			must := func(in scionWorkInput) scionIssue {
				t.Helper()
				got, err := do(in)
				if err != nil {
					t.Fatal(in.Operation, err)
				}
				return got.(scionIssue)
			}
			published := scionWorkInput{Operation: "deliver", Branch: branch, Revision: head}
			must(scionWorkInput{Operation: "claim", Target: "work"})
			must(published)
			must(scionWorkInput{Operation: "resume"})
			files := scionWorkInput{Operation: "deliver", WorkspaceFiles: []string{"change.txt"}, Revision: head}
			switch scenario {
			case "reclaim":
				must(scionWorkInput{Operation: "release"})
				for range 2 {
					claim := must(scionWorkInput{Operation: "claim"})
					if claim.SourceBranch != branch || claim.SourceRevision != head || claim.TargetRevision != base {
						t.Fatalf("expected distinct source and target pins: %+v", claim)
					}
					files.Revision = claim.SourceRevision
				}
				if got := must(files); got.WorkspaceCommit != remote.branches[branch] || remote.reviews != 1 || remote.commits != 1 {
					t.Fatalf("failed to deliver on the reclaimed source: %+v", got)
				}
				return
			case "stale refresh":
				remote.mergeBase = base
				remote.branches["work"] = strings.Repeat("d", 66)
				if _, err := do(scionWorkInput{Operation: "claim", Revision: remote.branches["work"]}); err == nil || !strings.Contains(err.Error(), "Reconcile") {
					t.Fatalf("accepted stale review base on refresh: %v", err)
				}
				saved, _ := h.im.Room(room.ID)
				if saved.ScionIssueLinks[516].TargetRevision != base {
					t.Fatal("rejected refresh changed the saved target")
				}
			}
			for _, in := range []scionWorkInput{files, {Operation: "deliver", Path: "change.txt", Content: "follow-up"}} {
				if _, err := do(in); err == nil || remote.commitAttempts != 0 || len(remote.issues[516].Progress) != 1 {
					t.Fatalf("unsafe local publication: attempts=%d err=%v", remote.commitAttempts, err)
				}
			}
			if scenario == "default source" {
				must(published)
			}
		})
	}
}
