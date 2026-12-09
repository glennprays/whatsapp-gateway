# Blueprint 8: consumer contract (PRD 7)

Implementation blueprint for [`prd-7-consumer-contract.md`](../prd-7-consumer-contract.md). It follows the shape of the other blueprints in this folder: what exists today, the exact contracts, the ordered edit list, and the test seams.

All `file:line` references are to commit `88ee93b` (tag `v0.16.1`, `main`). Re-check them before editing: line numbers drift.

The eight changes keep the cross-repo handles `WAGA-0` to `WAGA-7` so they can be matched with the consumer that asked for them (Parley). Each change is one commit on `dev`, tests and docs inside it. One pull request `dev` to `main` at the end.

## 0. Grounding summary (what exists today)

**Incoming messages**

- `internal/whatsapp/handler.go:75` `HandleEvent`. The `*events.Message` case starts at `:81` and returns immediately for own messages: `if v.Info.IsFromMe { return }` (`:83`). After that it pushes to the in-memory buffer (`:100`, via `toIncomingMessage`), then either publishes the raw event to RabbitMQ (`PublishIncomingEvent`, `:113`) or delivers directly (`asyncDeliverWebhook`, `:349`, then `deliverWebhook`, `:362`).
- `deliverWebhook` hard-codes `const event = string(domainQueue.EventMessageIncoming)`, builds the payload once, and for each subscription checks `domainQueue.EventMatches(sub.Events, event)` and `utils.ValidateURL(sub.Url)` (`:388`).
- Queue mode: `internal/queue/handlers/incoming_event_handler.go` unmarshals the raw event, calls `whatsapp.BuildWebhookPayload` (`:57`) and hard-codes `event := string(domainQueue.EventMessageIncoming)` (`:70`).
- `internal/whatsapp/incoming_payload.go:24` `BuildWebhookPayload` is the single payload builder for both modes. Fields: `event`, `message_id`, `timestamp`, `from`, `addressing_mode`, `chat`, `is_group`, `push_name`, then a type switch: `text` (Conversation, ExtendedTextMessage), `image`, `video`, `audio`, `document`, `sticker`, `contact`, `location`, `poll`, and `default: "unknown"`. It reads no `ContextInfo`.
- Everything whatsmeow dispatches as `*events.Message` that is not one of those content types lands in `unknown`. That includes reactions (`ReactionMessage`), deletions and edits (`ProtocolMessage` with type `REVOKE` or `MESSAGE_EDIT`), disappearing-message toggles and other protocol traffic. So today a customer's thumbs-up arrives at the consumer as `message.incoming` with `type: "unknown"` and no detail.
- `internal/whatsapp/incoming_buffer.go:90` `toIncomingMessage` is a second, parallel type switch for `GET /message/incoming`. Its struct (`IncomingMessage`, `:16`) has no reply or reaction fields.

**Media**

- `build*MediaInfo` (`incoming_payload.go:151` to `:262`) set `media.url` to the storage URL when the download succeeded, and to the raw WhatsApp URL otherwise (`:167`, `:192`, `:217`, `:239`, `:262`). There is no field that tells the two apart.
- `config/config.go:192` declares `WebhookMediaFallbackToWhatsAppURL` (`WEBHOOK_MEDIA_FALLBACK_TO_WHATSAPP_URL`, default `true`). **No code reads it.** The fallback always happens. It is dead config, like the `HTTP_ORIGIN` key removed in 0.16.0.
- `internal/whatsapp/media_downloader.go:61` `DownloadAndStoreMedia` does, in this order: download all bytes (`client.Download`, `:86`), check the size (`:95`), pick the extension (`getExtension`, `:186`), upload, build the URL. `getExtension` checks the MIME type against an exact-match allowlist (`:210` to `:227`). A WhatsApp voice note has `audio/ogg; codecs=opus`, which is not equal to `audio/ogg`, so it is rejected with `unsupported MIME type` after its bytes were already downloaded. Oversized and unsupported files are also downloaded in full before being rejected.
- Errors from the downloader are plain `fmt.Errorf` values, so the payload builder cannot tell "too large" from "unsupported" from "download failed".

**Webhook targets**

- `internal/utils/url_utils.go:10` `ValidateURL` checks the scheme and host, then `validateSSRF` resolves the host and rejects when any address is private (`IsPrivateIP`, `:57`). Callers: `internal/whatsapp/manager.go:207` (registration, mapped to 400) and `internal/whatsapp/handler.go:388` (direct incoming delivery).
- `internal/whatsapp/webhook_sender.go:75` `ssrfSafeDialContext` resolves again at dial time, rejects private addresses and dials the first resolved address. It is a package-level function with no access to config. Redirects are not followed (`:61`).
- There is no way to allow a private target. No document under `wiki/`, `docs/ui/assets/docs/`, `llms.txt`, `README.md` or `.env.example` mentions this restriction at all.

**Signing**

- `webhook_sender.go:96` `Send` marshals the payload, computes `HMAC-SHA256(secret, body)` (`:116`) and sets `X-Webhook-Signature: sha256=<hex>` (`:128`). An empty stored secret signs with an empty key. `Send` runs once per attempt (`sendWithRetry`, `:264`) and once per dead-letter replay (`ReplayDeadLetter`, `:238`, calls `Send` at `:255`). The queue-mode consumers call the same `Send` (`internal/queue/handlers/webhook_delivery_handler.go:43`, `outgoing_message_handler.go:290`, `dlq_handler.go:145`). So one edit in `Send` covers every delivery path.
- The signature has no timestamp. A captured request can be replayed indefinitely.

