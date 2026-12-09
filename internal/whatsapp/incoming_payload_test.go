package whatsapp

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/binary/proto"
	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
)

// blockingDownloader blocks until its context is cancelled, proving the
// download deadline comes from the injected mediaTimeout.
type blockingDownloader struct {
	calls    int
	mu       sync.Mutex
	gotStart chan struct{}
}

func (b *blockingDownloader) DownloadAndStoreMedia(ctx context.Context, traceID, phoneNumber string, media DownloadableMessage, mediaType string) (string, error) {
	b.mu.Lock()
	b.calls++
	b.mu.Unlock()
	if b.gotStart != nil {
		b.gotStart <- struct{}{}
	}
	<-ctx.Done()
	return "", ctx.Err()
}
func contactCardEvent() *events.Message {
	return &events.Message{
		Info: types.MessageInfo{
			MessageSource: types.MessageSource{
				Sender: types.NewJID("6281", types.DefaultUserServer),
				Chat:   types.NewJID("6282", types.DefaultUserServer),
			},
			ID:        "msgid-1",
			Timestamp: time.Unix(1730000000, 0),
			PushName:  "Bob",
		},
		Message: &proto.Message{
			ContactMessage: &proto.ContactMessage{
				DisplayName: new("Alice"),
				Vcard:       new("BEGIN:VCARD\nEND:VCARD"),
			},
		},
	}
}

// TestBuildWebhookPayloadContactCard locks the direct-mode payload shape for a
// contact card — the case that previously diverged between direct and queue
// modes (queue mode had no ContactMessage branch at all).
func TestBuildWebhookPayloadContactCard(t *testing.T) {
	msg := contactCardEvent()
	payload := BuildWebhookPayload(msg, nil, "trace-1", "6282", nil, 5*time.Second)

	if payload["event"] != "message.incoming" {
		t.Fatalf("event = %v", payload["event"])
	}
	if payload["type"] != "contact" {
		t.Fatalf("type = %v, want contact", payload["type"])
	}
	if payload["display_name"] != "Alice" {
		t.Fatalf("display_name = %v, want Alice", payload["display_name"])
	}
	if payload["message_id"] != "msgid-1" {
		t.Fatalf("message_id = %v", payload["message_id"])
	}
	if _, hasMedia := payload["media"]; hasMedia {
		t.Fatal("contact card must not carry a media block")
	}

	// The payload must marshal cleanly for webhook delivery.
	if _, err := json.Marshal(payload); err != nil {
		t.Fatalf("payload not marshallable: %v", err)
	}
}

// TestBuildWebhookPayloadTextAndUnknown covers the text branch and the
// nil-Message early return (nil-message handling).
func TestBuildWebhookPayloadTextAndUnknown(t *testing.T) {
	msg := &events.Message{
		Info: types.MessageInfo{
			MessageSource: types.MessageSource{
				Sender: types.NewJID("6281", types.DefaultUserServer),
				Chat:   types.NewJID("6282", types.DefaultUserServer),
			},
			ID:        "id-2",
			Timestamp: time.Unix(1730000001, 0),
		},
		Message: &proto.Message{Conversation: new("hello")},
	}
	p := BuildWebhookPayload(msg, nil, "t", "6282", nil, 5*time.Second)
	if p["type"] != "text" || p["text"] != "hello" {
		t.Fatalf("text payload = %v/%v", p["type"], p["text"])
	}

	nilMsg := &events.Message{Info: msg.Info}
	np := BuildWebhookPayload(nilMsg, nil, "t", "6282", nil, 5*time.Second)
	if _, has := np["type"]; has {
		t.Fatal("nil Message must produce no type field")
	}
	if np["message_id"] != "id-2" {
		t.Fatalf("message_id = %v", np["message_id"])
	}
}

