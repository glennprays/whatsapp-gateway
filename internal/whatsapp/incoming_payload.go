package whatsapp

import (
	"context"
	"errors"
	"time"

	domainQueue "github.com/glennprays/whatsapp-gateway/domain/queue"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/binary/proto"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
)

// IncomingEventName is the webhook event a whatsmeow message maps to:
// message.from_me for messages the account sent from another linked device,
// message.incoming otherwise.
func IncomingEventName(msg *events.Message) string {
	if msg.Info.IsFromMe {
		return string(domainQueue.EventMessageFromMe)
	}
	return string(domainQueue.EventMessageIncoming)
}

// IsUserContent reports whether m carries one of the content types the
// payload builder emits (text, media, contact, location, poll). Reactions,
// edits, deletions and protocol traffic are not user content.
func IsUserContent(m *proto.Message) bool {
	if m == nil {
		return false
	}
	return m.Conversation != nil || m.ExtendedTextMessage != nil ||
		m.ImageMessage != nil || m.VideoMessage != nil || m.AudioMessage != nil ||
		m.DocumentMessage != nil || m.StickerMessage != nil || m.ContactMessage != nil ||
		m.LocationMessage != nil || m.PollCreationMessage != nil
}

// contextInfoOf returns the ContextInfo of whichever content carries one.
func contextInfoOf(m *proto.Message) *proto.ContextInfo {
	if m == nil {
		return nil
	}
	for _, ci := range []*proto.ContextInfo{
		m.GetExtendedTextMessage().GetContextInfo(),
		m.GetImageMessage().GetContextInfo(),
		m.GetVideoMessage().GetContextInfo(),
		m.GetAudioMessage().GetContextInfo(),
		m.GetDocumentMessage().GetContextInfo(),
		m.GetStickerMessage().GetContextInfo(),
		m.GetContactMessage().GetContextInfo(),
		m.GetLocationMessage().GetContextInfo(),
		m.GetPollCreationMessage().GetContextInfo(),
	} {
		if ci != nil {
			return ci
		}
	}
	return nil
}

// textOf returns the text or caption of m, "" when it has neither.
func textOf(m *proto.Message) string {
	if m == nil {
		return ""
	}
	for _, t := range []string{
		m.GetConversation(),
		m.GetExtendedTextMessage().GetText(),
		m.GetImageMessage().GetCaption(),
		m.GetVideoMessage().GetCaption(),
		m.GetDocumentMessage().GetCaption(),
	} {
		if t != "" {
			return t
		}
	}
	return ""
}

const replyTextMaxRunes = 200

// buildReplyTo extracts the quoted-message reference; nil when nothing is
// quoted. sender is reported as WhatsApp gave it (PN or LID), without device.
func buildReplyTo(ci *proto.ContextInfo, client *whatsmeow.Client) *IncomingReplyTo {
	if ci.GetStanzaID() == "" {
		return nil
	}
	r := &IncomingReplyTo{ID: ci.GetStanzaID()}
	if part := ci.GetParticipant(); part != "" {
		if jid, err := types.ParseJID(part); err == nil {
			jid = jid.ToNonAD()
			r.Sender = jid.String()
			r.FromMe = isSelfJID(client, jid)
		}
	}
	text := []rune(textOf(ci.GetQuotedMessage()))
	if len(text) > replyTextMaxRunes {
		text = text[:replyTextMaxRunes]
	}
	r.Text = string(text)
	return r
}

// replyToMap renders reply_to for the map-shaped webhook payload.
func replyToMap(r *IncomingReplyTo) map[string]interface{} {
	m := map[string]interface{}{"id": r.ID, "from_me": r.FromMe}
	if r.Sender != "" {
		m["sender"] = r.Sender
	}
	if r.Text != "" {
		m["text"] = r.Text
	}
	return m
}