**Event catalog and filters**

- `domain/queue/status_webhook.go`: `WebhookEventCatalog`, `IsKnownEvent`, and `EventMatches` (`:60`), where an empty filter means "all events". All three dispatch sites use `EventMatches`.
- `manager.go:197` rejects unknown event names at registration with 400.

**Rate limit responses**

- `internal/usecase/whatsapp/message_usecase.go:193` `pace` turns a `*ratelimiter.RateLimitError` into `errDomain.NewError(errDomain.ErrTooManyRequests, fmt.Errorf("rate limited; retry after %ds", ...))` (`:203`). `internal/usecase/whatsapp/query.go:87` `spendReadBudget` does the same with `read query budget exceeded; retry after %ds` (`:90`). The duration survives only as text.
- `internal/httperror/httperror.go` `FromError` maps the domain error to `{code, error}`. Handlers write it with the two-line pattern `httpErr := httperror.FromError(err); return c.Status(httpErr.Status).JSON(httpErr)` (76 call sites).
- The only place that sets a `Retry-After` header is the per-IP limiter, `internal/middleware/rate_limit.go:43`.
- Two other 429 sources carry no duration and stay as they are: the reach-out time lock (`internal/whatsapp/client.go:277`) and WhatsApp IQ errors 419 and 429 (`client.go:317`).

**Version and wiring**

- `config.AppVersion` (set from `main.version` by `-ldflags`, default `dev`) is already returned by `GET {BasePath}/health` (`internal/router/router.go:70`).
- Dependency wiring uses Wire (`make generate`, `internal/infrastructure/wire.go`). `NewManager` (`manager.go:90`) receives `*config.Config` and constructs the sender (`NewWebhookSender(cp, logger, config, db)`) and the event handler (`NewHandler(...)`, `:106`) itself. Anything derived from config can therefore be passed down inside `NewManager` without touching Wire. `NewHandler` is also called in `internal/whatsapp/handler_test.go:87`.

## 1. Features and contracts

### WAGA-1. Allowlist for private webhook targets

New env key `WEBHOOK_PRIVATE_ALLOWLIST`, default empty. Comma-separated entries, whitespace trimmed. Each entry is one of:

| Entry | Example | Meaning |
|---|---|---|
| hostname | `parley`, `host.docker.internal`, `localhost` | A webhook URL whose host equals this name (case-insensitive, exact, no wildcards) is allowed whatever it resolves to |
| CIDR | `10.20.0.0/16`, `fd12:3456::/48` | A target whose resolved address is inside the range is allowed |
| IP literal | `192.168.1.10` | Same as a `/32` or `/128` range |

Rules:

- With the key empty, behavior is byte-identical to today.
- An entry that does not parse, or that overlaps `169.254.0.0/16` or `fe80::/10` (link-local, where cloud metadata services live), stops startup. The process exits with a message naming the entry. `0.0.0.0/0` overlaps link-local and is rejected too.
- Link-local addresses are blocked for every target, allowlisted hostnames included. A hostname entry that resolves to `169.254.169.254` is still refused.
- The policy applies at registration (`manager.SetWebhookSubscription`), at the direct-delivery pre-check (`handler.deliverWebhook`), and in the dialer of every `WebhookSender` (after DNS resolution, on the address that is actually dialed). Wire builds a second sender (`ProvideWebhookSender`) for queue delivery, status webhooks, the DLQ handler and admin replay, so the policy is parsed once in `config.Load()` and both senders read it from `*config.Config`.
- For a CIDR match, every resolved address must be either public or inside an allowlisted range. One private address outside the allowlist blocks the target, as today.
- Redirects stay disabled.
- At startup, when the list is not empty, log one `Warn` line: the number of entries and the entries themselves.

### WAGA-2. `message.from_me`

New webhook event for messages the account sent from another linked device (the phone, WhatsApp Web, desktop).

- Added to `WebhookEventCatalog`.
- **Opt-in by name.** It is delivered only to subscriptions whose `events` filter lists `message.from_me` explicitly. A subscription with an empty filter does not receive it. Reason: an existing consumer that treats every message webhook as an incoming message would answer its own owner. This is the one event where "empty filter means all" must not apply.
- Not emitted for messages sent through this gateway's API (the sending device does not receive its own message from the server. See section 9 for the live check).
- Not written to the incoming buffer. `GET /message/incoming` keeps returning incoming messages only.
- Emitted only for user content: `type` is one of `text`, `image`, `video`, `audio`, `document`, `sticker`, `contact`, `location`, `poll`. Own protocol traffic, reactions, edits and deletions are not emitted.
- Media is never downloaded for this event.

Payload (flat, same builder as `message.incoming`):

| Field | Value |
|---|---|
| `event` | `"message.from_me"` |
| `from_me` | `true` |
| `message_id`, `timestamp`, `is_group`, `type`, and the content fields of the type | as for `message.incoming` |
| `from`, `addressing_mode` | the account's own phone-number JID from `client.Store.ID`, `"pn"`. Not `ConvertJIDToNonADLID`: for an own LID sender it falls back to the chat JID, which is the customer |
| `chat` | the conversation the message was sent to (`msg.Info.Chat`) |
| `to`, `to_addressing_mode` | the other party, resolved to a phone-number JID when possible, with `"pn"` or `"lid"`. Uses `ConvertJIDToNonADLID` fed with `msg.Info.Chat` and `msg.Info.RecipientAlt`. Omitted unless the chat is a user or LID chat |
| `push_name` | as provided by whatsmeow, may be empty |
| `media` | when the type has media: `type`, `mime_type`, `size`, `caption`, `file_name` as applicable, plus `hosted: false`. No `url` |