// TestBuildWebhookPayloadMediaFailureFields covers the media-error path: when
// the download fails, the media block still exists with the WhatsApp URL.
func TestBuildWebhookPayloadMediaFailureFields(t *testing.T) {
	msg := &events.Message{
		Info: types.MessageInfo{
			MessageSource: types.MessageSource{
				Sender: types.NewJID("6281", types.DefaultUserServer),
				Chat:   types.NewJID("6282", types.DefaultUserServer),
			},
			ID:        "id-3",
			Timestamp: time.Unix(1730000002, 0),
		},
		Message: &proto.Message{
			ImageMessage: &proto.ImageMessage{
				URL:      new("https://mmg.example/img.jpeg"),
				Mimetype: new("image/jpeg"),
			},
		},
	}
	// Blocking downloader + short timeout => download fails via ctx deadline.
	bd := &blockingDownloader{}
	start := time.Now()
	p := BuildWebhookPayload(msg, bd, "t", "6282", nil, 50*time.Millisecond)
	if time.Since(start) < 40*time.Millisecond {
		t.Fatal("media download returned before the injected timeout")
	}
	if p["type"] != "image" {
		t.Fatalf("type = %v", p["type"])
	}
	media, ok := p["media"].(map[string]interface{})
	if !ok {
		t.Fatalf("media block missing: %#v", p["media"])
	}
	if media["url"] != "https://mmg.example/img.jpeg" {
		t.Fatalf("fallback url = %v", media["url"])
	}
	if media["hosted"] != false || media["error"] != "download_failed" {
		t.Fatalf("hosted/error = %v/%v, want false/download_failed", media["hosted"], media["error"])
	}
}

// TestDownloadMediaTimeoutBoundsCancellation proves the injected timeout is
// the download deadline: a blocking downloader is released at ~that deadline.
func TestDownloadMediaTimeoutBoundsCancellation(t *testing.T) {
	bd := &blockingDownloader{gotStart: make(chan struct{}, 1)}
	start := time.Now()
	_, err := downloadMedia(bd, "t", "6282", &proto.ImageMessage{}, "image", 80*time.Millisecond)
	if err == nil {
		t.Fatal("expected ctx deadline error")
	}
	if !strings.Contains(err.Error(), "context deadline exceeded") {
		t.Fatalf("err = %v, want deadline exceeded", err)
	}
	elapsed := time.Since(start)
	if elapsed < 60*time.Millisecond || elapsed > 2*time.Second {
		t.Fatalf("download cancelled after %v, want ~80ms", elapsed)
	}
}

// TestDownloadMediaZeroTimeoutFallsBackTo5s: <= 0 keeps the historical default.
func TestDownloadMediaZeroTimeoutFallsBackTo5s(t *testing.T) {
	bd := &blockingDownloader{gotStart: make(chan struct{}, 1)}
	start := time.Now()
	// 0 must normalize to 5s; assert we are NOT cancelled early. The point is
	// that 0 did not mean "immediate".
	done := make(chan error, 1)
	go func() {
		_, err := downloadMedia(bd, "t", "6282", &proto.ImageMessage{}, "image", 0)
		done <- err
	}()
	<-bd.gotStart
	// Give the download 300ms; a zero-timeout bug would cancel immediately.
	select {
	case <-done:
		t.Fatal("download with 0 timeout finished early; 0 must fall back to 5s")
	case <-time.After(300 * time.Millisecond):
	}
	// Now wait for the real 5s fallback to fire (bounded by test timeout).
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "context deadline exceeded") {
			t.Fatalf("err = %v, want deadline exceeded after 5s fallback", err)
		}
	case <-time.After(7 * time.Second):
		t.Fatal("5s fallback deadline never fired")
	}
	if time.Since(start) < 4*time.Second {
		t.Fatalf("0 timeout cancelled at %v; want ~5s fallback", time.Since(start))
	}
}

// countingDownloader records calls and reports a hosted URL.
type countingDownloader struct {
	mu    sync.Mutex
	calls int
}

func (c *countingDownloader) DownloadAndStoreMedia(ctx context.Context, traceID, phoneNumber string, media DownloadableMessage, mediaType string) (string, error) {
	c.mu.Lock()
	c.calls++
	c.mu.Unlock()
	return "https://storage.example/m", nil
}

func selfClient() *whatsmeow.Client {
	own := types.NewADJID("6281200000001", 0, 7)
	return &whatsmeow.Client{Store: &store.Device{ID: &own, LID: types.NewJID("99887766", types.HiddenUserServer)}}
}

