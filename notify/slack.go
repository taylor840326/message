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
	body, err := json.Marshal(map[string]string{"text": text})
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
