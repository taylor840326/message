package message

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestANSIStripperPreservesTextAndStripsSequences(t *testing.T) {
	payload := "  indented\ttext\n\x1b[31mred\x1b[0m 中文\n" +
		"\x1b]0;window title\x07" +
		"\x1b]8;;https://example.com\x1b\\link\x1b]8;;\x1b\\\n" +
		"\x1b(Bcharset\n" +
		"line with spaces   \n"
	want := "  indented\ttext\nred 中文\n" +
		"link\n" +
		"charset\n" +
		"line with spaces   \n"

	var s ansiStripper
	var got strings.Builder
	// Split inside an escape sequence to exercise state across Write calls.
	for _, chunk := range []string{payload[:15], payload[15:34], payload[34:]} {
		got.Write(s.filter([]byte(chunk)))
	}
	if got.String() != want {
		t.Fatalf("stripped output mismatch:\n got: %q\nwant: %q", got.String(), want)
	}
}

func TestANSIStripperKeepsTextAfterStrayESC(t *testing.T) {
	var s ansiStripper
	// ESC followed by a control byte is not a complete escape sequence; the
	// ESC is dropped and the following byte is preserved.
	got := string(s.filter([]byte("a\x1b\nb")))
	if got != "a\nb" {
		t.Fatalf("got %q, want %q", got, "a\nb")
	}
}

func TestCaptureWriterKeepsBoundedTail(t *testing.T) {
	var w captureWriter
	payload := strings.Repeat("a", OutputCaptureLimit+128) + "TAIL-UNIQUE"
	n, err := w.Write([]byte(payload))
	if err != nil || n != len(payload) {
		t.Fatalf("Write = (%d, %v), want (%d, nil)", n, err, len(payload))
	}
	got := w.String()
	if len(got) > OutputCaptureLimit {
		t.Fatalf("captured length = %d, want <= %d", len(got), OutputCaptureLimit)
	}
	if !strings.HasSuffix(got, "TAIL-UNIQUE") {
		t.Fatalf("captured tail lost: %q", got[len(got)-40:])
	}
}

func TestCaptureWriterCutsOnUTF8Boundary(t *testing.T) {
	var w captureWriter
	payload := strings.Repeat("中", OutputCaptureLimit) // 3 bytes each, well over limit
	if _, err := w.Write([]byte(payload)); err != nil {
		t.Fatal(err)
	}
	got := w.String()
	if len(got) > OutputCaptureLimit {
		t.Fatalf("captured length = %d, want <= %d", len(got), OutputCaptureLimit)
	}
	if !utf8.ValidString(got) {
		t.Fatal("captured output is not valid UTF-8")
	}
	if got == "" || strings.Trim(got, "中") != "" {
		t.Fatalf("unexpected captured content: %q", got)
	}
}
