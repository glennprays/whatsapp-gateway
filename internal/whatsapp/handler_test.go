package whatsapp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	customLog "github.com/glennprays/log"
	waDomain "github.com/glennprays/whatsapp-gateway/domain/whatsapp"
	"github.com/glennprays/whatsapp-gateway/pkg/netpolicy"
	"go.mau.fi/whatsmeow"
	waProto "go.mau.fi/whatsmeow/binary/proto"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
)

// mockSessionRepo captures the last UpsertSessionStatus call. The webhook
// methods are unused by the lifecycle-event paths under test.
type mockSessionRepo struct {
	called bool
	phone  string
	state  string
	reason string
	banExp *time.Time
	subs   []waDomain.WebhookSubscription
}

func (m *mockSessionRepo) SetWebhook(ctx context.Context, jid, url, secret string) error { return nil }
func (m *mockSessionRepo) GetWebhook(ctx context.Context, jid string) (*waDomain.Webhook, error) {
	return nil, nil
}
func (m *mockSessionRepo) GetWebhookByPhone(ctx context.Context, phone string) (*waDomain.Webhook, string, error) {
	return nil, "", nil
}
func (m *mockSessionRepo) DeleteWebhook(ctx context.Context, jid string) error { return nil }
func (m *mockSessionRepo) SetWebhookSubscription(ctx context.Context, jid, url, hmacSecret, events string) error {
	return nil
}
func (m *mockSessionRepo) GetWebhookSubscriptions(ctx context.Context, jid string) ([]waDomain.WebhookSubscription, error) {
	return m.subs, nil
}
func (m *mockSessionRepo) DeleteWebhookSubscription(ctx context.Context, jid, url string) error {
	return nil
}
func (m *mockSessionRepo) DeleteAllWebhookSubscriptions(ctx context.Context, jid string) error {
	return nil
}
func (m *mockSessionRepo) UpsertSessionStatus(ctx context.Context, phone, state, reason string, banExpiresAt *time.Time) error {
	m.called, m.phone, m.state, m.reason, m.banExp = true, phone, state, reason, banExpiresAt
	return nil
}
func (m *mockSessionRepo) ListSessionStatuses(ctx context.Context) (map[string]waDomain.SessionStatus, error) {
	return nil, nil
}
func (m *mockSessionRepo) GetSessionStatus(ctx context.Context, phone string) (*waDomain.SessionStatus, error) {
	return nil, nil
}

func newTestLogger(t *testing.T) *customLog.Logger {
	t.Helper()
	l, err := customLog.New(customLog.Config{
		Service: "test", Env: "development", Level: customLog.InfoLevel, Output: customLog.OutputStdout,
	})
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func TestHandleEventSessionStatus(t *testing.T) {
	const phone = "628999"

	tests := []struct {
		name          string
		evt           any
		wantState     string
		wantEvicted   bool
		wantBanFuture bool
	}{
		{"logged_out_stream", &events.LoggedOut{OnConnect: false}, "logged_out", true, false},
		{"logged_out_connect", &events.LoggedOut{OnConnect: true, Reason: events.ConnectFailureLoggedOut}, "logged_out", true, false},
		{"temporary_ban", &events.TemporaryBan{Code: events.TempBanSentToTooManyPeople, Expire: time.Hour}, "banned", true, true},
		{"connect_failure_loggedout", &events.ConnectFailure{Reason: events.ConnectFailureLoggedOut}, "logged_out", true, false},
		{"connect_failure_transient", &events.ConnectFailure{Reason: events.ConnectFailureServiceUnavailable}, "disconnected", false, false},
		{"stream_replaced", &events.StreamReplaced{}, "disconnected", true, false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			repo := &mockSessionRepo{}
			h := NewHandler(repo, nil, nil, newTestLogger(t), nil, 1, 5*time.Second, nil)

			// Seed a live in-memory client so eviction is observable.
			clients.Set(phone, &whatsmeow.Client{})
			t.Cleanup(func() { clients.Delete(phone) })

			h.HandleEvent(phone, tc.evt)

			if !repo.called {
				t.Fatalf("UpsertSessionStatus was not called")
			}
			if repo.state != tc.wantState {
				t.Fatalf("state = %q, want %q", repo.state, tc.wantState)
			}
			if repo.phone != phone {
				t.Fatalf("phone = %q, want %q", repo.phone, phone)
			}
			if tc.wantBanFuture {
				if repo.banExp == nil || !repo.banExp.After(time.Now()) {
					t.Fatalf("ban_expires_at = %v, want a future time", repo.banExp)
				}
			} else if repo.banExp != nil {
				t.Fatalf("ban_expires_at = %v, want nil", repo.banExp)
			}

			evicted := clients.Get(phone) == nil
			if evicted != tc.wantEvicted {
				t.Fatalf("evicted = %v, want %v", evicted, tc.wantEvicted)
			}
		})
	}
}