```json
{
  "event": "message.from_me", "from_me": true,
  "message_id": "3EB0C767D26A1B2E", "timestamp": 1765245600,
  "from": "6281200000001@s.whatsapp.net", "addressing_mode": "pn",
  "chat": "6281300000821@s.whatsapp.net",
  "to": "6281300000821@s.whatsapp.net", "to_addressing_mode": "pn",
  "is_group": false, "push_name": "",
  "type": "text", "text": "Stoknya ada kak, sisa 6 pack"
}
```

### WAGA-3. Quoted context on incoming messages

When the message quotes another message, `message.incoming` (and `message.from_me`) gains:

| Field | Value |
|---|---|
| `reply_to.id` | the quoted message id (`ContextInfo.StanzaID`) |
| `reply_to.sender` | JID of the quoted message's sender, without device part, as WhatsApp gave it (phone-number or LID form) |
| `reply_to.from_me` | `true` when that sender is this account (phone-number JID or LID) |
| `reply_to.text` | first 200 characters (runes) of the quoted text or caption. Omitted when the quoted message has neither |

The key is absent when nothing is quoted or when `StanzaID` is empty. The buffered message of `GET /message/incoming` gets the same `reply_to` object.

### WAGA-4. Media that says what it is

Three parts, one pull request.

**a. MIME normalization.** Before the allowlist check, lowercase the MIME type, cut it at the first `;`, trim it. The normalized value is what the allowlist sees and what `media.mime_type` reports. `audio/ogg; codecs=opus` becomes `audio/ogg` and is re-hosted.

**b. Explicit result.** `media` gains:

| Field | Value |
|---|---|
| `hosted` | `true` only when the bytes were downloaded and stored and `url` points to the gateway's storage (or a presigned URL). Otherwise `false` |
| `error` | only when `hosted` is `false` and a download was attempted: `too_large`, `unsupported_type`, `download_failed` |

With `WEBHOOK_MEDIA_DOWNLOAD_ENABLED=false` the payload has `hosted: false` and no `error`.

**c. Honor `WEBHOOK_MEDIA_FALLBACK_TO_WHATSAPP_URL`.** When it is `false` and the media is not hosted, omit `media.url`. When it is `true` (default) keep today's fallback. This makes the existing key do what its name and documentation say.

**d. Check before downloading.** Decide from the message's declared MIME type and `FileLength` first. A file whose declared size exceeds `WEBHOOK_MEDIA_MAX_FILE_SIZE_BYTES`, or whose normalized MIME type is not allowed, is not downloaded at all (`error: too_large` or `unsupported_type`). The size check after download stays, because the declared size is sender-controlled.

### WAGA-5. Timestamped signature

Every delivery carries two additional headers next to the unchanged `X-Webhook-Signature`:

```
X-Webhook-Timestamp: 1765245600
X-Webhook-Signature-V2: sha256=<hex of HMAC-SHA256(secret, "1765245600" + "." + body)>
```

- The timestamp is Unix seconds, taken when this attempt is made. Retries and dead-letter replays get a fresh value because `Send` runs per attempt.
- The key rule is the same as for the old header (an empty stored secret signs with an empty key).
- Documented receiver rule: recompute V2, compare in constant time, reject when the timestamp is more than 300 seconds from the receiver's clock.

### WAGA-6. `Retry-After` on pacing and budget rejections

Every 429 that comes from the outbound pacer (account bucket, per-recipient cap, ban gate) or from the read-query budget carries `Retry-After: <seconds>`, equal to the number already printed in the message. The body does not change. The two 429 sources without a known duration (reach-out time lock, WhatsApp IQ 419 and 429) stay without the header.

### WAGA-7. Inbound parse gaps: reactions, edits, deletions, protocol traffic

`ROADMAP.md` section 9 already lists "the small inbound-parse gaps (reactions, contacts-array, live-location, reply/quoted context)". This closes the part that makes consumers misbehave today.

