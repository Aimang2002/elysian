package notify

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Aimang2002/operations/internal/core"
)

type mapSecrets map[string]string

func (m mapSecrets) Secret(name string) (string, bool, error) {
	v, ok := m[name]
	return v, ok, nil
}

type captured struct {
	method, path string
	header       http.Header
	body         []byte
}

// fakeService records one request and answers with reply.
func fakeService(t *testing.T, status int, reply string) (*httptest.Server, *captured) {
	c := &captured{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c.method, c.path, c.header = r.Method, r.URL.Path, r.Header.Clone()
		c.body, _ = io.ReadAll(r.Body)
		w.WriteHeader(status)
		_, _ = io.WriteString(w, reply)
	}))
	t.Cleanup(srv.Close)
	return srv, c
}

var testMsg = core.Message{Title: "🔴 critical · 迅雷 · 反复重启", Body: "10 分钟内重启了 5 次\n2026-12-01 12:00:00",
	Severity: core.SeverityCritical, Time: time.Date(2026, 12, 1, 4, 0, 0, 0, time.UTC),
	Links: []core.Link{{Title: "面板", URL: "https://ops.example.test/units/local/docker/xunlei"}}}

const (
	token   = "secret-token-0a1b2c"
	barkKey = "bark/key+with?chars"
	sendKey = "SCT123secretkey"
	hmacKey = "hmac-signing-key-9z"
)

