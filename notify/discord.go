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

type discordEmbed struct {
	Title  string              `json:"title"`
	Color  int                 `json:"color"`
	Fields []discordEmbedField `json:"fields"`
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
	color := 0x2ECC71 // green
	switch {
	case m.Signal != "" && !m.Succeeded():
		color = 0xF39C12 // orange
	case !m.Succeeded():
		color = 0xE74C3C // red
	}
	embed := discordEmbed{Title: limit(m.Title(), 256), Color: color}
	for _, f := range m.fields() {
		value := f.value
		if value == "" {
			value = "-"
		}
		if f.label == "Command" {
			value = "`" + limit(value, 890) + "`"
		} else {
			value = limit(value, 900)
		}
		embed.Fields = append(embed.Fields, discordEmbedField{
			Name:   f.label,
			Value:  value,
			Inline: false,
		})
	}
	return embed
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
	payload := map[string]any{"embeds": []discordEmbed{m.discordEmbed()}}
	if content, allowed := discordMentionContent(e.Mentions); allowed != nil {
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
