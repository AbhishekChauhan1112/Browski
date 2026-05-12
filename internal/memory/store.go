package memory

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"time"

	_ "github.com/mattn/go-sqlite3"
)

type Project struct {
	ID         string    `json:"id"`
	Path       string    `json:"path"`
	Name       string    `json:"name"`
	LastActive time.Time `json:"last_active"`
	CreatedAt  time.Time `json:"created_at"`
}

type Session struct {
	ID        string     `json:"id"`
	ProjectID string     `json:"project_id"`
	IDE       string     `json:"ide"`
	StartedAt time.Time  `json:"started_at"`
	EndedAt   *time.Time `json:"ended_at,omitempty"`
	Summary   string     `json:"summary"`
}

type Event struct {
	ID        string    `json:"id"`
	ProjectID string    `json:"project_id"`
	SessionID string    `json:"session_id"`
	Type      string    `json:"type"`
	Payload   string    `json:"payload"`
	Timestamp time.Time `json:"timestamp"`
}

type Decision struct {
	ID          string    `json:"id"`
	ProjectID   string    `json:"project_id"`
	Description string    `json:"description"`
	Context     string    `json:"context"`
	Outcome     string    `json:"outcome"`
	Timestamp   time.Time `json:"timestamp"`
}

type FileSummary struct {
	ID           string    `json:"id"`
	ProjectID    string    `json:"project_id"`
	Path         string    `json:"path"`
	LastModified time.Time `json:"last_modified"`
	Summary      string    `json:"summary"`
}

type Store struct {
	db *sql.DB
	mu sync.Mutex
}

func Open(dbPath string) (*Store, error) {
	dsn := fmt.Sprintf("file:%s?_journal=WAL&_busy_timeout=5000&_foreign_keys=on", dbPath)
	db, err := sql.Open("sqlite3", dsn)
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}
	db.SetMaxOpenConns(1)
	if err := db.Ping(); err != nil {
		return nil, fmt.Errorf("ping sqlite: %w", err)
	}
	s := &Store{db: db}
	if err := s.migrate(); err != nil {
		return nil, fmt.Errorf("migrate: %w", err)
	}
	return s, nil
}

func (s *Store) Close() error {
	return s.db.Close()
}

