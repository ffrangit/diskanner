package tui

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"golang.org/x/sys/unix"

	"github.com/ffrangit/diskanner/internal/scan"
)

func TestCancelledTerminalRestoresStateWithOutputPaused(t *testing.T) {
	t.Setenv("TERM", "xterm-256color")
	t.Setenv("DISKANNER_THEME", "dark")
	master, slave := testTTY(t, 24, 100)
	slaveFD := int(slave.Fd())
	state, err := unix.IoctlGetTermios(slaveFD, unix.TCGETS)
	must(t, err)
	flags, err := unix.FcntlInt(uintptr(slaveFD), unix.F_GETFL, 0)
	must(t, err)

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	ready := make(chan struct{})
	go func() {
		var buf [4096]byte
		var tail []byte
		for {
			n, err := master.Read(buf[:])
			tail = append(tail, buf[:n]...)
			if bytes.Contains(tail, []byte("New Scan")) {
				close(ready)
				return
			}
			if err != nil {
				return
			}
			if len(tail) > 32 {
				tail = append(tail[:0], tail[len(tail)-32:]...)
			}
		}
	}()
	done := make(chan error, 1)
	root := t.TempDir()
	go func() { done <- Run(ctx, root, scan.Options{Workers: 4}, slave, slave) }()
	select {
	case <-ready:
	case err := <-done:
		t.Fatalf("program exited before drawing: %v", err)
	case <-time.After(4 * time.Second):
		t.Fatal("program did not draw its initial frame")
	}
	must(t, unix.IoctlSetInt(slaveFD, unix.TCXONC, unix.TCOOFF))
	defer unix.IoctlSetInt(slaveFD, unix.TCXONC, unix.TCOON)
	// F1 requests a repaint while output is paused.
	_, err = master.Write([]byte("\x1bOP"))
	must(t, err)
	time.Sleep(50 * time.Millisecond)
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) && !errors.Is(err, ErrTerminalOutput) {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("terminal program still running with output paused")
	}
	restored, err := unix.IoctlGetTermios(slaveFD, unix.TCGETS)
	must(t, err)
	gotFlags, err := unix.FcntlInt(uintptr(slaveFD), unix.F_GETFL, 0)
	must(t, err)
	if *restored != *state || gotFlags != flags {
		t.Fatal("terminal settings or caller's output flags changed")
	}
}

func testTTY(t *testing.T, rows, columns uint16) (*os.File, *os.File) {
	t.Helper()
	fd, err := unix.Open("/dev/ptmx", unix.O_RDWR|unix.O_NOCTTY|unix.O_CLOEXEC|unix.O_NONBLOCK, 0)
	if err != nil {
		t.Skipf("pseudoterminal unavailable: %v", err)
	}
	master := os.NewFile(uintptr(fd), "test pty master")
	t.Cleanup(func() { _ = master.Close() })
	must(t, unix.IoctlSetPointerInt(fd, unix.TIOCSPTLCK, 0))
	n, err := unix.IoctlGetInt(fd, unix.TIOCGPTN)
	must(t, err)
	slave, err := os.OpenFile(fmt.Sprintf("/dev/pts/%d", n), os.O_RDWR|unix.O_NOCTTY, 0)
	must(t, err)
	t.Cleanup(func() { _ = slave.Close() })
	must(t, unix.IoctlSetWinsize(int(slave.Fd()), unix.TIOCSWINSZ, &unix.Winsize{Row: rows, Col: columns}))
	return master, slave
}

type ttyCapture struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (out *ttyCapture) has(value string) bool {
	out.mu.Lock()
	defer out.mu.Unlock()
	return bytes.Contains(out.buf.Bytes(), []byte(value))
}

