package notify

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"
)

type dingTalkResponse struct {
	ErrCode int    `json:"errcode"`
	ErrMsg  string `json:"errmsg"`
}

// dingTalkTarget splits a DingTalk endpoint key into the webhook URL and the
// optional signing secret.
//
// Accepted shapes:
//
//	<access_token>
//	<access_token>:<sign_secret>
//	<full webhook URL>
//	<full webhook URL>|<sign_secret>
func dingTalkTarget(key string) (string, string) {
	key = strings.TrimSpace(key)
	if i := strings.LastIndex(key, "|"); i > 0 && i < len(key)-1 {
		base, secret := key[:i], key[i+1:]
		if strings.HasPrefix(base, "http://") || strings.HasPrefix(base, "https://") {
			return base, secret
		}
	}
	if strings.HasPrefix(key, "http://") || strings.HasPrefix(key, "https://") {
		return key, ""
	}
	token, secret := key, ""
	if i := strings.Index(key, ":"); i >= 0 {
		token, secret = key[:i], key[i+1:]
	}
	return "https://oapi.dingtalk.com/robot/send?access_token=" + url.QueryEscape(token), secret
}

func dingTalkSignedURL(rawURL, secret string) (string, error) {
	if secret == "" {
		return rawURL, nil
	}
	timestamp := strconv.FormatInt(time.Now().UnixMilli(), 10)
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(timestamp + "\n" + secret))
	sign := base64.StdEncoding.EncodeToString(mac.Sum(nil))

	u, err := url.Parse(rawURL)
	if err != nil {
		return "", fmt.Errorf("invalid DingTalk webhook URL: %w", err)
	}
	q := u.Query()
	q.Set("timestamp", timestamp)
	q.Set("sign", sign)
	u.RawQuery = q.Encode()
	return u.String(), nil
}

func (e Endpoint) sendDingTalk(ctx context.Context, m Message) error {
	rawURL, secret := dingTalkTarget(e.Key)
	signedURL, err := dingTalkSignedURL(rawURL, secret)
	if err != nil {
		return err
	}

	p := struct {
		MsgType  string `json:"msgtype"`
		Markdown struct {
			Title string `json:"title"`
			Text  string `json:"text"`
		} `json:"markdown"`
	}{MsgType: "markdown"}
	p.Markdown.Title = limit(m.Title(), 64)
	p.Markdown.Text = m.Markdown()

	body, err := json.Marshal(p)
	if err != nil {
		return fmt.Errorf("encoding the DingTalk payload failed: %w", err)
	}

	status, respBody, err := postJSON(ctx, signedURL, body)
	if err != nil {
		return err
	}

	var r dingTalkResponse
	_ = json.Unmarshal(respBody, &r)
	if status != 200 || r.ErrCode != 0 {
		msg := strings.TrimSpace(r.ErrMsg)
		if msg == "" {
			msg = strings.TrimSpace(string(respBody))
		}
		return fmt.Errorf("DingTalk returned an error: http=%d errcode=%d errmsg=%s", status, r.ErrCode, limit(msg, 300))
	}
	return nil
}
