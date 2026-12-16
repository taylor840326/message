package notify

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestParseRobotsMentions(t *testing.T) {
	raw := "wecom@alice+13800138000:abc,feishu@ou_1:tok,dingtalk@13800138000+u2:dt:secret,slack@U012AB3CD:https://hooks.slack.com/services/T/B/S,discord@123456789012345678:https://discord.com/api/webhooks/1/T"
	eps, err := ParseRobots(raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(eps) != 5 {
		t.Fatalf("got %d endpoints, want 5: %+v", len(eps), eps)
	}
	want := map[Kind][]string{
		KindWeCom:    {"alice", "13800138000"},
		KindFeishu:   {"ou_1"},
		KindDingTalk: {"13800138000", "u2"},
		KindSlack:    {"U012AB3CD"},
		KindDiscord:  {"123456789012345678"},
	}
	for _, ep := range eps {
		got := strings.Join(ep.Mentions, "+")
		if got != strings.Join(want[ep.Kind], "+") {
			t.Errorf("%s mentions = %v, want %v", ep.Kind, ep.Mentions, want[ep.Kind])
		}
	}
}

func TestParseRobotsMentionsAll(t *testing.T) {
	for _, raw := range []string{
		"wecom@all:abc",
		"feishu@all:tok",
		"dingtalk@all:tok",
		"slack@all:https://hooks.slack.com/services/T/B/S",
		"slack@channel:https://hooks.slack.com/services/T/B/S",
		"discord@here:https://discord.com/api/webhooks/1/T",
		"discord@&123456789012345678:https://discord.com/api/webhooks/1/T",
	} {
		if _, err := ParseRobots(raw); err != nil {
			t.Errorf("ParseRobots(%q): %v", raw, err)
		}
	}
}

func TestParseRobotsMentionsJSON(t *testing.T) {
	eps, err := ParseRobots(`{"wecom@alice+all":"abc","slack@U012AB3CD":"https://hooks.slack.com/services/T/B/S"}`)
	if err != nil {
		t.Fatal(err)
	}
	if len(eps) != 2 {
		t.Fatalf("got %d endpoints: %+v", len(eps), eps)
	}
	for _, ep := range eps {
		if len(ep.Mentions) == 0 {
			t.Errorf("%s lost its mentions", ep.Kind)
		}
	}
}

func TestParseRobotsMentionsMergeDedupe(t *testing.T) {
	eps, err := ParseRobots("wecom@alice:abc,wecom@bob+alice:abc")
	if err != nil {
		t.Fatal(err)
	}
	if len(eps) != 1 {
		t.Fatalf("got %d endpoints, want 1: %+v", len(eps), eps)
	}
	if got := strings.Join(eps[0].Mentions, "+"); got != "alice+bob" {
		t.Fatalf("mentions = %q, want alice+bob", got)
	}
}

func TestParseRobotsMentionsRejected(t *testing.T) {
	for _, raw := range []string{
		"wecom@:abc",
		"wecom@alice+:abc",
		"feishu@bad!id:tok",
		"slack@alice:https://hooks.slack.com/services/T/B/S",
		"discord@notanid:https://discord.com/api/webhooks/1/T",
		"discord@&role:https://discord.com/api/webhooks/1/T",
	} {
		if _, err := ParseRobots(raw); err == nil {
			t.Errorf("ParseRobots(%q) accepted an invalid mention target", raw)
		}
	}
}

func TestSendWeComMentions(t *testing.T) {
	var bodies [][]byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		bodies = append(bodies, b)
		_, _ = io.WriteString(w, `{"errcode":0,"errmsg":"ok"}`)
	}))
	defer srv.Close()

	ep := Endpoint{Kind: KindWeCom, Key: srv.URL, Mentions: []string{"alice", "13800138000", "all"}}
	if err := ep.Send(context.Background(), sampleMessage()); err != nil {
		t.Fatalf("send: %v", err)
	}
	if len(bodies) != 2 {
		t.Fatalf("got %d requests, want markdown + mention text", len(bodies))
	}
	if !strings.Contains(string(bodies[0]), `"msgtype":"markdown"`) {
		t.Fatalf("first request is not markdown: %s", bodies[0])
	}
	var p wecomTextPayload
	if err := json.Unmarshal(bodies[1], &p); err != nil {
		t.Fatalf("decode mention payload: %v", err)
	}
	if p.MsgType != "text" || p.Text.Content == "" {
		t.Fatalf("unexpected mention payload: %s", bodies[1])
	}
	if got := strings.Join(p.Text.MentionedList, ","); got != "alice,@all" {
		t.Fatalf("mentioned_list = %q", got)
	}
	if got := strings.Join(p.Text.MentionedMobileList, ","); got != "13800138000" {
		t.Fatalf("mentioned_mobile_list = %q", got)
	}
}

