package notify

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

// SlackMarkdown renders the message using Slack's mrkdwn dialect: *bold*
// instead of **bold**, with the command wrapped in inline code.
func (m Message) SlackMarkdown() string {
	var b strings.Builder
	b.WriteString("*" + m.Title() + "*\n")
	for _, f := range m.fields() {
		if f.label == "Command" {
			fmt.Fprintf(&b, "*%s*: `%s`\n", f.label, f.value)
			continue
		}
		fmt.Fprintf(&b, "*%s*: %s\n", f.label, f.value)
	}
	return limit(strings.TrimRight(b.String(), "\n"), 3900)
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
	text := m.SlackMarkdown()
	if len(e.Mentions) > 0 {
		text = limit(strings.Join(slackMentionTokens(e.Mentions), " ")+"\n"+text, 3900)
	}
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
