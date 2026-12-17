package notify

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

type feishuResponse struct {
	Code          int    `json:"code"`
	Msg           string `json:"msg"`
	StatusCode    int    `json:"StatusCode"`
	StatusMessage string `json:"StatusMessage"`
}

func (r feishuResponse) ok() bool {
	return r.Code == 0 && r.StatusCode == 0
}

func (r feishuResponse) describe() string {
	switch {
	case r.StatusMessage != "":
		return fmt.Sprintf("StatusCode=%d StatusMessage=%s", r.StatusCode, limit(r.StatusMessage, 300))
	case r.Msg != "":
		return fmt.Sprintf("code=%d msg=%s", r.Code, limit(r.Msg, 300))
	}
	return fmt.Sprintf("code=%d StatusCode=%d", r.Code, r.StatusCode)
}

// feishuCard builds an interactive card; Feishu renders it much better than a
// plain text message, especially the colored header for failures.
func (m Message) feishuCard() map[string]any {
	return m.feishuCardFor(nil)
}

func (m Message) feishuCardFor(mentions []string) map[string]any {
	template := "green"
	switch {
	case m.Signal != "" && !m.Succeeded():
		template = "orange"
	case !m.Succeeded():
		template = "red"
	}
	prefix := ""
	if p := feishuCardMentions(mentions); p != "" {
		prefix = p + "\n"
	}
	full := m.render(styleCard, prefix, "", MaxMessageBytes)
	content, note := splitNoteFooter(full)
	elements := []any{
		map[string]any{
			"tag":  "div",
			"text": map[string]any{"tag": "lark_md", "content": content},
		},
	}
	if note != "" {
		// Feishu's note element renders small muted gray text at the card bottom.
		elements = append(elements, map[string]any{
			"tag": "note",
			"elements": []any{
				map[string]any{"tag": "plain_text", "content": note},
			},
		})
	}
	return map[string]any{
		"config": map[string]any{"wide_screen_mode": true},
		"header": map[string]any{
			"template": template,
			"title": map[string]any{
				"tag":     "plain_text",
				"content": m.Title(),
			},
		},
		"elements": elements,
	}
}

// splitNoteFooter splits the rendered footer from the body at the last block
// boundary. The footer line is always appended after a blank line.
func splitNoteFooter(s string) (body, note string) {
	const sep = "\n\nNote: "
	if i := strings.LastIndex(s, sep); i >= 0 {
		return s[:i], s[i+2:]
	}
	return s, ""
}

func feishuCardMentions(mentions []string) string {
	var tags []string
	for _, target := range mentions {
		id := target
		if strings.EqualFold(id, "all") {
			id = "all"
		}
		tags = append(tags, "<at id="+id+"></at>")
	}
	return strings.Join(tags, " ")
}

func feishuTextMentions(mentions []string) string {
	var tags []string
	for _, target := range mentions {
		id := target
		name := target
		if strings.EqualFold(id, "all") {
			id = "all"
			name = "All"
		}
		tags = append(tags, `<at user_id="`+id+`">`+name+`</at>`)
	}
	return strings.Join(tags, " ")
}

func (e Endpoint) sendFeishu(ctx context.Context, m Message) error {
	cardBody, err := json.Marshal(map[string]any{
		"msg_type": "interactive",
		"card":     m.feishuCardFor(e.Mentions),
	})
	if err != nil {
		return fmt.Errorf("encoding the Feishu card payload failed: %w", err)
	}

	status, respBody, err := postJSON(ctx, e.webhookURL(), cardBody)
	if err != nil {
		return err
	}
	cardErr := checkFeishu(status, respBody)
	if cardErr == nil {
		return nil
	}

	// A custom-bot app that has card messages switched off rejects the card but
	// still accepts plain text, so fall back rather than losing the report.
	textPrefix := ""
	if p := feishuTextMentions(e.Mentions); p != "" {
		textPrefix = p + "\n"
	}
	text := m.render(styleText, textPrefix, "", MaxMessageBytes)
	textBody, merr := json.Marshal(map[string]any{
		"msg_type": "text",
		"content":  map[string]string{"text": text},
	})
	if merr != nil {
		return fmt.Errorf("encoding the Feishu text payload failed: %w", merr)
	}
	status, respBody, err = postJSON(ctx, e.webhookURL(), textBody)
	if err != nil {
		return err
	}
	if err := checkFeishu(status, respBody); err != nil {
		return fmt.Errorf("both the Feishu card and text messages failed (card: %v; text: %v)", cardErr, err)
	}
	return nil
}

func checkFeishu(status int, respBody []byte) error {
	var r feishuResponse
	_ = json.Unmarshal(respBody, &r)
	if status != 200 || !r.ok() {
		return fmt.Errorf("Feishu returned an error: http=%d %s", status, r.describe())
	}
	return nil
}
