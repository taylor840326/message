package notify

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func httptestServer(t *testing.T, handler http.HandlerFunc) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(handler)
	return srv
}

func writeTempFile(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "report.txt")
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestFileSupport(t *testing.T) {
	for _, tc := range []struct {
		kind Kind
		want bool
	}{
		{KindWeCom, true},
		{KindDiscord, true},
		{KindFeishu, false},
		{KindDingTalk, false},
		{KindSlack, false},
	} {
		ep := Endpoint{Kind: tc.kind, Key: "demo"}
		if got := ep.SupportsFile(); got != tc.want {
			t.Errorf("%s SupportsFile = %v, want %v", tc.kind, got, tc.want)
		}
		err := ep.FileSupportError()
		if tc.want && err != nil {
			t.Errorf("%s FileSupportError = %v, want nil", tc.kind, err)
		}
		if !tc.want && (err == nil || !strings.Contains(err.Error(), "not supported")) {
			t.Errorf("%s FileSupportError = %v, want a not-supported error", tc.kind, err)
		}
	}
}

func TestSendFileUnsupported(t *testing.T) {
	path := writeTempFile(t, "data")
	for _, kind := range []Kind{KindFeishu, KindDingTalk, KindSlack} {
		ep := Endpoint{Kind: kind, Key: "demo"}
		err := ep.SendFile(context.Background(), File{Path: path})
		if err == nil || !strings.Contains(err.Error(), "not supported") {
			t.Errorf("%s SendFile = %v, want not-supported error", kind, err)
		}
	}
}

func TestSendWeComFile(t *testing.T) {
	path := writeTempFile(t, "hello file")
	var uploaded, sent bool
	srv := httptestServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/cgi-bin/webhook/upload_media":
			uploaded = true
			if r.Method != "POST" {
				t.Errorf("upload method = %s, want POST", r.Method)
			}
			if r.URL.Query().Get("key") != "abc" || r.URL.Query().Get("type") != "file" {
				t.Errorf("upload query = %q, want key=abc&type=file", r.URL.RawQuery)
			}
			if !strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data;") {
				t.Errorf("upload Content-Type = %q, want multipart", r.Header.Get("Content-Type"))
			}
			if err := r.ParseMultipartForm(1 << 20); err != nil {
				t.Fatalf("ParseMultipartForm: %v", err)
			}
			f, hdr, err := r.FormFile("media")
			if err != nil {
				t.Fatalf("FormFile(media): %v", err)
			}
			defer f.Close()
			data, _ := io.ReadAll(f)
			if string(data) != "hello file" {
				t.Errorf("uploaded content = %q, want %q", data, "hello file")
			}
			if hdr.Filename != "report.txt" {
				t.Errorf("uploaded filename = %q, want report.txt", hdr.Filename)
			}
			_, _ = io.WriteString(w, `{"errcode":0,"errmsg":"ok","type":"file","media_id":"media-1","created_at":"123"}`)
		case "/cgi-bin/webhook/send":
			sent = true
			body, _ := io.ReadAll(r.Body)
			var p wecomFilePayload
			if err := json.Unmarshal(body, &p); err != nil {
				t.Fatalf("send payload: %v\n%s", err, body)
			}
			if p.MsgType != "file" || p.File.MediaID != "media-1" {
				t.Errorf("send payload = %+v, want msgtype=file media_id=media-1", p)
			}
			_, _ = io.WriteString(w, `{"errcode":0,"errmsg":"ok"}`)
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			http.NotFound(w, r)
		}
	})
	defer srv.Close()

	ep := Endpoint{Kind: KindWeCom, Key: srv.URL + "/cgi-bin/webhook/send?key=abc"}
	if err := ep.SendFile(context.Background(), File{Path: path}); err != nil {
		t.Fatalf("SendFile: %v", err)
	}
	if !uploaded || !sent {
		t.Fatalf("uploaded=%v sent=%v, want both true", uploaded, sent)
	}
}

