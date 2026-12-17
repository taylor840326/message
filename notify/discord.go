package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"strings"
)

type discordEmbedField struct {
	Name   string `json:"name"`
	Value  string `json:"value"`
	Inline bool   `json:"inline"`
}

type discordEmbedFooter struct {
	Text string `json:"text"`
}

type discordEmbed struct {
	Title       string              `json:"title"`
	Description string              `json:"description,omitempty"`
	Color       int                 `json:"color"`
	Fields      []discordEmbedField `json:"fields"`
	Footer      *discordEmbedFooter `json:"footer,omitempty"`
}

type discordErrorResponse struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type discordAllowedMentions struct {
	Parse []string `json:"parse,omitempty"`
	Users []string `json:"users,omitempty"`
	Roles []string `json:"roles,omitempty"`
}

func discordMentionContent(mentions []string) (string, *discordAllowedMentions) {
	if len(mentions) == 0 {
		return "", nil
	}
	var tokens []string
	allowed := &discordAllowedMentions{}
	for _, target := range mentions {
		switch {
		case strings.EqualFold(target, "all"), strings.EqualFold(target, "everyone"):
			tokens = append(tokens, "@everyone")
			allowed.Parse = appendUnique(allowed.Parse, "everyone")
		case strings.EqualFold(target, "here"):
			tokens = append(tokens, "@here")
			allowed.Parse = appendUnique(allowed.Parse, "everyone")
		case strings.HasPrefix(target, "&"):
			id := strings.TrimPrefix(target, "&")
			tokens = append(tokens, "<@&"+id+">")
			allowed.Roles = appendUnique(allowed.Roles, id)
		default:
			tokens = append(tokens, "<@"+target+">")
			allowed.Users = appendUnique(allowed.Users, target)
		}
	}
	return strings.Join(tokens, " "), allowed
}

func appendUnique(values []string, want string) []string {
	for _, v := range values {
		if v == want {
			return values
		}
	}
	return append(values, want)
}

func (m Message) discordEmbed() discordEmbed {
	return m.discordEmbedFor("")
}

// discordEmbedFor builds the embed while reserving room for the top-level
// mention content. The total visible text (title + field names/values +
// description) stays within MaxMessageBytes bytes, which also satisfies
// Discord's 6000-character combined embed limit.
func (m Message) discordEmbedFor(mentionContent string) discordEmbed {
	color := 0x2ECC71 // green
	switch {
	case m.Signal != "" && !m.Succeeded():
		color = 0xF39C12 // orange
	case !m.Succeeded():
		color = 0xE74C3C // red
	}
	title := limit(m.Title(), 256)

	baseFields := make([]field, 0, len(m.fields()))
	for _, f := range m.fields() {
		value := f.value
		if f.label == "Command" {
			value = limit(value, 890)
		} else {
			value = limit(value, 900)
		}
		baseFields = append(baseFields, field{label: f.label, value: value})
	}

	footerText := m.noteLine()
	footerText = limit(footerText, 2048)

	build := func(fs []field, description, footer string) discordEmbed {
		embed := discordEmbed{Title: title, Description: description, Color: color}
		if footer != "" {
			embed.Footer = &discordEmbedFooter{Text: footer}
		}
		for _, f := range fs {
			value := f.value
			if value == "" {
				value = "-"
			}
			if f.label == "Command" {
				value = "`" + value + "`"
			}
			embed.Fields = append(embed.Fields, discordEmbedField{
				Name:   f.label,
				Value:  value,
				Inline: false,
			})
		}
		return embed
	}

	budget := MaxMessageBytes
	if mentionContent != "" {
		budget -= len(mentionContent) + 1
	}
	if budget < 0 {
		budget = 0
	}
	stdout := strings.ToValidUTF8(m.Stdout, "\uFFFD")
	stderr := strings.ToValidUTF8(m.Stderr, "\uFFFD")
	hasOutput := stdout != "" || stderr != ""

	fields := baseFields
	if hasOutput {
		reserve := len(renderOutputSections(stdout, stderr, budget))
		if reserve > 512 {
			reserve = 512
		}
		if reserve > 0 {
			fields = fitDiscordFields(fields, budget-reserve, func(fs []field, _ string) discordEmbed {
				return build(fs, "", footerText)
			})
		}
	}

	var description string
	if hasOutput {
		remaining := budget - embedTextLen(build(fields, "", footerText))
		if remaining > 0 {
			description = renderOutputSections(stdout, stderr, remaining)
		}
	}
	embed := build(fields, description, footerText)
	if embedTextLen(embed) > budget {
		fields = fitDiscordFields(fields, budget, func(fs []field, _ string) discordEmbed {
			return build(fs, "", footerText)
		})
		embed = build(fields, "", footerText)
		if embedTextLen(embed) > budget {
			embed = build(nil, "", footerText)
		}
		if embedTextLen(embed) > budget {
			// The footer itself is too long for the remaining budget.
			avail := budget - len(embed.Title)
			if avail < 0 {
				avail = 0
			}
			footerText = prefixWithEllipsis(footerText, avail)
			embed = build(nil, "", footerText)
		}
	}
	return embed
}

