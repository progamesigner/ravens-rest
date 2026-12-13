package wake

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/progamesigner/ravens-rest/internal/hub"
	"github.com/progamesigner/ravens-rest/internal/store"
)

func newWaker(t *testing.T, opts ...Options) *Waker {
	t.Helper()
	st, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "ravens.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	h, err := hub.New(context.Background(), st, log)
	if err != nil {
		t.Fatal(err)
	}
	var config Options
	if len(opts) > 0 {
		config = opts[0]
	}
	w := New(h, log, config)
	t.Cleanup(w.Stop)
	return w
}

func TestValidateWebhookURL(t *testing.T) {
	for _, raw := range []string{"http://[", "https://", "http:///path", "https://example.com/%zz", "https://example.com:bad"} {
		if _, err := hub.ValidateWake(&hub.Wake{Type: "webhook", URL: raw}); err == nil {
			t.Errorf("accepted malformed URL %q", raw)
		}
	}
}

func TestMalformedWebhookDelivery(t *testing.T) {
	w := newWaker(t)
	ok, detail, retry := w.deliver(hub.Resident{Wake: hub.Wake{Type: "webhook", URL: "http://["}}, "wake")
	if ok || retry || !strings.Contains(detail, "config") {
		t.Fatalf("got %v, %q, %v", ok, detail, retry)
	}
}

func TestWebhookRefusesPrivateAddress(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("private server received wake")
	}))
	defer srv.Close()
	w := newWaker(t)
	for _, raw := range []string{srv.URL, strings.Replace(srv.URL, "http:", "https:", 1)} {
		ok, detail, retry := w.deliver(hub.Resident{Wake: hub.Wake{Type: "webhook", URL: raw}}, "wake")
		if ok || retry || !strings.Contains(detail, "config") {
			t.Errorf("%s: got %v, %q, %v", raw, ok, detail, retry)
		}
	}
}

func TestValidateWebhookSecret(t *testing.T) {
	for _, secret := range []string{"secret", "whsec_AAAA", "whsec_!!!"} {
		if _, err := hub.ValidateWake(&hub.Wake{Type: "webhook", URL: "https://example.com", Secret: secret}); err == nil {
			t.Errorf("accepted malformed secret %q", secret)
		}
	}
}

func TestWebhookSigningFailureDoesNotSend(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("sent unsigned wake after signing failure")
	}))
	defer srv.Close()
	w := newWaker(t, Options{AllowInsecure: true})
	ok, detail, retry := w.deliver(hub.Resident{Wake: hub.Wake{Type: "webhook", URL: srv.URL, Secret: "whsec_!!!"}}, "wake")
	if ok || retry || !strings.Contains(detail, "config") {
		t.Fatalf("got %v, %q, %v", ok, detail, retry)
	}
}

func TestWebhookAllowsPrivateAddressOnlyWhenInsecure(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	w := newWaker(t, Options{AllowInsecure: true})
	ok, detail, retry := w.deliver(hub.Resident{Wake: hub.Wake{Type: "webhook", URL: srv.URL}}, "wake")
	if !ok || retry || detail != "HTTP 204" {
		t.Fatalf("got %v, %q, %v", ok, detail, retry)
	}
}
