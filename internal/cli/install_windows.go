//go:build windows

package cli

import (
	"bytes"
	"fmt"
	"os/exec"
	"strings"
)

const winServiceName = "Browski"

// installService registers a Windows service that runs the daemon. Requires
// administrator privileges. We deliberately avoid an external dep (NSSM) by
// using the built-in `sc.exe` — sufficient for a Go program that handles
// SIGTERM cleanly.
func installService(opts installOptions) error {
	if err := requireAdmin(); err != nil {
		return err
	}

	binPath := fmt.Sprintf(`"%s" run`, opts.binary)
	args := []string{
		"create", winServiceName,
		"binPath=", binPath,
		"start=", "auto",
		"DisplayName=", "Browski Memory Daemon",
	}
	if out, err := runSC(args...); err != nil {
		return fmt.Errorf("sc create: %w (%s)", err, out)
	}
	if out, err := runSC("description", winServiceName, "Local persistent memory layer for AI-assisted development."); err != nil {
		return fmt.Errorf("sc description: %w (%s)", err, out)
	}
	// Set BROWSKI_ADDR via the registry-based environment if a non-default address was requested.
	if opts.addr != "" && opts.addr != DefaultAddr {
		if err := setServiceEnv(opts.addr); err != nil {
			return fmt.Errorf("set env: %w", err)
		}
	}
	if out, err := runSC("start", winServiceName); err != nil {
		return fmt.Errorf("sc start: %w (%s)", err, out)
	}
	fmt.Printf("Installed and started Windows service %q (binPath=%s)\n", winServiceName, binPath)
	return nil
}

func uninstallService() error {
	if err := requireAdmin(); err != nil {
		return err
	}
	// Best-effort stop, then delete. Ignore errors from stop because the
	// service might already be stopped.
	_, _ = runSC("stop", winServiceName)
	if out, err := runSC("delete", winServiceName); err != nil {
		return fmt.Errorf("sc delete: %w (%s)", err, out)
	}
	fmt.Printf("Uninstalled Windows service %q\n", winServiceName)
	return nil
}

func runSC(args ...string) (string, error) {
	cmd := exec.Command("sc.exe", args...)
	var buf bytes.Buffer
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	err := cmd.Run()
	return strings.TrimSpace(buf.String()), err
}

func setServiceEnv(addr string) error {
	// Use setx /m to write a system-level env var visible to services on next start.
	// Since the service is freshly installed and not yet started, this works
	// without needing to restart anything.
	cmd := exec.Command("setx.exe", "BROWSKI_ADDR", addr, "/M")
	var buf bytes.Buffer
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("setx: %w (%s)", err, strings.TrimSpace(buf.String()))
	}
	return nil
}

// requireAdmin returns a friendly error if the current process isn't elevated.
// It does this by attempting an SC query that requires elevation.
func requireAdmin() error {
	cmd := exec.Command("net.exe", "session")
	var buf bytes.Buffer
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("this command must be run from an elevated (Administrator) PowerShell — right-click → Run as Administrator")
	}
	return nil
}