// ownAddress returns the account's own phone-number JID for a from-me message.
// ConvertJIDToNonADLID is not usable here: for an own @lid sender it falls back
// to the chat JID, which is the other party.
func ownAddress(msg *events.Message, client *whatsmeow.Client) (string, string) {
	if client != nil && client.Store != nil && client.Store.ID != nil {
		return client.Store.ID.ToNonAD().String(), "pn"
	}
	if msg.Info.Sender.Server == types.DefaultUserServer {
		return msg.Info.Sender.ToNonAD().String(), "pn"
	}
	if msg.Info.SenderAlt.Server == types.DefaultUserServer {
		return msg.Info.SenderAlt.ToNonAD().String(), "pn"
	}
	return msg.Info.Sender.ToNonAD().String(), "lid"
}

// BuildWebhookPayload is the single incoming-message webhook builder shared by
// direct mode (handler.deliverWebhook) and queue mode
// (queue/handlers.IncomingEventHandler). Both modes must emit byte-identical
// payloads for the same event; this function is the authority on the shape,
// including ContactMessage handling, media error fields, nil-message handling
// and JID resolution.
//
// Media is downloaded at most once per event (per call), before any
// subscription fan-out. Each download runs on its own context bounded by
// mediaTimeout (callers pass the configured INCOMING_MEDIA_DOWNLOAD_TIMEOUT_
// SECONDS; <= 0 is normalized to 5s upstream).
func BuildWebhookPayload(msg *events.Message, mediaDownloader MediaDownloader, traceID string, phoneNumber string, client *whatsmeow.Client, mediaTimeout time.Duration) map[string]interface{} {
	fromMe := msg.Info.IsFromMe
	var from, addrMode string
	if fromMe {
		from, addrMode = ownAddress(msg, client)
	} else {
		from, addrMode = ConvertJIDToNonADLID(msg.Info.Sender, msg.Info.SenderAlt, msg.Info.Chat, client)
	}
	payload := map[string]interface{}{
		"event":           IncomingEventName(msg),
		"message_id":      msg.Info.ID,
		"timestamp":       msg.Info.Timestamp.Unix(),
		"from":            from,
		"addressing_mode": addrMode,
		"chat":            msg.Info.Chat.String(),
		"is_group":        msg.Info.IsGroup,
		"push_name":       msg.Info.PushName,
	}
	if fromMe {
		payload["from_me"] = true
		if !msg.Info.IsGroup && (msg.Info.Chat.Server == types.DefaultUserServer || msg.Info.Chat.Server == types.HiddenUserServer) {
			to, toMode := ConvertJIDToNonADLID(msg.Info.Chat, msg.Info.RecipientAlt, types.JID{}, client)
			payload["to"] = to
			payload["to_addressing_mode"] = toMode
		}
		// Own media is never downloaded: the owner already has the file.
		mediaDownloader = nil
	}
	fallback := fallbackEnabled(mediaDownloader)

	// Extract message content based on type
	if msg.Message == nil {
		return payload
	}

	// Extract media URLs
	var mediaInfo map[string]interface{}

	switch {
	case msg.Message.Conversation != nil:
		payload["type"] = "text"
		payload["text"] = *msg.Message.Conversation

	case msg.Message.ExtendedTextMessage != nil:
		payload["type"] = "text"
		payload["text"] = *msg.Message.ExtendedTextMessage.Text

	case msg.Message.ImageMessage != nil:
		payload["type"] = "image"
		whatsappURL := msg.Message.ImageMessage.GetURL()
		storageURL, err := downloadMedia(mediaDownloader, traceID, phoneNumber, msg.Message.ImageMessage, "image", mediaTimeout)
		mediaInfo = buildImageMediaInfo(msg.Message.ImageMessage, storageURL, whatsappURL, err, fallback)

	case msg.Message.VideoMessage != nil:
		payload["type"] = "video"
		whatsappURL := msg.Message.VideoMessage.GetURL()
		storageURL, err := downloadMedia(mediaDownloader, traceID, phoneNumber, msg.Message.VideoMessage, "video", mediaTimeout)
		mediaInfo = buildVideoMediaInfo(msg.Message.VideoMessage, storageURL, whatsappURL, err, fallback)

	case msg.Message.AudioMessage != nil:
		payload["type"] = "audio"
		whatsappURL := msg.Message.AudioMessage.GetURL()
		storageURL, err := downloadMedia(mediaDownloader, traceID, phoneNumber, msg.Message.AudioMessage, "audio", mediaTimeout)
		mediaInfo = buildAudioMediaInfo(msg.Message.AudioMessage, storageURL, whatsappURL, err, fallback)

	case msg.Message.DocumentMessage != nil:
		payload["type"] = "document"
		whatsappURL := msg.Message.DocumentMessage.GetURL()
		storageURL, err := downloadMedia(mediaDownloader, traceID, phoneNumber, msg.Message.DocumentMessage, "document", mediaTimeout)
		mediaInfo = buildDocumentMediaInfo(msg.Message.DocumentMessage, storageURL, whatsappURL, err, fallback)

	case msg.Message.StickerMessage != nil:
		payload["type"] = "sticker"
		whatsappURL := msg.Message.StickerMessage.GetURL()
		storageURL, err := downloadMedia(mediaDownloader, traceID, phoneNumber, msg.Message.StickerMessage, "sticker", mediaTimeout)
		mediaInfo = buildStickerMediaInfo(msg.Message.StickerMessage, storageURL, whatsappURL, err, fallback)

	case msg.Message.ContactMessage != nil:
		payload["type"] = "contact"
		if msg.Message.ContactMessage.DisplayName != nil {
			payload["display_name"] = *msg.Message.ContactMessage.DisplayName
		}

	case msg.Message.LocationMessage != nil:
		payload["type"] = "location"
		if msg.Message.LocationMessage.DegreesLatitude != nil {
			payload["latitude"] = *msg.Message.LocationMessage.DegreesLatitude
		}
		if msg.Message.LocationMessage.DegreesLongitude != nil {
			payload["longitude"] = *msg.Message.LocationMessage.DegreesLongitude
		}
		if name := msg.Message.LocationMessage.GetName(); name != "" {
			payload["name"] = name
		}
		if addr := msg.Message.LocationMessage.GetAddress(); addr != "" {
			payload["address"] = addr
		}

	case msg.Message.PollCreationMessage != nil:
		payload["type"] = "poll"
		payload["question"] = msg.Message.PollCreationMessage.GetName()
		var opts []string
		for _, o := range msg.Message.PollCreationMessage.GetOptions() {
			opts = append(opts, o.GetOptionName())
		}
		payload["options"] = opts
		payload["selectable_count"] = msg.Message.PollCreationMessage.GetSelectableOptionsCount()

	default:
		payload["type"] = "unknown"
	}

	if r := buildReplyTo(contextInfoOf(msg.Message), client); r != nil {
		payload["reply_to"] = replyToMap(r)
	}

	if mediaInfo != nil {
		if fromMe {
			delete(mediaInfo, "url")
			mediaInfo["hosted"] = false
		}
		payload["media"] = mediaInfo
	}

	return payload
}

