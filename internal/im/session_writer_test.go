package im

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"csgclaw/internal/diagnostics"
)

func newSessionFixture(t *testing.T) (*Service, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "state.json")
	state := Bootstrap{CurrentUserID: AdminUserID, Rooms: []Room{
		{ID: "a", Members: []string{AdminUserID}}, {ID: "b", Members: []string{AdminUserID}},
	}}
	if err := SaveBootstrap(path, state); err != nil {
		t.Fatal(err)
	}
	s, err := NewServiceFromPath(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := s.Diagnostics().Flush(ctx); err != nil {
			t.Errorf("flush fixture diagnostics: %v", err)
		}
	})
	for _, id := range []string{"a", "b"} {
		if _, err := s.DeliverMessage(DeliverMessageRequest{RoomID: id, SenderID: AdminUserID, MessageID: "first", Content: "first"}); err != nil {
			t.Fatal(err)
		}
	}
	return s, path
}

func sessionContents(t *testing.T, s *Service, id string) []string {
	t.Helper()
	ms, err := s.ListMessages(id)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, m := range ms {
		out = append(out, m.Content)
	}
	return out
}

func checkRestarted(t *testing.T, path string, want ...string) {
	t.Helper()
	s, err := NewServiceFromPath(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := sessionContents(t, s, "a"); !slices.Equal(got, want) {
		t.Fatalf("after restart: %d messages, want %d", len(got), len(want))
	}
}

type gatedSessionValue struct {
	entered chan struct{}
	release chan struct{}
	once    sync.Once
}

func (v *gatedSessionValue) MarshalJSON() ([]byte, error) {
	v.once.Do(func() { close(v.entered); <-v.release })
	return []byte("true"), nil
}

func TestRoomWriteIsolationAndPublication(t *testing.T) {
	s, path := newSessionFixture(t)
	block := &gatedSessionValue{entered: make(chan struct{}), release: make(chan struct{})}
	release := sync.OnceFunc(func() { close(block.release) })
	defer release()
	send := func(id, text string, meta map[string]any) <-chan error {
		done := make(chan error, 1)
		go func() {
			_, err := s.DeliverMessage(DeliverMessageRequest{RoomID: id, SenderID: AdminUserID, MessageID: text, Content: text, Metadata: meta})
			done <- err
		}()
		return done
	}
	await := func(done <-chan error) {
		t.Helper()
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("session operation blocked")
		}
	}
	first := send("a", "slow", map[string]any{"value": block})
	select {
	case <-block.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("writer never started")
	}
	second := send("a", "later", nil)
	await(send("b", "independent", nil))
	if got := sessionContents(t, s, "a"); !slices.Equal(got, []string{"first"}) {
		t.Fatal("uncommitted write was visible")
	}
	if got := sessionContents(t, s, "b"); !slices.Equal(got, []string{"first", "independent"}) {
		t.Fatal("unrelated room stalled")
	}
	select {
	case <-second:
		t.Fatal("later write overtook first")
	default:
	}
	release()
	await(first)
	await(second)
	checkRestarted(t, path, "first", "slow", "later")
}

func TestClearDrainsPendingRoomWrite(t *testing.T) {
	s, path := newSessionFixture(t)
	block := &gatedSessionValue{entered: make(chan struct{}), release: make(chan struct{})}
	release := sync.OnceFunc(func() { close(block.release) })
	defer release()
	done := make(chan error, 2)
	go func() {
		_, err := s.CreateMessage(CreateMessageRequest{RoomID: "a", SenderID: AdminUserID, Content: "slow", Metadata: map[string]any{"value": block}})
		done <- err
	}()
	select {
	case <-block.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("writer never started")
	}
	go func() { _, err := s.ClearRoomMessages("a"); done <- err }()
	select {
	case err := <-done:
		t.Fatalf("operation completed before write: %v", err)
	case <-time.After(25 * time.Millisecond):
	}
	release()
	for range 2 {
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("deadlock")
		}
	}
	checkRestarted(t, path)
}

