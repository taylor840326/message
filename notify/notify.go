// Package notify renders command-completion notifications and delivers them to
// group-robot webhooks: WeCom, Feishu, DingTalk, Slack and Discord.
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
	"unicode"
)

// Kind identifies a chat-robot vendor.
type Kind string

const (
	// KindWeCom is a WeCom group robot.
	KindWeCom Kind = "wecom"
	// KindFeishu is a Feishu group robot.
	KindFeishu Kind = "feishu"
	// KindDingTalk is a DingTalk group robot.
	KindDingTalk Kind = "dingtalk"
	// KindSlack is a Slack incoming webhook.
	KindSlack Kind = "slack"
	// KindDiscord is a Discord channel webhook.
	KindDiscord Kind = "discord"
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
	// Stdout and Stderr are the captured command output (ANSI escapes
	// stripped, tail-bounded). They are rendered as separate labeled code
	// blocks after the regular fields when non-empty.
	Stdout string
	Stderr string
}

// Succeeded reports whether the command exited with status 0.
func (m Message) Succeeded() bool { return m.ExitCode == 0 }

// Title is the one-line headline of the notification.
func (m Message) Title() string {
	switch {
	case m.Succeeded():
		return "✅ Command completed"
	case m.Signal != "":
		return "⚠️ Command interrupted (signal: " + m.Signal + ")"
	default:
		return fmt.Sprintf("❌ Command failed (exit code %d)", m.ExitCode)
	}
}

// Name is a human readable channel name used in logs.
func (e Endpoint) Name() string {
	return kindName(e.Kind)
}

// Endpoint is one configured robot.
type Endpoint struct {
	Kind Kind
	// Key is the robot key/token, or a full webhook URL.
	Key string
	// Mentions is the platform-specific list of people to notify. Empty means
	// no mention; "all" means everyone the platform can reach (see the docs
	// for each channel's target format).
	Mentions []string
}

// Redacted returns a log-safe representation; secrets never leak into output.
func (e Endpoint) Redacted() string {
	if e.Kind == KindDingTalk {
		if target, _ := dingTalkTarget(e.Key); strings.HasPrefix(target, "http://") || strings.HasPrefix(target, "https://") {
			return redactURL(target)
		}
		return e.Name() + ":****"
	}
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
	case KindDingTalk:
		u, _ := dingTalkTarget(e.Key)
		return u
	case KindSlack, KindDiscord:
		return e.Key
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
	case KindDingTalk:
		return e.sendDingTalk(ctx, m)
	case KindSlack:
		return e.sendSlack(ctx, m)
	case KindDiscord:
		return e.sendDiscord(ctx, m)
	}
	return fmt.Errorf("unknown robot kind %q", e.Kind)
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
		{"Command", codeSafe(m.Command)},
		{"Started", formatTime(m.Start)},
		{"Finished", formatTime(m.End)},
		{"Duration", formatDuration(m.Duration)},
		{"Exit code", fmt.Sprintf("%d", m.ExitCode)},
	}
	if m.Host != "" {
		fs = append(fs, field{"Host", limit(m.Host, 200)})
	}
	return fs
}

// noteValue returns the Note value; an empty MESSAGE_BODY falls back to the
// default English wording. Long notes are bounded like other free-text fields.
func (m Message) noteValue() string {
	note := strings.TrimSpace(m.Note)
	if note == "" {
		note = DefaultNote
	}
	return limit(note, 2000)
}

// noteLine returns the footer line shown at the very bottom of a message.
func (m Message) noteLine() string {
	return "Note: " + m.noteValue()
}

// Markdown renders the message as WeCom markdown, which understands bold,
// inline code, the "> " quote prefix and muted gray <font color="comment">.
// The Note footer is rendered last, kept within MaxMessageBytes UTF-8 bytes.
func (m Message) Markdown() string {
	return m.render(styleMarkdown, "", "", MaxMessageBytes)
}

// DingTalkMarkdown renders the message for DingTalk markdown; its Note footer
// uses a quote because DingTalk markdown has no font-size/color control.
func (m Message) DingTalkMarkdown() string {
	return m.render(styleDingTalk, "", "", MaxMessageBytes)
}

// CardBody is the Feishu card body: lark_md with bold labels, no inline code.
// The whole rendering is kept within MaxMessageBytes UTF-8 bytes.
func (m Message) CardBody() string {
	return m.render(styleCard, "", "", MaxMessageBytes)
}

// Text is the plain-text rendering used by Feishu's text fallback and by
// -dry-run output. The whole rendering is kept within MaxMessageBytes UTF-8
// bytes.
func (m Message) Text() string {
	return m.render(styleText, "", "", MaxMessageBytes)
}