// fromMeHandlerSetup registers a live client for phone and returns a handler
// whose sender points at a counting httptest server.
func fromMeHandlerSetup(t *testing.T, phone string, subs []waDomain.WebhookSubscription, policy *netpolicy.Policy) (Handler, *int32) {
	t.Helper()
	var hits int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)
	for i := range subs {
		if subs[i].Url == "" {
			subs[i].Url = srv.URL
		}
	}
	own := types.NewJID(phone, types.DefaultUserServer)
	clients.Set(phone, &whatsmeow.Client{Store: &store.Device{ID: &own}})
	t.Cleanup(func() { clients.Delete(phone) })
	sender, _ := newTestSender(t, 0)
	repo := &mockSessionRepo{subs: subs}
	return NewHandler(repo, sender, nil, newTestLogger(t), nil, 4, time.Second, policy), &hits
}

func ownTextEvent(phone string, m *waProto.Message) *events.Message {
	return &events.Message{
		Info: types.MessageInfo{
			MessageSource: types.MessageSource{
				Sender:   types.NewJID(phone, types.DefaultUserServer),
				Chat:     types.NewJID("6281300000821", types.DefaultUserServer),
				IsFromMe: true,
			},
			ID:        "own-1",
			Timestamp: time.Unix(1765245600, 0),
		},
		Message: m,
	}
}

func TestHandleEventFromMeSkippedWithoutOptIn(t *testing.T) {
	const phone = "628100000001"
	h, hits := fromMeHandlerSetup(t, phone, []waDomain.WebhookSubscription{{Events: ""}}, nil)
	h.HandleEvent(phone, ownTextEvent(phone, &waProto.Message{Conversation: new("hello")}))
	time.Sleep(200 * time.Millisecond)
	if n := atomic.LoadInt32(hits); n != 0 {
		t.Fatalf("receiver got %d requests, want 0", n)
	}
	if got := h.GetIncomingMessages(phone, 10); len(got) != 0 {
		t.Fatalf("buffer holds %d messages, want 0", len(got))
	}
}

func TestHandleEventFromMeProtocolMessageIgnored(t *testing.T) {
	const phone = "628100000002"
	h, hits := fromMeHandlerSetup(t, phone, []waDomain.WebhookSubscription{{Events: "message.from_me"}}, nil)
	h.HandleEvent(phone, ownTextEvent(phone, &waProto.Message{ReactionMessage: &waProto.ReactionMessage{Text: new("x")}}))
	time.Sleep(200 * time.Millisecond)
	if n := atomic.LoadInt32(hits); n != 0 {
		t.Fatalf("receiver got %d requests, want 0", n)
	}
	if got := h.GetIncomingMessages(phone, 10); len(got) != 0 {
		t.Fatalf("buffer holds %d messages, want 0", len(got))
	}
}

func TestHandleEventFromMeDeliveredToOptedInSubscription(t *testing.T) {
	const phone = "628100000003"
	p, err := netpolicy.Parse("127.0.0.0/8")
	if err != nil {
		t.Fatal(err)
	}
	var got atomic.Value
	var hits int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		got.Store(body)
		atomic.AddInt32(&hits, 1)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	h, _ := fromMeHandlerSetup(t, phone, []waDomain.WebhookSubscription{
		{Url: srv.URL, Events: "message.from_me"},
		{Url: srv.URL + "/all", Events: ""},
	}, p)
	h.HandleEvent(phone, ownTextEvent(phone, &waProto.Message{Conversation: new("hello")}))

	deadline := time.Now().Add(3 * time.Second)
	for atomic.LoadInt32(&hits) == 0 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	time.Sleep(100 * time.Millisecond)
	if n := atomic.LoadInt32(&hits); n != 1 {
		t.Fatalf("receiver got %d requests, want 1", n)
	}
	body := got.Load().(map[string]any)
	if body["event"] != "message.from_me" || body["from_me"] != true {
		t.Fatalf("body = %v", body)
	}
	if got := h.GetIncomingMessages(phone, 10); len(got) != 0 {
		t.Fatalf("buffer holds %d messages, want 0", len(got))
	}
}

func TestHandleEventProtocolMessageNotBuffered(t *testing.T) {
	const phone = "628100000004"
	h, hits := fromMeHandlerSetup(t, phone, []waDomain.WebhookSubscription{{Events: ""}}, nil)
	ev := ownTextEvent(phone, &waProto.Message{ProtocolMessage: &waProto.ProtocolMessage{
		Type: waProto.ProtocolMessage_EPHEMERAL_SETTING.Enum(),
	}})
	ev.Info.IsFromMe = false
	ev.Info.Sender = types.NewJID("6281300000821", types.DefaultUserServer)
	h.HandleEvent(phone, ev)
	time.Sleep(200 * time.Millisecond)
	if n := atomic.LoadInt32(hits); n != 0 {
		t.Fatalf("receiver got %d requests, want 0", n)
	}
	if got := h.GetIncomingMessages(phone, 10); len(got) != 0 {
		t.Fatalf("buffer holds %d messages, want 0", len(got))
	}

	// A plain incoming text still lands in the buffer.
	ev2 := ownTextEvent(phone, &waProto.Message{Conversation: new("hi")})
	ev2.Info.IsFromMe = false
	h.HandleEvent(phone, ev2)
	if got := h.GetIncomingMessages(phone, 10); len(got) != 1 {
		t.Fatalf("buffer holds %d messages, want 1", len(got))
	}
}
