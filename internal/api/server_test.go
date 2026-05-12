package api

import (
	"bytes"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	bcontext "github.com/AbhishekChauhan1112/browski/internal/context"
	"github.com/AbhishekChauhan1112/browski/internal/memory"
)

type stubWatcher struct {
	registered []string
}

func (s *stubWatcher) WatchProject(_, path string) error {
	s.registered = append(s.registered, path)
	return nil
}
func (s *stubWatcher) UnwatchProject(string) error { return nil }

type stubGit struct{ branch string }

func (s *stubGit) WatchProject(_, _ string) error { return nil }
func (s *stubGit) UnwatchProject(string)          {}
func (s *stubGit) CurrentBranch(string) string    { return s.branch }

func newTestServer(t *testing.T) (*httptest.Server, *Server) {
	t.Helper()
	store, err := memory.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	git := &stubGit{branch: "main"}
	asm := bcontext.NewAssembler(store, git)
	srv := NewServer("", store, asm, &stubWatcher{}, git, log.New(io.Discard, "", 0))
	ts := httptest.NewServer(srv.server.Handler)
	t.Cleanup(ts.Close)
	return ts, srv
}

func mustJSON(t *testing.T, body any) io.Reader {
	t.Helper()
	b, err := json.Marshal(body)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return bytes.NewReader(b)
}

func decodeBody(t *testing.T, resp *http.Response, into any) {
	t.Helper()
	defer resp.Body.Close()
	if err := json.NewDecoder(resp.Body).Decode(into); err != nil {
		t.Fatalf("decode: %v", err)
	}
}

func TestHealth(t *testing.T) {
	ts, _ := newTestServer(t)
	resp, err := http.Get(ts.URL + "/health")
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if resp.StatusCode != 200 {
		t.Fatalf("status %d", resp.StatusCode)
	}
	var got map[string]string
	decodeBody(t, resp, &got)
	if got["status"] != "ok" || got["version"] == "" {
		t.Errorf("body: %v", got)
	}
}

func TestRegisterAndContextRoundTrip(t *testing.T) {
	ts, _ := newTestServer(t)
	dir := t.TempDir()

	resp, err := http.Post(ts.URL+"/project/register", "application/json",
		mustJSON(t, map[string]string{"path": dir, "ide": "test"}))
	if err != nil {
		t.Fatalf("register: %v", err)
	}
	if resp.StatusCode != 200 {
		t.Fatalf("status %d", resp.StatusCode)
	}
	var reg map[string]string
	decodeBody(t, resp, &reg)
	if reg["project_id"] == "" || reg["session_id"] == "" {
		t.Fatalf("missing ids: %v", reg)
	}

	dr, err := http.Post(ts.URL+"/decision", "application/json",
		mustJSON(t, map[string]string{
			"project_path": dir,
			"description":  "use json",
			"context":      "easy",
			"outcome":      "ok",
		}))
	if err != nil {
		t.Fatalf("decision: %v", err)
	}
	if dr.StatusCode != 200 {
		t.Fatalf("decision status %d", dr.StatusCode)
	}
	dr.Body.Close()

	cr, err := http.Get(ts.URL + "/context?path=" + dir)
	if err != nil {
		t.Fatalf("context: %v", err)
	}
	var packet bcontext.ContextPacket
	decodeBody(t, cr, &packet)
	if packet.CurrentBranch != "main" {
		t.Errorf("branch = %q", packet.CurrentBranch)
	}
	if len(packet.Decisions) != 1 || packet.Decisions[0].Description != "use json" {
		t.Errorf("decisions = %v", packet.Decisions)
	}

	cr2, err := http.Get(ts.URL + "/context?path=" + dir + "&format=text")
	if err != nil {
		t.Fatalf("text context: %v", err)
	}
	defer cr2.Body.Close()
	body, _ := io.ReadAll(cr2.Body)
	if !strings.Contains(string(body), "use json") {
		t.Errorf("text output missing decision: %s", body)
	}
}

func TestEventRequiresRegisteredProject(t *testing.T) {
	ts, _ := newTestServer(t)
	resp, err := http.Post(ts.URL+"/event", "application/json",
		mustJSON(t, map[string]string{
			"project_path": t.TempDir(),
			"type":         "ai_response",
			"payload":      "x",
		}))
	if err != nil {
		t.Fatalf("post: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 404 {
		t.Errorf("status = %d", resp.StatusCode)
	}
}

func TestRegisterRequiresPath(t *testing.T) {
	ts, _ := newTestServer(t)
	resp, err := http.Post(ts.URL+"/project/register", "application/json",
		mustJSON(t, map[string]string{}))
	if err != nil {
		t.Fatalf("post: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 400 {
		t.Errorf("status = %d", resp.StatusCode)
	}
}

func TestProjectsListReflectsRegistrations(t *testing.T) {
	ts, _ := newTestServer(t)
	dir := t.TempDir()
	_, _ = http.Post(ts.URL+"/project/register", "application/json",
		mustJSON(t, map[string]string{"path": dir, "ide": "test"}))

	resp, err := http.Get(ts.URL + "/projects")
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	var projects []map[string]any
	decodeBody(t, resp, &projects)
	if len(projects) != 1 {
		t.Fatalf("len = %d", len(projects))
	}
}

func TestShutdownHookFires(t *testing.T) {
	ts, srv := newTestServer(t)
	called := make(chan struct{}, 1)
	srv.SetShutdownHook(func() { called <- struct{}{} })

	resp, err := http.Post(ts.URL+"/shutdown", "application/json", nil)
	if err != nil {
		t.Fatalf("post: %v", err)
	}
	if resp.StatusCode != 200 {
		t.Fatalf("status %d", resp.StatusCode)
	}
	resp.Body.Close()

	select {
	case <-called:
	case <-time.After(2 * time.Second):
		t.Error("shutdown hook never fired")
	}
}

func TestCORSAllowsLocalhostOnly(t *testing.T) {
	ts, _ := newTestServer(t)

	cases := []struct {
		origin string
		want   bool
	}{
		{"http://localhost:3000", true},
		{"http://127.0.0.1:5173", true},
		{"http://[::1]:7878", true},
		{"https://evil.com", false},
		{"http://example.org", false},
	}
	for _, c := range cases {
		req, _ := http.NewRequest("GET", ts.URL+"/health", nil)
		req.Header.Set("Origin", c.origin)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("%s: %v", c.origin, err)
		}
		got := resp.Header.Get("Access-Control-Allow-Origin")
		if c.want && got != c.origin {
			t.Errorf("%s should be allowed, got %q", c.origin, got)
		}
		if !c.want && got != "" {
			t.Errorf("%s should be blocked, got %q", c.origin, got)
		}
		resp.Body.Close()
	}
}