func fromMeEvent(m *proto.Message) *events.Message {
	return &events.Message{
		Info: types.MessageInfo{
			MessageSource: types.MessageSource{
				// Own LID sender, customer PN chat: the case where
				// ConvertJIDToNonADLID would return the customer.
				Sender:   types.NewADJID("99887766", 0, 7).ToNonAD(),
				Chat:     types.NewJID("6281300000821", types.DefaultUserServer),
				IsFromMe: true,
			},
			ID:        "own-1",
			Timestamp: time.Unix(1765245600, 0),
		},
		Message: m,
	}
}

func TestBuildWebhookPayloadFromMe(t *testing.T) {
	msg := fromMeEvent(&proto.Message{Conversation: new("Stoknya ada kak")})
	msg.Info.Sender = types.NewJID("99887766", types.HiddenUserServer)
	cd := &countingDownloader{}
	p := BuildWebhookPayload(msg, cd, "t", "6281200000001", selfClient(), time.Second)

	want := map[string]interface{}{
		"event":              "message.from_me",
		"from_me":            true,
		"from":               "6281200000001@s.whatsapp.net",
		"addressing_mode":    "pn",
		"chat":               "6281300000821@s.whatsapp.net",
		"to":                 "6281300000821@s.whatsapp.net",
		"to_addressing_mode": "pn",
		"type":               "text",
		"text":               "Stoknya ada kak",
	}
	for k, v := range want {
		if p[k] != v {
			t.Errorf("%s = %v, want %v", k, p[k], v)
		}
	}
	if cd.calls != 0 {
		t.Fatalf("downloader called %d times, want 0", cd.calls)
	}

	// Group chat: no `to`.
	g := fromMeEvent(&proto.Message{Conversation: new("hi")})
	g.Info.Chat = types.NewJID("1203630", types.GroupServer)
	g.Info.IsGroup = true
	if _, has := BuildWebhookPayload(g, cd, "t", "x", selfClient(), time.Second)["to"]; has {
		t.Fatal("group from-me payload must not carry `to`")
	}
	// Status broadcast: no `to`.
	s := fromMeEvent(&proto.Message{Conversation: new("hi")})
	s.Info.Chat = types.StatusBroadcastJID
	if _, has := BuildWebhookPayload(s, cd, "t", "x", selfClient(), time.Second)["to"]; has {
		t.Fatal("status from-me payload must not carry `to`")
	}

	// Incoming payloads carry no from_me key.
	in := BuildWebhookPayload(contactCardEvent(), nil, "t", "x", nil, time.Second)
	if _, has := in["from_me"]; has {
		t.Fatal("incoming payload must not carry from_me")
	}
}

func TestBuildWebhookPayloadFromMeMediaHasNoURL(t *testing.T) {
	msg := fromMeEvent(&proto.Message{ImageMessage: &proto.ImageMessage{
		URL: new("https://mmg.example/img"), Mimetype: new("image/jpeg"), FileLength: new(uint64(10)),
	}})
	cd := &countingDownloader{}
	p := BuildWebhookPayload(msg, cd, "t", "x", selfClient(), time.Second)
	media, ok := p["media"].(map[string]interface{})
	if !ok {
		t.Fatalf("media missing: %#v", p["media"])
	}
	if _, has := media["url"]; has {
		t.Fatalf("from-me media must not carry url: %v", media["url"])
	}
	if media["hosted"] != false {
		t.Fatalf("hosted = %v, want false", media["hosted"])
	}
	if cd.calls != 0 {
		t.Fatalf("downloader called %d times, want 0", cd.calls)
	}
}

func TestIsUserContent(t *testing.T) {
	yes := []*proto.Message{
		{Conversation: new("x")},
		{ExtendedTextMessage: &proto.ExtendedTextMessage{}},
		{ImageMessage: &proto.ImageMessage{}},
		{VideoMessage: &proto.VideoMessage{}},
		{AudioMessage: &proto.AudioMessage{}},
		{DocumentMessage: &proto.DocumentMessage{}},
		{StickerMessage: &proto.StickerMessage{}},
		{ContactMessage: &proto.ContactMessage{}},
		{LocationMessage: &proto.LocationMessage{}},
		{PollCreationMessage: &proto.PollCreationMessage{}},
	}
	for i, m := range yes {
		if !IsUserContent(m) {
			t.Errorf("case %d: IsUserContent = false, want true", i)
		}
	}
	no := []*proto.Message{
		nil,
		{},
		{ReactionMessage: &proto.ReactionMessage{}},
		{ProtocolMessage: &proto.ProtocolMessage{}},
	}
	for i, m := range no {
		if IsUserContent(m) {
			t.Errorf("case %d: IsUserContent = true, want false", i)
		}
	}
}

