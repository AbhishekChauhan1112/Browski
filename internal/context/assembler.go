package context

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/AbhishekChauhan1112/browski/internal/memory"
)

const (
	maxRecentEvents     = 10
	maxDecisions        = 5
	maxActiveFiles      = 10
	maxFailedAttempts   = 5
	maxHypotheses       = 5
	maxPayloadInPrompt  = 200
)

type SessionSummary struct {
	ID        string    `json:"id"`
	IDE       string    `json:"ide"`
	StartedAt time.Time `json:"started_at"`
	EndedAt   *time.Time `json:"ended_at,omitempty"`
	Summary   string    `json:"summary"`
}

type ContextPacket struct {
	Project        string             `json:"project"`
	ProjectID      string             `json:"project_id"`
	CurrentBranch  string             `json:"current_branch"`
	ActiveFiles    []string           `json:"active_files"`
	RecentEvents   []memory.Event     `json:"recent_events"`
	Decisions      []memory.Decision  `json:"decisions"`
	LastSession    SessionSummary     `json:"last_session"`
	FailedAttempts []string           `json:"failed_attempts"`
	Hypotheses     []string           `json:"hypotheses"`
	GeneratedAt    time.Time          `json:"generated_at"`
}

// BranchResolver returns the current git branch for a project root, or empty
// string if unknown. Implemented by *watcher.GitWatcher.
type BranchResolver interface {
	CurrentBranch(root string) string
}

type Assembler struct {
	store    *memory.Store
	branches BranchResolver
}

func NewAssembler(store *memory.Store, branches BranchResolver) *Assembler {
	return &Assembler{store: store, branches: branches}
}

// BuildContextPacket assembles the IDE-facing context payload for a project.
// It returns ErrNotFound if the project has not been registered.
func (a *Assembler) BuildContextPacket(projectPath string) (ContextPacket, error) {
	project, err := a.store.GetProjectByPath(projectPath)
	if err != nil {
		return ContextPacket{}, err
	}

	events, err := a.store.GetRecentEvents(project.ID, maxRecentEvents)
	if err != nil {
		return ContextPacket{}, fmt.Errorf("recent events: %w", err)
	}
	decisions, err := a.store.GetDecisions(project.ID)
	if err != nil {
		return ContextPacket{}, fmt.Errorf("decisions: %w", err)
	}
	if len(decisions) > maxDecisions {
		decisions = decisions[:maxDecisions]
	}
	files, err := a.store.GetActiveFiles(project.ID, maxActiveFiles)
	if err != nil {
		return ContextPacket{}, fmt.Errorf("active files: %w", err)
	}
	failedRaw, err := a.store.GetEventsByType(project.ID, "failed_attempt", maxFailedAttempts)
	if err != nil {
		return ContextPacket{}, fmt.Errorf("failed attempts: %w", err)
	}
	hypothesesRaw, err := a.store.GetEventsByType(project.ID, "hypothesis", maxHypotheses)
	if err != nil {
		return ContextPacket{}, fmt.Errorf("hypotheses: %w", err)
	}

	last := SessionSummary{}
	if sess, err := a.store.GetLastSession(project.ID); err == nil {
		last = SessionSummary{
			ID:        sess.ID,
			IDE:       sess.IDE,
			StartedAt: sess.StartedAt,
			EndedAt:   sess.EndedAt,
			Summary:   sess.Summary,
		}
	}

	branch := ""
	if a.branches != nil {
		branch = a.branches.CurrentBranch(project.Path)
	}

	return ContextPacket{
		Project:        project.Name,
		ProjectID:      project.ID,
		CurrentBranch:  branch,
		ActiveFiles:    files,
		RecentEvents:   events,
		Decisions:      decisions,
		LastSession:    last,
		FailedAttempts: extractPayloads(failedRaw),
		Hypotheses:     extractPayloads(hypothesesRaw),
		GeneratedAt:    time.Now().UTC(),
	}, nil
}