// ParseRobots turns the MESSAGE_ROBOT environment value into endpoints.
//
// Accepted shapes:
//
//	wecom:<key>,feishu:<token>,dingtalk:<token>[:<secret>]
//	slack:<webhook-url>,discord:<webhook-url>
//	wecom=<key>;feishu=<token>
//	{"wecom":"<key>","feishu":"<token>"}
//	https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=<key>
//
// A channel prefix may carry a reminder list: <channel>@<target>[+<target>] .
// For example wecom@alice+bob:<key>, feishu@ou_xxx:<token>,
// dingtalk@13800138000:<token>:<secret>, slack@U012AB3CD:<url> and
// discord@123456789012345678:<url>. The same extended prefix works as a JSON
// key, e.g. {"wecom@alice":"<key>"}.
//
// A bare token without a channel prefix is rejected on purpose: guessing the
// vendor would silently deliver to the wrong robot.
func ParseRobots(raw string) ([]Endpoint, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}

	var out []Endpoint
	add := func(kind Kind, value string, mentions []string) error {
		value = strings.TrimSpace(value)
		if value == "" {
			return fmt.Errorf("empty key/token for %s", kindName(kind))
		}
		if (kind == KindSlack || kind == KindDiscord) && !strings.HasPrefix(value, "http://") && !strings.HasPrefix(value, "https://") {
			return fmt.Errorf("%s requires a full webhook URL", kindName(kind))
		}
		for i := range out {
			if out[i].Kind == kind && strings.EqualFold(out[i].Key, value) {
				for _, mention := range mentions {
					if !containsString(out[i].Mentions, mention) {
						out[i].Mentions = append(out[i].Mentions, mention)
					}
				}
				return nil
			}
		}
		out = append(out, Endpoint{Kind: kind, Key: value, Mentions: append([]string(nil), mentions...)})
		return nil
	}

	if strings.HasPrefix(raw, "{") {
		var m map[string]string
		if err := json.Unmarshal([]byte(raw), &m); err != nil {
			return nil, fmt.Errorf("MESSAGE_ROBOT is not valid JSON: %w", err)
		}
		keys := make([]string, 0, len(m))
		for k := range m {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			kind, mentions, err := parseChannelPrefix(k)
			if err != nil {
				return nil, err
			}
			if err := add(kind, m[k], mentions); err != nil {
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
		sep := strings.IndexFunc(part, func(r rune) bool { return r == ':' || r == '=' })
		if sep > 0 {
			prefix := part[:sep]
			base := prefix
			if i := strings.IndexByte(prefix, '@'); i >= 0 {
				base = prefix[:i]
			}
			if _, ok := normalizeKind(base); ok {
				kind, mentions, err := parseChannelPrefix(prefix)
				if err != nil {
					return nil, err
				}
				if err := add(kind, part[sep+1:], mentions); err != nil {
					return nil, err
				}
				continue
			}
		}
		if strings.Contains(part, "://") {
			kind, ok := kindFromURL(part)
			if !ok {
				return nil, fmt.Errorf("cannot tell the robot kind from URL: %s", redactURL(part))
			}
			if err := add(kind, part, nil); err != nil {
				return nil, err
			}
			continue
		}
		if sep <= 0 || sep == len(part)-1 {
			return nil, fmt.Errorf("unrecognised config fragment %q; use <channel>[:@<targets>]:<key> (wecom / feishu / dingtalk / slack / discord)", part)
		}
		return nil, fmt.Errorf("unknown channel %q in MESSAGE_ROBOT (supported: wecom / feishu / dingtalk / slack / discord)", part[:sep])
	}
	return out, nil
}

// parseChannelPrefix parses "wecom" or "wecom@alice+bob" into the channel kind
// and its validated mention targets.
func parseChannelPrefix(prefix string) (Kind, []string, error) {
	name, rawMentions, hasMentions := strings.Cut(prefix, "@")
	kind, ok := normalizeKind(name)
	if !ok {
		return "", nil, fmt.Errorf("unknown channel %q in MESSAGE_ROBOT (supported: wecom / feishu / dingtalk / slack / discord)", name)
	}
	if !hasMentions {
		return kind, nil, nil
	}
	if rawMentions == "" {
		return "", nil, fmt.Errorf("empty mention list for %s", kindName(kind))
	}
	var mentions []string
	for _, raw := range strings.Split(rawMentions, "+") {
		target := strings.TrimSpace(raw)
		if target == "" {
			return "", nil, fmt.Errorf("empty mention target for %s", kindName(kind))
		}
		normalized, err := normalizeMentionTarget(kind, target)
		if err != nil {
			return "", nil, err
		}
		if !containsString(mentions, normalized) {
			mentions = append(mentions, normalized)
		}
	}
	return kind, mentions, nil
}

func normalizeMentionTarget(kind Kind, target string) (string, error) {
	for _, r := range target {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return "", fmt.Errorf("invalid %s mention target %q: whitespace and control characters are not allowed", kindName(kind), target)
		}
	}
	switch kind {
	case KindWeCom, KindDingTalk:
		if strings.EqualFold(target, "all") {
			return "all", nil
		}
		return target, nil
	case KindFeishu:
		if strings.EqualFold(target, "all") {
			return "all", nil
		}
		if !isSimpleToken(target) {
			return "", fmt.Errorf("invalid Feishu mention target %q: use an open_id/user_id containing letters, digits, '_' or '-' (or all)", target)
		}
		return target, nil
	case KindSlack:
		lower := strings.ToLower(target)
		switch lower {
		case "all", "here", "channel", "everyone":
			return lower, nil
		}
		if !isSlackID(target) {
			return "", fmt.Errorf("invalid Slack mention target %q: use a user ID like U012AB3CD, or here / channel / everyone / all", target)
		}
		return target, nil
	case KindDiscord:
		lower := strings.ToLower(target)
		switch lower {
		case "all", "here", "everyone":
			return lower, nil
		}
		if strings.HasPrefix(target, "&") {
			if !isDigits(target[1:]) {
				return "", fmt.Errorf("invalid Discord mention target %q: role IDs look like &123456789012345678", target)
			}
			return target, nil
		}
		if !isDigits(target) {
			return "", fmt.Errorf("invalid Discord mention target %q: use a numeric user ID, &roleID, or here / everyone / all", target)
		}
		return target, nil
	}
	return target, nil
}