func TestSessionCursorEditsAndTransientSuffix(t *testing.T) {
	s, path := newSessionFixture(t)
	send := func(id, text string, transient, move bool) {
		t.Helper()
		req := DeliverMessageRequest{RoomID: "a", SenderID: AdminUserID, MessageID: id, Content: text, Transient: transient, RefreshCreatedAt: move}
		if transient {
			req.Metadata = map[string]any{"csgclaw": map[string]any{"delivery_kind": "activity"}}
		}
		if _, err := s.DeliverMessage(req); err != nil {
			t.Fatal(err)
		}
	}
	send("first", "draft", true, false)
	send("second", "draft 2", true, false)
	checkRestarted(t, path, "first")
	send("third", "third", false, false)
	checkRestarted(t, path, "draft", "draft 2", "third")
	send("first", "moved", false, true)
	send("first", "updated", false, false)
	checkRestarted(t, path, "draft 2", "third", "updated")
	if _, err := s.UpdateDeliveredMessageMetadata("a", "first", AdminUserID, map[string]any{"bad": make(chan int)}); err == nil {
		t.Fatal("accepted invalid metadata")
	}
	if _, err := s.UpdateDeliveredMessageMetadata("a", "first", AdminUserID, map[string]any{"good": true}); err != nil {
		t.Fatal(err)
	}
	send("fourth", "fourth", false, false)
	checkRestarted(t, path, "draft 2", "third", "updated", "fourth")
}