func downloadMedia(
	mediaDownloader MediaDownloader,
	traceID string,
	phoneNumber string,
	mediaMessage DownloadableMessage,
	mediaType string,
	mediaTimeout time.Duration,
) (string, error) {
	if mediaDownloader == nil {
		return "", nil
	}
	if mediaTimeout <= 0 {
		mediaTimeout = 5 * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), mediaTimeout)
	defer cancel()
	return mediaDownloader.DownloadAndStoreMedia(
		ctx,
		traceID,
		phoneNumber,
		mediaMessage,
		mediaType,
	)
}

// whatsAppURLFallbacker is implemented by downloaders that carry the
// WEBHOOK_MEDIA_FALLBACK_TO_WHATSAPP_URL setting.
type whatsAppURLFallbacker interface {
	FallbackToWhatsAppURL() bool
}

// fallbackEnabled reports whether unhosted media keeps the WhatsApp URL.
// Downloaders without the setting (nil, test fakes) keep the historical true.
func fallbackEnabled(d MediaDownloader) bool {
	if f, ok := d.(whatsAppURLFallbacker); ok {
		return f.FallbackToWhatsAppURL()
	}
	return true
}

// applyMediaResult sets hosted, error and url from the download outcome.
// hosted is true only when the bytes were stored and url points to storage.
// error is set only when a download was attempted and failed. The WhatsApp
// URL is used only when the fallback is enabled.
func applyMediaResult(info map[string]interface{}, storageURL, whatsappURL string, err error, fallback bool) {
	hosted := err == nil && storageURL != ""
	info["hosted"] = hosted
	if hosted {
		info["url"] = storageURL
		return
	}
	if err != nil {
		switch {
		case errors.Is(err, ErrMediaTooLarge):
			info["error"] = "too_large"
		case errors.Is(err, ErrMediaUnsupportedType):
			info["error"] = "unsupported_type"
		default:
			info["error"] = "download_failed"
		}
	}
	if fallback {
		info["url"] = whatsappURL
	}
}

