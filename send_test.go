package message

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/taylor840326/message/notify"
)

func sampleResult() Result {
	start := time.Date(2026, 12, 14, 12, 0, 0, 0, time.FixedZone("CST", 8*3600))
	return Result{
		Command:  "make -j8",
		Host:     "builder-01",
		Start:    start,
		End:      start.Add(3*time.Minute + 20*time.Second),
		ExitCode: 0,
	}
}

func TestReportMapsResult(t *testing.T) {
	res := sampleResult()
	msg := Report(res, "nightly build")

	if msg.Command != res.Command || msg.Host != res.Host {
		t.Fatalf("Report lost command/host: %+v", msg)
	}
	if !msg.Start.Equal(res.Start) || !msg.End.Equal(res.End) {
		t.Fatalf("Report lost timestamps: %+v", msg)
	}
	if msg.Duration != res.Duration() {
		t.Fatalf("Duration = %v, want %v", msg.Duration, res.Duration())
	}
	if msg.Note != "nightly build" {
		t.Fatalf("Note = %q", msg.Note)
	}
	if !strings.Contains(msg.Text(), "make -j8") {
		t.Fatalf("rendered message is missing the command:\n%s", msg.Text())
	}
}

func TestSendAllIndexAligned(t *testing.T) {
	okSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"errcode":0,"errmsg":"ok"}`)
	}))
	defer okSrv.Close()

	badSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"errcode":93000,"errmsg":"invalid webhook url"}`)
	}))
	defer badSrv.Close()

	endpoints := []notify.Endpoint{
		{Kind: notify.KindWeCom, Key: okSrv.URL},
		{Kind: notify.KindWeCom, Key: badSrv.URL},
	}
	errs := SendAll(endpoints, Report(sampleResult(), ""), 2*time.Second)

	if len(errs) != len(endpoints) {
		t.Fatalf("len(errs) = %d, want %d", len(errs), len(endpoints))
	}
	if errs[0] != nil {
		t.Fatalf("healthy endpoint reported an error: %v", errs[0])
	}
	if errs[1] == nil || !strings.Contains(errs[1].Error(), "93000") {
		t.Fatalf("failing endpoint error = %v, want errcode 93000", errs[1])
	}
}

func TestPrintDryRunCoversBothChannels(t *testing.T) {
	endpoints := []notify.Endpoint{
		{Kind: notify.KindWeCom, Key: "demo"},
		{Kind: notify.KindFeishu, Key: "tok"},
	}
	var out bytes.Buffer
	PrintDryRun(&out, endpoints, Report(sampleResult(), "nightly build"))

	got := out.String()
	for _, want := range []string{
		"dry-run",
		"===== WeCom plain text =====",
		"----- WeCom markdown -----",
		"===== Feishu plain text =====",
		"----- Feishu markdown -----",
		"Note: nightly build",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("dry-run output is missing %q:\n%s", want, got)
		}
	}
}

func TestPrintDryRunCoversNewChannels(t *testing.T) {
	endpoints := []notify.Endpoint{
		{Kind: notify.KindDingTalk, Key: "tok:secret"},
		{Kind: notify.KindSlack, Key: "https://hooks.slack.com/services/T/B/S"},
		{Kind: notify.KindDiscord, Key: "https://discord.com/api/webhooks/1/T"},
	}
	var out bytes.Buffer
	PrintDryRun(&out, endpoints, Report(sampleResult(), "nightly build"))

	got := out.String()
	for _, want := range []string{
		"===== DingTalk plain text =====",
		"----- DingTalk markdown -----",
		"===== Slack plain text =====",
		"----- Slack markdown -----",
		"===== Discord plain text =====",
		"Note: nightly build",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("dry-run output is missing %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "secret") {
		t.Errorf("dry-run leaked a credential:\n%s", got)
	}
}

func TestPrintDryRunShowsMentions(t *testing.T) {
	endpoints := []notify.Endpoint{
		{Kind: notify.KindWeCom, Key: "demo", Mentions: []string{"alice", "13800138000"}},
		{Kind: notify.KindSlack, Key: "https://hooks.slack.com/services/T/B/S", Mentions: []string{"U012AB3CD", "here"}},
	}
	var out bytes.Buffer
	PrintDryRun(&out, endpoints, Report(sampleResult(), "nightly build"))

	got := out.String()
	for _, want := range []string{
		"mentions: alice, 13800138000",
		"----- WeCom mention reminder -----",
		"Reminder: ✅ Command completed",
		"mentions: U012AB3CD, here",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("dry-run output is missing %q:\n%s", want, got)
		}
	}
}

