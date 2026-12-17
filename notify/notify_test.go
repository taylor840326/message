package notify

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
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
	if !strings.HasSuffix(m.Text(), "Note: "+DefaultNote) {
		t.Fatalf("empty note should fall back to the default Note footer:\n%s", m.Text())
	}
	m.Note = "   "
	if !strings.HasSuffix(m.Text(), "Note: "+DefaultNote) {
		t.Fatalf("blank note should fall back to the default Note footer:\n%s", m.Text())
	}
}

func TestRenderNoteFooterPositionAndStyle(t *testing.T) {
	m := sampleMessage()
	m.Stdout = "stdout-body"
	m.Note = "custom note"
	text := m.Text()
	if !strings.HasSuffix(text, "\n\nNote: custom note") {
		t.Fatalf("Text footer should be the last block:\n%s", text)
	}
	if strings.Index(text, "stdout-body") > strings.LastIndex(text, "Note: custom note") {
		t.Fatalf("Note footer must follow stdout:\n%s", text)
	}
	md := m.Markdown()
	if !strings.HasSuffix(md, `<font color="comment">Note: custom note</font>`) {
		t.Fatalf("WeCom markdown footer should be gray comment text:\n%s", md)
	}
	if !strings.HasSuffix(m.DingTalkMarkdown(), "> Note: custom note") {
		t.Fatalf("DingTalk markdown footer should be a quote:\n%s", m.DingTalkMarkdown())
	}
	if n := strings.Count(text, "Note: "); n != 1 {
		t.Fatalf("expected exactly one Note footer, got %d:\n%s", n, text)
	}
}

