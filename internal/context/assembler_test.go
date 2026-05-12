package context

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/AbhishekChauhan1112/browski/internal/memory"
)

type fixedBranch string

func (f fixedBranch) CurrentBranch(string) string { return string(f) }

func newStore(t *testing.T) *memory.Store {
	t.Helper()
	store, err := memory.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

func TestBuildContextPacketUnknownProject(t *testing.T) {
	asm := NewAssembler(newStore(t), fixedBranch(""))
	if _, err := asm.BuildContextPacket(t.TempDir()); err == nil {
		t.Fatal("expected error for unknown project")
	}
}

func TestBuildContextPacketHappyPath(t *testing.T) {
	store := newStore(t)
	asm := NewAssembler(store, fixedBranch("feat/x"))

	dir := t.TempDir()
	p, _ := store.RegisterProject(dir)
	_, _ = store.RecordEvent(p.ID, "", "file_write", `{"path":"main.go"}`)
	_, _ = store.RecordEvent(p.ID, "", "failed_attempt", "tried setting GOMAXPROCS to 1")
	_, _ = store.RecordEvent(p.ID, "", "hypothesis", "the latency is DNS")
	_, _ = store.SaveDecision(p.ID, "use sqlite", "local store", "WAL mode")
	_ = store.UpdateFileSummary(p.ID, "main.go", "")

	packet, err := asm.BuildContextPacket(dir)
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	if packet.CurrentBranch != "feat/x" {
		t.Errorf("branch = %q", packet.CurrentBranch)
	}
	if len(packet.RecentEvents) != 3 {
		t.Errorf("events = %d", len(packet.RecentEvents))
	}
	if len(packet.FailedAttempts) != 1 || packet.FailedAttempts[0] != "tried setting GOMAXPROCS to 1" {
		t.Errorf("failed_attempts = %v", packet.FailedAttempts)
	}
	if len(packet.Hypotheses) != 1 || packet.Hypotheses[0] != "the latency is DNS" {
		t.Errorf("hypotheses = %v", packet.Hypotheses)
	}
	if len(packet.Decisions) != 1 {
		t.Errorf("decisions = %d", len(packet.Decisions))
	}
	if len(packet.ActiveFiles) != 1 || packet.ActiveFiles[0] != "main.go" {
		t.Errorf("active_files = %v", packet.ActiveFiles)
	}
}

func TestFormatPromptIncludesAllSections(t *testing.T) {
	store := newStore(t)
	asm := NewAssembler(store, fixedBranch("main"))
	dir := t.TempDir()
	p, _ := store.RegisterProject(dir)
	_, _ = store.RecordEvent(p.ID, "", "file_write", "")
	_, _ = store.RecordEvent(p.ID, "", "failed_attempt", "stale cache caused 404")
	_, _ = store.RecordEvent(p.ID, "", "hypothesis", "leak in retry middleware")
	_, _ = store.SaveDecision(p.ID, "favor explicit timeouts", "", "")
	_ = store.UpdateFileSummary(p.ID, "api.go", "")
	sess, _ := store.StartSession(p.ID, "vscode")
	_ = store.EndSession(sess.ID, "wrote integration tests")

	packet, err := asm.BuildContextPacket(dir)
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	out := FormatPrompt(packet)
	wantSubstrings := []string{
		"## Browski Context:",
		"Current branch: main",
		"### Active files",
		"api.go",
		"### Last session",
		"vscode",
		"### Recent decisions",
		"favor explicit timeouts",
		"### Recent events",
		"### Failed attempts",
		"stale cache caused 404",
		"### Open hypotheses",
		"leak in retry middleware",
	}
	for _, w := range wantSubstrings {
		if !strings.Contains(out, w) {
			t.Errorf("FormatPrompt missing %q\n---\n%s", w, out)
		}
	}
}

func TestDecodePayloadJSONMessage(t *testing.T) {
	got := decodePayload(`{"message":"hello","extra":"x"}`)
	if got != "hello" {
		t.Errorf("decoded = %q", got)
	}
	if got := decodePayload("plain text"); got != "plain text" {
		t.Errorf("plain = %q", got)
	}
	if got := decodePayload(`{"foo":1}`); got != `{"foo":1}` {
		t.Errorf("opaque json should fall through, got %q", got)
	}
}

func TestTruncate(t *testing.T) {
	if got := truncate("abcdef", 3); got != "abc…" {
		t.Errorf("got %q", got)
	}
	if got := truncate("abc", 5); got != "abc" {
		t.Errorf("got %q", got)
	}
}