func newNotifier(t *testing.T, cfg core.ChannelConfig) core.Notifier {
	t.Helper()
	reg := NewRegistry(nil)
	f, ok := reg.Get(cfg.Type)
	if !ok {
		t.Fatalf("no factory %s", cfg.Type)
	}
	n, err := f.New(cfg, mapSecrets{"tok": token, "bark": barkKey, "sc": sendKey, "hmac": hmacKey})
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func TestRequestFormats(t *testing.T) {
	t.Run("qq private", func(t *testing.T) {
		srv, c := fakeService(t, 200, `{"status":"ok","retcode":0}`)
		n := newNotifier(t, core.ChannelConfig{Name: "qq", Type: KindQQ, URL: srv.URL + "/", SecretRef: "tok", UserID: "10001"})
		if err := n.Send(context.Background(), testMsg); err != nil {
			t.Fatal(err)
		}
		var body map[string]any
		_ = json.Unmarshal(c.body, &body)
		if c.method != "POST" || c.path != "/send_private_msg" || c.header.Get("Authorization") != "Bearer "+token ||
			body["user_id"] != float64(10001) || !strings.HasPrefix(body["message"].(string), testMsg.Title+"\n10 分钟内") ||
			!strings.HasSuffix(body["message"].(string), testMsg.Links[0].URL) {
			t.Fatalf("qq request: %s %s %v %s", c.method, c.path, c.header, c.body)
		}
	})
	t.Run("qq group", func(t *testing.T) {
		srv, c := fakeService(t, 200, `{"status":"ok","retcode":0}`)
		n := newNotifier(t, core.ChannelConfig{Name: "qq", Type: KindQQ, URL: srv.URL, GroupID: "2002"})
		if err := n.Send(context.Background(), testMsg); err != nil {
			t.Fatal(err)
		}
		if c.path != "/send_group_msg" || !strings.Contains(string(c.body), `"group_id":2002`) || c.header.Get("Authorization") != "" {
			t.Fatalf("qq group request: %s %s %v", c.path, c.body, c.header)
		}
	})
	t.Run("qq retcode failure", func(t *testing.T) {
		srv, _ := fakeService(t, 200, `{"status":"failed","retcode":1404}`)
		n := newNotifier(t, core.ChannelConfig{Name: "qq", Type: KindQQ, URL: srv.URL, UserID: "1"})
		if err := n.Send(context.Background(), testMsg); err == nil || !strings.Contains(err.Error(), "1404") {
			t.Fatalf("want retcode error, got %v", err)
		}
	})
	t.Run("bark", func(t *testing.T) {
		srv, c := fakeService(t, 200, `{"code":200}`)
		n := newNotifier(t, core.ChannelConfig{Name: "bark", Type: KindBark, URL: srv.URL, SecretRef: "bark"})
		if err := n.Send(context.Background(), testMsg); err != nil {
			t.Fatal(err)
		}
		var body map[string]any
		_ = json.Unmarshal(c.body, &body)
		if c.path != "/"+barkKey || body["title"] != testMsg.Title || body["level"] != "timeSensitive" || body["url"] != testMsg.Links[0].URL {
			t.Fatalf("bark request: %s %s", c.path, c.body)
		}
		warn := testMsg
		warn.Severity = core.SeverityWarning
		_ = n.Send(context.Background(), warn)
		if !strings.Contains(string(c.body), `"level":"active"`) {
			t.Fatalf("warning level: %s", c.body)
		}
	})
	t.Run("serverchan", func(t *testing.T) {
		srv, c := fakeService(t, 200, `{"code":0}`)
		n := newNotifier(t, core.ChannelConfig{Name: "sc", Type: KindServerChan, URL: srv.URL, SecretRef: "sc"})
		if err := n.Send(context.Background(), testMsg); err != nil {
			t.Fatal(err)
		}
		var body map[string]any
		_ = json.Unmarshal(c.body, &body)
		if c.path != "/"+sendKey+".send" || body["title"] != testMsg.Title || !strings.Contains(body["desp"].(string), testMsg.Links[0].URL) {
			t.Fatalf("serverchan request: %s %s", c.path, c.body)
		}
	})
	t.Run("webhook signature", func(t *testing.T) {
		srv, c := fakeService(t, 204, "")
		n := newNotifier(t, core.ChannelConfig{Name: "hook", Type: KindWebhook, URL: srv.URL + "/hook", SecretRef: "hmac"})
		if err := n.Send(context.Background(), testMsg); err != nil {
			t.Fatal(err)
		}
		sig := c.header.Get(SignatureHeader)
		if c.path != "/hook" || !strings.HasPrefix(sig, "sha256=") || !Verify(hmacKey, c.body, sig) || Verify("other", c.body, sig) {
			t.Fatalf("webhook signature %q does not verify over %s", sig, c.body)
		}
		var body map[string]any
		_ = json.Unmarshal(c.body, &body)
		if body["severity"] != "critical" || body["timestamp"] != float64(testMsg.Time.Unix()) || c.header.Get(TimestampHeader) == "" {
			t.Fatalf("webhook body: %s", c.body)
		}
	})
}

func TestErrorsNeverContainSecrets(t *testing.T) {
	// A closed server: the client error quotes the URL, which embeds the key.
	srv := httptest.NewServer(http.NotFoundHandler())
	url := srv.URL
	srv.Close()
	for _, cfg := range []core.ChannelConfig{
		{Name: "bark", Type: KindBark, URL: url, SecretRef: "bark"},
		{Name: "sc", Type: KindServerChan, URL: url, SecretRef: "sc"},
		{Name: "qq", Type: KindQQ, URL: url, SecretRef: "tok", UserID: "1"},
	} {
		err := newNotifier(t, cfg).Send(context.Background(), testMsg)
		if err == nil {
			t.Fatalf("%s: expected an error", cfg.Type)
		}
		for _, s := range []string{token, barkKey, sendKey, "bark%2Fkey"} {
			if strings.Contains(err.Error(), s) {
				t.Fatalf("%s error leaks a secret: %v", cfg.Type, err)
			}
		}
	}
	// A missing secret names the reference, not a value.
	f, _ := NewRegistry(nil).Get(KindBark)
	n, _ := f.New(core.ChannelConfig{Name: "bark", Type: KindBark, SecretRef: "absent"}, mapSecrets{})
	if err := n.Send(context.Background(), testMsg); err == nil || !strings.Contains(err.Error(), "absent") {
		t.Fatalf("missing secret: %v", err)
	}
}

func TestValidate(t *testing.T) {
	bad := []core.ChannelConfig{
		{Name: "", Type: KindQQ},
		{Name: "qq", Type: KindQQ}, // no url
		{Name: "qq", Type: KindQQ, URL: "http://x", UserID: "1", GroupID: "2"}, // both targets
		{Name: "qq", Type: KindQQ, URL: "http://x", UserID: "abc"},
		{Name: "qq", Type: KindQQ, URL: "http://user:pw@x", UserID: "1"},
		{Name: "b", Type: KindBark},    // no secret_ref
		{Name: "w", Type: KindWebhook}, // no url
		{Name: "w", Type: KindWebhook, URL: "ftp://x"},
	}
	reg := NewRegistry(nil)
	for _, c := range bad {
		f, _ := reg.Get(c.Type)
		if _, err := f.New(c, nil); err == nil {
			t.Fatalf("accepted %+v", c)
		}
	}
}

func TestFileSecrets(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, SecretsFileName)
	fs := FileSecrets{Path: path}
	if _, ok, err := fs.Secret("x"); ok || err != nil {
		t.Fatalf("missing file: %v %v", ok, err)
	}
	if err := os.WriteFile(path, []byte("bark_key: abc\nempty: \"\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := fs.Secret("bark_key"); !errors.Is(err, ErrSecretsMode) {
		t.Fatalf("a world-readable secrets file must be refused: %v", err)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		t.Fatal(err)
	}
	if v, ok, err := fs.Secret("bark_key"); v != "abc" || !ok || err != nil {
		t.Fatalf("secret: %q %v %v", v, ok, err)
	}
	got, err := fs.Configured("bark_key", "empty", "none")
	if err != nil || !got["bark_key"] || got["empty"] || got["none"] {
		t.Fatalf("configured: %v %v", got, err)
	}
	if err := os.WriteFile(path, []byte("bark_key: [unclosed\nabc-secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := fs.Secret("bark_key"); err == nil || strings.Contains(err.Error(), "abc-secret") {
		t.Fatalf("a syntax error must not quote the file: %v", err)
	}
}
