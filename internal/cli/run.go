package cli

import (
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"

	"github.com/AbhishekChauhan1112/browski/internal/daemon"
)

func cmdRun(args []string) int {
	_ = parseFlagsOrDie("run", args, nil)

	dataDir, err := DataDir()
	if err != nil {
		fmt.Fprintln(os.Stderr, "browski:", err)
		return 1
	}

	logger, logCloser, err := openLogger(filepath.Join(dataDir, LogName))
	if err != nil {
		fmt.Fprintln(os.Stderr, "browski:", err)
		return 1
	}
	defer logCloser.Close()

	releaseLock, err := acquireLock(filepath.Join(dataDir, LockName))
	if err != nil {
		fmt.Fprintln(os.Stderr, "browski:", err)
		return 1
	}
	defer releaseLock()

	logger.Printf("browski starting (pid=%d, data=%s)", os.Getpid(), dataDir)

	d, err := daemon.New(daemon.Config{
		DataDir: dataDir,
		Addr:    Addr(),
		Logger:  logger,
	})
	if err != nil {
		logger.Printf("init daemon: %v", err)
		return 1
	}

	// Allow POST /shutdown to trigger the same path as SIGINT/SIGTERM.
	shutdownCh := make(chan struct{}, 1)
	d.SetShutdownHook(func() {
		select {
		case shutdownCh <- struct{}{}:
		default:
		}
	})

	if err := d.Start(); err != nil {
		logger.Printf("start daemon: %v", err)
		return 1
	}

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)

	select {
	case sig := <-sigCh:
		logger.Printf("received signal %s, shutting down", sig)
	case <-shutdownCh:
		logger.Printf("received POST /shutdown, shutting down")
	}

	if err := d.Stop(); err != nil {
		logger.Printf("shutdown error: %v", err)
	}
	return 0
}

func openLogger(path string) (*log.Logger, io.Closer, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return nil, nil, fmt.Errorf("open %s: %w", path, err)
	}
	multi := io.MultiWriter(f, os.Stdout)
	logger := log.New(multi, "", log.LstdFlags|log.Lmicroseconds)
	return logger, f, nil
}

// acquireLock writes a PID lockfile and returns a release function. If the
// lockfile exists and points to a live process, registration fails. If the
// lockfile is stale, it is reclaimed.
func acquireLock(path string) (func(), error) {
	if existingPID, ok := readLock(path); ok {
		if processAlive(existingPID) {
			return nil, fmt.Errorf("another browski instance is already running (pid=%d, lock=%s)", existingPID, path)
		}
		_ = os.Remove(path)
	}

	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			pid, _ := readLock(path)
			return nil, fmt.Errorf("another browski instance is already running (pid=%d, lock=%s)", pid, path)
		}
		return nil, fmt.Errorf("create lockfile: %w", err)
	}
	if _, err := fmt.Fprintf(f, "%d\n", os.Getpid()); err != nil {
		_ = f.Close()
		_ = os.Remove(path)
		return nil, fmt.Errorf("write lockfile: %w", err)
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(path)
		return nil, fmt.Errorf("close lockfile: %w", err)
	}
	return func() {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			fmt.Fprintln(os.Stderr, "browski: failed to remove lockfile:", err)
		}
	}, nil
}

func readLock(path string) (int, bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0, false
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil || pid <= 0 {
		return 0, false
	}
	return pid, true
}

func processAlive(pid int) bool {
	proc, err := os.FindProcess(pid)
	if err != nil {
		return false
	}
	if runtime.GOOS == "windows" {
		_ = proc.Release()
		return true
	}
	if err := proc.Signal(syscall.Signal(0)); err != nil {
		return errors.Is(err, os.ErrPermission)
	}
	return true
}
