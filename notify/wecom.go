package notify

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

type wecomPayload struct {
	MsgType  string `json:"msgtype"`
	Markdown struct {
		Content string `json:"content"`
	} `json:"markdown"`
}

type wecomResponse struct {
	ErrCode int    `json:"errcode"`
	ErrMsg  string `json:"errmsg"`
}

func (e Endpoint) sendWeCom(ctx context.Context, m Message) error {
	var p wecomPayload
	p.MsgType = "markdown"
	p.Markdown.Content = m.Markdown()

	body, err := json.Marshal(p)
	if err != nil {
		return fmt.Errorf("encoding the WeCom payload failed: %w", err)
	}

	status, respBody, err := postJSON(ctx, e.webhookURL(), body)
	if err != nil {
		return err
	}

	var r wecomResponse
	_ = json.Unmarshal(respBody, &r)
	if status != 200 || r.ErrCode != 0 {
		msg := strings.TrimSpace(r.ErrMsg)
		if msg == "" {
			msg = strings.TrimSpace(string(respBody))
		}
		return fmt.Errorf("WeCom returned an error: http=%d errcode=%d errmsg=%s", status, r.ErrCode, limit(msg, 300))
	}
	return nil
}
