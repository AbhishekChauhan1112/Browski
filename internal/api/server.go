package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"strings"
	"time"

	bcontext "github.com/AbhishekChauhan1112/browski/internal/context"
	"github.com/AbhishekChauhan1112/browski/internal/memory"
)

const Version = "0.1.0"

// ProjectWatcher abstracts the file + git watcher subsystems so the API can
// register/unregister projects without knowing the watcher concrete types.
type ProjectWatcher interface {
	WatchProject(projectID, path string) error
	UnwatchProject(path string) error
}

// GitProjectWatcher is the lightweight git-side watcher counterpart.
type GitProjectWatcher interface {
	WatchProject(projectID, path string) error
	UnwatchProject(path string)
}

type Server struct {
	addr      string
	store     *memory.Store
	assembler *bcontext.Assembler
	files     ProjectWatcher
	git       GitProjectWatcher
	logger    *log.Logger
	server    *http.Server
	shutdown  func()
}

// SetShutdownHook registers a callback fired when POST /shutdown is hit. The
// hook should return quickly; it is invoked in a fresh goroutine so the HTTP
// response can flush before the server tears down.
func (s *Server) SetShutdownHook(fn func()) {
	s.shutdown = fn
}

func NewServer(addr string, store *memory.Store, assembler *bcontext.Assembler,
	files ProjectWatcher, git GitProjectWatcher, logger *log.Logger) *Server {
	s := &Server{
		addr:      addr,
		store:     store,
		assembler: assembler,
		files:     files,
		git:       git,
		logger:    logger,
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/health", s.handleHealth)
	mux.HandleFunc("/project/register", s.handleRegisterProject)
	mux.HandleFunc("/context", s.handleContext)
	mux.HandleFunc("/event", s.handleEvent)
	mux.HandleFunc("/decision", s.handleDecision)
	mux.HandleFunc("/decisions", s.handleDecisions)
	mux.HandleFunc("/sessions", s.handleSessions)
	mux.HandleFunc("/session/end", s.handleEndSession)
	mux.HandleFunc("/projects", s.handleProjects)
	mux.HandleFunc("/shutdown", s.handleShutdown)

	handler := chain(mux,
		withRecover(logger),
		withRequestLog(logger),
		withCORS,
		trimTrailingSlash,
	)

	s.server = &http.Server{
		Addr:              addr,
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      15 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	return s
}

// Start begins serving in a background goroutine and returns once the listener
// is bound (or fails to bind). Errors after that point are sent to errCh.
func (s *Server) Start(errCh chan<- error) error {
	ln, err := net.Listen("tcp", s.addr)
	if err != nil {
		return fmt.Errorf("listen %s: %w", s.addr, err)
	}
	go func() {
		if err := s.server.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()
	s.logger.Printf("api listening on %s", s.addr)
	return nil
}

func (s *Server) Stop(ctx context.Context) error {
	return s.server.Shutdown(ctx)
}

// ---- handlers ----

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{
		"status":  "ok",
		"version": Version,
	})
}

type registerProjectReq struct {
	Path string `json:"path"`
	IDE  string `json:"ide"`
}

func (s *Server) handleRegisterProject(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var req registerProjectReq
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if strings.TrimSpace(req.Path) == "" {
		writeError(w, http.StatusBadRequest, "path is required")
		return
	}

	project, err := s.store.RegisterProject(req.Path)
	if err != nil {
		s.logger.Printf("register project %s: %v", req.Path, err)
		writeError(w, http.StatusInternalServerError, "failed to register project")
		return
	}

	if s.files != nil {
		if err := s.files.WatchProject(project.ID, project.Path); err != nil {
			s.logger.Printf("file watch %s: %v", project.Path, err)
		}
	}
	if s.git != nil {
		if err := s.git.WatchProject(project.ID, project.Path); err != nil {
			s.logger.Printf("git watch %s: %v", project.Path, err)
		}
	}

	session, err := s.store.StartSession(project.ID, req.IDE)
	if err != nil {
		s.logger.Printf("start session for %s: %v", project.ID, err)
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"project_id": project.ID,
		"session_id": session.ID,
		"path":       project.Path,
		"name":       project.Name,
		"status":     "watching",
	})
}

func (s *Server) handleContext(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	path := r.URL.Query().Get("path")
	if path == "" {
		writeError(w, http.StatusBadRequest, "path query parameter is required")
		return
	}
	packet, err := s.assembler.BuildContextPacket(path)
	if err != nil {
		if errors.Is(err, memory.ErrNotFound) {
			writeError(w, http.StatusNotFound, "project not registered")
			return
		}
		s.logger.Printf("build context %s: %v", path, err)
		writeError(w, http.StatusInternalServerError, "failed to build context")
		return
	}

	format := r.URL.Query().Get("format")
	if format == "text" || format == "prompt" {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(bcontext.FormatPrompt(packet)))
		return
	}
	writeJSON(w, http.StatusOK, packet)
}

type eventReq struct {
	ProjectPath string `json:"project_path"`
	SessionID   string `json:"session_id"`
	Type        string `json:"type"`
	Payload     string `json:"payload"`
}