func TestSendFeishuMentions(t *testing.T) {
	var body []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ = io.ReadAll(r.Body)
		_, _ = io.WriteString(w, `{"code":0,"msg":"ok"}`)
	}))
	defer srv.Close()

	ep := Endpoint{Kind: KindFeishu, Key: srv.URL, Mentions: []string{"ou_xxx", "all"}}
	if err := ep.Send(context.Background(), sampleMessage()); err != nil {
		t.Fatalf("send: %v", err)
	}
	var card struct {
		Card struct {
			Elements []struct {
				Text struct {
					Content string `json:"content"`
				} `json:"text"`
			} `json:"elements"`
		} `json:"card"`
	}
	if err := json.Unmarshal(body, &card); err != nil {
		t.Fatalf("decode card: %v", err)
	}
	if len(card.Card.Elements) == 0 {
		t.Fatalf("card has no elements: %s", body)
	}
	content := card.Card.Elements[0].Text.Content
	if !strings.Contains(content, "<at id=ou_xxx></at>") || !strings.Contains(content, "<at id=all></at>") {
		t.Fatalf("card is missing Feishu mentions: %s", content)
	}
	if got := feishuTextMentions([]string{"ou_xxx", "all"}); !strings.Contains(got, `<at user_id="ou_xxx">ou_xxx</at>`) || !strings.Contains(got, `<at user_id="all">All</at>`) {
		t.Fatalf("unexpected fallback text mentions: %s", got)
	}
}

func TestSendDingTalkMentions(t *testing.T) {
	var body []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ = io.ReadAll(r.Body)
		_, _ = io.WriteString(w, `{"errcode":0,"errmsg":"ok"}`)
	}))
	defer srv.Close()

	ep := Endpoint{Kind: KindDingTalk, Key: srv.URL + "?access_token=tok", Mentions: []string{"13800138000", "u2", "all"}}
	if err := ep.Send(context.Background(), sampleMessage()); err != nil {
		t.Fatalf("send: %v", err)
	}
	var p dingTalkPayload
	if err := json.Unmarshal(body, &p); err != nil {
		t.Fatalf("decode payload: %v", err)
	}
	if p.At == nil || !p.At.IsAtAll {
		t.Fatalf("at.isAtAll not set: %s", body)
	}
	if strings.Join(p.At.AtMobiles, ",") != "13800138000" || strings.Join(p.At.AtUserIds, ",") != "u2" {
		t.Fatalf("unexpected at payload: %+v", p.At)
	}
	if !strings.Contains(p.Markdown.Text, "@13800138000") || !strings.Contains(p.Markdown.Text, "@all") {
		t.Fatalf("markdown text is missing mention tokens: %s", p.Markdown.Text)
	}
}

func TestSendSlackMentions(t *testing.T) {
	var body []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ = io.ReadAll(r.Body)
		_, _ = io.WriteString(w, "ok")
	}))
	defer srv.Close()

	ep := Endpoint{Kind: KindSlack, Key: srv.URL, Mentions: []string{"U012AB3CD", "here", "channel"}}
	if err := ep.Send(context.Background(), sampleMessage()); err != nil {
		t.Fatalf("send: %v", err)
	}
	var p struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal(body, &p); err != nil {
		t.Fatalf("decode payload: %v", err)
	}
	for _, want := range []string{"<@U012AB3CD>", "<!here>", "<!channel>", "Command completed"} {
		if !strings.Contains(p.Text, want) {
			t.Errorf("Slack text is missing %q:\n%s", want, p.Text)
		}
	}
}

func TestSendDiscordMentions(t *testing.T) {
	var body []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ = io.ReadAll(r.Body)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	ep := Endpoint{Kind: KindDiscord, Key: srv.URL, Mentions: []string{"123456789012345678", "&999", "here", "everyone"}}
	if err := ep.Send(context.Background(), sampleMessage()); err != nil {
		t.Fatalf("send: %v", err)
	}
	var p struct {
		Content         string                  `json:"content"`
		AllowedMentions *discordAllowedMentions `json:"allowed_mentions"`
		Embeds          []json.RawMessage       `json:"embeds"`
	}
	if err := json.Unmarshal(body, &p); err != nil {
		t.Fatalf("decode payload: %v", err)
	}
	for _, want := range []string{"<@123456789012345678>", "<@&999>", "@here", "@everyone"} {
		if !strings.Contains(p.Content, want) {
			t.Errorf("Discord content is missing %q: %s", want, p.Content)
		}
	}
	if len(p.Embeds) == 0 {
		t.Fatal("embeds were dropped")
	}
	if p.AllowedMentions == nil || strings.Join(p.AllowedMentions.Users, ",") != "123456789012345678" ||
		strings.Join(p.AllowedMentions.Roles, ",") != "999" ||
		strings.Join(p.AllowedMentions.Parse, ",") != "everyone" {
		t.Fatalf("unexpected allowed_mentions: %+v", p.AllowedMentions)
	}
}