func TestBuildMediaInfoHostedAndError(t *testing.T) {
	const wa = "https://mmg.example/enc"
	cases := []struct {
		name       string
		storage    string
		err        error
		wantHosted bool
		wantError  string
	}{
		{"success", "https://storage.example/m", nil, true, ""},
		{"too large", "", ErrMediaTooLarge, false, "too_large"},
		{"unsupported", "", ErrMediaUnsupportedType, false, "unsupported_type"},
		{"generic", "", errors.New("boom"), false, "download_failed"},
		{"downloads disabled", "", nil, false, ""},
	}
	for _, tc := range cases {
		for _, fallback := range []bool{true, false} {
			info := buildImageMediaInfo(&proto.ImageMessage{Mimetype: new("Image/JPEG")}, tc.storage, wa, tc.err, fallback)
			if info["hosted"] != tc.wantHosted {
				t.Errorf("%s/fallback=%v: hosted = %v", tc.name, fallback, info["hosted"])
			}
			gotErr, hasErr := info["error"]
			if tc.wantError == "" && hasErr || tc.wantError != "" && gotErr != tc.wantError {
				t.Errorf("%s/fallback=%v: error = %v, want %q", tc.name, fallback, gotErr, tc.wantError)
			}
			url, hasURL := info["url"]
			switch {
			case tc.wantHosted && url != tc.storage:
				t.Errorf("%s: url = %v, want storage", tc.name, url)
			case !tc.wantHosted && fallback && url != wa:
				t.Errorf("%s/fallback: url = %v, want WhatsApp URL", tc.name, url)
			case !tc.wantHosted && !fallback && hasURL:
				t.Errorf("%s/no fallback: url present: %v", tc.name, url)
			}
			if info["mime_type"] != "image/jpeg" {
				t.Errorf("mime_type = %v, want normalized", info["mime_type"])
			}
		}
	}
}

func TestBuildWebhookPayloadHonorsFallbackFlag(t *testing.T) {
	msg := &events.Message{
		Info: types.MessageInfo{
			MessageSource: types.MessageSource{
				Sender: types.NewJID("6281", types.DefaultUserServer),
				Chat:   types.NewJID("6282", types.DefaultUserServer),
			},
			ID: "id-fb",
		},
		Message: &proto.Message{AudioMessage: &proto.AudioMessage{
			URL: new("https://mmg.example/a"), Mimetype: new("audio/ogg; codecs=opus"),
		}},
	}
	d := &failingNoFallback{}
	p := BuildWebhookPayload(msg, d, "t", "6282", nil, time.Second)
	media := p["media"].(map[string]interface{})
	if _, has := media["url"]; has {
		t.Fatalf("url present with fallback off: %v", media["url"])
	}
	if media["mime_type"] != "audio/ogg" || media["hosted"] != false || media["error"] != "download_failed" {
		t.Fatalf("media = %v", media)
	}
}

type failingNoFallback struct{}

func (failingNoFallback) DownloadAndStoreMedia(ctx context.Context, traceID, phoneNumber string, media DownloadableMessage, mediaType string) (string, error) {
	return "", errors.New("cdn down")
}
func (failingNoFallback) FallbackToWhatsAppURL() bool { return false }

func incomingWith(m *proto.Message) *events.Message {
	return &events.Message{
		Info: types.MessageInfo{
			MessageSource: types.MessageSource{
				Sender: types.NewJID("6281300000821", types.DefaultUserServer),
				Chat:   types.NewJID("6281300000821", types.DefaultUserServer),
			},
			ID:        "in-1",
			Timestamp: time.Unix(1765245600, 0),
		},
		Message: m,
	}
}

