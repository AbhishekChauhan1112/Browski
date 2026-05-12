//go:build !windows

package cli

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
)

// installService installs a per-user auto-start unit:
//   - macOS:   ~/Library/LaunchAgents/com.browski.daemon.plist (launchd)
//   - Linux:   ~/.config/systemd/user/browski.service          (systemd --user)
func installService(opts installOptions) error {
	switch runtime.GOOS {
	case "darwin":
		return installLaunchd(opts)
	case "linux":
		return installSystemd(opts)
	default:
		return fmt.Errorf("install is not supported on %s — start `browski run` from your shell init or process supervisor", runtime.GOOS)
	}
}

func uninstallService() error {
	switch runtime.GOOS {
	case "darwin":
		return uninstallLaunchd()
	case "linux":
		return uninstallSystemd()
	default:
		return fmt.Errorf("uninstall is not supported on %s", runtime.GOOS)
	}
}

// ---------- macOS / launchd ----------

const launchdLabel = "com.browski.daemon"

func launchdPlistPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, "Library", "LaunchAgents", launchdLabel+".plist"), nil
}

func installLaunchd(opts installOptions) error {
	path, err := launchdPlistPath()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	dir, err := DataDir()
	if err != nil {
		return err
	}
	plist := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key>             <string>%s</string>
  <key>ProgramArguments</key>  <array>
    <string>%s</string>
    <string>run</string>
  </array>
  <key>EnvironmentVariables</key><dict>
    <key>BROWSKI_ADDR</key>    <string>%s</string>
  </dict>
  <key>RunAtLoad</key>         <true/>
  <key>KeepAlive</key>         <true/>
  <key>StandardOutPath</key>   <string>%s/launchd.out.log</string>
  <key>StandardErrorPath</key> <string>%s/launchd.err.log</string>
</dict>
</plist>
`, launchdLabel, opts.binary, opts.addr, dir, dir)

	if err := os.WriteFile(path, []byte(plist), 0o644); err != nil {
		return fmt.Errorf("write plist: %w", err)
	}
	if err := exec.Command("launchctl", "unload", path).Run(); err != nil {
		// Ignore: it might not be loaded yet.
	}
	if err := exec.Command("launchctl", "load", "-w", path).Run(); err != nil {
		return fmt.Errorf("launchctl load: %w", err)
	}
	fmt.Printf("Installed launchd agent %s\n", path)
	return nil
}

func uninstallLaunchd() error {
	path, err := launchdPlistPath()
	if err != nil {
		return err
	}
	if _, err := os.Stat(path); os.IsNotExist(err) {
		fmt.Println("No launchd agent installed.")
		return nil
	}
	if err := exec.Command("launchctl", "unload", "-w", path).Run(); err != nil {
		return fmt.Errorf("launchctl unload: %w", err)
	}
	if err := os.Remove(path); err != nil {
		return fmt.Errorf("remove plist: %w", err)
	}
	fmt.Printf("Uninstalled launchd agent %s\n", path)
	return nil
}

// ---------- Linux / systemd --user ----------

const systemdUnitName = "browski.service"

func systemdUnitPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".config", "systemd", "user", systemdUnitName), nil
}

func installSystemd(opts installOptions) error {
	path, err := systemdUnitPath()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	unit := fmt.Sprintf(`[Unit]
Description=Browski memory daemon
After=network.target

[Service]
Type=simple
ExecStart=%s run
Environment=BROWSKI_ADDR=%s
Restart=on-failure
RestartSec=2

[Install]
WantedBy=default.target
`, opts.binary, opts.addr)
	if err := os.WriteFile(path, []byte(unit), 0o644); err != nil {
		return fmt.Errorf("write unit: %w", err)
	}
	for _, args := range [][]string{
		{"--user", "daemon-reload"},
		{"--user", "enable", "--now", systemdUnitName},
	} {
		cmd := exec.Command("systemctl", args...)
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		if err := cmd.Run(); err != nil {
			return fmt.Errorf("systemctl %v: %w", args, err)
		}
	}
	fmt.Printf("Installed systemd user unit %s\n", path)
	return nil
}

func uninstallSystemd() error {
	path, err := systemdUnitPath()
	if err != nil {
		return err
	}
	if _, err := os.Stat(path); os.IsNotExist(err) {
		fmt.Println("No systemd unit installed.")
		return nil
	}
	for _, args := range [][]string{
		{"--user", "disable", "--now", systemdUnitName},
		{"--user", "daemon-reload"},
	} {
		cmd := exec.Command("systemctl", args...)
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		if err := cmd.Run(); err != nil {
			fmt.Fprintf(os.Stderr, "systemctl %v: %v\n", args, err)
		}
	}
	if err := os.Remove(path); err != nil {
		return fmt.Errorf("remove unit: %w", err)
	}
	fmt.Printf("Uninstalled systemd unit %s\n", path)
	return nil
}
