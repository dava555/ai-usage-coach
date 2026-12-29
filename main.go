// Command coach starts AgentsView on an isolated copy of new session events.
package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/dava555/ai-usage-coach/internal/capture"
	"github.com/dava555/ai-usage-coach/internal/coach"
)

type options struct {
	codex, claude, state, bin string
	port, coachPort           int
	demo                      bool
}

func main() {
	var o options
	flag.StringVar(&o.codex, "codex-dir", "", "Codex sessions directory (opt in)")
	flag.StringVar(&o.claude, "claude-dir", "", "Claude Code projects directory (opt in)")
	flag.StringVar(&o.state, "state", "", "retain a fresh run under this existing directory (default: temporary)")
	flag.StringVar(&o.bin, "agentsview", "agentsview", "path to AgentsView v0.53.0")
	flag.IntVar(&o.port, "port", 18630, "local dashboard port")
	flag.IntVar(&o.coachPort, "coach-port", 0, "live assessment port (default: choose a free loopback port)")
	flag.BoolVar(&o.demo, "demo-label", false, "label synthetic inputs on the assessment page")
	flag.Parse()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, o); err != nil && !errors.Is(err, context.Canceled) {
		log.Fatal(err)
	}
}

const settings = `disable_update_check = true
sync_interval = "1s"
background_sync_interval = "0s"
`

// Resolve roots before writing anything. Each run has a fresh config and DB.
func resolve(dir string) (string, error) {
	path, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(path)
}

func contains(dir, path string) bool {
	rel, err := filepath.Rel(dir, path)
	return err == nil && (rel == "." || filepath.IsLocal(rel))
}

func prepareState(home string) error {
	for _, sub := range []string{".codex/sessions", ".claude/projects", ".agentsview"} {
		if err := os.MkdirAll(filepath.Join(home, sub), 0700); err != nil {
			return err
		}
	}
	return os.WriteFile(filepath.Join(home, ".agentsview", "config.toml"), []byte(settings), 0600)
}

func run(ctx context.Context, o options) error {
	if o.codex == "" && o.claude == "" {
		return errors.New("supply -codex-dir or -claude-dir")
	}
	if o.port < 1 || o.port > 65535 {
		return errors.New("invalid port")
	}
	bin, err := exec.LookPath(o.bin)
	if err != nil {
		return err
	}
	bin, err = filepath.Abs(bin)
	if err != nil {
		return err
	}
	parent := o.state
	if parent == "" {
		parent = os.TempDir()
	}
	parent, err = resolve(parent)
	if err != nil {
		return err
	}
	for _, root := range []*string{&o.codex, &o.claude} {
		if *root == "" {
			continue
		}
		*root, err = resolve(*root)
		if err != nil {
			return err
		}
		if contains(*root, parent) {
			return errors.New("state must not be inside a session source")
		}
	}
	if o.codex != "" && o.claude != "" && (contains(o.codex, o.claude) || contains(o.claude, o.codex)) {
		return errors.New("Codex and Claude roots must not overlap")
	}
	home, err := os.MkdirTemp(parent, "run-")
	if err != nil {
		return err
	}
	if o.state == "" {
		defer os.RemoveAll(home)
	}
	if err := prepareState(home); err != nil {
		return err
	}
	var sources []*capture.Source
	var reads coach.ReadIndex
	for _, in := range []struct {
		path, sub string
		codex     bool
	}{{o.codex, ".codex/sessions", true}, {o.claude, ".claude/projects", false}} {
		if in.path == "" {
			continue
		}
		src, err := capture.Open(in.path, filepath.Join(home, in.sub), in.codex)
		if err != nil {
			return err
		}
		defer src.Close()
		if !in.codex {
			src.OnRecord = reads.ObserveClaude
		}
		if err := src.Baseline(ctx); err != nil {
			return err
		}
		sources = append(sources, src)
	}
	return serve(ctx, bin, home, o, sources, &reads)
}

func serve(ctx context.Context, bin, home string, o options, sources []*capture.Source, reads *coach.ReadIndex) error {
	port := o.port
	// Never inherit agent roots, cloud credentials, or the user's real HOME.
	cmd := exec.Command(bin, "serve", "--host", "127.0.0.1", "--port", strconv.Itoa(port), "--no-browser", "--no-update-check", "--events-coalesce-interval", "1s")
	cmd.Dir = home
	cmd.Env = []string{"HOME=" + home, "AGENTSVIEW_DATA_DIR=" + filepath.Join(home, ".agentsview"), "PATH=/usr/bin:/bin", "DO_NOT_TRACK=1", "HTTPS_PROXY=http://127.0.0.1:1", "HTTP_PROXY=http://127.0.0.1:1"}
	cmd.Stderr = os.Stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	ready := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		lines := bufio.NewScanner(stdout)
		listening := false
		for lines.Scan() {
			line := lines.Text()
			fmt.Println(line)
			if !listening && strings.Contains(line, fmt.Sprintf(" listening at http://127.0.0.1:%d ", port)) {
				listening = true
				close(ready)
			}
		}
		if lines.Err() != nil {
			_ = cmd.Process.Kill()
		}
		done <- errors.Join(lines.Err(), cmd.Wait())
		close(done)
	}()
	defer func() {
		_ = cmd.Process.Signal(os.Interrupt)
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			_ = cmd.Process.Kill()
			<-done
		}
	}()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-ready:
	case err := <-done:
		return errors.Join(errors.New("AgentsView stopped before binding"), err)
	case <-time.After(20 * time.Second):
		return errors.New("AgentsView startup timeout")
	}
	stopCoach, err := coach.Start(ctx, o.coachPort, port, o.demo, reads)
	if err != nil {
		return fmt.Errorf("start live coach: %w", err)
	}
	defer stopCoach()
	start := time.Now().UTC()
	log.Printf("collector ready since %s; dashboard http://127.0.0.1:%d", start.Format(time.RFC3339Nano), port)
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case err := <-done:
			return err
		case <-ticker.C:
			for _, s := range sources {
				if err := s.Poll(ctx, start); err != nil {
					return fmt.Errorf("collect: %w", err)
				}
			}
		}
	}
}
