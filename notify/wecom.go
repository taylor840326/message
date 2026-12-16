package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/url"
	"strings"
)

const wecomFileLimit = 20 * 1024 * 1024

type wecomPayload struct {
	MsgType  string `json:"msgtype"`
	Markdown struct {
		Content string `json:"content"`
	} `json:"markdown"`
}

type wecomTextPayload struct {
	MsgType string `json:"msgtype"`
	Text    struct {
		Content             string   `json:"content"`
		MentionedList       []string `json:"mentioned_list,omitempty"`
		MentionedMobileList []string `json:"mentioned_mobile_list,omitempty"`
	} `json:"text"`
}

type wecomFilePayload struct {
	MsgType string `json:"msgtype"`
	File    struct {
		MediaID string `json:"media_id"`
	} `json:"file"`
}

type wecomResponse struct {
	ErrCode int    `json:"errcode"`
	ErrMsg  string `json:"errmsg"`
}

type wecomUploadResponse struct {
	wecomResponse
	Type      string `json:"type"`
	MediaID   string `json:"media_id"`
	CreatedAt string `json:"created_at"`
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
	if err := wecomCheck(status, respBody, "WeCom"); err != nil {
		return err
	}
	if len(e.Mentions) == 0 {
		return nil
	}
	return e.sendWeComMentions(ctx, m)
}

// sendWeComMentions sends a short text message after the markdown report.
// WeCom group-robot markdown messages have no mention fields, so a separate
// text message with mentioned_list / mentioned_mobile_list is required.
func (e Endpoint) sendWeComMentions(ctx context.Context, m Message) error {
	var p wecomTextPayload
	p.MsgType = "text"
	p.Text.Content = "Reminder: " + limit(m.Title(), 200)
	for _, target := range e.Mentions {
		switch {
		case strings.EqualFold(target, "all"):
			p.Text.MentionedList = append(p.Text.MentionedList, "@all")
		case isChineseMobile(target):
			p.Text.MentionedMobileList = append(p.Text.MentionedMobileList, target)
		default:
			p.Text.MentionedList = append(p.Text.MentionedList, target)
		}
	}
	body, err := json.Marshal(p)
	if err != nil {
		return fmt.Errorf("encoding the WeCom mention payload failed: %w", err)
	}
	status, respBody, err := postJSON(ctx, e.webhookURL(), body)
	if err != nil {
		return err
	}
	if err := wecomCheck(status, respBody, "WeCom"); err != nil {
		return fmt.Errorf("sending the WeCom mention reminder failed: %w", err)
	}
	return nil
}

func wecomCheck(status int, respBody []byte, prefix string) error {
	var r wecomResponse
	_ = json.Unmarshal(respBody, &r)
	if status != 200 || r.ErrCode != 0 {
		msg := strings.TrimSpace(r.ErrMsg)
		if msg == "" {
			msg = strings.TrimSpace(string(respBody))
		}
		return fmt.Errorf("%s returned an error: http=%d errcode=%d errmsg=%s", prefix, status, r.ErrCode, limit(msg, 300))
	}
	return nil
}

func (e Endpoint) wecomUploadURL() (string, error) {
	webhook := e.webhookURL()
	u, err := url.Parse(webhook)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return "", fmt.Errorf("invalid WeCom webhook URL: %s", redactURL(webhook))
	}
	if !strings.HasSuffix(u.Path, "/send") {
		return "", fmt.Errorf("cannot derive the WeCom upload URL from %s (path must end in /send)", redactURL(webhook))
	}
	if u.Query().Get("key") == "" {
		return "", fmt.Errorf("WeCom webhook URL is missing its key parameter")
	}
	u.Path = strings.TrimSuffix(u.Path, "/send") + "/upload_media"
	q := u.Query()
	q.Set("type", "file")
	u.RawQuery = q.Encode()
	return u.String(), nil
}

func (e Endpoint) sendWeComFile(ctx context.Context, f File) error {
	fh, f, err := openUploadFile(f)
	if err != nil {
		return err
	}
	defer fh.Close()
	if f.Size > wecomFileLimit {
		return fmt.Errorf("WeCom file limit is 20 MiB, but %s is %d bytes", limit(f.Name, 100), f.Size)
	}

	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	part, err := mw.CreateFormFile("media", f.Name)
	if err != nil {
		return fmt.Errorf("encoding the WeCom upload failed: %w", err)
	}
	if _, err := io.Copy(part, fh); err != nil {
		return fmt.Errorf("reading %s failed: %w", f.Path, err)
	}
	if err := mw.Close(); err != nil {
		return fmt.Errorf("encoding the WeCom upload failed: %w", err)
	}

	uploadURL, err := e.wecomUploadURL()
	if err != nil {
		return err
	}
	status, respBody, err := doPost(ctx, uploadURL, mw.FormDataContentType(), buf.Bytes())
	if err != nil {
		return err
	}
	var up wecomUploadResponse
	_ = json.Unmarshal(respBody, &up)
	if status != 200 || up.ErrCode != 0 || up.MediaID == "" {
		msg := strings.TrimSpace(up.ErrMsg)
		if msg == "" {
			msg = strings.TrimSpace(string(respBody))
		}
		return fmt.Errorf("WeCom media upload failed: http=%d errcode=%d errmsg=%s", status, up.ErrCode, limit(msg, 300))
	}

	var p wecomFilePayload
	p.MsgType = "file"
	p.File.MediaID = up.MediaID
	body, err := json.Marshal(p)
	if err != nil {
		return fmt.Errorf("encoding the WeCom payload failed: %w", err)
	}
	status, respBody, err = postJSON(ctx, e.webhookURL(), body)
	if err != nil {
		return err
	}
	return wecomCheck(status, respBody, "WeCom")
}
