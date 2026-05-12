package cli

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

func cmdStop(args []string) int {
	parseFlagsOrDie("stop", args, nil)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	if err := newClient().post(ctx, "/shutdown", nil, nil); err != nil {
		fmt.Fprintln(os.Stderr, "browski:", err)
		return 1
	}

	dir, _ := DataDir()
	lockPath := filepath.Join(dir, LockName)

	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(lockPath); os.IsNotExist(err) {
			fmt.Println("browski stopped")
			return 0
		}
		time.Sleep(150 * time.Millisecond)
	}
	fmt.Fprintln(os.Stderr, "browski: shutdown requested but lockfile still present after 10s")
	return 1
}