func TestChannelNoteFooters(t *testing.T) {
	m := sampleMessage()
	m.Note = "custom note"

	card := m.feishuCardFor(nil)
	elements := card["elements"].([]any)
	last := elements[len(elements)-1].(map[string]any)
	if last["tag"] != "note" {
		t.Fatalf("Feishu card should end with a note element, got %+v", last)
	}
	noteEl := last["elements"].([]any)[0].(map[string]any)
	if noteEl["tag"] != "plain_text" || noteEl["content"] != "Note: custom note" {
		t.Fatalf("unexpected Feishu note element: %+v", noteEl)
	}

	blocks := slackBlocks("body", "Note: custom note")
	lastBlock := blocks[len(blocks)-1].(map[string]any)
	if lastBlock["type"] != "context" {
		t.Fatalf("Slack should end with a context block, got %+v", lastBlock)
	}
	ctxText := lastBlock["elements"].([]any)[0].(map[string]any)["text"]
	if ctxText != "Note: custom note" {
		t.Fatalf("unexpected Slack context text: %v", ctxText)
	}

	embed := m.discordEmbedFor("")
	if embed.Footer == nil || embed.Footer.Text != "Note: custom note" {
		t.Fatalf("Discord should have a footer with the Note line, got %+v", embed.Footer)
	}
	m.Note = ""
	embed = m.discordEmbedFor("")
	if embed.Footer == nil || embed.Footer.Text != "Note: "+DefaultNote {
		t.Fatalf("Discord footer should use the default Note, got %+v", embed.Footer)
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

func TestParseRobotsNewChannels(t *testing.T) {
	t.Run("channel prefixes", func(t *testing.T) {
		eps, err := ParseRobots("dingtalk:tok:signsecret,slack:https://hooks.slack.com/services/T/B/SECRET,discord:https://discord.com/api/webhooks/1/TOKEN")
		if err != nil {
			t.Fatal(err)
		}
		if len(eps) != 3 {
			t.Fatalf("expected 3 endpoints, got %d: %+v", len(eps), eps)
		}
		if eps[0].Kind != KindDingTalk || eps[0].Key != "tok:signsecret" {
			t.Fatalf("unexpected DingTalk endpoint: %+v", eps[0])
		}
		if eps[1].Kind != KindSlack || !strings.HasPrefix(eps[1].Key, "https://hooks.slack.com/") {
			t.Fatalf("unexpected Slack endpoint: %+v", eps[1])
		}
		if eps[2].Kind != KindDiscord || !strings.HasPrefix(eps[2].Key, "https://discord.com/") {
			t.Fatalf("unexpected Discord endpoint: %+v", eps[2])
		}
	})

	t.Run("full urls are auto-detected", func(t *testing.T) {
		raw := strings.Join([]string{
			"https://oapi.dingtalk.com/robot/send?access_token=dt",
			"https://hooks.slack.com/services/T/B/sl",
			"https://discord.com/api/webhooks/1/dc",
		}, ",")
		eps, err := ParseRobots(raw)
		if err != nil {
			t.Fatal(err)
		}
		assertEndpoints(t, eps, map[Kind]string{
			KindDingTalk: "https://oapi.dingtalk.com/robot/send?access_token=dt",
			KindSlack:    "https://hooks.slack.com/services/T/B/sl",
			KindDiscord:  "https://discord.com/api/webhooks/1/dc",
		})
	})

	t.Run("aliases", func(t *testing.T) {
		eps, err := ParseRobots("钉钉:tok,slack:https://hooks.slack.com/services/T/B/x,discord:https://discordapp.com/api/webhooks/1/x")
		if err != nil {
			t.Fatal(err)
		}
		if len(eps) != 3 || eps[0].Kind != KindDingTalk || eps[0].Key != "tok" {
			t.Fatalf("unexpected endpoints: %+v", eps)
		}
	})

	t.Run("slack and discord require a full URL", func(t *testing.T) {
		for _, raw := range []string{"slack:abc", "discord:abc"} {
			if _, err := ParseRobots(raw); err == nil {
				t.Fatalf("expected an error for %q", raw)
			}
		}
	})
}

func TestRedactedHidesNewChannelSecrets(t *testing.T) {
	eps, err := ParseRobots("dingtalk:SECRET-TOKEN:SECRET-SIGN,slack:https://hooks.slack.com/services/T1/B2/SECRET-SLACK,discord:https://discord.com/api/webhooks/123/SECRET-DISCORD,https://oapi.dingtalk.com/robot/send?access_token=SECRET-DT")
	if err != nil {
		t.Fatal(err)
	}
	for _, ep := range eps {
		red := ep.Redacted()
		if strings.Contains(red, "SECRET") {
			t.Fatalf("redacted form leaked the secret: %s", red)
		}
	}
}

func TestSendDingTalk(t *testing.T) {
	var body []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.URL.Query().Get("access_token"); got != "tok" {
			t.Errorf("access_token = %q, want tok", got)
		}
		body, _ = io.ReadAll(r.Body)
		_, _ = io.WriteString(w, `{"errcode":0,"errmsg":"ok"}`)
	}))
	defer srv.Close()

	ep := Endpoint{Kind: KindDingTalk, Key: srv.URL + "?access_token=tok"}
	if err := ep.Send(context.Background(), sampleMessage()); err != nil {
		t.Fatalf("send: %v", err)
	}

	var p struct {
		MsgType  string `json:"msgtype"`
		Markdown struct {
			Title string `json:"title"`
			Text  string `json:"text"`
		} `json:"markdown"`
	}
	if err := json.Unmarshal(body, &p); err != nil {
		t.Fatalf("decode payload: %v", err)
	}
	if p.MsgType != "markdown" || !strings.Contains(p.Markdown.Title, "Command completed") {
		t.Fatalf("unexpected payload: %s", body)
	}
	if !strings.Contains(p.Markdown.Text, "make -j8") || !strings.Contains(p.Markdown.Text, "nightly build") {
		t.Fatalf("unexpected content:\n%s", p.Markdown.Text)
	}
}

