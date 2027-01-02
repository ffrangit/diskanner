package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSummary(t *testing.T) {
	path := filepath.Join(t.TempDir(), "file\nname")
	if err := os.WriteFile(path, []byte("abc"), 0600); err != nil {
		t.Fatal(err)
	}
	var out, errOut bytes.Buffer
	code := run(t.Context(), []string{path}, &out, &errOut)
	if code != 0 || !strings.Contains(out.String(), "Apparent: 3 B") || !strings.Contains(out.String(), "Coverage: Complete") || !strings.Contains(out.String(), `file\nname`) {
		t.Fatal(code, out.String(), errOut.String())
	}
	if run(t.Context(), nil, &out, &errOut) != 2 {
		t.Fatal("missing usage error")
	}
	if run(t.Context(), []string{path + "missing"}, &out, &errOut) != 1 {
		t.Fatal("missing root error")
	}
	if run(t.Context(), []string{"-index-budget", "1", path}, &out, &errOut) != 1 || !strings.Contains(errOut.String(), "memory limit reached") {
		t.Fatal(errOut.String())
	}
	if run(t.Context(), []string{"-help"}, &out, &errOut) != 0 {
		t.Fatal("help failed")
	}
	if metric(5, true) != "Unavailable" {
		t.Fatal("unknown metric")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if run(ctx, []string{path}, &out, &errOut) != 130 {
		t.Fatal("cancelled exit status")
	}
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("output unavailable") }

func TestOutputFailure(t *testing.T) {
	path := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(path, []byte("abc"), 0600); err != nil {
		t.Fatal(err)
	}
	var diagnostics bytes.Buffer
	if code := run(t.Context(), []string{path}, failingWriter{}, &diagnostics); code != 1 ||
		!strings.Contains(diagnostics.String(), `Cannot write scan summary: "output unavailable"`) {
		t.Fatalf("exit %d, diagnostics %q", code, diagnostics.String())
	}
	if code := run(t.Context(), []string{"-help"}, io.Discard, failingWriter{}); code != 1 {
		t.Fatalf("help exit %d, want 1", code)
	}
}

func TestClosedOutputPipe(t *testing.T) {
	const pathKey = "DISKANNER_TEST_CLOSED_PIPE"
	if path := os.Getenv(pathKey); path != "" {
		os.Args = []string{"diskanner", path}
		main()
	}
	path := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	if err := reader.Close(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestClosedOutputPipe$")
	cmd.Env = append(os.Environ(), pathKey+"="+path)
	cmd.Stdout = writer
	var diagnostics bytes.Buffer
	cmd.Stderr = &diagnostics
	var exit *exec.ExitError
	if err := cmd.Run(); !errors.As(err, &exit) || exit.ExitCode() != 1 ||
		!strings.Contains(diagnostics.String(), "Cannot write scan summary:") {
		t.Fatalf("want exit 1 and a write diagnostic, got %v, %q", err, diagnostics.String())
	}
}

func TestArgumentDiagnostics(t *testing.T) {
	const argument = "-bad\x1b\n\r\xff"
	var diagnostics bytes.Buffer
	if code := run(t.Context(), []string{argument}, io.Discard, &diagnostics); code != 2 {
		t.Fatalf("exit %d, want 2", code)
	}
	if message := diagnostics.String(); !strings.Contains(message, `-bad\x1b\n\r\xff`) ||
		strings.ContainsAny(message, "\x1b\r\xff") {
		t.Fatalf("unexpected diagnostic %q", message)
	}
	t.Chdir(t.TempDir())
	if err := os.WriteFile(argument, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if code := run(t.Context(), []string{"--", argument}, io.Discard, &diagnostics); code != 0 {
		t.Fatalf("escaped path exit %d, want 0", code)
	}
	diagnostics.Reset()
	if code := run(t.Context(), []string{"-scan-workers", "17", "--", argument}, io.Discard, &diagnostics); code != 2 ||
		!strings.Contains(diagnostics.String(), "Scan workers must be between 1 and 16") {
		t.Fatalf("invalid worker count: exit %d, diagnostic %q", code, diagnostics.String())
	}
}

func TestInterrupts(t *testing.T) {
	const modeKey = "DISKANNER_TEST_INTERRUPT"
	if mode := os.Getenv(modeKey); mode != "" {
		ctx, stop := interruptContext()
		fmt.Println("ready")
		<-ctx.Done()
		fmt.Println("cancelled")
		if mode == "second" {
			// Hold the process open until the second interrupt forces exit.
			_, _ = io.Copy(io.Discard, os.Stdin)
			os.Exit(1)
		}
		code := run(ctx, []string{"."}, io.Discard, io.Discard)
		stop()
		os.Exit(code)
	}
	for _, mode := range []string{"first", "second"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestInterrupts$")
			cmd.Env = append(os.Environ(), modeKey+"="+mode)
			stdin, err := cmd.StdinPipe()
			if err != nil {
				t.Fatal(err)
			}
			defer stdin.Close()
			stdout, err := cmd.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if cmd.ProcessState == nil {
					_ = cmd.Process.Kill()
					_ = cmd.Wait()
				}
			})
			lines := bufio.NewScanner(stdout)
			if !lines.Scan() || lines.Text() != "ready" {
				t.Fatalf("child did not register signals: %q (%v)", lines.Text(), lines.Err())
			}
			if err := cmd.Process.Signal(os.Interrupt); err != nil {
				t.Fatal(err)
			}
			if !lines.Scan() || lines.Text() != "cancelled" {
				t.Fatalf("first interrupt did not cancel the context: %q (%v)", lines.Text(), lines.Err())
			}
			if mode == "second" {
				if err := cmd.Process.Signal(os.Interrupt); err != nil {
					t.Fatal(err)
				}
			}
			var exit *exec.ExitError
			if err := cmd.Wait(); !errors.As(err, &exit) || exit.ExitCode() != 130 {
				t.Fatalf("want exit 130, got %v", err)
			}
		})
	}
}
