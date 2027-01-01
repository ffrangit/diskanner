package tui

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"golang.org/x/sys/unix"
)

var ErrTerminalOutput = errors.New("terminal output could not advance")

const terminalWriteLimit = 250 * time.Millisecond

// terminalOutput opens a new file description. Setting nonblocking mode on a
// dup of stdout would also change the shell's descriptor after Diskanner exits.
type terminalOutput struct {
	ctx    context.Context
	fd     int
	cancel context.CancelCauseFunc
}

func openTerminalOutput(ctx context.Context, file *os.File, cancel context.CancelCauseFunc) (*terminalOutput, error) {
	fd, err := unix.Open(fmt.Sprintf("/proc/self/fd/%d", file.Fd()),
		unix.O_WRONLY|unix.O_NONBLOCK|unix.O_NOCTTY|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, fmt.Errorf("open bounded terminal output: %w", err)
	}
	return &terminalOutput{ctx: ctx, fd: fd, cancel: cancel}, nil
}

func (t *terminalOutput) Fd() uintptr { return uintptr(t.fd) }

func (t *terminalOutput) Close() error { return unix.Close(t.fd) }

func (t *terminalOutput) Read(p []byte) (int, error) {
	n, err := unix.Read(t.fd, p)
	return max(n, 0), err
}

func (t *terminalOutput) Write(p []byte) (int, error) {
	deadline := time.Now().Add(terminalWriteLimit)
	poll := [1]unix.PollFd{{Fd: int32(t.fd), Events: unix.POLLOUT}}
	written := 0
	for len(p) != 0 {
		// Try once even after cancellation so a writable terminal gets the
		// renderer's final reset sequences.
		n, err := unix.Write(t.fd, p)
		if n > 0 {
			written += n
			p = p[n:]
		}
		if len(p) == 0 {
			return written, nil
		}
		if err != nil && err != unix.EAGAIN && err != unix.EINTR {
			return written, t.fail(err)
		}
		if t.ctx.Err() != nil || time.Until(deadline) <= 0 {
			return written, t.fail(nil)
		}
		if err == unix.EAGAIN {
			if _, err := unix.Poll(poll[:], 15); err != nil && err != unix.EINTR {
				return written, t.fail(err)
			}
		} else if n == 0 && err == nil {
			return written, t.fail(io.ErrShortWrite)
		}
	}
	return written, nil
}

func (t *terminalOutput) fail(err error) error {
	cause := errors.Join(ErrTerminalOutput, err)
	t.cancel(cause)
	return cause
}
