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

func (e Endpoint) sendSlack(ctx context.Context, m Message) error {
	body, err := json.Marshal(map[string]string{"text": m.SlackMarkdown()})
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
