package daemon

import (
	"context"
	"fmt"
	"log"
	"path/filepath"
	"time"

	"github.com/AbhishekChauhan1112/browski/internal/api"
	bcontext "github.com/AbhishekChauhan1112/browski/internal/context"
	"github.com/AbhishekChauhan1112/browski/internal/memory"
	"github.com/AbhishekChauhan1112/browski/internal/watcher"
)

// Config controls how a Daemon is built. All fields are required.
type Config struct {
	DataDir string
	Addr    string
	Logger  *log.Logger
}

// Daemon owns and coordinates every Browski subsystem. It is a single
// long-lived value created by main and torn down on shutdown.
type Daemon struct {
	cfg Config

	store     *memory.Store
	files     *watcher.FileWatcher
	git       *watcher.GitWatcher
	assembler *bcontext.Assembler
	api       *api.Server

	errCh   chan error
	stopped chan struct{}
}

// New constructs a Daemon, opening the SQLite store and wiring subsystems.
// Returns an error if any subsystem fails to initialize; callers should treat
// such failures as fatal.
func New(cfg Config) (*Daemon, error) {
	if cfg.Logger == nil {
		return nil, fmt.Errorf("logger is required")
	}
	if cfg.DataDir == "" {
		return nil, fmt.Errorf("data dir is required")
	}
	if cfg.Addr == "" {
		cfg.Addr = "127.0.0.1:7878"
	}

	dbPath := filepath.Join(cfg.DataDir, "browski.db")
	store, err := memory.Open(dbPath)
	if err != nil {
		return nil, fmt.Errorf("open memory store: %w", err)
	}

	fw, err := watcher.NewFileWatcher(store, cfg.Logger)
	if err != nil {
		_ = store.Close()
		return nil, fmt.Errorf("create file watcher: %w", err)
	}
	gw := watcher.NewGitWatcher(store, cfg.Logger)
	asm := bcontext.NewAssembler(store, gw)
	srv := api.NewServer(cfg.Addr, store, asm, fw, gw, cfg.Logger)

	return &Daemon{
		cfg:       cfg,
		store:     store,
		files:     fw,
		git:       gw,
		assembler: asm,
		api:       srv,
		errCh:     make(chan error, 4),
		stopped:   make(chan struct{}),
	}, nil
}

// Start brings up watchers + API. Returns once the API is listening.
func (d *Daemon) Start() error {
	d.files.Start()
	d.git.Start()

	if err := d.api.Start(d.errCh); err != nil {
		// Roll back watchers if the API fails to bind.
		_ = d.files.Stop()
		d.git.Stop()
		return fmt.Errorf("start api: %w", err)
	}

	go d.watchSubsystemErrors()

	// Re-watch projects we already know about so cross-IDE sessions resume cleanly.
	if err := d.rewatchKnownProjects(); err != nil {
		d.cfg.Logger.Printf("rewatch projects: %v", err)
	}

	d.cfg.Logger.Printf("browski daemon ready on %s", d.cfg.Addr)
	return nil
}

// SetShutdownHook wires the API's POST /shutdown endpoint to a callback.
// Pass a function that nudges the main goroutine into Stop() — typically by
// pushing onto a channel that's selected alongside the OS signal channel.
func (d *Daemon) SetShutdownHook(fn func()) {
	d.api.SetShutdownHook(fn)
}

// Stop gracefully shuts down all subsystems. Safe to call once.
func (d *Daemon) Stop() error {
	select {
	case <-d.stopped:
		return nil
	default:
	}
	close(d.stopped)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	var firstErr error
	if err := d.api.Stop(ctx); err != nil {
		d.cfg.Logger.Printf("stop api: %v", err)
		firstErr = err
	}
	if err := d.files.Stop(); err != nil {
		d.cfg.Logger.Printf("stop file watcher: %v", err)
		if firstErr == nil {
			firstErr = err
		}
	}
	d.git.Stop()
	if err := d.store.Close(); err != nil {
		d.cfg.Logger.Printf("close store: %v", err)
		if firstErr == nil {
			firstErr = err
		}
	}
	d.cfg.Logger.Printf("browski daemon stopped")
	return firstErr
}

func (d *Daemon) watchSubsystemErrors() {
	for {
		select {
		case <-d.stopped:
			return
		case err, ok := <-d.errCh:
			if !ok {
				return
			}
			if err != nil {
				d.cfg.Logger.Printf("subsystem error (continuing): %v", err)
			}
		}
	}
}

func (d *Daemon) rewatchKnownProjects() error {
	projects, err := d.store.ListProjects()
	if err != nil {
		return fmt.Errorf("list projects: %w", err)
	}
	for _, p := range projects {
		if err := d.files.WatchProject(p.ID, p.Path); err != nil {
			d.cfg.Logger.Printf("rewatch file %s: %v", p.Path, err)
		}
		if err := d.git.WatchProject(p.ID, p.Path); err != nil {
			d.cfg.Logger.Printf("rewatch git %s: %v", p.Path, err)
		}
	}
	return nil
}