func embedTextLen(embed discordEmbed) int {
	n := len(embed.Title) + len(embed.Description)
	for _, f := range embed.Fields {
		n += len(f.Name) + len(f.Value)
	}
	if embed.Footer != nil {
		n += len(embed.Footer.Text)
	}
	return n
}

func fitDiscordFields(fs []field, target int, build func([]field, string) discordEmbed) []field {
	out := append([]field(nil), fs...)
	for {
		over := embedTextLen(build(out, "")) - target
		if over <= 0 {
			return out
		}
		idx := -1
		for i := range out {
			if !trimmableField(out[i].label) || out[i].value == "" {
				continue
			}
			if idx == -1 || len(out[i].value) > len(out[idx].value) {
				idx = i
			}
		}
		if idx == -1 {
			return out
		}
		cur := out[idx].value
		newBudget := len(cur) - over
		if newBudget < 0 {
			newBudget = 0
		}
		if newBudget >= len(cur) {
			newBudget = len(cur) - 1
		}
		next := prefixWithEllipsis(cur, newBudget)
		if next == cur {
			next = ""
		}
		out[idx].value = next
	}
}

func discordCheck(status int, respBody []byte) error {
	if status >= 200 && status < 300 {
		return nil
	}
	var r discordErrorResponse
	_ = json.Unmarshal(respBody, &r)
	detail := strings.TrimSpace(string(respBody))
	if r.Message != "" {
		detail = fmt.Sprintf("code=%d message=%s", r.Code, r.Message)
	}
	return fmt.Errorf("Discord returned an error: http=%d %s", status, limit(detail, 300))
}

func (e Endpoint) sendDiscord(ctx context.Context, m Message) error {
	content, allowed := discordMentionContent(e.Mentions)
	payload := map[string]any{"embeds": []discordEmbed{m.discordEmbedFor(content)}}
	if allowed != nil {
		payload["content"] = content
		payload["allowed_mentions"] = allowed
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("encoding the Discord payload failed: %w", err)
	}

	status, respBody, err := postJSON(ctx, e.webhookURL(), body)
	if err != nil {
		return err
	}
	return discordCheck(status, respBody)
}

func (e Endpoint) sendDiscordFile(ctx context.Context, f File) error {
	fh, f, err := openUploadFile(f)
	if err != nil {
		return err
	}
	defer fh.Close()

	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	if err := mw.WriteField("payload_json", `{}`); err != nil {
		return fmt.Errorf("encoding the Discord upload failed: %w", err)
	}
	part, err := mw.CreateFormFile("files[0]", f.Name)
	if err != nil {
		return fmt.Errorf("encoding the Discord upload failed: %w", err)
	}
	if _, err := io.Copy(part, fh); err != nil {
		return fmt.Errorf("reading %s failed: %w", f.Path, err)
	}
	if err := mw.Close(); err != nil {
		return fmt.Errorf("encoding the Discord upload failed: %w", err)
	}

	status, respBody, err := doPost(ctx, e.webhookURL(), mw.FormDataContentType(), buf.Bytes())
	if err != nil {
		return err
	}
	return discordCheck(status, respBody)
}