func TestBuildWebhookPayloadReplyTo(t *testing.T) {
	long := strings.Repeat("é", 250)
	cases := []struct {
		name string
		msg  *proto.Message
		want map[string]interface{} // nil: no reply_to
	}{
		{"text reply", &proto.Message{ExtendedTextMessage: &proto.ExtendedTextMessage{
			Text: new("yang ini berapa?"),
			ContextInfo: &proto.ContextInfo{
				StanzaID:      new("Q1"),
				Participant:   new("6281200000001:7@s.whatsapp.net"),
				QuotedMessage: &proto.Message{Conversation: new("Stok ready")},
			},
		}}, map[string]interface{}{"id": "Q1", "sender": "6281200000001@s.whatsapp.net", "from_me": true, "text": "Stok ready"}},
		{"captioned media reply", &proto.Message{ImageMessage: &proto.ImageMessage{
			ContextInfo: &proto.ContextInfo{
				StanzaID:      new("Q2"),
				Participant:   new("6281300000821@s.whatsapp.net"),
				QuotedMessage: &proto.Message{VideoMessage: &proto.VideoMessage{Caption: new("promo")}},
			},
		}}, map[string]interface{}{"id": "Q2", "sender": "6281300000821@s.whatsapp.net", "from_me": false, "text": "promo"}},
		{"no context", &proto.Message{Conversation: new("hi")}, nil},
		{"empty stanza id", &proto.Message{ExtendedTextMessage: &proto.ExtendedTextMessage{
			Text: new("x"), ContextInfo: &proto.ContextInfo{StanzaID: new("")},
		}}, nil},
		{"long multibyte quote", &proto.Message{ExtendedTextMessage: &proto.ExtendedTextMessage{
			Text: new("x"),
			ContextInfo: &proto.ContextInfo{
				StanzaID:      new("Q3"),
				QuotedMessage: &proto.Message{Conversation: new(long)},
			},
		}}, map[string]interface{}{"id": "Q3", "from_me": false, "text": strings.Repeat("é", 200)}},
		{"own LID participant", &proto.Message{ExtendedTextMessage: &proto.ExtendedTextMessage{
			Text: new("x"),
			ContextInfo: &proto.ContextInfo{
				StanzaID:    new("Q4"),
				Participant: new("99887766@lid"),
			},
		}}, map[string]interface{}{"id": "Q4", "sender": "99887766@lid", "from_me": true}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ev := incomingWith(tc.msg)
			p := BuildWebhookPayload(ev, nil, "t", "x", selfClient(), time.Second)
			got, has := p["reply_to"].(map[string]interface{})
			if tc.want == nil {
				if _, present := p["reply_to"]; present {
					t.Fatalf("reply_to = %v, want absent", p["reply_to"])
				}
				if im := toIncomingMessage(ev, selfClient()); im.ReplyTo != nil {
					t.Fatalf("buffer reply_to = %+v, want nil", im.ReplyTo)
				}
				return
			}
			if !has || len(got) != len(tc.want) {
				t.Fatalf("reply_to = %v, want %v", p["reply_to"], tc.want)
			}
			for k, v := range tc.want {
				if got[k] != v {
					t.Errorf("reply_to.%s = %v, want %v", k, got[k], v)
				}
			}
			im := toIncomingMessage(ev, selfClient())
			if im.ReplyTo == nil || im.ReplyTo.ID != tc.want["id"] || im.ReplyTo.FromMe != tc.want["from_me"] {
				t.Fatalf("buffer reply_to = %+v", im.ReplyTo)
			}
		})
	}
}

func reactionTo(targetID string, keyFromMe bool, participant string) *proto.Message {
	key := &waCommon.MessageKey{ID: new(targetID), FromMe: new(keyFromMe)}
	if participant != "" {
		key.Participant = new(participant)
	}
	return &proto.Message{ReactionMessage: &proto.ReactionMessage{Text: new("👍"), Key: key}}
}

func TestBuildWebhookPayloadReaction(t *testing.T) {
	cases := []struct {
		name string
		ev   *events.Message
		want bool
	}{
		// Customer reacts in a DM to a message the account sent: from the
		// reactor's view the target is not theirs (FromMe false).
		{"customer reacts to account message", incomingWith(reactionTo("T1", false, "")), true},
		// Customer reacts to their own message (FromMe true from their view).
		{"customer reacts to own message", incomingWith(reactionTo("T2", true, "")), false},
		{"group reaction to account message", incomingWith(reactionTo("T3", false, "6281200000001@s.whatsapp.net")), true},
		{"group reaction to third party", incomingWith(reactionTo("T4", false, "6289999@s.whatsapp.net")), false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := BuildWebhookPayload(tc.ev, nil, "t", "x", selfClient(), time.Second)
			if p["type"] != "reaction" {
				t.Fatalf("type = %v", p["type"])
			}
			r := p["reaction"].(map[string]interface{})
			if r["emoji"] != "👍" || r["target_id"] == "" || r["target_from_me"] != tc.want {
				t.Fatalf("reaction = %v, want target_from_me %v", r, tc.want)
			}
			im := toIncomingMessage(tc.ev, selfClient())
			if im.Type != "reaction" || im.Reaction == nil || im.Reaction.TargetFromMe != tc.want {
				t.Fatalf("buffer = %+v", im)
			}
		})
	}
}

