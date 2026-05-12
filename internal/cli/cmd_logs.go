package cli

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"
)

func cmdLogs(args []string) int {
	var n int
	var follow bool
	parseFlagsOrDie("logs", args, func(fs *flag.FlagSet) {
		fs.IntVar(&n, "n", 100, "number of lines from the end of the log to print")
		fs.BoolVar(&follow, "f", false, "follow the log as new lines are appended")
	})

	dir, err := DataDir()
	if err != nil {
		fmt.Fprintln(os.Stderr, "browski:", err)
		return 1
	}
	path := filepath.Join(dir, LogName)

	f, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			fmt.Fprintf(os.Stderr, "browski: no log file at %s yet\n", path)
			return 1
		}
		fmt.Fprintln(os.Stderr, "browski:", err)
		return 1
	}
	defer f.Close()

	if err := tailLastLines(f, n, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "browski:", err)
		return 1
	}
	if !follow {
		return 0
	}

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	r := bufio.NewReader(f)
	for {
		line, err := r.ReadString('\n')
		if line != "" {
			_, _ = io.WriteString(os.Stdout, line)
		}
		if err == nil {
			continue
		}
		if !errors.Is(err, io.EOF) {
			fmt.Fprintln(os.Stderr, "browski:", err)
			return 1
		}
		select {
		case <-sigCh:
			return 0
		case <-time.After(250 * time.Millisecond):
		}
	}
}

// tailLastLines prints the final n lines of the file, then leaves the file
// position at EOF so a subsequent reader can follow appends.
func tailLastLines(f *os.File, n int, w io.Writer) error {
	if n <= 0 {
		// Seek to end so follow-mode picks up only new lines.
		_, err := f.Seek(0, io.SeekEnd)
		return err
	}
	const chunk = 4096
	stat, err := f.Stat()
	if err != nil {
		return err
	}
	size := stat.Size()
	if size == 0 {
		return nil
	}

	var (
		offset = size
		buf    = make([]byte, chunk)
		acc    []byte
		lines  int
	)
	for offset > 0 && lines <= n {
		read := int64(chunk)
		if offset < read {
			read = offset
		}
		offset -= read
		if _, err := f.Seek(offset, io.SeekStart); err != nil {
			return err
		}
		readBuf := buf[:read]
		if _, err := io.ReadFull(f, readBuf); err != nil {
			return err
		}
		acc = append(append([]byte(nil), readBuf...), acc...)
		lines = countNewlines(acc)
	}

	out := acc
	if lines > n {
		// Trim leading lines beyond what we want.
		extra := lines - n
		for i := 0; i < len(out) && extra > 0; i++ {
			if out[i] == '\n' {
				extra--
				if extra == 0 {
					out = out[i+1:]
					break
				}
			}
		}
	}
	if _, err := w.Write(out); err != nil {
		return err
	}
	if len(out) > 0 && out[len(out)-1] != '\n' {
		_, _ = io.WriteString(w, "\n")
	}
	if _, err := f.Seek(0, io.SeekEnd); err != nil {
		return err
	}
	return nil
}

func countNewlines(b []byte) int {
	n := 0
	for _, c := range b {
		if c == '\n' {
			n++
		}
	}
	return n
}
