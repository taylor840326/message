package notify

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func sampleMessage() Message {
	start := time.Date(2026, 12, 14, 12, 0, 0, 0, time.FixedZone("CST", 8*3600))
	return Message{
		Command:  "make -j8",
		Host:     "builder-01",
		Start:    start,
		End:      start.Add(3*time.Minute + 20*time.Second),
		Duration: 3*time.Minute + 20*time.Second,
		ExitCode: 0,
		Note:     "nightly build",
	}
}

func TestParseRobots(t *testing.T) {
	t.Run("empty", func(t *testing.T) {
		eps, err := ParseRobots("  ")
		if err != nil || len(eps) != 0 {
			t.Fatalf("got %v, %v", eps, err)
		}
	})

	t.Run("colon pairs", func(t *testing.T) {
		eps, err := ParseRobots("wecom:abc123,feishu:tok456")
		if err != nil {
			t.Fatal(err)
		}
		assertEndpoints(t, eps, map[Kind]string{KindWeCom: "abc123", KindFeishu: "tok456"})
	})

	t.Run("equals pairs", func(t *testing.T) {
		eps, err := ParseRobots("feishu=tok456;wecom=abc123")
		if err != nil {
			t.Fatal(err)
		}
		assertEndpoints(t, eps, map[Kind]string{KindWeCom: "abc123", KindFeishu: "tok456"})
	})

	t.Run("json", func(t *testing.T) {
		eps, err := ParseRobots(`{"wecom":"abc123","feishu":"tok456"}`)
		if err != nil {
			t.Fatal(err)
		}
		assertEndpoints(t, eps, map[Kind]string{KindWeCom: "abc123", KindFeishu: "tok456"})
	})

	t.Run("aliases", func(t *testing.T) {
		eps, err := ParseRobots("wecom:abc,lark:tok")
		if err != nil {
			t.Fatal(err)
		}
		assertEndpoints(t, eps, map[Kind]string{KindWeCom: "abc", KindFeishu: "tok"})
	})

	t.Run("full urls", func(t *testing.T) {
		eps, err := ParseRobots("https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=abc")
		if err != nil {
			t.Fatal(err)
		}
		if len(eps) != 1 || eps[0].Kind != KindWeCom || !strings.Contains(eps[0].Key, "key=abc") {
			t.Fatalf("unexpected endpoints: %+v", eps)
		}
	})

	t.Run("dedupe", func(t *testing.T) {
		eps, err := ParseRobots("wecom:abc,wecom:abc")
		if err != nil {
			t.Fatal(err)
		}
		if len(eps) != 1 {
			t.Fatalf("expected 1 endpoint, got %d", len(eps))
		}
	})

	t.Run("bare token is rejected", func(t *testing.T) {
		if _, err := ParseRobots("d1a2b3c4"); err == nil {
			t.Fatal("expected an error for a token without a channel prefix")
		}
	})

	t.Run("empty key is rejected", func(t *testing.T) {
		if _, err := ParseRobots("wecom:"); err == nil {
			t.Fatal("expected an error for an empty key")
		}
	})
}

func assertEndpoints(t *testing.T, got []Endpoint, want map[Kind]string) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("expected %d endpoints, got %d (%+v)", len(want), len(got), got)
	}
	for _, ep := range got {
		if want[ep.Kind] != ep.Key {
			t.Fatalf("unexpected endpoint %+v, want %v", ep, want)
		}
		delete(want, ep.Kind)
	}
	if len(want) != 0 {
		t.Fatalf("missing endpoints: %v", want)
	}
}

func TestRenderContainsAllFields(t *testing.T) {
	m := sampleMessage()
	for name, text := range map[string]string{
		"markdown": m.Markdown(),
		"card":     m.CardBody(),
		"text":     m.Text(),
	} {
		for _, want := range []string{"make -j8", "2026-12-14 12:00:00 +0800", "2026-12-14 12:03:20 +0800", "3m20s", "nightly build", "builder-01"} {
			if !strings.Contains(text, want) {
				t.Errorf("%s is missing %q:\n%s", name, want, text)
			}
		}
	}
}

func TestRenderEmptyNote(t *testing.T) {
	m := sampleMessage()
	m.Note = ""
	if !strings.HasSuffix(m.Text(), "Note: ") {
		t.Fatalf("empty note should still be rendered as an empty trailing line:\n%s", m.Text())
	}
}

