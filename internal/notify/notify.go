// Package notify renders command-completion notifications and delivers them to
// WeCom (企业微信) and Feishu (飞书) group robots.
package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
)

// Kind identifies a chat-robot vendor.
type Kind string

const (
	// KindWeCom is a WeCom (企业微信) group robot.
	KindWeCom Kind = "wecom"
	// KindFeishu is a Feishu (飞书) group robot.
	KindFeishu Kind = "feishu"
)

// Message describes one finished command run.
type Message struct {
	Command  string
	Host     string
	Start    time.Time
	End      time.Time
	Duration time.Duration
	ExitCode int
	Signal   string
	Note     string
}

// Succeeded reports whether the command exited with status 0.
func (m Message) Succeeded() bool { return m.ExitCode == 0 }

// Title is the one-line headline of the notification.
func (m Message) Title() string {
	switch {
	case m.Succeeded():
		return "✅ 命令执行完成"
	case m.Signal != "":
		return "⚠️ 命令被中断（" + m.Signal + "）"
	default:
		return fmt.Sprintf("❌ 命令执行失败（退出码 %d）", m.ExitCode)
	}
}

// Name is a human readable channel name used in logs.
func (e Endpoint) Name() string {
	switch e.Kind {
	case KindWeCom:
		return "企业微信"
	case KindFeishu:
		return "飞书"
	}
	return string(e.Kind)
}

func (e Endpoint) kindName() string {
	switch e.Kind {
	case KindWeCom:
		return "企业微信"
	case KindFeishu:
		return "飞书"
	}
	return string(e.Kind)
}

// Endpoint is one configured robot.
type Endpoint struct {
	Kind Kind
	// Key is the robot key/token, or a full webhook URL.
	Key string
}

// Redacted returns a log-safe representation; secrets never leak into output.
func (e Endpoint) Redacted() string {
	if strings.HasPrefix(e.Key, "http://") || strings.HasPrefix(e.Key, "https://") {
		return redactURL(e.Key)
	}
	return e.Name() + ":****"
}

func (e Endpoint) webhookURL() string {
	if strings.HasPrefix(e.Key, "http://") || strings.HasPrefix(e.Key, "https://") {
		return e.Key
	}
	switch e.Kind {
	case KindWeCom:
		return "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=" + e.Key
	case KindFeishu:
		return "https://open.feishu.cn/open-apis/bot/v2/hook/" + e.Key
	}
	return ""
}

// Send delivers the message to the robot behind the endpoint.
func (e Endpoint) Send(ctx context.Context, m Message) error {
	switch e.Kind {
	case KindWeCom:
		return e.sendWeCom(ctx, m)
	case KindFeishu:
		return e.sendFeishu(ctx, m)
	}
	return fmt.Errorf("未知的机器人类型 %q", e.Kind)
}

const timeLayout = "2006-01-02 15:04:05 -0700"

func formatTime(t time.Time) string {
	if t.IsZero() {
		return "-"
	}
	return t.Format(timeLayout)
}

func formatDuration(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	if d < time.Second {
		return fmt.Sprintf("%dms", d.Milliseconds())
	}
	return d.Round(time.Millisecond).String()
}

// limit keeps a single unbroken value from flooding the chat window.
func limit(s string, n int) string {
	s = strings.TrimSpace(s)
	if len([]rune(s)) <= n {
		return s
	}
	r := []rune(s)
	return string(r[:n]) + "…"
}

func codeSafe(s string) string {
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "`", "'")
	return limit(s, 2000)
}

type field struct {
	label string
	value string
}

func (m Message) fields() []field {
	fs := []field{
		{"命令", codeSafe(m.Command)},
		{"开始", formatTime(m.Start)},
		{"完成", formatTime(m.End)},
		{"耗时", formatDuration(m.Duration)},
		{"退出码", fmt.Sprintf("%d", m.ExitCode)},
	}
	if m.Host != "" {
		fs = append(fs, field{"主机", limit(m.Host, 200)})
	}
	fs = append(fs, field{"特殊说明", limit(m.Note, 2000)})
	return fs
}

// Markdown renders the message as WeCom markdown, which understands bold,
// inline code and the "> " quote prefix.
func (m Message) Markdown() string {
	var b strings.Builder
	b.WriteString("**" + m.Title() + "**\n")
	for _, f := range m.fields() {
		if f.label == "命令" {
			fmt.Fprintf(&b, "> %s：`%s`\n", f.label, f.value)
			continue
		}
		fmt.Fprintf(&b, "> %s：%s\n", f.label, f.value)
	}
	return strings.TrimRight(b.String(), "\n")
}

// CardBody is the Feishu card body: lark_md with bold labels, no inline code.
func (m Message) CardBody() string {
	var b strings.Builder
	for _, f := range m.fields() {
		fmt.Fprintf(&b, "**%s**：%s\n", f.label, f.value)
	}
	return strings.TrimRight(b.String(), "\n")
}