func TestSendDingTalkSigned(t *testing.T) {
	secret := "SECdemo"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ts := r.URL.Query().Get("timestamp")
		sign := r.URL.Query().Get("sign")
		if ts == "" || sign == "" {
			t.Errorf("missing timestamp/sign query: %s", r.URL.RawQuery)
		}
		mac := hmac.New(sha256.New, []byte(secret))
		mac.Write([]byte(ts + "\n" + secret))
		want := base64.StdEncoding.EncodeToString(mac.Sum(nil))
		if sign != want {
			t.Errorf("sign = %q, want %q", sign, want)
		}
		_, _ = io.WriteString(w, `{"errcode":0,"errmsg":"ok"}`)
	}))
	defer srv.Close()

	ep := Endpoint{Kind: KindDingTalk, Key: srv.URL + "|" + secret}
	if err := ep.Send(context.Background(), sampleMessage()); err != nil {
		t.Fatalf("send: %v", err)
	}
}

func TestSendDingTalkError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"errcode":310000,"errmsg":"sign not match"}`)
	}))
	defer srv.Close()

	ep := Endpoint{Kind: KindDingTalk, Key: srv.URL}
	err := ep.Send(context.Background(), sampleMessage())
	if err == nil || !strings.Contains(err.Error(), "310000") {
		t.Fatalf("expected an errcode=310000 error, got %v", err)
	}
}

func TestSendSlack(t *testing.T) {
	var body []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ = io.ReadAll(r.Body)
		_, _ = io.WriteString(w, "ok")
	}))
	defer srv.Close()

	ep := Endpoint{Kind: KindSlack, Key: srv.URL}
	if err := ep.Send(context.Background(), sampleMessage()); err != nil {
		t.Fatalf("send: %v", err)
	}
	var p struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal(body, &p); err != nil {
		t.Fatalf("decode payload: %v", err)
	}
	if !strings.Contains(p.Text, "✅ Command completed") || !strings.Contains(p.Text, "`make -j8`") {
		t.Fatalf("unexpected Slack text:\n%s", p.Text)
	}
}

func TestSendSlackError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "invalid_payload", http.StatusBadRequest)
	}))
	defer srv.Close()

	ep := Endpoint{Kind: KindSlack, Key: srv.URL}
	err := ep.Send(context.Background(), sampleMessage())
	if err == nil || !strings.Contains(err.Error(), "400") {
		t.Fatalf("expected http=400 error, got %v", err)
	}
}

func TestSendDiscord(t *testing.T) {
	var body []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ = io.ReadAll(r.Body)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	ep := Endpoint{Kind: KindDiscord, Key: srv.URL}
	if err := ep.Send(context.Background(), sampleMessage()); err != nil {
		t.Fatalf("send: %v", err)
	}
	var p struct {
		Embeds []struct {
			Title  string `json:"title"`
			Color  int    `json:"color"`
			Fields []struct {
				Name  string `json:"name"`
				Value string `json:"value"`
			} `json:"fields"`
		} `json:"embeds"`
	}
	if err := json.Unmarshal(body, &p); err != nil {
		t.Fatalf("decode payload: %v", err)
	}
	if len(p.Embeds) != 1 || !strings.Contains(p.Embeds[0].Title, "Command completed") {
		t.Fatalf("unexpected embeds: %s", body)
	}
	if p.Embeds[0].Color != 0x2ECC71 {
		t.Fatalf("color = %#x, want green", p.Embeds[0].Color)
	}
	if len(p.Embeds[0].Fields) == 0 || !strings.Contains(p.Embeds[0].Fields[0].Value, "make -j8") {
		t.Fatalf("unexpected fields: %+v", p.Embeds[0].Fields)
	}
}

func TestSendDiscordError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, `{"code":50035,"message":"Invalid Form Body"}`)
	}))
	defer srv.Close()

	ep := Endpoint{Kind: KindDiscord, Key: srv.URL}
	err := ep.Send(context.Background(), sampleMessage())
	if err == nil || !strings.Contains(err.Error(), "50035") {
		t.Fatalf("expected a code=50035 error, got %v", err)
	}
}
