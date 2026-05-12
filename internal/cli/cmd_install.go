package cli

import (
	"flag"
	"fmt"
	"os"
)

// install/uninstall delegate to platform-specific implementations defined in
// install_windows.go / install_unix.go.

type installOptions struct {
	addr   string
	binary string
}

func cmdInstall(args []string) int {
	opts := installOptions{addr: Addr()}
	parseFlagsOrDie("install", args, func(fs *flag.FlagSet) {
		fs.StringVar(&opts.addr, "addr", opts.addr, "address the daemon should listen on")
		fs.StringVar(&opts.binary, "binary", "", "absolute path to the browski binary to register (defaults to current binary)")
	})
	if opts.binary == "" {
		exe, err := os.Executable()
		if err != nil {
			fmt.Fprintln(os.Stderr, "browski: cannot resolve current binary path:", err)
			return 1
		}
		opts.binary = exe
	}
	if err := installService(opts); err != nil {
		fmt.Fprintln(os.Stderr, "browski:", err)
		return 1
	}
	return 0
}

func cmdUninstall(args []string) int {
	parseFlagsOrDie("uninstall", args, nil)
	if err := uninstallService(); err != nil {
		fmt.Fprintln(os.Stderr, "browski:", err)
		return 1
	}
	return 0
}
