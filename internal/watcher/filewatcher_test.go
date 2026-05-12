package watcher

import (
	"io"
	"log"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/AbhishekChauhan1112/browski/internal/memory"
)

func newTestStore(t *testing.T) *memory.Store {
	t.Helper()
	store, err := memory.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

func TestIsIgnoredPath(t *testing.T) {
	cases := []struct {
		rel  string
		want bool
	}{
		{".git", true},
		{".git/objects/ab/cd", true},
		{"node_modules/foo", true},
		{"src/main.go", false},
		{"vendor/x", true},
		{"deep/.browski/state", true},
		{"", false},
	}
	for _, c := range cases {
		if got := isIgnoredPath(c.rel); got != c.want {
			t.Errorf("isIgnoredPath(%q) = %v, want %v", c.rel, got, c.want)
		}
	}
}

func TestIsIgnoredFile(t *testing.T) {
	cases := []struct {
		path string
		want bool
	}{
		{"main.go", false},
		{"image.PNG", true},
		{"archive.zip", true},
		{"db.sqlite3", true},
		{"plain.txt", false},
	}
	for _, c := range cases {
		if got := isIgnoredFile(c.path); got != c.want {
			t.Errorf("isIgnoredFile(%q) = %v, want %v", c.path, got, c.want)
		}
	}
}

func TestFileWatcherRecordsWriteEvent(t *testing.T) {
	store := newTestStore(t)
	root := t.TempDir()
	p, err := store.RegisterProject(root)
	if err != nil {
		t.Fatalf("register: %v", err)
	}

	logger := log.New(io.Discard, "", 0)
	fw, err := NewFileWatcher(store, logger)
	if err != nil {
		t.Fatalf("new: %v", err)
	}
	fw.Start()
	t.Cleanup(func() { _ = fw.Stop() })

	if err := fw.WatchProject(p.ID, root); err != nil {
		t.Fatalf("watch: %v", err)
	}

	target := filepath.Join(root, "hello.go")
	if err := os.WriteFile(target, []byte("package main\n"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}

	// Allow fsnotify + our 300ms debounce to fire.
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		events, err := store.GetRecentEvents(p.ID, 10)
		if err != nil {
			t.Fatalf("recent: %v", err)
		}
		if len(events) > 0 {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatal("expected at least one file event within 3s")
}

func TestFileWatcherIgnoresHiddenDirs(t *testing.T) {
	store := newTestStore(t)
	root := t.TempDir()
	p, _ := store.RegisterProject(root)

	if err := os.MkdirAll(filepath.Join(root, ".git"), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}

	logger := log.New(io.Discard, "", 0)
	fw, err := NewFileWatcher(store, logger)
	if err != nil {
		t.Fatalf("new: %v", err)
	}
	fw.Start()
	t.Cleanup(func() { _ = fw.Stop() })

	if err := fw.WatchProject(p.ID, root); err != nil {
		t.Fatalf("watch: %v", err)
	}

	// Writing inside .git should NOT produce an event.
	if err := os.WriteFile(filepath.Join(root, ".git", "HEAD"), []byte("ref"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	time.Sleep(700 * time.Millisecond)

	events, err := store.GetRecentEvents(p.ID, 10)
	if err != nil {
		t.Fatalf("recent: %v", err)
	}
	if len(events) != 0 {
		t.Errorf("expected no events from .git, got %d: %+v", len(events), events)
	}
}
