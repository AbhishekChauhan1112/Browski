// Package cli implements the user-facing subcommands of the browski binary.
// Subcommands talk to the running daemon over its localhost HTTP API; only
// "run" boots the daemon in-process.
package cli

import (
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

const (
	DefaultAddr = "127.0.0.1:7878"
	DirName     = ".browski"
	LogName     = "browski.log"
	LockName    = "browski.lock"
	DBName      = "browski.db"
	envAddr     = "BROWSKI_ADDR"
)

// Command represents a single subcommand. Run is invoked with the args after
// the subcommand name (so `browski install --user` would receive ["--user"]).
type Command struct {
	Name    string
	Summary string
	Run     func(args []string) int
}

// Dispatch parses argv and runs the matching subcommand. It returns the exit
// code so main.go can call os.Exit cleanly.
func Dispatch(argv []string) int {
	cmds := registry()

	if len(argv) < 2 {
		// No subcommand → run the daemon (the original behavior).
		return cmds["run"].Run(nil)
	}
	name := argv[1]
	switch name {
	case "-h", "--help", "help":
		printUsage(os.Stdout, cmds)
		return 0
	case "-v", "--version", "version":
		fmt.Println("browski", Version)
		return 0
	}
	cmd, ok := cmds[name]
	if !ok {
		fmt.Fprintf(os.Stderr, "browski: unknown command %q\n\n", name)
		printUsage(os.Stderr, cmds)
		return 2
	}
	return cmd.Run(argv[2:])
}

func registry() map[string]Command {
	return map[string]Command{
		"run":       {Name: "run", Summary: "Run the daemon in the foreground (default)", Run: cmdRun},
		"status":    {Name: "status", Summary: "Show daemon health and watched projects", Run: cmdStatus},
		"stop":      {Name: "stop", Summary: "Gracefully stop the running daemon", Run: cmdStop},
		"logs":      {Name: "logs", Summary: "Tail the daemon log (-n N for last N lines, -f to follow)", Run: cmdLogs},
		"projects":  {Name: "projects", Summary: "List projects the daemon is watching", Run: cmdProjects},
		"install":   {Name: "install", Summary: "Install browski as a per-user auto-start service", Run: cmdInstall},
		"uninstall": {Name: "uninstall", Summary: "Uninstall the auto-start service", Run: cmdUninstall},
		"context":   {Name: "context", Summary: "Print the context packet for a project (--path)", Run: cmdContext},
	}
}

func printUsage(w io.Writer, cmds map[string]Command) {
	fmt.Fprintln(w, "browski — local persistent memory for AI-assisted development")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "Usage:")
	fmt.Fprintln(w, "  browski <command> [flags]")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "Commands:")

	names := make([]string, 0, len(cmds))
	for n := range cmds {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		fmt.Fprintf(w, "  %-10s %s\n", n, cmds[n].Summary)
	}
	fmt.Fprintln(w)
	fmt.Fprintln(w, "Environment:")
	fmt.Fprintln(w, "  BROWSKI_ADDR  daemon listen address (default 127.0.0.1:7878)")
}

// DataDir returns the resolved ~/.browski path, creating it if needed.
func DataDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("home dir: %w", err)
	}
	dir := filepath.Join(home, DirName)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("mkdir %s: %w", dir, err)
	}
	return dir, nil
}

// Addr resolves the listen / target address for the daemon, honoring the
// BROWSKI_ADDR environment variable.
func Addr() string {
	if v := strings.TrimSpace(os.Getenv(envAddr)); v != "" {
		return v
	}
	return DefaultAddr
}

// parseFlagsOrDie parses flags for a subcommand and exits the process with
// code 2 on parse errors (matching the convention of stdlib `flag`). The
// setup callback wires flag bindings before parsing.
func parseFlagsOrDie(name string, args []string, setup func(*flag.FlagSet)) *flag.FlagSet {
	fs := flag.NewFlagSet("browski "+name, flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	if setup != nil {
		setup(fs)
	}
	if err := fs.Parse(args); err != nil {
		// flag prints its own usage; exit with the conventional code.
		os.Exit(2)
	}
	return fs
}
