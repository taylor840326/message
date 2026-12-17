package notify

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

// SlackMarkdown renders the message using Slack's mrkdwn dialect: *bold*
// instead of **bold**, with the command wrapped in inline code. The whole
// rendering is kept within MaxMessageBytes UTF-8 bytes.
func (m Message) SlackMarkdown() string {
	return m.render(styleSlack, "", "", MaxMessageBytes)
}

func slackMentionTokens(mentions []string) []string {
	tokens := make([]string, 0, len(mentions))
	for _, target := range mentions {
		switch strings.ToLower(target) {
		case "all", "channel":
			tokens = append(tokens, "<!channel>")
		case "here", "everyone":
			tokens = append(tokens, "<!"+strings.ToLower(target)+">")
		default:
			tokens = append(tokens, "<@"+target+">")
		}
	}
	return tokens
}

func (e Endpoint) sendSlack(ctx context.Context, m Message) error {
	prefix := ""
	if len(e.Mentions) > 0 {
		prefix = strings.Join(slackMentionTokens(e.Mentions), " ") + "\n"
	}
	text := m.render(styleSlack, prefix, "", MaxMessageBytes)
	bodyText, note := splitNoteFooter(text)
	payload := map[string]any{
		"text":   text,
		"blocks": slackBlocks(bodyText, note),
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("encoding the Slack payload failed: %w", err)
	}

	status, respBody, err := postJSON(ctx, e.webhookURL(), body)
	if err != nil {
		return err
	}
	if status != 200 || strings.TrimSpace(string(respBody)) != "ok" {
		return fmt.Errorf("Slack returned an error: http=%d body=%s", status, limit(strings.TrimSpace(string(respBody)), 300))
	}
	return nil
}

// slackBlocks renders the body as section blocks and the Note footer as a
// context block, Slack's native small muted text style. Top-level "text" is
// still sent as the notification fallback.
func slackBlocks(bodyText, note string) []any {
	const maxSectionChars = 3000
	blocks := make([]any, 0, 3)
	runes := []rune(bodyText)
	for len(runes) > 0 {
		n := len(runes)
		if n > maxSectionChars {
			n = maxSectionChars
		}
		chunk := string(runes[:n])
		runes = runes[n:]
		blocks = append(blocks, map[string]any{
			"type": "section",
			"text": map[string]any{"type": "mrkdwn", "text": chunk},
		})
	}
	if note != "" {
		blocks = append(blocks, map[string]any{
			"type": "context",
			"elements": []any{
				map[string]any{"type": "mrkdwn", "text": note},
			},
		})
	}
	return blocks
}