func TestBuildWebhookPayloadRevoke(t *testing.T) {
	ev := incomingWith(&proto.Message{ProtocolMessage: &proto.ProtocolMessage{
		Type: proto.ProtocolMessage_REVOKE.Enum(), Key: &waCommon.MessageKey{ID: new("T9")},
	}})
	p := BuildWebhookPayload(ev, nil, "t", "x", nil, time.Second)
	if p["type"] != "revoke" || p["target_id"] != "T9" {
		t.Fatalf("payload = %v", p)
	}
	if im := toIncomingMessage(ev, nil); im.Type != "revoke" || im.TargetID != "T9" {
		t.Fatalf("buffer = %+v", im)
	}
}

func TestBuildWebhookPayloadEdit(t *testing.T) {
	ev := incomingWith(&proto.Message{ProtocolMessage: &proto.ProtocolMessage{
		Type:          proto.ProtocolMessage_MESSAGE_EDIT.Enum(),
		Key:           &waCommon.MessageKey{ID: new("T8")},
		EditedMessage: &proto.Message{ImageMessage: &proto.ImageMessage{Caption: new("new caption")}},
	}})
	p := BuildWebhookPayload(ev, nil, "t", "x", nil, time.Second)
	if p["type"] != "edit" || p["target_id"] != "T8" || p["text"] != "new caption" {
		t.Fatalf("payload = %v", p)
	}
	if _, has := p["media"]; has {
		t.Fatal("edit must not carry media")
	}
}

func TestBuildWebhookPayloadUnknownHasRawType(t *testing.T) {
	ev := incomingWith(&proto.Message{
		LiveLocationMessage: &proto.LiveLocationMessage{},
		MessageContextInfo:  &proto.MessageContextInfo{},
	})
	p := BuildWebhookPayload(ev, nil, "t", "x", nil, time.Second)
	if p["type"] != "unknown" || p["raw_type"] != "liveLocationMessage" {
		t.Fatalf("payload = %v", p)
	}
	if im := toIncomingMessage(ev, nil); im.RawType != "liveLocationMessage" {
		t.Fatalf("buffer raw_type = %q", im.RawType)
	}
}

func TestClassifyNonContentDropsProtocol(t *testing.T) {
	drops := []*proto.Message{
		{ProtocolMessage: &proto.ProtocolMessage{Type: proto.ProtocolMessage_EPHEMERAL_SETTING.Enum()}},
		{ProtocolMessage: &proto.ProtocolMessage{Type: proto.ProtocolMessage_APP_STATE_SYNC_KEY_SHARE.Enum()}},
		{ProtocolMessage: &proto.ProtocolMessage{Type: proto.ProtocolMessage_HISTORY_SYNC_NOTIFICATION.Enum()}},
		{ProtocolMessage: &proto.ProtocolMessage{Type: proto.ProtocolMessage_REVOKE.Enum()}}, // no key id
		{SenderKeyDistributionMessage: &proto.SenderKeyDistributionMessage{GroupID: new("g")}},
		{MessageContextInfo: &proto.MessageContextInfo{}},
	}
	for i, m := range drops {
		if _, drop := ClassifyNonContent(m); !drop {
			t.Errorf("case %d: drop = false, want true", i)
		}
	}
	keeps := []*proto.Message{
		nil,
		{Conversation: new("x")},
		{Conversation: new("x"), SenderKeyDistributionMessage: &proto.SenderKeyDistributionMessage{}},
		{LiveLocationMessage: &proto.LiveLocationMessage{}},
		reactionTo("T", false, ""),
	}
	for i, m := range keeps {
		if _, drop := ClassifyNonContent(m); drop {
			t.Errorf("keep case %d: drop = true", i)
		}
	}
}
