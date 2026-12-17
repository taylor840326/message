package notify

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"unicode/utf8"
)

func outputMessage() Message {
	m := sampleMessage()
	m.Stdout = "hello\n  indented\n"
	m.Stderr = "warn\n"
	return m
}

func longOutputMessage() Message {
	m := sampleMessage()
	m.Stdout = "HEAD-STDOUT\n" + strings.Repeat("a", 8000) + "\nTAIL-STDOUT"
	m.Stderr = "HEAD-STDERR\n" + strings.Repeat("b", 8000) + "\nTAIL-STDERR"
	return m
}

func TestRenderIncludesSeparateOutputSections(t *testing.T) {
	m := outputMessage()
	wantStdout := "stdout:\n```\nhello\n  indented\n```"
	wantStderr := "stderr:\n```\nwarn\n```"
	for name, text := range map[string]string{
		"markdown": m.Markdown(),
		"card":     m.CardBody(),
		"text":     m.Text(),
		"slack":    m.SlackMarkdown(),
	} {
		if !strings.Contains(text, wantStdout) {
			t.Errorf("%s is missing stdout section:\n%s", name, text)
		}
		if !strings.Contains(text, wantStderr) {
			t.Errorf("%s is missing stderr section:\n%s", name, text)
		}
		if strings.Index(text, "stdout:") > strings.Index(text, "stderr:") {
			t.Errorf("%s should render stdout before stderr:\n%s", name, text)
		}
	}
}

func TestRenderOmitsMissingOutputSections(t *testing.T) {
	m := sampleMessage()
	if strings.Contains(m.Markdown(), "stdout:") || strings.Contains(m.Markdown(), "stderr:") {
		t.Fatalf("empty output should not produce sections:\n%s", m.Markdown())
	}
	m.Stdout = "only stdout\n"
	text := m.Markdown()
	if !strings.Contains(text, "stdout:\n```\nonly stdout\n```") {
		t.Fatalf("missing stdout section:\n%s", text)
	}
	if strings.Contains(text, "stderr:") {
		t.Fatalf("unexpected stderr section:\n%s", text)
	}
}

func TestRenderLongOutputKeepsTailWithinLimit(t *testing.T) {
	m := longOutputMessage()
	m.Command = strings.Repeat("c", 3000)
	m.Note = strings.Repeat("note ", 1000)

	for name, text := range map[string]string{
		"markdown": m.Markdown(),
		"card":     m.CardBody(),
		"text":     m.Text(),
		"slack":    m.SlackMarkdown(),
	} {
		if len(text) > MaxMessageBytes {
			t.Errorf("%s length = %d bytes, want <= %d", name, len(text), MaxMessageBytes)
		}
		if !utf8.ValidString(text) {
			t.Errorf("%s is not valid UTF-8", name)
		}
		if !strings.Contains(text, outputTruncatedMarker) {
			t.Errorf("%s is missing the truncation marker", name)
		}
		for _, want := range []string{"stdout:", "stderr:", "TAIL-STDOUT", "TAIL-STDERR"} {
			if !strings.Contains(text, want) {
				t.Errorf("%s is missing %q", name, want)
			}
		}
		if strings.Contains(text, "HEAD-STDOUT") || strings.Contains(text, "HEAD-STDERR") {
			t.Errorf("%s should keep the tail, not the head, of the output", name)
		}
	}
}

func TestRenderTruncatesUTF8Safely(t *testing.T) {
	m := sampleMessage()
	m.Stdout = strings.Repeat("中", 3000) + "尾标"
	text := m.Text()
	if len(text) > MaxMessageBytes {
		t.Fatalf("length = %d bytes, want <= %d", len(text), MaxMessageBytes)
	}
	if !utf8.ValidString(text) {
		t.Fatal("rendered text is not valid UTF-8")
	}
	if !strings.Contains(text, "尾标") {
		t.Fatalf("tail lost:\n%s", text)
	}
}

func TestRenderUsesLongerFenceForBackticks(t *testing.T) {
	m := sampleMessage()
	m.Stdout = "a ``` b"
	text := m.Text()
	want := "stdout:\n````\na ``` b\n````"
	if !strings.Contains(text, want) {
		t.Fatalf("missing fence-protected block %q in:\n%s", want, text)
	}
}

func TestRenderGuardTruncatesHugePrefix(t *testing.T) {
	m := sampleMessage()
	text := m.render(styleText, strings.Repeat("p", MaxMessageBytes+100), "", MaxMessageBytes)
	if len(text) > MaxMessageBytes {
		t.Fatalf("length = %d bytes, want <= %d", len(text), MaxMessageBytes)
	}
	if !utf8.ValidString(text) {
		t.Fatal("rendered text is not valid UTF-8")
	}
}

