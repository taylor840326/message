package notify

import (
	"context"
	"encoding/json"
	"fmt"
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

func (e Endpoint) sendDiscord(ctx context.Context, m Message) error {
	body, err := json.Marshal(map[string]any{"embeds": []discordEmbed{m.discordEmbed()}})
	if err != nil {
		return fmt.Errorf("encoding the Discord payload failed: %w", err)
	}

	status, respBody, err := postJSON(ctx, e.webhookURL(), body)
	if err != nil {
		return err
	}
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