func buildImageMediaInfo(
	imgMsg *proto.ImageMessage,
	storageURL string,
	whatsappURL string,
	storageErr error,
	fallback bool,
) map[string]interface{} {
	mediaInfo := map[string]interface{}{
		"type":      "image",
		"mime_type": normalizeMIME(imgMsg.GetMimetype()),
		"size":      imgMsg.GetFileLength(),
	}
	applyMediaResult(mediaInfo, storageURL, whatsappURL, storageErr, fallback)
	if caption := imgMsg.GetCaption(); caption != "" {
		mediaInfo["caption"] = caption
	}
	return mediaInfo
}

func buildVideoMediaInfo(
	vidMsg *proto.VideoMessage,
	storageURL string,
	whatsappURL string,
	storageErr error,
	fallback bool,
) map[string]interface{} {
	mediaInfo := map[string]interface{}{
		"type":      "video",
		"mime_type": normalizeMIME(vidMsg.GetMimetype()),
		"size":      vidMsg.GetFileLength(),
	}
	applyMediaResult(mediaInfo, storageURL, whatsappURL, storageErr, fallback)
	if caption := vidMsg.GetCaption(); caption != "" {
		mediaInfo["caption"] = caption
	}
	return mediaInfo
}

func buildAudioMediaInfo(
	audioMsg *proto.AudioMessage,
	storageURL string,
	whatsappURL string,
	storageErr error,
	fallback bool,
) map[string]interface{} {
	mediaInfo := map[string]interface{}{
		"type":      "audio",
		"mime_type": normalizeMIME(audioMsg.GetMimetype()),
		"size":      audioMsg.GetFileLength(),
	}
	applyMediaResult(mediaInfo, storageURL, whatsappURL, storageErr, fallback)
	return mediaInfo
}

func buildDocumentMediaInfo(
	docMsg *proto.DocumentMessage,
	storageURL string,
	whatsappURL string,
	storageErr error,
	fallback bool,
) map[string]interface{} {
	mediaInfo := map[string]interface{}{
		"type":      "document",
		"file_name": docMsg.GetFileName(),
		"mime_type": normalizeMIME(docMsg.GetMimetype()),
		"size":      docMsg.GetFileLength(),
	}
	applyMediaResult(mediaInfo, storageURL, whatsappURL, storageErr, fallback)
	return mediaInfo
}

func buildStickerMediaInfo(
	stickerMsg *proto.StickerMessage,
	storageURL string,
	whatsappURL string,
	storageErr error,
	fallback bool,
) map[string]interface{} {
	mediaInfo := map[string]interface{}{
		"type": "sticker",
	}
	if stickerMsg.Mimetype != nil {
		mediaInfo["mime_type"] = normalizeMIME(*stickerMsg.Mimetype)
	}
	applyMediaResult(mediaInfo, storageURL, whatsappURL, storageErr, fallback)
	return mediaInfo
}