func TestSendWeComOutputWithinLimit(t *testing.T) {
	var body []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ = io.ReadAll(r.Body)
		_, _ = io.WriteString(w, `{"errcode":0,"errmsg":"ok"}`)
	}))
	defer srv.Close()

	ep := Endpoint{Kind: KindWeCom, Key: srv.URL}
	if err := ep.Send(context.Background(), longOutputMessage()); err != nil {
		t.Fatal(err)
	}
	var p wecomPayload
	if err := json.Unmarshal(body, &p); err != nil {
		t.Fatal(err)
	}
	if len(p.Markdown.Content) > MaxMessageBytes {
		t.Fatalf("WeCom markdown = %d bytes, want <= %d", len(p.Markdown.Content), MaxMessageBytes)
	}
	if !strings.Contains(p.Markdown.Content, "TAIL-STDOUT") || !strings.Contains(p.Markdown.Content, outputTruncatedMarker) {
		t.Fatalf("WeCom content lost tail/truncation marker:\n%s", p.Markdown.Content)
	}
}

func TestSendSlackOutputWithinLimitWithMention(t *testing.T) {
	var body []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ = io.ReadAll(r.Body)
		_, _ = io.WriteString(w, "ok")
	}))
	defer srv.Close()

	ep := Endpoint{Kind: KindSlack, Key: srv.URL, Mentions: []string{"U012AB3CD"}}
	if err := ep.Send(context.Background(), longOutputMessage()); err != nil {
		t.Fatal(err)
	}
	var p struct {
		Text   string `json:"text"`
		Blocks []any  `json:"blocks"`
	}
	if err := json.Unmarshal(body, &p); err != nil {
		t.Fatal(err)
	}
	if len(p.Text) > MaxMessageBytes {
		t.Fatalf("Slack text = %d bytes, want <= %d", len(p.Text), MaxMessageBytes)
	}
	for _, want := range []string{"<@U012AB3CD>", "TAIL-STDOUT", outputTruncatedMarker} {
		if !strings.Contains(p.Text, want) {
			t.Fatalf("Slack text is missing %q:\n%s", want, p.Text)
		}
	}
	if len(p.Blocks) == 0 {
		t.Fatal("Slack payload should include blocks")
	}
	last := p.Blocks[len(p.Blocks)-1].(map[string]any)
	if last["type"] != "context" {
		t.Fatalf("Slack payload should end with a context Note block, got %+v", last)
	}
}

func TestFeishuCardOutputWithinLimitWithMention(t *testing.T) {
	m := longOutputMessage()
	card := m.feishuCardFor([]string{"ou_123"})
	elements := card["elements"].([]any)
	content := elements[0].(map[string]any)["text"].(map[string]any)["content"].(string)
	if len(content) > MaxMessageBytes {
		t.Fatalf("Feishu card content = %d bytes, want <= %d", len(content), MaxMessageBytes)
	}
	for _, want := range []string{"<at id=ou_123></at>", "TAIL-STDOUT", outputTruncatedMarker} {
		if !strings.Contains(content, want) {
			t.Fatalf("Feishu card content is missing %q:\n%s", want, content)
		}
	}

	text := m.render(styleText, feishuTextMentions([]string{"ou_123"})+"\n", "", MaxMessageBytes)
	if len(text) > MaxMessageBytes || !utf8.ValidString(text) {
		t.Fatalf("Feishu fallback text invalid: %d bytes", len(text))
	}
}

func TestSendDingTalkOutputWithinLimitWithMention(t *testing.T) {
	var body []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ = io.ReadAll(r.Body)
		_, _ = io.WriteString(w, `{"errcode":0,"errmsg":"ok"}`)
	}))
	defer srv.Close()

	ep := Endpoint{Kind: KindDingTalk, Key: srv.URL, Mentions: []string{"13800138000"}}
	if err := ep.Send(context.Background(), longOutputMessage()); err != nil {
		t.Fatal(err)
	}
	var p dingTalkPayload
	if err := json.Unmarshal(body, &p); err != nil {
		t.Fatal(err)
	}
	if len(p.Markdown.Text) > MaxMessageBytes {
		t.Fatalf("DingTalk markdown text = %d bytes, want <= %d", len(p.Markdown.Text), MaxMessageBytes)
	}
	for _, want := range []string{"@13800138000", "TAIL-STDOUT", outputTruncatedMarker} {
		if !strings.Contains(p.Markdown.Text, want) {
			t.Fatalf("DingTalk text is missing %q:\n%s", want, p.Markdown.Text)
		}
	}
	if p.At == nil || len(p.At.AtMobiles) != 1 || p.At.AtMobiles[0] != "13800138000" {
		t.Fatalf("unexpected DingTalk at field: %+v", p.At)
	}
}

func TestDiscordEmbedOutputWithinLimitWithMention(t *testing.T) {
	m := longOutputMessage()
	content, _ := discordMentionContent([]string{"123456789012345678"})
	embed := m.discordEmbedFor(content)
	if budget := MaxMessageBytes - len(content) - 1; embedTextLen(embed) > budget {
		t.Fatalf("Discord embed text = %d, want <= %d (content %d)", embedTextLen(embed), budget, len(content))
	}
	if len(embed.Description) > 4096 {
		t.Fatalf("Discord description = %d, want <= 4096", len(embed.Description))
	}
	for _, want := range []string{"TAIL-STDOUT", outputTruncatedMarker} {
		if !strings.Contains(embed.Description, want) {
			t.Fatalf("Discord description is missing %q:\n%s", want, embed.Description)
		}
	}
	if !strings.Contains(content, "<@123456789012345678>") {
		t.Fatalf("unexpected mention content: %q", content)
	}
}