func TestRenderFailedCommand(t *testing.T) {
	m := sampleMessage()
	m.ExitCode = 2
	if !strings.Contains(m.Markdown(), "Command failed") {
		t.Fatalf("failure headline missing:\n%s", m.Markdown())
	}
	if got := m.feishuCard()["header"].(map[string]any)["template"]; got != "red" {
		t.Fatalf("expected red card header, got %v", got)
	}
}

func TestSendWeCom(t *testing.T) {
	var body []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ = io.ReadAll(r.Body)
		_, _ = io.WriteString(w, `{"errcode":0,"errmsg":"ok"}`)
	}))
	defer srv.Close()

	ep := Endpoint{Kind: KindWeCom, Key: srv.URL}
	if err := ep.Send(context.Background(), sampleMessage()); err != nil {
		t.Fatalf("send: %v", err)
	}

	var p struct {
		MsgType  string `json:"msgtype"`
		Markdown struct {
			Content string `json:"content"`
		} `json:"markdown"`
	}
	if err := json.Unmarshal(body, &p); err != nil {
		t.Fatalf("decode payload: %v", err)
	}
	if p.MsgType != "markdown" {
		t.Fatalf("unexpected msgtype %q", p.MsgType)
	}
	if !strings.Contains(p.Markdown.Content, "make -j8") || !strings.Contains(p.Markdown.Content, "nightly build") {
		t.Fatalf("unexpected content:\n%s", p.Markdown.Content)
	}
}

func TestSendWeComError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"errcode":93000,"errmsg":"invalid webhook url"}`)
	}))
	defer srv.Close()

	ep := Endpoint{Kind: KindWeCom, Key: srv.URL}
	err := ep.Send(context.Background(), sampleMessage())
	if err == nil || !strings.Contains(err.Error(), "93000") {
		t.Fatalf("expected an errcode=93000 error, got %v", err)
	}
}

func TestSendFeishuFallsBackToText(t *testing.T) {
	var (
		attempts int
		lastBody []byte
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts++
		lastBody, _ = io.ReadAll(r.Body)
		if attempts == 1 {
			_, _ = io.WriteString(w, `{"code":19001,"msg":"card not allowed"}`)
			return
		}
		_, _ = io.WriteString(w, `{"code":0,"msg":"ok"}`)
	}))
	defer srv.Close()

	ep := Endpoint{Kind: KindFeishu, Key: srv.URL}
	if err := ep.Send(context.Background(), sampleMessage()); err != nil {
		t.Fatalf("send: %v", err)
	}
	if attempts != 2 {
		t.Fatalf("expected card then text attempt, got %d attempts", attempts)
	}
	if !strings.Contains(string(lastBody), `"msg_type":"text"`) {
		t.Fatalf("fallback should be a text message, got:\n%s", lastBody)
	}
}

func TestSendFeishuCard(t *testing.T) {
	var body []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ = io.ReadAll(r.Body)
		_, _ = io.WriteString(w, `{"code":0,"msg":"ok","StatusCode":0,"StatusMessage":"success"}`)
	}))
	defer srv.Close()

	ep := Endpoint{Kind: KindFeishu, Key: srv.URL}
	if err := ep.Send(context.Background(), sampleMessage()); err != nil {
		t.Fatalf("send: %v", err)
	}
	var p struct {
		MsgType string `json:"msg_type"`
		Card    struct {
			Header struct {
				Template string `json:"template"`
				Title    struct {
					Content string `json:"content"`
				} `json:"title"`
			} `json:"header"`
		} `json:"card"`
	}
	if err := json.Unmarshal(body, &p); err != nil {
		t.Fatalf("decode payload: %v", err)
	}
	if p.MsgType != "interactive" || p.Card.Header.Template != "green" {
		t.Fatalf("unexpected payload: %s", body)
	}
	if !strings.Contains(p.Card.Header.Title.Content, "Command completed") {
		t.Fatalf("unexpected title: %q", p.Card.Header.Title.Content)
	}
}

func TestRedactedHidesSecrets(t *testing.T) {
	eps, err := ParseRobots("wecom:SECRET-KEY,feishu:SECRET-TOKEN")
	if err != nil {
		t.Fatal(err)
	}
	for _, ep := range eps {
		if strings.Contains(ep.Redacted(), "SECRET") {
			t.Fatalf("redacted form leaked the secret: %s", ep.Redacted())
		}
	}
}