func (s *Server) handleEvent(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var req eventReq
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if strings.TrimSpace(req.ProjectPath) == "" || strings.TrimSpace(req.Type) == "" {
		writeError(w, http.StatusBadRequest, "project_path and type are required")
		return
	}
	project, err := s.store.GetProjectByPath(req.ProjectPath)
	if err != nil {
		if errors.Is(err, memory.ErrNotFound) {
			writeError(w, http.StatusNotFound, "project not registered")
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to lookup project")
		return
	}
	ev, err := s.store.RecordEvent(project.ID, req.SessionID, req.Type, req.Payload)
	if err != nil {
		s.logger.Printf("record event: %v", err)
		writeError(w, http.StatusInternalServerError, "failed to record event")
		return
	}
	writeJSON(w, http.StatusOK, ev)
}

type decisionReq struct {
	ProjectPath string `json:"project_path"`
	Description string `json:"description"`
	Context     string `json:"context"`
	Outcome     string `json:"outcome"`
}

func (s *Server) handleDecision(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var req decisionReq
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if strings.TrimSpace(req.ProjectPath) == "" || strings.TrimSpace(req.Description) == "" {
		writeError(w, http.StatusBadRequest, "project_path and description are required")
		return
	}
	project, err := s.store.GetProjectByPath(req.ProjectPath)
	if err != nil {
		if errors.Is(err, memory.ErrNotFound) {
			writeError(w, http.StatusNotFound, "project not registered")
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to lookup project")
		return
	}
	d, err := s.store.SaveDecision(project.ID, req.Description, req.Context, req.Outcome)
	if err != nil {
		s.logger.Printf("save decision: %v", err)
		writeError(w, http.StatusInternalServerError, "failed to save decision")
		return
	}
	writeJSON(w, http.StatusOK, d)
}

func (s *Server) handleDecisions(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	path := r.URL.Query().Get("path")
	if path == "" {
		writeError(w, http.StatusBadRequest, "path query parameter is required")
		return
	}
	project, err := s.store.GetProjectByPath(path)
	if err != nil {
		if errors.Is(err, memory.ErrNotFound) {
			writeError(w, http.StatusNotFound, "project not registered")
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to lookup project")
		return
	}
	decisions, err := s.store.GetDecisions(project.ID)
	if err != nil {
		s.logger.Printf("get decisions: %v", err)
		writeError(w, http.StatusInternalServerError, "failed to read decisions")
		return
	}
	if decisions == nil {
		decisions = []memory.Decision{}
	}
	writeJSON(w, http.StatusOK, decisions)
}

func (s *Server) handleSessions(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	path := r.URL.Query().Get("path")
	if path == "" {
		writeError(w, http.StatusBadRequest, "path query parameter is required")
		return
	}
	project, err := s.store.GetProjectByPath(path)
	if err != nil {
		if errors.Is(err, memory.ErrNotFound) {
			writeError(w, http.StatusNotFound, "project not registered")
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to lookup project")
		return
	}
	sessions, err := s.store.GetRecentSessions(project.ID, 10)
	if err != nil {
		s.logger.Printf("get sessions: %v", err)
		writeError(w, http.StatusInternalServerError, "failed to read sessions")
		return
	}
	if sessions == nil {
		sessions = []memory.Session{}
	}
	writeJSON(w, http.StatusOK, sessions)
}

type endSessionReq struct {
	SessionID string `json:"session_id"`
	Summary   string `json:"summary"`
}

func (s *Server) handleEndSession(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var req endSessionReq
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if strings.TrimSpace(req.SessionID) == "" {
		writeError(w, http.StatusBadRequest, "session_id is required")
		return
	}
	if err := s.store.EndSession(req.SessionID, req.Summary); err != nil {
		if errors.Is(err, memory.ErrNotFound) {
			writeError(w, http.StatusNotFound, "session not found")
			return
		}
		s.logger.Printf("end session %s: %v", req.SessionID, err)
		writeError(w, http.StatusInternalServerError, "failed to end session")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ended"})
}

func (s *Server) handleProjects(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	projects, err := s.store.ListProjects()
	if err != nil {
		s.logger.Printf("list projects: %v", err)
		writeError(w, http.StatusInternalServerError, "failed to list projects")
		return
	}
	if projects == nil {
		projects = []memory.Project{}
	}
	writeJSON(w, http.StatusOK, projects)
}

func (s *Server) handleShutdown(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	hook := s.shutdown
	if hook == nil {
		writeError(w, http.StatusServiceUnavailable, "shutdown not wired")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "shutting down"})
	go func() {
		// Give the response a beat to flush before the daemon tears the
		// listener down underneath us.
		time.Sleep(50 * time.Millisecond)
		hook()
	}()
}

// ---- helpers ----

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		// At this point headers are already flushed; nothing useful to do but log.
		_ = err
	}
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

func decodeJSON(r *http.Request, v any) error {
	if r.Body == nil {
		return fmt.Errorf("empty body")
	}
	defer r.Body.Close()
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return fmt.Errorf("invalid json: %w", err)
	}
	return nil
}
