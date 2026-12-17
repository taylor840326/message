package message

import (
	"strings"
	"sync"
	"unicode/utf8"
)

// OutputCaptureLimit is the maximum number of tail bytes kept for each of the
// command's stdout and stderr. It is deliberately much larger than the
// notification size limit (4096 UTF-8 bytes) so that message rendering can
// always keep the tail that matters.
const OutputCaptureLimit = 64 * 1024

// captureWriter keeps a bounded tail of one output stream after stripping ANSI
// escape sequences. It is written by the pipe-copy goroutine and read after the
// command has finished.
type captureWriter struct {
	mu    sync.Mutex
	strip ansiStripper
	buf   []byte
}

func (w *captureWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	w.buf = append(w.buf, w.strip.filter(p)...)
	if len(w.buf) > OutputCaptureLimit {
		cut := len(w.buf) - OutputCaptureLimit
		// Never start the retained tail in the middle of a UTF-8 rune.
		for cut < len(w.buf) && !utf8.RuneStart(w.buf[cut]) {
			cut++
		}
		w.buf = append([]byte(nil), w.buf[cut:]...)
	}
	return len(p), nil
}

func (w *captureWriter) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.buf) == 0 {
		return ""
	}
	out := string(w.buf)
	if !utf8.ValidString(out) {
		out = strings.ToValidUTF8(out, "\uFFFD")
	}
	return out
}

type ansiState uint8

const (
	ansiGround ansiState = iota
	ansiEsc
	ansiCSI
	ansiOSC
	ansiOSCEsc
	ansiString
	ansiStringEsc
	ansiCharset
)

// ansiStripper removes ANSI terminal control sequences from a byte stream
// while preserving every other byte (newlines, spaces, indentation, UTF-8
// text). State is kept across Write calls so a sequence split across pipe reads
// is still stripped correctly.
type ansiStripper struct {
	state ansiState
}

func (s *ansiStripper) filter(p []byte) []byte {
	out := make([]byte, 0, len(p))
	for _, b := range p {
		switch s.state {
		case ansiGround:
			switch b {
			case 0x1b:
				s.state = ansiEsc
			case 0x9b: // 8-bit CSI
				s.state = ansiCSI
			default:
				out = append(out, b)
			}
		case ansiEsc:
			switch b {
			case '[':
				s.state = ansiCSI
			case ']':
				s.state = ansiOSC
			case 'P', 'X', '^', '_':
				s.state = ansiString
			case '(', ')', '*', '+', '-', '.', '/':
				s.state = ansiCharset
			case 0x1b:
				// Start of a new escape sequence; ignore the stale ESC.
			default:
				if b >= 0x20 && b <= 0x7e {
					s.state = ansiGround
					continue
				}
				// Not an escape sequence: drop the ESC and keep the byte.
				s.state = ansiGround
				if b == 0x9b {
					s.state = ansiCSI
				} else {
					out = append(out, b)
				}
			}
		case ansiCSI:
			switch {
			case b >= 0x40 && b <= 0x7e:
				s.state = ansiGround
			case b == 0x1b:
				s.state = ansiEsc
			}
		case ansiOSC:
			switch b {
			case 0x07: // BEL terminator
				s.state = ansiGround
			case 0x1b:
				s.state = ansiOSCEsc
			}
		case ansiOSCEsc:
			if b == '\\' { // ST terminator
				s.state = ansiGround
			} else if b == ']' {
				s.state = ansiOSC
			} else {
				s.state = ansiEsc
				if b == '[' {
					s.state = ansiCSI
				} else if b == ']' {
					s.state = ansiOSC
				} else if b >= 0x20 && b <= 0x7e {
					s.state = ansiGround
				} else if b != 0x1b {
					s.state = ansiGround
					out = append(out, b)
				}
			}
		case ansiString:
			if b == 0x1b {
				s.state = ansiStringEsc
			}
		case ansiStringEsc:
			if b == '\\' {
				s.state = ansiGround
			} else if b == 0x1b {
				// Another ESC while waiting for ST: stay in the string.
			} else {
				s.state = ansiString
			}
		case ansiCharset:
			s.state = ansiGround
		}
	}
	return out
}
