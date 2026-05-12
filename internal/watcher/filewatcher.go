package watcher

import (
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/AbhishekChauhan1112/browski/internal/memory"
	"github.com/fsnotify/fsnotify"
)

const debounceWindow = 300 * time.Millisecond

var ignoredDirs = map[string]struct{}{
	".git":         {},
	"node_modules": {},
	"vendor":       {},
	"__pycache__":  {},
	".browski":     {},
	".idea":        {},
	".vscode":      {},
	"dist":         {},
	"build":        {},
	"target":       {},
	".next":        {},
	".cache":       {},
	".venv":        {},
	"venv":         {},
}

var binaryExts = map[string]struct{}{
	".exe": {}, ".dll": {}, ".so": {}, ".dylib": {}, ".a": {}, ".o": {},
	".obj": {}, ".class": {}, ".jar": {}, ".war": {}, ".pyc": {},
	".png": {}, ".jpg": {}, ".jpeg": {}, ".gif": {}, ".bmp": {}, ".ico": {},
	".webp": {}, ".tiff": {}, ".svg": {},
	".mp3": {}, ".mp4": {}, ".avi": {}, ".mov": {}, ".webm": {}, ".wav": {},
	".pdf": {}, ".zip": {}, ".tar": {}, ".gz": {}, ".7z": {}, ".rar": {},
	".db": {}, ".sqlite": {}, ".sqlite3": {}, ".bin": {}, ".lock": {},
}

type projectState struct {
	id        string
	root      string
	watched   map[string]struct{}
	debouncer map[string]*time.Timer
}

type FileWatcher struct {
	store    *memory.Store
	logger   *log.Logger
	watcher  *fsnotify.Watcher
	mu       sync.Mutex
	projects map[string]*projectState // keyed by project root (absolute, cleaned)
	dirIndex map[string]string        // dir path -> project root
	stop     chan struct{}
	done     chan struct{}
}

func NewFileWatcher(store *memory.Store, logger *log.Logger) (*FileWatcher, error) {
	w, err := fsnotify.NewWatcher()
	if err != nil {
		return nil, fmt.Errorf("create fsnotify watcher: %w", err)
	}
	return &FileWatcher{
		store:    store,
		logger:   logger,
		watcher:  w,
		projects: make(map[string]*projectState),
		dirIndex: make(map[string]string),
		stop:     make(chan struct{}),
		done:     make(chan struct{}),
	}, nil
}

func (f *FileWatcher) Start() {
	go f.loop()
}

func (f *FileWatcher) Stop() error {
	close(f.stop)
	<-f.done
	return f.watcher.Close()
}

func (f *FileWatcher) loop() {
	defer close(f.done)
	for {
		select {
		case <-f.stop:
			return
		case event, ok := <-f.watcher.Events:
			if !ok {
				return
			}
			f.handleEvent(event)
		case err, ok := <-f.watcher.Errors:
			if !ok {
				return
			}
			if err != nil {
				f.logger.Printf("fsnotify error: %v", err)
			}
		}
	}
}

func (f *FileWatcher) handleEvent(event fsnotify.Event) {
	path := filepath.Clean(event.Name)

	f.mu.Lock()
	root := f.findRootLocked(path)
	if root == "" {
		f.mu.Unlock()
		return
	}
	state := f.projects[root]
	f.mu.Unlock()

	rel, err := filepath.Rel(root, path)
	if err != nil {
		return
	}
	if isIgnoredPath(rel) {
		return
	}

	// If a directory was created, start watching it.
	if event.Op&fsnotify.Create != 0 {
		if info, err := safeStat(path); err == nil && info != nil && info.IsDir() {
			f.addDirTree(state, path)
			return
		}
	}

	if isIgnoredFile(path) {
		return
	}

	f.debounce(state, path, event.Op)
}

func (f *FileWatcher) findRootLocked(path string) string {
	if root, ok := f.dirIndex[path]; ok {
		return root
	}
	dir := filepath.Dir(path)
	for {
		if root, ok := f.dirIndex[dir]; ok {
			return root
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return ""
		}
		dir = parent
	}
}

func (f *FileWatcher) debounce(state *projectState, path string, op fsnotify.Op) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if t, ok := state.debouncer[path]; ok {
		t.Stop()
	}
	state.debouncer[path] = time.AfterFunc(debounceWindow, func() {
		f.fireEvent(state, path, op)
	})
}

