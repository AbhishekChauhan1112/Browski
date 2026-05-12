package watcher

import (
	"bytes"
	"context"
	"fmt"
	"log"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/AbhishekChauhan1112/browski/internal/memory"
)

const gitPollInterval = 30 * time.Second

type gitState struct {
	id      string
	root    string
	branch  string
	head    string
	hadDirty bool
}

type GitWatcher struct {
	store    *memory.Store
	logger   *log.Logger
	interval time.Duration
	mu       sync.Mutex
	projects map[string]*gitState // keyed by absolute project root
	stop     chan struct{}
	done     chan struct{}
}

func NewGitWatcher(store *memory.Store, logger *log.Logger) *GitWatcher {
	return &GitWatcher{
		store:    store,
		logger:   logger,
		interval: gitPollInterval,
		projects: make(map[string]*gitState),
		stop:     make(chan struct{}),
		done:     make(chan struct{}),
	}
}

func (g *GitWatcher) Start() {
	go g.loop()
}

func (g *GitWatcher) Stop() {
	close(g.stop)
	<-g.done
}

func (g *GitWatcher) WatchProject(projectID, root string) error {
	abs, err := filepath.Abs(root)
	if err != nil {
		return fmt.Errorf("absolute path: %w", err)
	}
	abs = filepath.Clean(abs)

	g.mu.Lock()
	defer g.mu.Unlock()

	if existing, ok := g.projects[abs]; ok {
		existing.id = projectID
		return nil
	}
	state := &gitState{id: projectID, root: abs}
	// Seed initial branch + head so we don't fire spurious events on first poll.
	if br, err := g.gitOutput(abs, "rev-parse", "--abbrev-ref", "HEAD"); err == nil {
		state.branch = strings.TrimSpace(br)
	}
	if head, err := g.gitOutput(abs, "rev-parse", "HEAD"); err == nil {
		state.head = strings.TrimSpace(head)
	}
	g.projects[abs] = state
	return nil
}

func (g *GitWatcher) UnwatchProject(root string) {
	abs, err := filepath.Abs(root)
	if err != nil {
		return
	}
	abs = filepath.Clean(abs)

	g.mu.Lock()
	delete(g.projects, abs)
	g.mu.Unlock()
}

func (g *GitWatcher) loop() {
	defer close(g.done)
	ticker := time.NewTicker(g.interval)
	defer ticker.Stop()

	for {
		select {
		case <-g.stop:
			return
		case <-ticker.C:
			g.poll()
		}
	}
}

func (g *GitWatcher) poll() {
	g.mu.Lock()
	states := make([]*gitState, 0, len(g.projects))
	for _, s := range g.projects {
		states = append(states, s)
	}
	g.mu.Unlock()

	for _, s := range states {
		g.pollOne(s)
	}
}

func (g *GitWatcher) pollOne(s *gitState) {
	if !isGitRepo(s.root) {
		return
	}
	branch, err := g.gitOutput(s.root, "rev-parse", "--abbrev-ref", "HEAD")
	if err != nil {
		g.logger.Printf("git branch %s: %v", s.root, err)
		return
	}
	branch = strings.TrimSpace(branch)

	head, err := g.gitOutput(s.root, "rev-parse", "HEAD")
	if err != nil {
		// Repository might have no commits yet; skip head changes but keep branch.
		head = ""
	}
	head = strings.TrimSpace(head)

	statusOut, err := g.gitOutput(s.root, "status", "--porcelain")
	if err != nil {
		g.logger.Printf("git status %s: %v", s.root, err)
	}
	dirty := strings.TrimSpace(statusOut) != ""

	g.mu.Lock()
	prevBranch := s.branch
	prevHead := s.head
	prevDirty := s.hadDirty
	s.branch = branch
	s.head = head
	s.hadDirty = dirty
	g.mu.Unlock()

	if prevBranch != "" && branch != "" && prevBranch != branch {
		payload := fmt.Sprintf(`{"old":%q,"new":%q}`, prevBranch, branch)
		if _, err := g.store.RecordEvent(s.id, "", "branch_switch", payload); err != nil {
			g.logger.Printf("record branch_switch: %v", err)
		}
	}

	if prevHead != "" && head != "" && prevHead != head {
		msg, _ := g.gitOutput(s.root, "log", "-1", "--pretty=%s", head)
		payload := fmt.Sprintf(`{"hash":%q,"message":%q,"branch":%q}`,
			head, strings.TrimSpace(msg), branch)
		if _, err := g.store.RecordEvent(s.id, "", "commit", payload); err != nil {
			g.logger.Printf("record commit: %v", err)
		}
	}

	if dirty != prevDirty {
		eventType := "working_tree_clean"
		if dirty {
			eventType = "working_tree_dirty"
		}
		if _, err := g.store.RecordEvent(s.id, "", eventType, ""); err != nil {
			g.logger.Printf("record %s: %v", eventType, err)
		}
	}
}

func (g *GitWatcher) gitOutput(dir string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	var out, errBuf bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errBuf
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("git %s: %w (%s)", strings.Join(args, " "), err, strings.TrimSpace(errBuf.String()))
	}
	return out.String(), nil
}

// CurrentBranch returns the cached branch for a project root, or empty string
// if the project is not being watched.
func (g *GitWatcher) CurrentBranch(root string) string {
	abs, err := filepath.Abs(root)
	if err != nil {
		return ""
	}
	abs = filepath.Clean(abs)

	g.mu.Lock()
	defer g.mu.Unlock()
	if s, ok := g.projects[abs]; ok {
		return s.branch
	}
	return ""
}

func isGitRepo(root string) bool {
	info, err := safeStat(filepath.Join(root, ".git"))
	if err != nil {
		return false
	}
	return info != nil
}