func TestSendWeComFileErrors(t *testing.T) {
	path := writeTempFile(t, "hello")
	srv := httptestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/cgi-bin/webhook/upload_media" {
			_, _ = io.WriteString(w, `{"errcode":40005,"errmsg":"unsupported file type"}`)
			return
		}
		t.Errorf("unexpected send request after upload error")
	})
	defer srv.Close()

	ep := Endpoint{Kind: KindWeCom, Key: srv.URL + "/cgi-bin/webhook/send?key=abc"}
	err := ep.SendFile(context.Background(), File{Path: path})
	if err == nil || !strings.Contains(err.Error(), "40005") || !strings.Contains(err.Error(), "media upload") {
		t.Fatalf("SendFile error = %v, want upload errcode 40005", err)
	}
}

func TestSendWeComFileTooLarge(t *testing.T) {
	path := filepath.Join(t.TempDir(), "big.bin")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(wecomFileLimit + 1); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()

	requested := false
	srv := httptestServer(t, func(w http.ResponseWriter, r *http.Request) {
		requested = true
	})
	defer srv.Close()

	ep := Endpoint{Kind: KindWeCom, Key: srv.URL + "/cgi-bin/webhook/send?key=abc"}
	err = ep.SendFile(context.Background(), File{Path: path})
	if err == nil || !strings.Contains(err.Error(), "20 MiB") {
		t.Fatalf("SendFile error = %v, want 20 MiB limit error", err)
	}
	if requested {
		t.Fatal("oversized file should not be uploaded")
	}
}

func TestSendDiscordFile(t *testing.T) {
	path := writeTempFile(t, "discord payload")
	srv := httptestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" {
			t.Errorf("method = %s, want POST", r.Method)
		}
		if !strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data;") {
			t.Errorf("Content-Type = %q, want multipart", r.Header.Get("Content-Type"))
		}
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			t.Fatalf("ParseMultipartForm: %v", err)
		}
		if got := r.FormValue("payload_json"); got != "{}" {
			t.Errorf("payload_json = %q, want {}", got)
		}
		f, hdr, err := r.FormFile("files[0]")
		if err != nil {
			t.Fatalf("FormFile(files[0]): %v", err)
		}
		defer f.Close()
		data, _ := io.ReadAll(f)
		if string(data) != "discord payload" {
			t.Errorf("uploaded content = %q", data)
		}
		if hdr.Filename != "report.txt" {
			t.Errorf("uploaded filename = %q, want report.txt", hdr.Filename)
		}
		w.WriteHeader(http.StatusNoContent)
	})
	defer srv.Close()

	ep := Endpoint{Kind: KindDiscord, Key: srv.URL}
	if err := ep.SendFile(context.Background(), File{Path: path}); err != nil {
		t.Fatalf("SendFile: %v", err)
	}
}

func TestSendDiscordFileError(t *testing.T) {
	path := writeTempFile(t, "x")
	srv := httptestServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, `{"code":40005,"message":"Request entity too large"}`)
	})
	defer srv.Close()

	ep := Endpoint{Kind: KindDiscord, Key: srv.URL}
	err := ep.SendFile(context.Background(), File{Path: path})
	if err == nil || !strings.Contains(err.Error(), "40005") || !strings.Contains(err.Error(), "Discord") {
		t.Fatalf("SendFile error = %v, want Discord code 40005", err)
	}
}

func TestSendFileValidation(t *testing.T) {
	ep := Endpoint{Kind: KindWeCom, Key: "demo"}
	if err := ep.SendFile(context.Background(), File{}); err == nil {
		t.Fatal("expected an error for an empty path")
	}
	if err := ep.SendFile(context.Background(), File{Path: filepath.Join(t.TempDir(), "missing")}); err == nil {
		t.Fatal("expected an error for a missing file")
	}
	if err := ep.SendFile(context.Background(), File{Path: t.TempDir()}); err == nil || !strings.Contains(err.Error(), "directory") {
		t.Fatalf("SendFile on a directory = %v, want directory error", err)
	}
}
