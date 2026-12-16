package notify

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// File describes a local file to upload to a chat robot.
type File struct {
	Path string
	Name string
	Size int64
}

// SupportsFile reports whether the endpoint's webhook configuration can upload
// files directly. WeCom and Discord support it; Feishu, DingTalk and Slack
// webhooks do not.
func (e Endpoint) SupportsFile() bool {
	return e.Kind == KindWeCom || e.Kind == KindDiscord
}

// FileSupportError explains why the endpoint cannot upload files over its
// current webhook configuration. It returns nil for supporting endpoints.
func (e Endpoint) FileSupportError() error {
	if e.SupportsFile() {
		return nil
	}
	return fmt.Errorf("file upload is not supported by %s webhooks (only WeCom and Discord support direct file upload)", kindName(e.Kind))
}

// SendFile uploads f to the endpoint. Endpoints whose webhook cannot upload
// files return an error without making a request.
func (e Endpoint) SendFile(ctx context.Context, f File) error {
	switch e.Kind {
	case KindWeCom:
		return e.sendWeComFile(ctx, f)
	case KindDiscord:
		return e.sendDiscordFile(ctx, f)
	}
	return e.FileSupportError()
}

// openUploadFile validates f, fills in Name and Size, and opens it for reading.
func openUploadFile(f File) (*os.File, File, error) {
	if strings.TrimSpace(f.Path) == "" {
		return nil, f, fmt.Errorf("file path is empty")
	}
	info, err := os.Stat(f.Path)
	if err != nil {
		return nil, f, fmt.Errorf("cannot read file %q: %w", f.Path, err)
	}
	if info.IsDir() {
		return nil, f, fmt.Errorf("cannot upload %q: it is a directory", f.Path)
	}
	if f.Name == "" {
		f.Name = filepath.Base(f.Path)
	}
	f.Size = info.Size()
	fh, err := os.Open(f.Path)
	if err != nil {
		return nil, f, fmt.Errorf("cannot open file %q: %w", f.Path, err)
	}
	return fh, f, nil
}
