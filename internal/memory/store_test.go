package memory

import (
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func newTestStore(t *testing.T) *Store {
	t.Helper()
	dir := t.TempDir()
	store, err := Open(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

func TestRegisterProjectIdempotent(t *testing.T) {
	s := newTestStore(t)
	dir := t.TempDir()

	first, err := s.RegisterProject(dir)
	if err != nil {
		t.Fatalf("first register: %v", err)
	}
	if first.ID == "" {
		t.Fatal("expected non-empty id")
	}

	// Second registration returns the same row but updates last_active.
	time.Sleep(10 * time.Millisecond)
	second, err := s.RegisterProject(dir)
	if err != nil {
		t.Fatalf("second register: %v", err)
	}
	if second.ID != first.ID {
		t.Errorf("project id changed: %s != %s", second.ID, first.ID)
	}
	if !second.LastActive.After(first.LastActive) {
		t.Errorf("last_active should advance: %v vs %v", second.LastActive, first.LastActive)
	}
}

func TestSessionLifecycle(t *testing.T) {
	s := newTestStore(t)
	dir := t.TempDir()

	p, err := s.RegisterProject(dir)
	if err != nil {
		t.Fatalf("register: %v", err)
	}
	sess, err := s.StartSession(p.ID, "test-ide")
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	if sess.IDE != "test-ide" {
		t.Errorf("ide = %q", sess.IDE)
	}
	if sess.EndedAt != nil {
		t.Error("session should be open")
	}
	if err := s.EndSession(sess.ID, "did things"); err != nil {
		t.Fatalf("end: %v", err)
	}

	last, err := s.GetLastSession(p.ID)
	if err != nil {
		t.Fatalf("last: %v", err)
	}
	if last.Summary != "did things" {
		t.Errorf("summary = %q", last.Summary)
	}
	if last.EndedAt == nil {
		t.Error("ended_at should be set")
	}
}

func TestRecordEventAndQuery(t *testing.T) {
	s := newTestStore(t)
	dir := t.TempDir()

	p, _ := s.RegisterProject(dir)
	for i, kind := range []string{"file_write", "file_write", "failed_attempt", "hypothesis"} {
		if _, err := s.RecordEvent(p.ID, "", kind, "payload"); err != nil {
			t.Fatalf("event %d: %v", i, err)
		}
		time.Sleep(time.Millisecond)
	}

	all, err := s.GetRecentEvents(p.ID, 10)
	if err != nil {
		t.Fatalf("recent: %v", err)
	}
	if len(all) != 4 {
		t.Errorf("len(events) = %d, want 4", len(all))
	}
	if all[0].Type != "hypothesis" {
		t.Errorf("first should be newest (hypothesis), got %s", all[0].Type)
	}

	failures, err := s.GetEventsByType(p.ID, "failed_attempt", 5)
	if err != nil {
		t.Fatalf("by type: %v", err)
	}
	if len(failures) != 1 || failures[0].Type != "failed_attempt" {
		t.Errorf("failed_attempt query wrong: %v", failures)
	}
}

func TestSaveAndGetDecisions(t *testing.T) {
	s := newTestStore(t)
	dir := t.TempDir()

	p, _ := s.RegisterProject(dir)
	if _, err := s.SaveDecision(p.ID, "use SQLite", "needed local storage", "WAL mode"); err != nil {
		t.Fatalf("save: %v", err)
	}
	if _, err := s.SaveDecision(p.ID, "ignore node_modules", "noise", ""); err != nil {
		t.Fatalf("save 2: %v", err)
	}
	ds, err := s.GetDecisions(p.ID)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if len(ds) != 2 {
		t.Errorf("decisions = %d, want 2", len(ds))
	}
}

func TestUpdateFileSummaryUpsert(t *testing.T) {
	s := newTestStore(t)
	dir := t.TempDir()

	p, _ := s.RegisterProject(dir)
	if err := s.UpdateFileSummary(p.ID, "main.go", "v1"); err != nil {
		t.Fatalf("first: %v", err)
	}
	if err := s.UpdateFileSummary(p.ID, "main.go", "v2"); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	files, err := s.GetActiveFiles(p.ID, 10)
	if err != nil {
		t.Fatalf("active: %v", err)
	}
	if len(files) != 1 || files[0] != "main.go" {
		t.Errorf("active files = %v", files)
	}
}

func TestEndSessionNotFound(t *testing.T) {
	s := newTestStore(t)
	if err := s.EndSession("does-not-exist", "x"); !errors.Is(err, ErrNotFound) {
		t.Errorf("want ErrNotFound, got %v", err)
	}
}

func TestGetProjectByPathNotFound(t *testing.T) {
	s := newTestStore(t)
	_, err := s.GetProjectByPath(t.TempDir())
	if !errors.Is(err, ErrNotFound) {
		t.Errorf("want ErrNotFound, got %v", err)
	}
}