// Text is the plain-text rendering used by Feishu's text fallback and by
// -dry-run output.
func (m Message) Text() string {
	var b strings.Builder
	b.WriteString(m.Title() + "\n")
	for _, f := range m.fields() {
		fmt.Fprintf(&b, "%s：%s\n", f.label, f.value)
	}
	return strings.TrimRight(b.String(), "\n")
}

// ParseRobots turns the MESSAGE_ROBOT environment value into endpoints.
//
// Accepted shapes:
//
//	wecom:<key>,feishu:<token>
//	wecom=<key>;feishu=<token>
//	{"wecom":"<key>","feishu":"<token>"}
//	https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=<key>
//
// A bare token without a channel prefix is rejected on purpose: guessing the
// vendor would silently deliver to the wrong robot.
func ParseRobots(raw string) ([]Endpoint, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}

	var out []Endpoint
	add := func(kind Kind, value string) error {
		value = strings.TrimSpace(value)
		if value == "" {
			return fmt.Errorf("%s 的 key/token 为空", kindName(kind))
		}
		for _, e := range out {
			if e.Kind == kind && strings.EqualFold(e.Key, value) {
				return nil
			}
		}
		out = append(out, Endpoint{Kind: kind, Key: value})
		return nil
	}

	if strings.HasPrefix(raw, "{") {
		var m map[string]string
		if err := json.Unmarshal([]byte(raw), &m); err != nil {
			return nil, fmt.Errorf("MESSAGE_ROBOT 不是合法的 JSON: %w", err)
		}
		keys := make([]string, 0, len(m))
		for k := range m {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			kind, ok := normalizeKind(k)
			if !ok {
				return nil, fmt.Errorf("MESSAGE_ROBOT 中无法识别的渠道 %q（支持 wecom / feishu）", k)
			}
			if err := add(kind, m[k]); err != nil {
				return nil, err
			}
		}
		return out, nil
	}

	for _, part := range splitParts(raw) {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if strings.Contains(part, "://") {
			kind, ok := kindFromURL(part)
			if !ok {
				return nil, fmt.Errorf("无法根据 URL 判断机器人类型: %s", redactURL(part))
			}
			if err := add(kind, part); err != nil {
				return nil, err
			}
			continue
		}
		sep := strings.IndexFunc(part, func(r rune) bool { return r == ':' || r == '=' })
		if sep <= 0 || sep == len(part)-1 {
			return nil, fmt.Errorf("无法识别的配置片段 %q，请使用 wecom:<key> 或 feishu:<token> 的形式", part)
		}
		kind, ok := normalizeKind(part[:sep])
		if !ok {
			return nil, fmt.Errorf("MESSAGE_ROBOT 中无法识别的渠道 %q（支持 wecom / feishu）", part[:sep])
		}
		if err := add(kind, part[sep+1:]); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func splitParts(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool {
		return r == ',' || r == ';' || r == '\n' || r == '\r' || r == '\t' || r == ' '
	})
}

func normalizeKind(s string) (Kind, bool) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "wecom", "wx", "wxwork", "qywx", "weixin", "企业微信", "work", "workwechat":
		return KindWeCom, true
	case "feishu", "lark", "飞书", "fs":
		return KindFeishu, true
	}
	return "", false
}

func kindName(k Kind) string {
	switch k {
	case KindWeCom:
		return "企业微信"
	case KindFeishu:
		return "飞书"
	}
	return string(k)
}

func kindFromURL(raw string) (Kind, bool) {
	u, err := url.Parse(raw)
	if err != nil {
		return "", false
	}
	host := strings.ToLower(u.Host)
	switch {
	case strings.Contains(host, "weixin.qq.com"), strings.Contains(host, "qyapi.weixin"):
		return KindWeCom, true
	case strings.Contains(host, "feishu"), strings.Contains(host, "larksuite"):
		return KindFeishu, true
	}
	return "", false
}

// redactURL masks the credentials carried in a webhook URL.
func redactURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return "<invalid url>"
	}
	q := u.Query()
	if q.Has("key") {
		q.Set("key", "****")
		u.RawQuery = q.Encode()
	}
	if i := strings.Index(u.Path, "/hook/"); i >= 0 {
		u.Path = u.Path[:i+len("/hook/")] + "****"
	}
	return u.String()
}

var httpClient = &http.Client{Timeout: 20 * time.Second}

func postJSON(ctx context.Context, rawURL string, payload []byte) (int, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, rawURL, bytes.NewReader(payload))
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")

	resp, err := httpClient.Do(req)
	if err != nil {
		// *url.Error embeds the full webhook URL (and therefore the token).
		return 0, nil, fmt.Errorf("请求 %s 失败: %w", redactURL(rawURL), unwrapURLError(err))
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return resp.StatusCode, nil, fmt.Errorf("读取 %s 的响应失败: %w", redactURL(rawURL), err)
	}
	return resp.StatusCode, body, nil
}

func unwrapURLError(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) && ue.Err != nil {
		return ue.Err
	}
	return err
}
