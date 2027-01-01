package tui

import (
	"encoding/hex"
	"io"
	"os"

	tea "charm.land/bubbletea/v2"
	uv "github.com/charmbracelet/ultraviolet"
)

const (
	pasteStart = "\x1b[200~"
	pasteEnd   = "\x1b[201~"
	pasteEndC1 = "\x9b201~"
	pasteLimit = 64 << 10
	hexDigits  = "0123456789abcdef"
)

type rejectedPaste struct{}

// pasteInput leaves terminal keys and replies intact. It transports the bytes
// inside a bracketed paste as printable hex so the UTF-8 decoder cannot drop
// or reinterpret them. The embedded file exposes the original TTY descriptor
// to Bubble Tea's raw-mode and cancellable-input machinery.
type pasteInput struct {
	*os.File
	match   int
	pasting bool
	size    int
	end     string
	utfTail int
}

func (r *pasteInput) Read(dst []byte) (int, error) {
	// One input byte can emit two hex digits. Also leave room to flush an
	// end-delimiter prefix retained from the previous read and the envelope.
	room := (len(dst) - 2*len(pasteEnd) - 2) / 2
	if room < 1 {
		return 0, io.ErrShortBuffer
	}
	var buf [2048]byte
	n, err := r.File.Read(buf[:min(len(buf), room)])
	return len(r.encode(dst[:0], buf[:n])), err
}

func (r *pasteInput) encode(dst, src []byte) []byte {
	for _, b := range src {
		if !r.pasting {
			dst = append(dst, b)
			// A raw C1 CSI also has a bracketed-paste form. A UTF-8
			// continuation byte with the same value is ordinary text.
			if r.utfTail > 0 && b&0xc0 == 0x80 {
				r.utfTail--
				r.match = 0
				continue
			}
			r.utfTail = utfContinuation(b)
			if b == pasteStart[r.match] {
				if r.match == 0 {
					r.end = pasteEnd
				}
				r.match++
				if r.match == len(pasteStart) {
					r.pasting, r.match, r.size = true, 0, 0
					dst = append(dst, '!')
				}
			} else {
				r.match, r.end = 0, pasteEnd
				switch b {
				case pasteStart[0]:
					r.match = 1
				case pasteEndC1[0]:
					r.match, r.end = 2, pasteEndC1
				}
			}
			continue
		}
		if b == r.end[r.match] {
			r.match++
			if r.match == len(r.end) {
				if r.size <= pasteLimit {
					dst = append(dst, '.')
				}
				dst = append(dst, pasteEnd...)
				r.pasting, r.match = false, 0
			}
			continue
		}
		for i := range r.match {
			dst = r.appendByte(dst, r.end[i])
		}
		r.match = 0
		if b == r.end[0] {
			r.match = 1
		} else {
			dst = r.appendByte(dst, b)
		}
	}
	return dst
}

func utfContinuation(b byte) int {
	switch {
	case 0xc2 <= b && b <= 0xdf:
		return 1
	case 0xe0 <= b && b <= 0xef:
		return 2
	case 0xf0 <= b && b <= 0xf4:
		return 3
	default:
		return 0
	}
}

func (r *pasteInput) appendByte(dst []byte, b byte) []byte {
	if r.size >= pasteLimit {
		r.size = pasteLimit + 1
		return dst
	}
	r.size++
	return append(dst, hexDigits[b>>4], hexDigits[b&15])
}

func terminalInputFilter(_ tea.Model, msg tea.Msg) tea.Msg {
	switch event := msg.(type) {
	case tea.PasteMsg:
		s := event.Content
		if len(s) < 2 || s[0] != '!' || s[len(s)-1] != '.' {
			return rejectedPaste{}
		}
		decoded, err := hex.DecodeString(s[1 : len(s)-1])
		if err != nil {
			return rejectedPaste{}
		}
		return tea.PasteMsg{Content: string(decoded)}
	case uv.UnknownEvent:
		s := string(event)
		if len(s) > 0 && s[0] >= 0x80 {
			return rejectedPaste{}
		}
	}
	return msg
}