func (s *Store) migrate() error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS projects (
			id          TEXT PRIMARY KEY,
			path        TEXT NOT NULL UNIQUE,
			name        TEXT NOT NULL,
			last_active DATETIME NOT NULL,
			created_at  DATETIME NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS sessions (
			id         TEXT PRIMARY KEY,
			project_id TEXT NOT NULL,
			ide        TEXT NOT NULL,
			started_at DATETIME NOT NULL,
			ended_at   DATETIME,
			summary    TEXT NOT NULL DEFAULT '',
			FOREIGN KEY(project_id) REFERENCES projects(id) ON DELETE CASCADE
		)`,
		`CREATE TABLE IF NOT EXISTS events (
			id         TEXT PRIMARY KEY,
			project_id TEXT NOT NULL,
			session_id TEXT NOT NULL DEFAULT '',
			type       TEXT NOT NULL,
			payload    TEXT NOT NULL,
			timestamp  DATETIME NOT NULL,
			FOREIGN KEY(project_id) REFERENCES projects(id) ON DELETE CASCADE
		)`,
		`CREATE TABLE IF NOT EXISTS decisions (
			id          TEXT PRIMARY KEY,
			project_id  TEXT NOT NULL,
			description TEXT NOT NULL,
			context     TEXT NOT NULL,
			outcome     TEXT NOT NULL,
			timestamp   DATETIME NOT NULL,
			FOREIGN KEY(project_id) REFERENCES projects(id) ON DELETE CASCADE
		)`,
		`CREATE TABLE IF NOT EXISTS files (
			id            TEXT PRIMARY KEY,
			project_id    TEXT NOT NULL,
			path          TEXT NOT NULL,
			last_modified DATETIME NOT NULL,
			summary       TEXT NOT NULL DEFAULT '',
			UNIQUE(project_id, path),
			FOREIGN KEY(project_id) REFERENCES projects(id) ON DELETE CASCADE
		)`,
		`CREATE INDEX IF NOT EXISTS idx_events_project_ts ON events(project_id, timestamp DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_decisions_project_ts ON decisions(project_id, timestamp DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_sessions_project_started ON sessions(project_id, started_at DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_files_project ON files(project_id)`,
	}
	for _, q := range stmts {
		if _, err := s.db.Exec(q); err != nil {
			return fmt.Errorf("exec %q: %w", q, err)
		}
	}
	return nil
}

func newID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("id-%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(b)
}

// RegisterProject upserts a project by absolute path. The path is normalized
// (cleaned + made absolute when possible) before lookup. Returns the project row.
func (s *Store) RegisterProject(path string) (Project, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	abs, err := filepath.Abs(path)
	if err != nil {
		return Project{}, fmt.Errorf("absolute path: %w", err)
	}
	abs = filepath.Clean(abs)
	now := time.Now().UTC()

	var p Project
	row := s.db.QueryRow(`SELECT id, path, name, last_active, created_at FROM projects WHERE path = ?`, abs)
	err = row.Scan(&p.ID, &p.Path, &p.Name, &p.LastActive, &p.CreatedAt)
	if err == nil {
		if _, err := s.db.Exec(`UPDATE projects SET last_active = ? WHERE id = ?`, now, p.ID); err != nil {
			return Project{}, fmt.Errorf("update last_active: %w", err)
		}
		p.LastActive = now
		return p, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return Project{}, fmt.Errorf("query project: %w", err)
	}

	p = Project{
		ID:         newID(),
		Path:       abs,
		Name:       filepath.Base(abs),
		LastActive: now,
		CreatedAt:  now,
	}
	if _, err := s.db.Exec(
		`INSERT INTO projects(id, path, name, last_active, created_at) VALUES(?, ?, ?, ?, ?)`,
		p.ID, p.Path, p.Name, p.LastActive, p.CreatedAt,
	); err != nil {
		return Project{}, fmt.Errorf("insert project: %w", err)
	}
	return p, nil
}

func (s *Store) GetProjectByPath(path string) (Project, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return Project{}, fmt.Errorf("absolute path: %w", err)
	}
	abs = filepath.Clean(abs)

	var p Project
	row := s.db.QueryRow(`SELECT id, path, name, last_active, created_at FROM projects WHERE path = ?`, abs)
	if err := row.Scan(&p.ID, &p.Path, &p.Name, &p.LastActive, &p.CreatedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Project{}, ErrNotFound
		}
		return Project{}, fmt.Errorf("scan project: %w", err)
	}
	return p, nil
}

func (s *Store) ListProjects() ([]Project, error) {
	rows, err := s.db.Query(`SELECT id, path, name, last_active, created_at FROM projects ORDER BY last_active DESC`)
	if err != nil {
		return nil, fmt.Errorf("query projects: %w", err)
	}
	defer rows.Close()

	var out []Project
	for rows.Next() {
		var p Project
		if err := rows.Scan(&p.ID, &p.Path, &p.Name, &p.LastActive, &p.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan project: %w", err)
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// StartSession creates a new session for a project and returns it.
func (s *Store) StartSession(projectID, ide string) (Session, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if ide == "" {
		ide = "unknown"
	}
	sess := Session{
		ID:        newID(),
		ProjectID: projectID,
		IDE:       ide,
		StartedAt: time.Now().UTC(),
	}
	if _, err := s.db.Exec(
		`INSERT INTO sessions(id, project_id, ide, started_at, summary) VALUES(?, ?, ?, ?, '')`,
		sess.ID, sess.ProjectID, sess.IDE, sess.StartedAt,
	); err != nil {
		return Session{}, fmt.Errorf("insert session: %w", err)
	}
	return sess, nil
}

func (s *Store) EndSession(sessionID, summary string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	now := time.Now().UTC()
	res, err := s.db.Exec(
		`UPDATE sessions SET ended_at = ?, summary = ? WHERE id = ?`,
		now, summary, sessionID,
	)
	if err != nil {
		return fmt.Errorf("update session: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("rows affected: %w", err)
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) GetRecentSessions(projectID string, limit int) ([]Session, error) {
	if limit <= 0 {
		limit = 10
	}
	rows, err := s.db.Query(
		`SELECT id, project_id, ide, started_at, ended_at, summary
		   FROM sessions WHERE project_id = ?
		   ORDER BY started_at DESC LIMIT ?`,
		projectID, limit,
	)
	if err != nil {
		return nil, fmt.Errorf("query sessions: %w", err)
	}
	defer rows.Close()

	var out []Session
	for rows.Next() {
		var sess Session
		var ended sql.NullTime
		if err := rows.Scan(&sess.ID, &sess.ProjectID, &sess.IDE, &sess.StartedAt, &ended, &sess.Summary); err != nil {
			return nil, fmt.Errorf("scan session: %w", err)
		}
		if ended.Valid {
			t := ended.Time
			sess.EndedAt = &t
		}
		out = append(out, sess)
	}
	return out, rows.Err()
}

func (s *Store) GetLastSession(projectID string) (Session, error) {
	sessions, err := s.GetRecentSessions(projectID, 1)
	if err != nil {
		return Session{}, err
	}
	if len(sessions) == 0 {
		return Session{}, ErrNotFound
	}
	return sessions[0], nil
}

func (s *Store) RecordEvent(projectID, sessionID, eventType, payload string) (Event, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if projectID == "" {
		return Event{}, fmt.Errorf("project_id required")
	}
	if eventType == "" {
		return Event{}, fmt.Errorf("event type required")
	}
	ev := Event{
		ID:        newID(),
		ProjectID: projectID,
		SessionID: sessionID,
		Type:      eventType,
		Payload:   payload,
		Timestamp: time.Now().UTC(),
	}
	if _, err := s.db.Exec(
		`INSERT INTO events(id, project_id, session_id, type, payload, timestamp) VALUES(?, ?, ?, ?, ?, ?)`,
		ev.ID, ev.ProjectID, ev.SessionID, ev.Type, ev.Payload, ev.Timestamp,
	); err != nil {
		return Event{}, fmt.Errorf("insert event: %w", err)
	}
	return ev, nil
}

func (s *Store) GetRecentEvents(projectID string, limit int) ([]Event, error) {
	if limit <= 0 {
		limit = 10
	}
	rows, err := s.db.Query(
		`SELECT id, project_id, session_id, type, payload, timestamp
		   FROM events WHERE project_id = ?
		   ORDER BY timestamp DESC LIMIT ?`,
		projectID, limit,
	)
	if err != nil {
		return nil, fmt.Errorf("query events: %w", err)
	}
	defer rows.Close()

	var out []Event
	for rows.Next() {
		var ev Event
		if err := rows.Scan(&ev.ID, &ev.ProjectID, &ev.SessionID, &ev.Type, &ev.Payload, &ev.Timestamp); err != nil {
			return nil, fmt.Errorf("scan event: %w", err)
		}
		out = append(out, ev)
	}
	return out, rows.Err()
}

func (s *Store) GetEventsByType(projectID, eventType string, limit int) ([]Event, error) {
	if limit <= 0 {
		limit = 10
	}
	rows, err := s.db.Query(
		`SELECT id, project_id, session_id, type, payload, timestamp
		   FROM events WHERE project_id = ? AND type = ?
		   ORDER BY timestamp DESC LIMIT ?`,
		projectID, eventType, limit,
	)
	if err != nil {
		return nil, fmt.Errorf("query events by type: %w", err)
	}
	defer rows.Close()

	var out []Event
	for rows.Next() {
		var ev Event
		if err := rows.Scan(&ev.ID, &ev.ProjectID, &ev.SessionID, &ev.Type, &ev.Payload, &ev.Timestamp); err != nil {
			return nil, fmt.Errorf("scan event: %w", err)
		}
		out = append(out, ev)
	}
	return out, rows.Err()
}

func (s *Store) SaveDecision(projectID, description, context, outcome string) (Decision, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if projectID == "" {
		return Decision{}, fmt.Errorf("project_id required")
	}
	if description == "" {
		return Decision{}, fmt.Errorf("description required")
	}
	d := Decision{
		ID:          newID(),
		ProjectID:   projectID,
		Description: description,
		Context:     context,
		Outcome:     outcome,
		Timestamp:   time.Now().UTC(),
	}
	if _, err := s.db.Exec(
		`INSERT INTO decisions(id, project_id, description, context, outcome, timestamp) VALUES(?, ?, ?, ?, ?, ?)`,
		d.ID, d.ProjectID, d.Description, d.Context, d.Outcome, d.Timestamp,
	); err != nil {
		return Decision{}, fmt.Errorf("insert decision: %w", err)
	}
	return d, nil
}

func (s *Store) GetDecisions(projectID string) ([]Decision, error) {
	rows, err := s.db.Query(
		`SELECT id, project_id, description, context, outcome, timestamp
		   FROM decisions WHERE project_id = ?
		   ORDER BY timestamp DESC`,
		projectID,
	)
	if err != nil {
		return nil, fmt.Errorf("query decisions: %w", err)
	}
	defer rows.Close()

	var out []Decision
	for rows.Next() {
		var d Decision
		if err := rows.Scan(&d.ID, &d.ProjectID, &d.Description, &d.Context, &d.Outcome, &d.Timestamp); err != nil {
			return nil, fmt.Errorf("scan decision: %w", err)
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

func (s *Store) UpdateFileSummary(projectID, filePath, summary string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if projectID == "" || filePath == "" {
		return fmt.Errorf("project_id and path required")
	}
	now := time.Now().UTC()
	_, err := s.db.Exec(
		`INSERT INTO files(id, project_id, path, last_modified, summary)
		   VALUES(?, ?, ?, ?, ?)
		   ON CONFLICT(project_id, path) DO UPDATE SET
		     last_modified = excluded.last_modified,
		     summary       = excluded.summary`,
		newID(), projectID, filePath, now, summary,
	)
	if err != nil {
		return fmt.Errorf("upsert file: %w", err)
	}
	return nil
}

func (s *Store) GetActiveFiles(projectID string, limit int) ([]string, error) {
	if limit <= 0 {
		limit = 10
	}
	rows, err := s.db.Query(
		`SELECT path FROM files WHERE project_id = ? ORDER BY last_modified DESC LIMIT ?`,
		projectID, limit,
	)
	if err != nil {
		return nil, fmt.Errorf("query active files: %w", err)
	}
	defer rows.Close()

	var out []string
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			return nil, fmt.Errorf("scan path: %w", err)
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

var ErrNotFound = errors.New("not found")