func TestSessionCursorDetectsExternalChange(t *testing.T) {
	s, path := newSessionFixture(t)
	file := filepath.Join(filepath.Dir(path), sessionRelativePath("a"))
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	updated := bytes.Replace(data, []byte("first"), []byte("external"), 1)
	if err := os.WriteFile(file, updated, 0600); err != nil {
		t.Fatal(err)
	}
	req := CreateMessageRequest{RoomID: "a", SenderID: AdminUserID, Content: "local"}
	if _, err := s.CreateMessage(req); err == nil {
		t.Fatal("stale writer replaced external edit")
	}
	got, err := os.ReadFile(file)
	if err != nil || !bytes.Equal(got, updated) {
		t.Fatal("external data changed")
	}
	if err := s.Reload(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateMessage(req); err != nil {
		t.Fatal(err)
	}
	checkRestarted(t, path, "first", "local")
}

func TestSessionCursorSerializesOnlyDelta(t *testing.T) {
	s, path := newSessionFixture(t)
	for i := range 32 {
		if _, err := s.DeliverMessage(DeliverMessageRequest{RoomID: "a", SenderID: AdminUserID, Content: strings.Repeat("x", 4096), MessageID: fmt.Sprint(i)}); err != nil {
			t.Fatal(err)
		}
	}
	record := s.Diagnostics().Begin("a", "source", "", "agent", "turn")
	ctx := diagnostics.WithRecord(context.Background(), record)
	file := filepath.Join(filepath.Dir(path), sessionRelativePath("a"))
	before, err := os.Stat(file)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.DeliverMessageContext(ctx, DeliverMessageRequest{RoomID: "a", SenderID: AdminUserID, Content: "new"}); err != nil {
		t.Fatal(err)
	}
	after, err := os.Stat(file)
	if err != nil {
		t.Fatal(err)
	}
	metrics := record.Snapshot().Performance
	if !os.SameFile(before, after) || metrics["im.serialize"].Count != 1 || metrics["im.compare_read"].Bytes != 0 || metrics["im.append"].Bytes != after.Size()-before.Size() {
		t.Fatalf("unexpected work: %+v", metrics)
	}
}

// Exit without running defers after a durable acknowledgment and an incomplete
// next record. Neither a temporary replacement nor a torn tail is a commit.
func TestSessionCrashRestartAndIdempotentRetry(t *testing.T) {
	const env = "CSGCLAW_TEST_SESSION_CRASH_PATH"
	if path := os.Getenv(env); path != "" {
		s, err := NewServiceFromPath(path)
		if err != nil {
			t.Fatal(err)
		}
		for _, key := range []string{"checkpoint", "ack"} {
			if _, _, err := s.CreateMessageOnce(CreateMessageRequest{RoomID: "a", SenderID: AdminUserID, Content: key, ClientMessageID: key}); err != nil {
				t.Fatal(err)
			}
		}
		file := filepath.Join(filepath.Dir(path), sessionRelativePath("a"))
		f, err := os.OpenFile(file, os.O_WRONLY|os.O_APPEND, 0)
		if err != nil {
			t.Fatal(err)
		}
		row, _ := json.Marshal(sessionMessageLine{ID: "unfinished", Content: "incomplete"})
		if _, err = f.Write(row[:len(row)/2]); err != nil {
			t.Fatal(err)
		}
		if err = f.Sync(); err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(filepath.Join(filepath.Dir(file), ".session-orphan.tmp"), row, 0600); err != nil {
			t.Fatal(err)
		}
		os.Exit(73)
	}
	_, path := newSessionFixture(t)
	cmd := exec.Command(os.Args[0], "-test.run=^TestSessionCrashRestartAndIdempotentRetry$")
	cmd.Env = append(os.Environ(), env+"="+path)
	if out, err := cmd.CombinedOutput(); err == nil || cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != 73 {
		t.Fatalf("failed to simulate crash: %s %v", out, err)
	}
	s, err := NewServiceFromPath(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"ack", "new"} {
		msg, created, err := s.CreateMessageOnce(CreateMessageRequest{RoomID: "a", SenderID: AdminUserID, Content: key, ClientMessageID: key})
		if err != nil || created != (key == "new") || msg.Content != key {
			t.Fatalf("retry %q: %v %v", key, created, err)
		}
	}
	checkRestarted(t, path, "first", "checkpoint", "ack", "new")
}

func TestSessionCursorRejectsSameStampTamperingOnRetry(t *testing.T) {
	s, path := newSessionFixture(t)
	file := filepath.Join(filepath.Dir(path), sessionRelativePath("a"))
	info, err := os.Stat(file)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	changed := bytes.ReplaceAll(data, []byte("first"), []byte("other"))
	if err = os.WriteFile(file, changed, 0600); err != nil {
		t.Fatal(err)
	}
	if err = os.Chtimes(file, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, err := s.DeliverMessage(DeliverMessageRequest{RoomID: "a", SenderID: AdminUserID, MessageID: "first", Content: "rewrite"}); err == nil {
			t.Fatal("external edit overwritten")
		}
	}
	if got, err := os.ReadFile(file); err != nil || !bytes.Equal(got, changed) {
		t.Fatal("rejected write changed the file")
	}
}

func TestSessionCursorBlobsAndWindowBoundary(t *testing.T) {
	s, path := newSessionFixture(t)
	messages := []string{"first"}
	large := strings.Repeat("a", maxSessionJSONLLineBytes+100)
	send := func(i int, text string) {
		t.Helper()
		if _, err := s.DeliverMessage(DeliverMessageRequest{RoomID: "a", SenderID: AdminUserID, MessageID: fmt.Sprint(i), Content: text}); err != nil {
			t.Fatal(err)
		}
		if i == len(messages) {
			messages = append(messages, text)
		} else {
			messages[i] = text
		}
	}
	send(1, large)
	for i := 2; i < recentSessionRows+3; i++ {
		send(i, fmt.Sprint(i))
	}
	send(3, large+"3")
	send(4, large+"4")
	send(3, "small")
	send(2, "outside window")
	send(5, large+"5")
	send(4, "small again")
	checkRestarted(t, path, messages...)
	blobs, err := os.ReadDir(filepath.Join(filepath.Dir(path), "sessions", "blobs", "a"))
	if err != nil || len(blobs) != 2 {
		t.Fatalf("live blob count=%d, err=%v", len(blobs), err)
	}
}

func TestClientLookupTracksCommittedPrefixAndDirtyHistory(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	room := Room{ID: "room", Members: []string{AdminUserID, ManagerUserID}}
	for i := range recentSessionRows + 3 {
		m := Message{ID: fmt.Sprint("m-", i), SenderID: AdminUserID, ClientMessageID: fmt.Sprint("c-", i), Content: "old", CreatedAt: time.Unix(int64(1700000000+i), 0)}
		if i == 1 {
			m.SenderID = ManagerUserID
			m.ClientMessageID = "c-0"
		}
		if i == 2 {
			m.ClientMessageID = "c-0"
		} // Legacy duplicate: keep first-match semantics.
		room.Messages = append(room.Messages, m)
	}
	if err := SaveBootstrap(path, Bootstrap{Rooms: []Room{room}}); err != nil {
		t.Fatal(err)
	}
	s, err := NewServiceFromPath(path)
	if err != nil {
		t.Fatal(err)
	}
	lookup := func(sender, client, id string) {
		t.Helper()
		got, found := s.MessageByClientID(room.ID, sender, client)
		if got.ID != id || found != (id != "") {
			t.Fatalf("lookup %q/%q returned %q, found %v, want %q", sender, client, got.ID, found, id)
		}
	}
	send := func(key string) Message {
		t.Helper()
		m, created, err := s.CreateMessageOnce(CreateMessageRequest{RoomID: room.ID, SenderID: AdminUserID, Content: "new", ClientMessageID: key})
		if err != nil || !created {
			t.Fatalf("create %q: created=%v err=%v", key, created, err)
		}
		return m
	}
	lookup(AdminUserID, "c-0", "m-0")
	msg := send("new")
	lookup(AdminUserID, "c-0", "m-0")
	lookup(ManagerUserID, "c-0", "m-1")
	lookup(AdminUserID, "c-4", "m-4")
	lookup(ManagerUserID, "c-4", "")
	lookup(AdminUserID, "new", msg.ID)
	send("advance")
	lookup(AdminUserID, "c-4", "m-4")
	// A transient move outside the window invalidates offsets before a checkpoint.
	_, err = s.DeliverMessage(DeliverMessageRequest{RoomID: room.ID, SenderID: AdminUserID, MessageID: "m-0", Content: "draft", Transient: true, RefreshCreatedAt: true, Metadata: map[string]any{"csgclaw": map[string]any{"delivery_kind": "activity"}}})
	if err != nil {
		t.Fatal(err)
	}
	lookup(AdminUserID, "c-0", "m-2")
	lookup(ManagerUserID, "c-0", "m-1")
	send("checkpoint")
	lookup(AdminUserID, "c-0", "m-2")
	if _, err := s.ClearRoomMessages(room.ID); err != nil {
		t.Fatal(err)
	}
	lookup(AdminUserID, "c-0", "")
	send("c-0")
}

func TestLargeSessionPrefixCopyIsExact(t *testing.T) {
	prefix := bytes.Repeat([]byte("data"), sessionCopyBytes/2+17)
	src := bytes.NewReader(append(bytes.Clone(prefix), []byte("old tail")...))
	var dst bytes.Buffer
	n, err := copySessionPrefix(&dst, src, int64(len(prefix)))
	if err != nil || n != int64(len(prefix)) || !bytes.Equal(dst.Bytes(), prefix) {
		t.Fatalf("prefix size=%d err=%v", n, err)
	}
	if _, err := copySessionPrefix(&dst, bytes.NewReader(prefix), int64(len(prefix)+1)); err == nil {
		t.Fatal("a truncated prefix was accepted")
	}
}

func TestLargeSessionReplacementSurvivesReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	r := Room{ID: "large", Members: []string{AdminUserID}}
	for i := range 188 {
		r.Messages = append(r.Messages, Message{ID: fmt.Sprint("p-", i), SenderID: AdminUserID, Content: strings.Repeat(fmt.Sprint(i, "."), 4096), CreatedAt: time.Unix(1700000000+int64(i), 0)})
	}
	if err := SaveBootstrap(path, Bootstrap{Rooms: []Room{r}}); err != nil {
		t.Fatal(err)
	}
	s, err := NewServiceFromPath(path)
	if err != nil {
		t.Fatal(err)
	}
	req := DeliverMessageRequest{RoomID: r.ID, SenderID: AdminUserID, MessageID: "update", Content: "old"}
	if _, err = s.DeliverMessage(req); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(filepath.Dir(path), sessionRelativePath(r.ID))
	before, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	prefix := before[:bytes.LastIndexByte(before[:len(before)-1], '\n')+1]
	record := s.Diagnostics().Begin(r.ID, "source", "", "agent", "turn")
	req.Content = "new value"
	if _, err = s.DeliverMessageContext(diagnostics.WithRecord(context.Background(), record), req); err != nil {
		t.Fatal(err)
	}
	after, err := os.ReadFile(file)
	if err != nil || !bytes.HasPrefix(after, prefix) {
		t.Fatalf("changed prefix: %v", err)
	}
	metrics := record.Snapshot().Performance
	if metrics["im.rename"].Count != 1 || metrics["im.clone"].Bytes+metrics["im.prefix_copy"].Bytes != int64(len(prefix)) {
		t.Fatalf("unexpected replacement metrics: %+v", metrics)
	}
	restarted, err := NewServiceFromPath(path)
	if err != nil {
		t.Fatal(err)
	}
	got, err := restarted.ListMessages(r.ID)
	if err != nil || len(got) != len(r.Messages)+1 || got[len(r.Messages)].Content != req.Content {
		t.Fatalf("updated tail lost: %v", err)
	}
}