| whatsmeow content | Today | After |
|---|---|---|
| `ReactionMessage` | `type: "unknown"` | `type: "reaction"`, `reaction: { "emoji": "👍", "target_id": "<message id>", "target_from_me": true }`. `target_from_me` is true when the target message was sent by this account (not `MessageKey.FromMe`, which is from the reactor's point of view). An empty `emoji` means the reaction was removed |
| `ProtocolMessage` type `REVOKE` | `type: "unknown"` | `type: "revoke"`, `target_id: "<message id>"` |
| `ProtocolMessage` type `MESSAGE_EDIT` | `type: "unknown"` | `type: "edit"`, `target_id: "<message id>"`, `text: "<new text or caption>"` when the edit is textual |
| any other `ProtocolMessage` type (disappearing-message setting, key shares, history sync notices, peer data operations) | `type: "unknown"` | no webhook and no buffer entry. It is not a message |
| everything else that falls to the default branch (live location, button and list replies, poll votes, orders, invites) | `type: "unknown"` | `type: "unknown"` plus `raw_type: "<protobuf field name>"`, for example `liveLocationMessage` |
| only key-distribution or context fields set (`senderKeyDistributionMessage`, `messageContextInfo`) | `type: "unknown"` | no webhook, no buffer entry |

`reaction`, `revoke` and `edit` stay inside the `message.incoming` event with a new `type` value. The buffer type switch follows.

### WAGA-0. Capability discovery

`GET {BasePath}/meta`, JWT-protected like the other account routes:

```json
{ "name": "waga", "version": "0.17.0",
  "features": ["event.message.from_me", "incoming.reply_to", "media.hosted",
               "incoming.kinds", "webhook.signature_v2", "send.retry_after",
               "webhook.private_allowlist"] }
```

- `version` is `config.AppVersion`.
- A feature string is listed only when the feature is active in this process. `webhook.private_allowlist` appears only when the allowlist is not empty. The others appear once their code has shipped.
- Feature strings are stable. Never rename one.

Do this change last so the list matches what was merged.

## 2. Exact whatsmeow signatures used

Checked against whatsmeow `main` on 2026-12-08. The repository pins `v0.0.0-20261116172437-19d61352436f`: confirm each name in the module cache before use.

| Purpose | Signature |
|---|---|
| Own message flag, chat, alternate addresses | `types.MessageSource{ Chat, Sender JID; IsFromMe, IsGroup bool; AddressingMode; SenderAlt, RecipientAlt JID }` embedded in `types.MessageInfo` |
| Unwrapping | `events.Message` is dispatched after `UnwrapRaw()`: a message sent from another device arrives wrapped in `DeviceSentMessage` and is already unwrapped in `evt.Message`. `evt.IsEdit` is set when it was unwrapped from an `EditedMessage` |
| Quoted context | `(*waE2E.ContextInfo).GetStanzaID() string`, `GetParticipant() string`, `GetQuotedMessage() *waE2E.Message`. `ContextInfo` lives on `ExtendedTextMessage`, `ImageMessage`, `VideoMessage`, `AudioMessage`, `DocumentMessage`, `StickerMessage`, `ContactMessage`, `LocationMessage`, `PollCreationMessage`. The repository already builds one for outgoing replies in `internal/whatsapp/client.go:1241` `buildContextInfo` |
| Reactions | `(*waE2E.Message).ReactionMessage`, `(*waE2E.ReactionMessage).GetText() string`, `GetKey() *waCommon.MessageKey`, `(*waCommon.MessageKey).GetID() string`, `GetFromMe() bool` |
| Deletions and edits | `(*waE2E.Message).ProtocolMessage`, `(*waE2E.ProtocolMessage).GetType()`, constants `waE2E.ProtocolMessage_REVOKE`, `waE2E.ProtocolMessage_MESSAGE_EDIT`, `GetKey()`, `GetEditedMessage() *waE2E.Message` |
| Own identity | `client.Store.ID *types.JID` and `client.Store.LID types.JID`. `internal/whatsapp/client.go:782` `isSelfJID(cli, jid)` already compares against both |
| Protobuf field name | `msg.Message.ProtoReflect().Range(func(fd protoreflect.FieldDescriptor, _ protoreflect.Value) bool { ... })`, `fd.Name()` |
| JID parsing | `types.ParseJID(string) (types.JID, error)`, `(types.JID).ToNonAD()` |

## 3. Ordered edit list

Order of commits: WAGA-2, WAGA-1, WAGA-4, WAGA-3, WAGA-7, WAGA-5, WAGA-6, WAGA-0. Each commit contains its tests and the doc surfaces of section 10.

### WAGA-2

1. `domain/queue/status_webhook.go`: add `EventMessageFromMe StatusWebhookEvent = "message.from_me"`; add it to `WebhookEventCatalog`; add `var OptInEvents = map[string]struct{}{string(EventMessageFromMe): {}}`; in `EventMatches` the empty-filter branch becomes `_, optIn := OptInEvents[event]; return !optIn`.
2. `internal/whatsapp/incoming_payload.go`:
   - `func IncomingEventName(msg *events.Message) string`: `message.from_me` when `msg.Info.IsFromMe`, else `message.incoming`.
   - `func IsUserContent(m *waE2E.Message) bool`: false for nil; true when any of `Conversation`, `ExtendedTextMessage`, `ImageMessage`, `VideoMessage`, `AudioMessage`, `DocumentMessage`, `StickerMessage`, `ContactMessage`, `LocationMessage`, `PollCreationMessage` is non-nil.
   - `func ownAddress(msg *events.Message, client *whatsmeow.Client) (string, string)`: `client.Store.ID.ToNonAD().String(), "pn"` when client, Store and ID are non-nil; else the stripped `Sender` with `"pn"` when its server is `types.DefaultUserServer`; else the stripped `SenderAlt` with `"pn"` when that is a PN JID; else stripped `Sender` with `"lid"`.
   - `BuildWebhookPayload` keeps its signature. `event` comes from `IncomingEventName`. When `IsFromMe`: `from`/`addressing_mode` from `ownAddress`; `from_me: true`; when `!msg.Info.IsGroup` and `msg.Info.Chat.Server` is `types.DefaultUserServer` or `types.HiddenUserServer`, set `to`, `to_addressing_mode` from `ConvertJIDToNonADLID(msg.Info.Chat, msg.Info.RecipientAlt, types.JID{}, client)`; no `downloadMedia` call; after the switch, when `media` is set: remove `url`, set `hosted: false`. Incoming payloads get no `from_me` key.
3. `internal/whatsapp/handler.go`, `*events.Message` case: replace the early return with `fromMe := v.Info.IsFromMe; if fromMe && !IsUserContent(v.Message) { return }`. Push to the buffer only when `!fromMe`. When `fromMe`, load subscriptions (5 s context) and return unless one matches `message.from_me` (lookup error: log and return). Then the existing queue-or-direct path.
4. `deliverWebhook`: `event := IncomingEventName(msg)`; collect the matching subscriptions first; return when none; build once; send to the matched ones.
5. `internal/queue/handlers/incoming_event_handler.go`: `event := whatsapp.IncomingEventName(&waEvent)`; same filter-first order; when nothing matches, `MarkProcessed` and return nil.

### WAGA-1

1. New leaf package `pkg/netpolicy` (`policy.go`): `type Policy struct { hosts map[string]struct{}; nets []*net.IPNet; entries []string }`; `func Parse(raw string) (*Policy, error)` (split on `,`, trim, skip empty, zero entries gives `nil, nil`; CIDR via `net.ParseCIDR`, IP literal as single-address net, hostname lower-cased with one trailing dot stripped and matching `^[a-z0-9]([a-z0-9.-]*[a-z0-9])?$`; errors `invalid WEBHOOK_PRIVATE_ALLOWLIST entry %q` and `WEBHOOK_PRIVATE_ALLOWLIST entry %q overlaps link-local range`); nil-safe `AllowsHost`, `AllowsIP`, `Entries`; `func IsLinkLocal(ip net.IP) bool`.
2. `config/config.go`: `WebhookPrivateAllowlist string` (`mapstructure:"WEBHOOK_PRIVATE_ALLOWLIST" default:""`), unexported `webhookTargetPolicy *netpolicy.Policy`, `func (c *Config) ApplyWebhookPrivateAllowlist() error`, `func (c *Config) WebhookTargetPolicy() *netpolicy.Policy`. `Load()` calls `ApplyWebhookPrivateAllowlist` after `normalize()` and returns its error.
3. `internal/utils/url_utils.go`: `func ValidateURLWithPolicy(rawURL string, p *netpolicy.Policy) error`: structure check; resolve; any link-local address blocks; `p.AllowsHost(host)` returns nil; otherwise block on any private address not in `p.AllowsIP`. Error strings unchanged. `ValidateURL(rawURL)` becomes `ValidateURLWithPolicy(rawURL, nil)`.
4. `internal/whatsapp/webhook_sender.go`: `ssrfSafeDialContext` becomes `func newSSRFSafeDialContext(p *netpolicy.Policy)` with the same order of checks (link-local error `blocked SSRF: resolved to link-local IP %s`). `NewWebhookSender` uses `newSSRFSafeDialContext(cfg.WebhookTargetPolicy())`. Signature unchanged, Wire untouched.
5. `NewHandler` gains a trailing `policy *netpolicy.Policy`; `deliverWebhook` calls `ValidateURLWithPolicy(sub.Url, h.policy)`. `manager` stores the policy; `SetWebhookSubscription` calls `ValidateURLWithPolicy(webhook.Url, m.policy)`. `NewManager` logs `WEBHOOK_PRIVATE_ALLOWLIST active: %d entries: %s` at `Warn` when the policy is non-nil.

### WAGA-4

1. `internal/whatsapp/media_downloader.go`: `func normalizeMIME(s string) string` (cut at `;`, trim, lower-case); `var ErrMediaTooLarge`, `var ErrMediaUnsupportedType`; package var `allowedMimeTypes`; `declaredMIME` (image, video, audio, document) and `declaredSize` (those plus sticker); `func precheckMedia(m DownloadableMessage, maxSize int64) error`, called in `DownloadAndStoreMedia` after the enabled check and before the client lookup. The post-download size check stays, wrapped with `ErrMediaTooLarge`. `getExtension` uses the normalized MIME and wraps its rejection with `ErrMediaUnsupportedType`. `func (md *mediaDownloader) FallbackToWhatsAppURL() bool`.
2. `internal/whatsapp/incoming_payload.go`: unexported `whatsAppURLFallbacker` interface and `fallbackEnabled(d MediaDownloader) bool` (default `true` when the downloader does not implement it), so `MediaDownloader` and `BuildWebhookPayload` keep their shapes. `func applyMediaResult(info, storageURL, whatsappURL string, err error, fallback bool)`: `hosted` is `err == nil && storageURL != ""`; `error` is `too_large` / `unsupported_type` / `download_failed` when `err != nil`; the WhatsApp URL only when `fallback`. The five `build*MediaInfo` functions take `fallback bool` and report the normalized `mime_type`.
3. `internal/whatsapp/incoming_buffer.go`: `MimeType` values normalized.

### WAGA-3

1. `internal/whatsapp/incoming_buffer.go`: `type IncomingReplyTo struct { ID, Sender string; FromMe bool; Text string }` (json `id`, `sender,omitempty`, `from_me`, `text,omitempty`); `IncomingMessage.ReplyTo *IncomingReplyTo` (`reply_to,omitempty`), filled in `toIncomingMessage`.
2. `internal/whatsapp/incoming_payload.go`: `contextInfoOf(m)` (first non-nil `GetContextInfo()` among the nine carriers), `textOf(m)` (conversation, extended text, image, video, document caption), `buildReplyTo(ci, client) *IncomingReplyTo` (nil when `StanzaID` is empty; `Sender` from `types.ParseJID(ci.GetParticipant())` then `ToNonAD()`; `FromMe` from `isSelfJID`; `Text` cut to 200 runes). `BuildWebhookPayload` sets `payload["reply_to"]` after the type switch.

### WAGA-7

1. `internal/whatsapp/incoming_payload.go`: `func rawType(m) string` (`ProtoReflect().Range`, skip `messageContextInfo`, `senderKeyDistributionMessage`, `fastRatchetKeySenderKeyDistributionMessage`; lowest field number wins because `Range` order is undefined). `func ClassifyNonContent(m) (kind string, drop bool)`: reaction gives `reaction`; protocol `MESSAGE_EDIT` gives `edit`, `REVOKE` with a key id gives `revoke`, any other protocol type drops; no user content and empty `rawType` drops.
2. `BuildWebhookPayload`, before the content switch: `reaction` sets `type` and `reaction: {emoji, target_id, target_from_me}`; `revoke` sets `type`, `target_id`; `edit` sets `type`, `target_id`, and `text` when the edited content has text. `target_from_me`: if `key.GetFromMe()` then `msg.Info.IsFromMe`; else if `key.GetParticipant() != ""` then `isSelfJID(client, participant)`; else `!msg.Info.IsFromMe`. The default branch adds `raw_type`.
3. `IncomingMessage` gains `Reaction *IncomingReaction`, `TargetID`, `RawType`; `toIncomingMessage` mirrors them.
4. `handler.go`: the `*events.Message` case starts with `if _, drop := ClassifyNonContent(v.Message); drop { return }`. `incoming_event_handler.go`: same test after the duplicate check; on drop `MarkProcessed` and return nil (events queued by an older build).

### WAGA-5

1. `internal/whatsapp/webhook_sender.go`: field `now func() time.Time` and `clock()` (nil means `time.Now`). In `Send`, after the existing signature: `ts := strconv.FormatInt(ws.clock().Unix(), 10)`, second HMAC with the same key over `ts + "." + body`, headers `X-Webhook-Timestamp` and `X-Webhook-Signature-V2: sha256=<hex>`.
2. `internal/whatsapp/webhook_dead_letter.go`: `func (ws *WebhookSender) SetTestClock(f func() time.Time)` next to `SetTestHTTPClient`.

### WAGA-6

1. `domain/error/error.go`: `type RetryAfterError struct { Msg string; After time.Duration }`, `Error()` returns `Msg`.
2. `message_usecase.go` (`pace`) and `query.go` (`spendReadBudget`): `secs := int(d.Seconds()) + 1`; the app error becomes `&errDomain.RetryAfterError{Msg: <existing text>, After: time.Duration(secs) * time.Second}`.
3. `internal/httperror/httperror.go`: `APIError.RetryAfterSeconds int` (`json:"-"`), filled by `FromError` via `errors.As`; `func Write(c *fiber.Ctx, err error) error` sets `Retry-After` when positive and writes status and JSON.
4. Replace every two-line `FromError` / `c.Status(...).JSON(...)` pair with `return httperror.Write(c, err)` in all six handler files (`whatsapp_message_handler.go`, `whatsapp_group_handler.go`, `whatsapp_auth_handler.go`, `whatsapp_webhook_handler.go`, `incoming_message_handler.go`, `auth/auth_handler.go`). Middleware and `internal/utils/context.go` stay. `internal/middleware/error_handler.go` sets the header from `RetryAfterSeconds`. Every other error response stays byte-identical.

### WAGA-0

1. `domain/meta/features.go`: `func Features(privateAllowlist bool) []string`, in this order: `event.message.from_me`, `incoming.reply_to`, `media.hosted`, `incoming.kinds`, `webhook.signature_v2`, `send.retry_after`, and `webhook.private_allowlist` only when the argument is true.
2. `internal/router/meta_routes.go`: `func initMetaRoutes(r fiber.Router, cfg *config.Config, authMw *middleware.AuthMiddleware)` registering `GET /meta` behind JWT, body `{name: "waga", version: cfg.AppVersion, features: meta.Features(cfg.WebhookTargetPolicy() != nil)}`. Called from `router.go` after `initChatRoutes`.
3. Add the path to `docs/openapi.yaml`.

## 4. Migrations

None. No table changes. Subscriptions keep storing `events` as a comma-separated string.

## 5. New config keys

| Key | Default | Change |
|---|---|---|
| `WEBHOOK_PRIVATE_ALLOWLIST` | `""` | WAGA-1 |

Existing key that starts to have an effect: `WEBHOOK_MEDIA_FALLBACK_TO_WHATSAPP_URL` (default `true`, so no deployment changes behavior without touching it).

Add `WEBHOOK_PRIVATE_ALLOWLIST` to `config/config.go`, `.env.example`, `wiki/Environment-Variables.md`, `docs/ui/assets/docs/configuration/environment-variables.md`, `llms.txt`, the local `CLAUDE.md`, and the master list in `docs/plan/docs-surface-matrix.md`.

## 6. `openapi.yaml` delta (bump `info.version` 0.26.0 to 0.27.0)

| Where | Change |
|---|---|
| events enum (`:147`) and its examples | add `message.from_me` with the opt-in note |
| `IncomingMessageMediaInfo` (`:1290`) | add `hosted` (boolean), `error` (enum), mark `url` as not always present, note normalized `mime_type`, rename `filename` to `file_name` (matches the code) |
| `IncomingWebhookPayload` (`:1316`) | add `reply_to` object, `raw_type`, `reaction`, `target_id`, extend the `type` enum with `reaction`, `revoke`, `edit` |
| new schema `FromMeWebhookPayload` and an entry under `webhooks:` (`:3132`) | fields of WAGA-2 |
| buffered message schema (`:1365`) | `reply_to`, new `type` values |
| webhook delivery description | `X-Webhook-Timestamp`, `X-Webhook-Signature-V2`, receiver rule |
| every operation that can return a pacing or budget 429 | response header `Retry-After` |
| new path `/meta` | WAGA-0 |

## 7. Edge cases, partial failure, gating

| Case | Behavior |
|---|---|
| Own message to the "Message yourself" chat | emitted like any own message when a subscription opted in. `to` equals the own JID |
| Own status post (`status@broadcast`), own message in a group or community | emitted. Consumers filter by `chat` and `is_group`, exactly as for incoming messages |
| Own message that is a reaction, edit or deletion | not emitted (`IsUserContent` is false) |
| No subscription lists `message.from_me` | nothing is built, published or sent. The only cost is the subscription lookup |
| Queue mode with RabbitMQ down | same fallback to direct delivery as incoming messages |
| Rolling update: old build queued an event, new build consumes it | the queue handler derives everything from the event JSON, so it works. The WAGA-7 guard drops protocol traffic there too |
| Quoted message was sent by the account under its LID | `reply_to.from_me` is `true` (compare against `Store.ID` and `Store.LID`) |
| `client` is nil in the builder (tests, a session that just went away) | `reply_to.from_me` is `false`, `to` falls back to the chat JID |
| Reaction removed | `type: "reaction"` with `emoji: ""` |
| Edit of a media caption | `type: "edit"` with `text` set to the new caption |
| View-once and ephemeral messages | already unwrapped by whatsmeow, classified by their inner content as today |
| Declared `FileLength` is zero or missing | not rejected up front. The post-download size check still applies |
| Declared size is small but the real file is large | rejected after download as today (`too_large`) |
| MIME type with parameters or upper case (`Image/JPEG`, `audio/ogg; codecs=opus`) | normalized, allowed |
| Allowlist entry `parley`, URL host `parley.evil.example` | not allowed. Exact host match only |
| Allowlisted hostname resolves to a public address | allowed (it would be allowed anyway) |
| Allowlist contains `0.0.0.0/0` | rejected at startup (overlaps link-local) |
| Host is an IPv6 literal | compared by address against CIDR entries |
| Receiver ignores the new headers | nothing changes for it. The old header is untouched |
| Dead-letter replay hours later | fresh timestamp, so receivers with a tolerance window accept it |
| 429 from the reach-out time lock | no `Retry-After` (no duration is known) |
| `GET /meta` without a token | 401, same body as other protected routes |

Nothing here is ban-relevant: no change sends anything to WhatsApp or increases traffic to it. WAGA-4d reduces downloads.

## 8. Unit-test seams (write these first)

No test needs a live WhatsApp client. Names are suggestions that follow the existing files.

**`domain/queue/status_webhook_test.go`**
- `TestEventMatchesOptInEvent`: empty filter does not match `message.from_me`; a filter listing it matches; a filter listing only `message.incoming` does not.
- Extend `TestIsKnownEvent` with `message.from_me`. Extend `TestDispatcherSelectionSet`: the "all events" subscription is not selected for `message.from_me`.

**`internal/whatsapp/incoming_payload_test.go`**
- `TestBuildWebhookPayloadFromMe`: `IsFromMe` event gives `event: message.from_me`, `from_me: true`, `chat`, `to`, and never calls the downloader (use a counting fake).
- `TestBuildWebhookPayloadFromMeMediaHasNoURL`.
- `TestIsUserContent`: table over the nine content types plus reaction, protocol, nil.
- `TestBuildWebhookPayloadReplyTo`: text reply, media reply with caption, no context, empty `StanzaID`, quoted text longer than 200 runes (multi-byte), LID participant.
- `TestBuildWebhookPayloadReaction`, `...Revoke`, `...Edit`, `...UnknownHasRawType`.
- `TestClassifyNonContentDropsProtocol`: `EPHEMERAL_SETTING`, `APP_STATE_SYNC_KEY_SHARE`, `HISTORY_SYNC_NOTIFICATION`.
- `TestBuildMediaInfoHostedAndError`: success, `ErrMediaTooLarge`, `ErrMediaUnsupportedType`, generic error, downloads disabled; each with the fallback flag on and off.

**`internal/whatsapp/media_downloader_test.go`** (new file)
- `TestNormalizeMIME`: table.
- `TestGetExtensionAcceptsParameterizedMIME`: `audio/ogg; codecs=opus` gives `.ogg`.
- `TestPrecheckRejectsDeclaredOversize` and `TestPrecheckRejectsUnsupportedType`: with a fake client getter that fails the test if `Download` is reached. If the precheck is extracted as a pure function (`precheck(mediaMessage, mediaType, cfg) error`), no client is needed.

**`internal/whatsapp/handler_test.go`**
- `TestHandleEventFromMeSkippedWithoutOptIn`: a from-me text with one "all events" subscription produces no delivery and no buffer entry.
- `TestHandleEventFromMeDeliveredToOptedInSubscription`.
- `TestHandleEventFromMeProtocolMessageIgnored`.
- `TestHandleEventProtocolMessageNotBuffered` (WAGA-7).
These need a way to observe deliveries. `NewHandler` takes a concrete `*WebhookSender`; use `SetTestHTTPClient` with an `httptest.Server`, as the dead-letter tests do.

**`pkg/netpolicy/policy_test.go`**
- `TestParse`: accepted hostnames, CIDRs, IP literals, whitespace, empty string (nil policy); rejected garbage, `169.254.169.254`, `169.254.0.0/16`, `fe80::/10`, `0.0.0.0/0`.

**`internal/utils/url_utils_test.go`**
- `TestValidateURLWithPolicy`: private literal allowed by CIDR, blocked without it; near-miss hostname; `http://169.254.169.254/` blocked under a `10.0.0.0/8` policy.
- Existing `TestValidateURL_*` and `TestIsPrivateIP` stay green unchanged.

**`internal/whatsapp/webhook_sender_test.go`** (dialer)
- `TestDialerBlocksLinkLocal`: link-local error for a nil policy and for a `10.0.0.0/8` policy.

**`internal/whatsapp/webhook_sender_test.go`**
- `TestDialerHonorsPolicy`: with a policy allowing `127.0.0.0/8`, a delivery to an `httptest.Server` succeeds through the real dialer (no `SetTestHTTPClient`). Without the policy it fails with the SSRF error.
- `TestSendSetsTimestampAndV2Signature`: fixed clock, recompute both signatures in the test, assert the old one is unchanged.
- `TestSendWithRetryRefreshesTimestamp`: clock advances between attempts.
- Extend the replay test in `webhook_dead_letter_test.go` (`:207`) to assert the V2 pair.

**`internal/whatsapp/webhook_manager_test.go`**
- `TestSetWebhookSubscriptionPrivateTargetAllowedByPolicy` and `...RejectedWithoutPolicy`.

**`internal/httperror/httperror_test.go`**
- `TestFromErrorCarriesRetryAfter`, `TestWriteSetsRetryAfterHeader`, `TestWriteLeavesOtherErrorsUnchanged` (golden bodies for 400, 404, 409, 500).

**Usecase tests**
- A paced-out send and an exhausted read budget return an error whose text is unchanged and whose duration is recoverable.

**Router**
- `TestMetaRequiresAuth`, `TestMetaListsFeatures`, `TestMetaOmitsAllowlistFeatureWhenEmpty`.

**Docs guards**
- `cmd/docs-gen/main_test.go` lists webhook events for the landing page. Update it together with `docs/ui/landing.html` when the catalog grows.

## 9. Live verification checklist (needs a paired device)

Unit tests cannot prove these. Tick them once on a real account before the release and note the result in the pull request.

- [ ] A text sent from the phone to a customer arrives as one `message.from_me` on an opted-in subscription. `chat` and `to` are the customer.
- [ ] A text sent through `POST /message/text` produces **no** `message.from_me`. If it does, suppress by message id (short-lived cache of ids returned by sends) and add a test.
- [ ] An image sent from the phone arrives with `media.hosted: false` and no `url`.
- [ ] A customer replying to a gateway-sent message carries `reply_to.id` equal to the id the send call returned, and `from_me: true`.
- [ ] A voice note is re-hosted and arrives with `mime_type: "audio/ogg"` and `hosted: true`.
- [ ] A reaction, an edit and a "delete for everyone" from the customer arrive as `reaction`, `edit`, `revoke`.
- [ ] Turning disappearing messages on in a chat produces no webhook.
- [ ] With `WEBHOOK_PRIVATE_ALLOWLIST=<service name>`, a webhook to another container on the same Docker network is delivered.
- [ ] A customer reaction to a gateway-sent message arrives with `target_from_me: true`; a reaction to the customer's own message with `false`.

## 10. Doc surfaces

Follow `docs/plan/docs-surface-matrix.md`. Per change:

| Change | `openapi.yaml` | `llms.txt` | Wiki | Docs site (`docs/ui/assets/docs/`) | Other |
|---|---|---|---|---|---|
| WAGA-1 | webhook URL description | env table, a "webhook targets" note | `Environment-Variables.md`, `Security-Considerations.md` (document the restriction itself, which is not documented anywhere today, then the allowlist) | `configuration/environment-variables.md`, `installation/docker-deployment.md`, `security/important-security-consideration.md` | `.env.example`, `CHANGELOG.md` |
| WAGA-2 | section 6 | event list with the opt-in rule | `Gateway-Usage-Flow.md` | `architechture/webhook-flow.md`, `getting-started/feature-matrix.md` | `README.md`, `docs/ui/landing.html` and its test, `CHANGELOG.md` |
| WAGA-3, WAGA-7 | section 6 | incoming payload fields | `Gateway-Usage-Flow.md` | `architechture/webhook-flow.md` | `README.md`, `CHANGELOG.md`, tick the gaps in `ROADMAP.md` section 9 |
| WAGA-4 | section 6 | media fields, the fallback key now effective | `Environment-Variables.md` | `configuration/storage-configuration.md`, `architechture/webhook-flow.md` | `.env.example` comment, `CHANGELOG.md` (under Fixed: the dead key and the voice-note MIME) |
| WAGA-5 | section 6 | verification snippet | `Security-Considerations.md`, `Gateway-Usage-Flow.md` | `security/important-security-consideration.md`, `architechture/webhook-flow.md` | `CHANGELOG.md` |
| WAGA-6 | section 6 | pacing section | none | none | `CHANGELOG.md` |
| WAGA-0 | section 6 | endpoint list | none | `getting-started/feature-matrix.md` | `CHANGELOG.md` |

While editing `llms.txt`: its event list stops at `session.replaced` and does not mention `session.reachout_timelocked`, which the catalog has. Add it.

SDK (`whatsapp-gateway-sdk-go`) and MCP (`mcp-whatsapp-gateway`) trail this work under PRD 5 and PRD 6 and are not part of it. What the SDK will need: the new event constant and payload type, the new fields, a V2 verification helper, `Retry-After` on its rate-limit error, and a `Meta()` call.