func TestSendFilesIndexAligned(t *testing.T) {
	okSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	defer okSrv.Close()
	badSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, `{"code":40005,"message":"too large"}`)
	}))
	defer badSrv.Close()

	path := filepath.Join(t.TempDir(), "report.txt")
	if err := os.WriteFile(path, []byte("hello"), 0600); err != nil {
		t.Fatal(err)
	}
	endpoints := []notify.Endpoint{
		{Kind: notify.KindDiscord, Key: okSrv.URL},
		{Kind: notify.KindDiscord, Key: badSrv.URL},
		{Kind: notify.KindSlack, Key: "https://hooks.slack.com/services/T/B/S"},
	}
	errs := SendFiles(endpoints, notify.File{Path: path}, 2*time.Second)
	if len(errs) != len(endpoints) {
		t.Fatalf("len(errs) = %d, want %d", len(errs), len(endpoints))
	}
	if errs[0] != nil {
		t.Fatalf("healthy endpoint reported an error: %v", errs[0])
	}
	if errs[1] == nil || !strings.Contains(errs[1].Error(), "40005") {
		t.Fatalf("failing endpoint error = %v, want code 40005", errs[1])
	}
	if errs[2] == nil || !strings.Contains(errs[2].Error(), "not supported") {
		t.Fatalf("unsupported endpoint error = %v, want not-supported error", errs[2])
	}
}

func TestPrintFileDryRun(t *testing.T) {
	endpoints := []notify.Endpoint{
		{Kind: notify.KindWeCom, Key: "demo"},
		{Kind: notify.KindDiscord, Key: "https://discord.com/api/webhooks/1/T"},
		{Kind: notify.KindSlack, Key: "https://hooks.slack.com/services/T/B/S"},
	}
	var out bytes.Buffer
	PrintFileDryRun(&out, endpoints, notify.File{Name: "report.pdf", Size: 1234})

	got := out.String()
	for _, want := range []string{
		"dry-run",
		"===== WeCom file =====",
		"===== Discord file =====",
		"File: report.pdf",
		"Size: 1234 bytes",
		"===== Slack file (unsupported) =====",
		"not supported",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("dry-run output is missing %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "services/T/B/S") || strings.Contains(got, "webhooks/1/T") || strings.Contains(got, "demo") {
		t.Errorf("dry-run output leaked a credential:\n%s", got)
	}
}

func TestReportCopiesCapturedOutput(t *testing.T) {
	res := sampleResult()
	res.Stdout = "hello\n  indented\n"
	res.Stderr = "warning\n"
	msg := Report(res, "")

	if msg.Stdout != res.Stdout || msg.Stderr != res.Stderr {
		t.Fatalf("Report lost output: %+v", msg)
	}
	text := msg.Text()
	for _, want := range []string{
		"stdout:\n```\nhello\n  indented\n```",
		"stderr:\n```\nwarning\n```",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("rendered report is missing %q:\n%s", want, text)
		}
	}
}

func TestReportOmitsEmptyOutputSections(t *testing.T) {
	msg := Report(sampleResult(), "")
	if strings.Contains(msg.Text(), "stdout:") || strings.Contains(msg.Text(), "stderr:") {
		t.Fatalf("empty output should not create sections:\n%s", msg.Text())
	}
}

func TestPrintDryRunShowsCapturedOutput(t *testing.T) {
	res := sampleResult()
	res.Stdout = "build ok\n"
	res.Stderr = "a warning\n"
	endpoints := []notify.Endpoint{{Kind: notify.KindWeCom, Key: "demo"}}
	var out bytes.Buffer
	PrintDryRun(&out, endpoints, Report(res, ""))

	got := out.String()
	for _, want := range []string{"stdout:\n```\nbuild ok\n```", "stderr:\n```\na warning\n```"} {
		if !strings.Contains(got, want) {
			t.Errorf("dry-run output is missing %q:\n%s", want, got)
		}
	}
}