func (out *ttyCapture) wait(t *testing.T, value string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !out.has(value) {
		if time.Now().After(deadline) {
			out.mu.Lock()
			defer out.mu.Unlock()
			t.Fatalf("missing %q in terminal output %q", value, out.buf.Bytes())
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func launchTestTUI(t *testing.T, master, slave *os.File) (*ttyCapture, <-chan error) {
	t.Helper()
	t.Setenv("TERM", "xterm-256color")
	t.Setenv("DISKANNER_THEME", "dark")
	out := new(ttyCapture)
	drained := make(chan struct{})
	go func() {
		defer close(drained)
		var buf [4096]byte
		for {
			n, err := master.Read(buf[:])
			out.mu.Lock()
			out.buf.Write(buf[:n])
			out.mu.Unlock()
			if err != nil {
				return
			}
		}
	}()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		done <- Run(ctx, "", scan.Options{}, slave, slave)
	}()
	t.Cleanup(func() {
		cancel()
		<-stopped
		_ = master.Close()
		<-drained
	})
	out.wait(t, "\x1b[?2004h")
	out.wait(t, "New Scan")
	return out, done
}

func TestExactPathThroughBracketedPaste(t *testing.T) {
	for _, tc := range []struct{ label, middle string }{
		{"replacement", "\uFFFD"},
		{"invalid-UTF8", "\xff\x9b"},
		{"control", "\n\r\t\x1b[A"},
	} {
		t.Run(tc.label, func(t *testing.T) {
			root := t.TempDir()
			path := filepath.Join(root, "before"+tc.middle+"after")
			must(t, os.WriteFile(path, []byte("exact!!"), 0600))
			must(t, os.WriteFile(filepath.Join(root, "beforeafter"), bytes.Repeat([]byte{'x'}, 37), 0600))
			master, slave := testTTY(t, 28, 120)
			out, done := launchTestTUI(t, master, slave)
			// Fragment both delimiters and the path across terminal writes.
			event := pasteStart + path + pasteEnd
			for offset := 0; offset < len(event); offset += 5 {
				_, err := master.WriteString(event[offset:min(offset+5, len(event))])
				must(t, err)
				time.Sleep(time.Millisecond)
			}
			out.wait(t, "Escaped path")
			_, err := master.WriteString("\r")
			must(t, err)
			out.wait(t, "Complete")
			out.wait(t, "Apparent   7 B")
			if out.has("Apparent   37 B") {
				t.Fatal("a different file was scanned")
			}
			_, err = master.WriteString("q")
			must(t, err)
			select {
			case err := <-done:
				must(t, err)
			case <-time.After(3 * time.Second):
				t.Fatal("quit did not close the terminal")
			}
		})
	}
}

func TestTerminalEnterUsesAppliedSearchOrFilter(t *testing.T) {
	for _, tc := range []struct{ name, keys string }{
		{"search", "/z\r\r"},
		{"filter", "ff\r"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			other := filepath.Join(root, "a-other")
			must(t, os.Mkdir(other, 0700))
			must(t, os.WriteFile(filepath.Join(other, "excluded-child-marker"), nil, 0600))
			for i := range 600 {
				must(t, os.Mkdir(filepath.Join(root, fmt.Sprintf("b-%04d", i)), 0700))
			}
			must(t, os.WriteFile(filepath.Join(root, "z-target"), nil, 0600))
			master, slave := testTTY(t, 28, 120)
			out, done := launchTestTUI(t, master, slave)
			_, err := master.WriteString(pasteStart + root + pasteEnd + "\r")
			must(t, err)
			out.wait(t, "Complete")
			out.wait(t, "Sort: Largest first")
			out.wait(t, "a-other/")
			if out.has("z-target") {
				t.Fatal("the matching file must start outside the viewport")
			}
			// One terminal write makes Enter contend with the query reply.
			_, err = master.WriteString(tc.keys)
			must(t, err)
			out.wait(t, "z-target")
			_, err = master.WriteString("q")
			must(t, err)
			select {
			case err := <-done:
				must(t, err)
			case <-time.After(3 * time.Second):
				t.Fatal("quit did not close the terminal")
			}
			if out.has("excluded-child-marker") {
				t.Fatal("Enter opened the excluded directory")
			}
		})
	}
}

func TestPasteWithNULCannotStartScan(t *testing.T) {
	master, slave := testTTY(t, 28, 120)
	out, _ := launchTestTUI(t, master, slave)
	path := filepath.Join(t.TempDir(), "present")
	must(t, os.WriteFile(path, []byte("a different file"), 0600))
	_, err := master.WriteString(pasteStart + path + "\x00" + pasteEnd)
	must(t, err)
	out.wait(t, "Escaped path")
	_, err = master.WriteString("\r")
	must(t, err)
	out.wait(t, "A path cannot contain a NUL byte.")
	if out.has("Complete") {
		t.Fatal("a rejected input started a scan")
	}
}

func TestTerminalWriteDeadlineClosesProgram(t *testing.T) {
	master, slave := testTTY(t, 28, 120)
	fd := int(slave.Fd())
	state, err := unix.IoctlGetTermios(fd, unix.TCGETS)
	must(t, err)
	flags, err := unix.FcntlInt(uintptr(fd), unix.F_GETFL, 0)
	must(t, err)
	out, done := launchTestTUI(t, master, slave)
	_, err = master.WriteString("\x1bOP")
	must(t, err)
	out.wait(t, "Help")
	must(t, unix.IoctlSetInt(fd, unix.TCXONC, unix.TCOOFF))
	defer unix.IoctlSetInt(fd, unix.TCXONC, unix.TCOON)
	_, err = master.WriteString("\x1bOP")
	must(t, err)
	select {
	case err := <-done:
		if !errors.Is(err, ErrTerminalOutput) {
			t.Fatalf("output cause lost: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("write deadline did not close the program")
	}
	restored, err := unix.IoctlGetTermios(fd, unix.TCGETS)
	must(t, err)
	gotFlags, err := unix.FcntlInt(uintptr(fd), unix.F_GETFL, 0)
	must(t, err)
	if *restored != *state || gotFlags != flags {
		t.Fatal("terminal settings or caller's flags changed")
	}
}

func TestPasteInputTransportFraming(t *testing.T) {
	for _, tc := range []struct{ start, end string }{
		{pasteStart, pasteEnd},
		{"\x9b200~", pasteEndC1},
	} {
		r := new(pasteInput)
		input := tc.start + "a\xff\x1b[201X\r\n\xef\xbf\xbd" + tc.end + "q"
		var got []byte
		for i := range len(input) {
			got = r.encode(got, []byte{input[i]})
		}
		want := tc.start + "!61ff1b5b323031580d0aefbfbd." + pasteEnd + "q"
		if string(got) != want {
			t.Fatalf("transport changed the frame: %q, want %q", got, want)
		}
	}
	r := new(pasteInput)
	large := r.encode(nil, []byte(pasteStart+string(bytes.Repeat([]byte("a"), pasteLimit+3))+pasteEnd))
	msg := terminalInputFilter(nil, tea.PasteMsg{Content: string(large[len(pasteStart) : len(large)-len(pasteEnd)])})
	if _, ok := msg.(rejectedPaste); !ok || len(large) != 2*pasteLimit+len(pasteStart)+len(pasteEnd)+1 {
		t.Fatal("oversized paste was not bounded and rejected")
	}
}