func (f *FileWatcher) fireEvent(state *projectState, path string, op fsnotify.Op) {
	f.mu.Lock()
	delete(state.debouncer, path)
	f.mu.Unlock()

	rel, err := filepath.Rel(state.root, path)
	if err != nil {
		rel = path
	}
	rel = filepath.ToSlash(rel)

	eventType := classifyOp(op)
	payload := fmt.Sprintf(`{"path":%q,"op":%q}`, rel, op.String())

	if _, err := f.store.RecordEvent(state.id, "", eventType, payload); err != nil {
		f.logger.Printf("record event %s: %v", eventType, err)
		return
	}
	if eventType != "file_delete" {
		if err := f.store.UpdateFileSummary(state.id, rel, ""); err != nil {
			f.logger.Printf("update file summary: %v", err)
		}
	}
}

func classifyOp(op fsnotify.Op) string {
	switch {
	case op&fsnotify.Create != 0:
		return "file_create"
	case op&fsnotify.Write != 0:
		return "file_write"
	case op&fsnotify.Rename != 0:
		return "file_rename"
	case op&fsnotify.Remove != 0:
		return "file_delete"
	case op&fsnotify.Chmod != 0:
		return "file_chmod"
	default:
		return "file_change"
	}
}

// WatchProject begins watching a project's directory tree. Safe to call multiple times.
func (f *FileWatcher) WatchProject(projectID, root string) error {
	abs, err := filepath.Abs(root)
	if err != nil {
		return fmt.Errorf("absolute path: %w", err)
	}
	abs = filepath.Clean(abs)

	info, err := safeStat(abs)
	if err != nil {
		return fmt.Errorf("stat %s: %w", abs, err)
	}
	if info == nil || !info.IsDir() {
		return fmt.Errorf("not a directory: %s", abs)
	}

	f.mu.Lock()
	if _, exists := f.projects[abs]; exists {
		f.projects[abs].id = projectID
		f.mu.Unlock()
		return nil
	}
	state := &projectState{
		id:        projectID,
		root:      abs,
		watched:   make(map[string]struct{}),
		debouncer: make(map[string]*time.Timer),
	}
	f.projects[abs] = state
	f.mu.Unlock()

	f.addDirTree(state, abs)
	return nil
}

// UnwatchProject stops watching a project root and removes related fsnotify hooks.
func (f *FileWatcher) UnwatchProject(root string) error {
	abs, err := filepath.Abs(root)
	if err != nil {
		return fmt.Errorf("absolute path: %w", err)
	}
	abs = filepath.Clean(abs)

	f.mu.Lock()
	state, ok := f.projects[abs]
	if !ok {
		f.mu.Unlock()
		return nil
	}
	delete(f.projects, abs)
	dirs := make([]string, 0, len(state.watched))
	for d := range state.watched {
		dirs = append(dirs, d)
		delete(f.dirIndex, d)
	}
	for _, t := range state.debouncer {
		t.Stop()
	}
	f.mu.Unlock()

	var firstErr error
	for _, d := range dirs {
		if err := f.watcher.Remove(d); err != nil && !errors.Is(err, fsnotify.ErrNonExistentWatch) && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func (f *FileWatcher) addDirTree(state *projectState, root string) {
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			// Skip directories we can't read but keep walking siblings.
			if d != nil && d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if !d.IsDir() {
			return nil
		}
		rel, relErr := filepath.Rel(state.root, path)
		if relErr == nil && isIgnoredPath(rel) {
			return fs.SkipDir
		}
		f.addDir(state, path)
		return nil
	})
	if err != nil {
		f.logger.Printf("walk %s: %v", root, err)
	}
}

func (f *FileWatcher) addDir(state *projectState, dir string) {
	f.mu.Lock()
	if _, ok := state.watched[dir]; ok {
		f.mu.Unlock()
		return
	}
	state.watched[dir] = struct{}{}
	f.dirIndex[dir] = state.root
	f.mu.Unlock()

	if err := f.watcher.Add(dir); err != nil {
		f.logger.Printf("watch add %s: %v", dir, err)
		f.mu.Lock()
		delete(state.watched, dir)
		delete(f.dirIndex, dir)
		f.mu.Unlock()
	}
}

func isIgnoredPath(rel string) bool {
	if rel == "." || rel == "" {
		return false
	}
	rel = filepath.ToSlash(rel)
	for _, part := range strings.Split(rel, "/") {
		if _, ok := ignoredDirs[part]; ok {
			return true
		}
	}
	return false
}

func isIgnoredFile(path string) bool {
	ext := strings.ToLower(filepath.Ext(path))
	if _, ok := binaryExts[ext]; ok {
		return true
	}
	return false
}

func safeStat(path string) (fs.FileInfo, error) {
	info, err := os.Stat(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	return info, nil
}
