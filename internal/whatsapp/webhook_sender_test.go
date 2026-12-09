package whatsapp

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/glennprays/whatsapp-gateway/config"
	"github.com/glennprays/whatsapp-gateway/pkg/cipherx"
	"github.com/glennprays/whatsapp-gateway/pkg/netpolicy"
)

// newTestSender builds a sender with a vanilla http client (the production
// newSSRFSafeDialContext blocks loopback, which httptest listens on) and a tiny
// backoff so retry tests stay fast.
func newTestSender(t *testing.T, maxRetries int) (*WebhookSender, string) {
	t.Helper()
	cipher := cipherx.NewCipher("0123456789abcdef0123456789abcdef")
	enc, err := cipher.Encrypt("hmac-secret")
	if err != nil {
		t.Fatal(err)
	}
	ws := &WebhookSender{
		cipher:     cipher,
		logger:     newTestLogger(t),
		httpClient: &http.Client{Timeout: 2 * time.Second},
		maxRetries: maxRetries,
		backoff:    5 * time.Millisecond,
		sem:        make(chan struct{}, maxConcurrentWebhooks),
	}
	return ws, enc
}

func TestSendWithRetrySucceedsAfterFailures(t *testing.T) {
	var attempts int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if atomic.AddInt32(&attempts, 1) < 3 {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	ws, enc := newTestSender(t, 3)
	if err := ws.sendWithRetry(context.Background(), srv.URL, enc, map[string]string{"k": "v"}); err != nil {
		t.Fatalf("expected success after retries, got %v", err)
	}
	if got := atomic.LoadInt32(&attempts); got != 3 {
		t.Fatalf("attempts = %d, want 3", got)
	}
}

func TestSendWithRetryGivesUp(t *testing.T) {
	var attempts int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&attempts, 1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	ws, enc := newTestSender(t, 2)
	if err := ws.sendWithRetry(context.Background(), srv.URL, enc, map[string]string{"k": "v"}); err == nil {
		t.Fatal("expected error after exhausting retries")
	}
	if got := atomic.LoadInt32(&attempts); got != 3 { // maxRetries(2) + 1
		t.Fatalf("attempts = %d, want 3", got)
	}
}

func TestSendAsyncNonBlockingAndDetached(t *testing.T) {
	done := make(chan struct{}, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(80 * time.Millisecond) // slow handler
		w.WriteHeader(http.StatusOK)
		select {
		case done <- struct{}{}:
		default:
		}
	}))
	defer srv.Close()

	ws, enc := newTestSender(t, 0)

	start := time.Now()
	ws.SendAsync(srv.URL, enc, "message.sent", map[string]string{"k": "v"})
	if elapsed := time.Since(start); elapsed > 40*time.Millisecond {
		t.Fatalf("SendAsync blocked for %v, want immediate return", elapsed)
	}

	// The detached (context.Background-derived) ctx must let delivery complete
	// even though no request context is keeping it alive.
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("webhook was never delivered by the detached goroutine")
	}
}

func TestDialerHonorsPolicy(t *testing.T) {
	var hits int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	build := func(allowlist string) *WebhookSender {
		cfg := &config.Config{WebhookPrivateAllowlist: allowlist, WebhookMaxRetries: 0}
		if err := cfg.ApplyWebhookPrivateAllowlist(); err != nil {
			t.Fatal(err)
		}
		return NewWebhookSender(cipherx.NewCipher("0123456789abcdef0123456789abcdef"), newTestLogger(t), cfg, nil)
	}

	if err := build("127.0.0.0/8").Send(context.Background(), srv.URL, "", map[string]any{"x": 1}); err != nil {
		t.Fatalf("allowlisted delivery failed: %v", err)
	}
	if atomic.LoadInt32(&hits) != 1 {
		t.Fatalf("hits = %d, want 1", hits)
	}
	err := build("").Send(context.Background(), srv.URL, "", map[string]any{"x": 1})
	if err == nil || !strings.Contains(err.Error(), "blocked SSRF") {
		t.Fatalf("err = %v, want SSRF block", err)
	}
}

func TestDialerBlocksLinkLocal(t *testing.T) {
	p, err := netpolicy.Parse("10.0.0.0/8")
	if err != nil {
		t.Fatal(err)
	}
	for _, pol := range []*netpolicy.Policy{nil, p} {
		_, err := newSSRFSafeDialContext(pol)(context.Background(), "tcp", "169.254.169.254:80")
		if err == nil || !strings.Contains(err.Error(), "blocked SSRF: resolved to link-local IP") {
			t.Fatalf("policy %v: err = %v, want link-local block", pol.Entries(), err)
		}
	}
}

func TestSendSetsTimestampAndV2Signature(t *testing.T) {
	var hdr http.Header
	var body []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hdr = r.Header.Clone()
		body, _ = io.ReadAll(r.Body)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	ws, enc := newTestSender(t, 0)
	ws.SetTestClock(func() time.Time { return time.Unix(1765245600, 0) })
	if err := ws.Send(context.Background(), srv.URL, enc, map[string]any{"event": "message.incoming"}); err != nil {
		t.Fatal(err)
	}
	if got, want := hdr.Get("X-Webhook-Signature"), "sha256="+hmacSha256Hex("hmac-secret", body); got != want {
		t.Fatalf("v1 signature = %s, want %s (unchanged)", got, want)
	}
	if hdr.Get("X-Webhook-Timestamp") != "1765245600" {
		t.Fatalf("timestamp = %q", hdr.Get("X-Webhook-Timestamp"))
	}
	if got, want := hdr.Get("X-Webhook-Signature-V2"), "sha256="+hmacSha256Hex("hmac-secret", append([]byte("1765245600."), body...)); got != want {
		t.Fatalf("v2 signature = %s, want %s", got, want)
	}

	// Unsigned subscription: both signatures use the empty key.
	if err := ws.Send(context.Background(), srv.URL, "", map[string]any{"x": 1}); err != nil {
		t.Fatal(err)
	}
	if got, want := hdr.Get("X-Webhook-Signature-V2"), "sha256="+hmacSha256Hex("", append([]byte("1765245600."), body...)); got != want {
		t.Fatalf("empty-key v2 = %s, want %s", got, want)
	}
}

func TestSendWithRetryRefreshesTimestamp(t *testing.T) {
	var mu sync.Mutex
	var stamps []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		stamps = append(stamps, r.Header.Get("X-Webhook-Timestamp"))
		n := len(stamps)
		mu.Unlock()
		if n < 3 {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	ws, enc := newTestSender(t, 3)
	var tick int64 = 1765245600
	ws.SetTestClock(func() time.Time { return time.Unix(atomic.AddInt64(&tick, 7), 0) })
	if err := ws.sendWithRetry(context.Background(), srv.URL, enc, map[string]any{"k": 1}); err != nil {
		t.Fatal(err)
	}
	if len(stamps) != 3 || stamps[0] == stamps[1] || stamps[1] == stamps[2] {
		t.Fatalf("timestamps = %v, want a fresh value per attempt", stamps)
	}
}
