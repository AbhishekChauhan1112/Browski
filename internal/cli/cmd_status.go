package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"text/tabwriter"
	"time"
)

type healthResp struct {
	Status  string `json:"status"`
	Version string `json:"version"`
}

type projectListItem struct {
	ID         string    `json:"id"`
	Path       string    `json:"path"`
	Name       string    `json:"name"`
	LastActive time.Time `json:"last_active"`
}

func cmdStatus(args []string) int {
	parseFlagsOrDie("status", args, nil)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	c := newClient()

	var h healthResp
	if err := c.get(ctx, "/health", nil, &h); err != nil {
		fmt.Fprintln(os.Stderr, "browski:", err)
		return 1
	}

	dir, _ := DataDir()
	pid, hasLock := readLock(filepath.Join(dir, LockName))

	var projects []projectListItem
	if err := c.get(ctx, "/projects", nil, &projects); err != nil {
		fmt.Fprintln(os.Stderr, "browski:", err)
		return 1
	}

	fmt.Printf("Status   : %s\n", h.Status)
	fmt.Printf("Version  : %s\n", h.Version)
	fmt.Printf("Address  : %s\n", Addr())
	if hasLock {
		fmt.Printf("PID      : %d\n", pid)
	}
	fmt.Printf("DataDir  : %s\n", dir)
	fmt.Printf("Projects : %d\n", len(projects))
	if len(projects) == 0 {
		return 0
	}
	fmt.Println()
	tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "NAME\tLAST ACTIVE\tPATH")
	for _, p := range projects {
		fmt.Fprintf(tw, "%s\t%s\t%s\n", p.Name, p.LastActive.Local().Format("2006-01-02 15:04"), p.Path)
	}
	_ = tw.Flush()
	return 0
}

func cmdProjects(args []string) int {
	var jsonOut bool
	fs := parseFlagsOrDie("projects", args, func(fs *flag.FlagSet) {
		fs.BoolVar(&jsonOut, "json", false, "output JSON instead of a table")
	})
	_ = fs

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	var projects []projectListItem
	if err := newClient().get(ctx, "/projects", nil, &projects); err != nil {
		fmt.Fprintln(os.Stderr, "browski:", err)
		return 1
	}

	if jsonOut {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(projects)
		return 0
	}
	if len(projects) == 0 {
		fmt.Println("(no projects registered)")
		return 0
	}
	tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "NAME\tLAST ACTIVE\tID\tPATH")
	for _, p := range projects {
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n",
			p.Name, p.LastActive.Local().Format("2006-01-02 15:04"), shortID(p.ID), p.Path)
	}
	_ = tw.Flush()
	return 0
}

func cmdContext(args []string) int {
	var path string
	var asJSON bool
	parseFlagsOrDie("context", args, func(fs *flag.FlagSet) {
		fs.StringVar(&path, "path", "", "absolute project path (defaults to current directory)")
		fs.BoolVar(&asJSON, "json", false, "output JSON instead of the prompt-formatted text block")
	})
	if path == "" {
		wd, err := os.Getwd()
		if err != nil {
			fmt.Fprintln(os.Stderr, "browski:", err)
			return 1
		}
		path = wd
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		fmt.Fprintln(os.Stderr, "browski:", err)
		return 1
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	q := url.Values{}
	q.Set("path", abs)
	if !asJSON {
		q.Set("format", "text")
		if err := newClient().get(ctx, "/context", q, os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, "browski:", err)
			return 1
		}
		return 0
	}
	var packet json.RawMessage
	if err := newClient().get(ctx, "/context", q, &packet); err != nil {
		fmt.Fprintln(os.Stderr, "browski:", err)
		return 1
	}
	var pretty bytes.Buffer
	if err := json.Indent(&pretty, packet, "", "  "); err != nil {
		_, _ = os.Stdout.Write(packet)
	} else {
		_, _ = os.Stdout.Write(pretty.Bytes())
		fmt.Println()
	}
	return 0
}

func shortID(id string) string {
	if len(id) > 8 {
		return id[:8]
	}
	return id
}