func containsString(values []string, want string) bool {
	for _, v := range values {
		if v == want {
			return true
		}
	}
	return false
}

func isSimpleToken(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if !(r >= 'a' && r <= 'z') && !(r >= 'A' && r <= 'Z') && !(r >= '0' && r <= '9') && r != '_' && r != '-' {
			return false
		}
	}
	return true
}

func isSlackID(s string) bool {
	if s == "" || !(s[0] >= 'A' && s[0] <= 'Z') {
		return false
	}
	for _, r := range s {
		if !(r >= 'A' && r <= 'Z') && !(r >= '0' && r <= '9') {
			return false
		}
	}
	return true
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func isChineseMobile(s string) bool {
	return len(s) == 11 && s[0] == '1' && s[1] >= '3' && s[1] <= '9' && isDigits(s)
}

func splitParts(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool {
		return r == ',' || r == ';' || r == '\n' || r == '\r' || r == '\t' || r == ' '
	})
}

// normalizeKind maps a channel name to a Kind. The Chinese aliases are kept on
// purpose: older MESSAGE_ROBOT values used them and dropping them would break
// existing deployments.
func normalizeKind(s string) (Kind, bool) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "wecom", "wx", "wxwork", "qywx", "weixin", "企业微信", "work", "workwechat":
		return KindWeCom, true
	case "feishu", "lark", "飞书", "fs":
		return KindFeishu, true
	case "dingtalk", "ding", "钉钉":
		return KindDingTalk, true
	case "slack":
		return KindSlack, true
	case "discord":
		return KindDiscord, true
	}
	return "", false
}

func kindName(k Kind) string {
	switch k {
	case KindWeCom:
		return "WeCom"
	case KindFeishu:
		return "Feishu"
	case KindDingTalk:
		return "DingTalk"
	case KindSlack:
		return "Slack"
	case KindDiscord:
		return "Discord"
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
	case strings.Contains(host, "dingtalk.com"):
		return KindDingTalk, true
	case strings.HasSuffix(host, "slack.com"):
		return KindSlack, true
	case host == "discord.com", strings.HasSuffix(host, ".discord.com"), host == "discordapp.com", strings.HasSuffix(host, ".discordapp.com"):
		return KindDiscord, true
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
	for _, name := range []string{"key", "access_token", "sign", "secret", "token"} {
		if q.Has(name) {
			q.Set(name, "****")
		}
	}
	u.RawQuery = q.Encode()
	if i := strings.Index(u.Path, "/hook/"); i >= 0 {
		u.Path = u.Path[:i+len("/hook/")] + "****"
	}
	if i := strings.Index(u.Path, "/services/"); i >= 0 {
		u.Path = u.Path[:i+len("/services/")] + "****"
	}
	if i := strings.Index(u.Path, "/webhooks/"); i >= 0 {
		u.Path = u.Path[:i+len("/webhooks/")] + "****"
	}
	return u.String()
}

var httpClient = &http.Client{Timeout: 20 * time.Second}

func postJSON(ctx context.Context, rawURL string, payload []byte) (int, []byte, error) {
	return doPost(ctx, rawURL, "application/json; charset=utf-8", payload)
}

func doPost(ctx context.Context, rawURL, contentType string, payload []byte) (int, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, rawURL, bytes.NewReader(payload))
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Content-Type", contentType)

	resp, err := httpClient.Do(req)
	if err != nil {
		// *url.Error embeds the full webhook URL (and therefore the token).
		return 0, nil, fmt.Errorf("request to %s failed: %w", redactURL(rawURL), unwrapURLError(err))
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return resp.StatusCode, nil, fmt.Errorf("reading the response from %s failed: %w", redactURL(rawURL), err)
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