// FormatPrompt renders a packet as a clean human-readable text block suitable
// for direct injection into an AI system/user prompt.
func FormatPrompt(p ContextPacket) string {
	var b strings.Builder
	fmt.Fprintf(&b, "## Browski Context: %s\n", p.Project)
	if p.CurrentBranch != "" {
		fmt.Fprintf(&b, "Current branch: %s\n", p.CurrentBranch)
	}
	fmt.Fprintf(&b, "Generated: %s\n", p.GeneratedAt.Format(time.RFC3339))

	if len(p.ActiveFiles) > 0 {
		b.WriteString("\n### Active files\n")
		for _, f := range p.ActiveFiles {
			fmt.Fprintf(&b, "- %s\n", f)
		}
	}

	if !p.LastSession.StartedAt.IsZero() {
		b.WriteString("\n### Last session\n")
		fmt.Fprintf(&b, "- IDE: %s\n", nonEmpty(p.LastSession.IDE, "unknown"))
		fmt.Fprintf(&b, "- Started: %s\n", p.LastSession.StartedAt.Format(time.RFC3339))
		if p.LastSession.EndedAt != nil {
			fmt.Fprintf(&b, "- Ended: %s\n", p.LastSession.EndedAt.Format(time.RFC3339))
		}
		if p.LastSession.Summary != "" {
			fmt.Fprintf(&b, "- Summary: %s\n", p.LastSession.Summary)
		}
	}

	if len(p.Decisions) > 0 {
		b.WriteString("\n### Recent decisions\n")
		for _, d := range p.Decisions {
			fmt.Fprintf(&b, "- [%s] %s\n", d.Timestamp.Format("2006-01-02"), d.Description)
			if d.Outcome != "" {
				fmt.Fprintf(&b, "  outcome: %s\n", d.Outcome)
			}
		}
	}

	if len(p.RecentEvents) > 0 {
		b.WriteString("\n### Recent events\n")
		for _, e := range p.RecentEvents {
			payload := truncate(e.Payload, maxPayloadInPrompt)
			fmt.Fprintf(&b, "- [%s] %s %s\n", e.Timestamp.Format("15:04:05"), e.Type, payload)
		}
	}

	if len(p.FailedAttempts) > 0 {
		b.WriteString("\n### Failed attempts (avoid repeating)\n")
		for _, f := range p.FailedAttempts {
			fmt.Fprintf(&b, "- %s\n", truncate(f, maxPayloadInPrompt))
		}
	}

	if len(p.Hypotheses) > 0 {
		b.WriteString("\n### Open hypotheses\n")
		for _, h := range p.Hypotheses {
			fmt.Fprintf(&b, "- %s\n", truncate(h, maxPayloadInPrompt))
		}
	}

	return b.String()
}

func extractPayloads(events []memory.Event) []string {
	out := make([]string, 0, len(events))
	for _, e := range events {
		out = append(out, decodePayload(e.Payload))
	}
	return out
}

// decodePayload extracts the most useful human string from an event payload.
// If the payload is a JSON object containing a "message" or "summary" field,
// that text is returned; otherwise the raw payload is returned.
func decodePayload(payload string) string {
	payload = strings.TrimSpace(payload)
	if payload == "" {
		return ""
	}
	if !strings.HasPrefix(payload, "{") {
		return payload
	}
	var obj map[string]any
	if err := json.Unmarshal([]byte(payload), &obj); err != nil {
		return payload
	}
	for _, key := range []string{"message", "summary", "description", "text"} {
		if v, ok := obj[key]; ok {
			if s, ok := v.(string); ok && s != "" {
				return s
			}
		}
	}
	return payload
}

func truncate(s string, n int) string {
	if n <= 0 || len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

func nonEmpty(s, fallback string) string {
	if s == "" {
		return fallback
	}
	return s
}