func TestAppendRollbackProtectsCommittedPrefix(t *testing.T) {
	const prefix = "committed\n"
	for _, tc := range []struct {
		name, tail string
		rollback   bool
	}{
		{"short write", "part", true},
		{"sync failure", "partial\n", true},
		{"another writer", "partial\nlater\n", false},
		{"changed tail", "other!!!", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "a.jsonl")
			if err := os.WriteFile(path, []byte(prefix), 0600); err != nil {
				t.Fatal(err)
			}
			f, err := os.OpenFile(path, sessionAppendFlags(), 0)
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			info, err := f.Stat()
			if err != nil {
				t.Fatal(err)
			}
			if _, err = f.WriteString(tc.tail); err != nil {
				t.Fatal(err)
			}
			written := "partial\n"
			if tc.rollback {
				written = tc.tail
			}
			err = rollbackSessionAppend(f, info, []byte(written))
			if (err == nil) != tc.rollback {
				t.Fatalf("rollback error: %v", err)
			}
			want := prefix
			if !tc.rollback {
				want += tc.tail
			}
			got, err := os.ReadFile(path)
			if err != nil || string(got) != want {
				t.Fatalf("got %q, %v; want %q", got, err, want)
			}
		})
	}
}

func TestSessionCursorRejectsReplacementWithSameStamp(t *testing.T) {
	for _, mode := range []string{"snapshot", "append", "replace"} {
		t.Run(mode, func(t *testing.T) {
			s, path := newSessionFixture(t)
			send := func(id, text string) error {
				_, err := s.DeliverMessage(DeliverMessageRequest{RoomID: "a", SenderID: AdminUserID, MessageID: id, Content: text})
				return err
			}
			if mode != "snapshot" {
				if err := send("second", "two"); err != nil {
					t.Fatal(err)
				}
			}
			if mode == "replace" {
				if err := send("second", "edited"); err != nil {
					t.Fatal(err)
				}
			}
			file := filepath.Join(filepath.Dir(path), sessionRelativePath("a"))
			info, err := os.Stat(file)
			if err != nil {
				t.Fatal(err)
			}
			b, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			altered := bytes.ReplaceAll(b, []byte("first"), []byte("other"))
			if bytes.Equal(b, altered) {
				t.Fatal("missing fixture")
			}
			tmp := file + ".external"
			if err = os.WriteFile(tmp, altered, 0600); err != nil {
				t.Fatal(err)
			}
			if err = os.Chtimes(tmp, info.ModTime(), info.ModTime()); err != nil {
				t.Fatal(err)
			}
			if err = os.Rename(tmp, file); err != nil {
				t.Fatal(err)
			}
			if err := send("third", "three"); err == nil {
				t.Fatal("appended to replaced file")
			}
			if got, err := os.ReadFile(file); err != nil || !bytes.Equal(got, altered) {
				t.Fatal("replacement was modified")
			}
		})
	}
}
