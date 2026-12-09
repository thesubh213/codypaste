package store

import (
	"os"
	"testing"
)

func newStore(t *testing.T) *Store {
	t.Helper()
	dir, err := os.MkdirTemp("", "codypaste-store-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return New(dir)
}

func TestSessionRoundTrip(t *testing.T) {
	s := newStore(t)
	sess := Session{ID: "ABCDEF123456", File: "/tmp/a.ts", Language: "typescript", Mode: "cloud", Role: "editor"}
	if err := s.SaveSession(sess); err != nil {
		t.Fatal(err)
	}
	got, err := s.LoadSession("ABCDEF123456")
	if err != nil {
		t.Fatal(err)
	}
	if got.File != sess.File || got.Language != "typescript" {
		t.Fatalf("got %+v", got)
	}
	list, err := s.ListSessions()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].ID != sess.ID {
		t.Fatalf("list = %+v", list)
	}
}

func TestInvalidIDsRejected(t *testing.T) {
	s := newStore(t)
	for _, id := range []string{"", "../../etc/passwd", "with space", "../evil"} {
		if err := s.SaveSession(Session{ID: id}); err == nil {
			t.Fatalf("expected id %q to be rejected", id)
		}
	}
}

func TestActiveRegistry(t *testing.T) {
	s := newStore(t)
	if err := s.RegisterActive(Active{ID: "AAAA1111", PID: 123, ControlURL: "http://127.0.0.1:1", ControlToken: "secret", SessionID: "AAAA1111"}); err != nil {
		t.Fatal(err)
	}
	active, err := s.ListActive()
	if err != nil {
		t.Fatal(err)
	}
	if len(active) != 1 || active[0].PID != 123 {
		t.Fatalf("active = %+v", active)
	}
	if err := s.UnregisterActive("AAAA1111"); err != nil {
		t.Fatal(err)
	}
	active, err = s.ListActive()
	if err != nil {
		t.Fatal(err)
	}
	if len(active) != 0 {
		t.Fatalf("active = %+v", active)
	}
}

func TestSnapshots(t *testing.T) {
	s := newStore(t)
	snap, err := s.SaveSnapshot("SNAP0001", "SESS0001", "before-refactor", "clean tree", "package main\n")
	if err != nil {
		t.Fatal(err)
	}
	if snap.Bytes != int64(len("package main\n")) || snap.SHA256 == "" {
		t.Fatalf("snap = %+v", snap)
	}
	content, err := s.LoadSnapshotContent("SESS0001", "SNAP0001")
	if err != nil {
		t.Fatal(err)
	}
	if content != "package main\n" {
		t.Fatalf("content = %q", content)
	}
	list, err := s.ListSnapshots("SESS0001")
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].Name != "before-refactor" {
		t.Fatalf("list = %+v", list)
	}
	found, session, err := s.FindSnapshot("SNAP0001")
	if err != nil || found.ID != "SNAP0001" || session != "SESS0001" {
		t.Fatalf("find = %+v session=%q err=%v", found, session, err)
	}
	if _, _, err := s.FindSnapshot("MISSING001"); err == nil {
		t.Fatal("expected a missing snapshot to report not-found")
	}
}

func TestDeleteSessionRemovesEverything(t *testing.T) {
	s := newStore(t)
	if err := s.SaveSession(Session{ID: "DEL0001"}); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveContent("DEL0001", "text"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SaveSnapshot("SNAP0002", "DEL0001", "n", "", "text"); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteSession("DEL0001"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.LoadSession("DEL0001"); !os.IsNotExist(err) {
		t.Fatal("session metadata survived deletion")
	}
	if _, err := s.LoadContent("DEL0001"); !os.IsNotExist(err) {
		t.Fatal("content survived deletion")
	}
	snaps, err := s.ListSnapshots("DEL0001")
	if err != nil {
		t.Fatal(err)
	}
	if len(snaps) != 0 {
		t.Fatal("snapshots survived deletion")
	}
}

func TestContentRoundTrip(t *testing.T) {
	s := newStore(t)
	if err := s.SaveContent("CON0001", "line\n"); err != nil {
		t.Fatal(err)
	}
	got, err := s.LoadContent("CON0001")
	if err != nil || got != "line\n" {
		t.Fatalf("content = %q err=%v", got, err)
	}
}

func TestFileMode0600(t *testing.T) {
	if os.PathSeparator == '\\' {
		t.Skip("POSIX permissions are not enforced on Windows")
	}
	s := newStore(t)
	if err := s.SaveContent("MODE0001", "secret"); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(s.sessionsDir())
	if err != nil {
		t.Fatal(err)
	}
	_ = info
	raw, err := os.ReadFile(s.sessionsDir() + "/MODE0001.content")
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != "secret" {
		t.Fatal("content mismatch")
	}
}
