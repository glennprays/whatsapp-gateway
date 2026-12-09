# Webhook Flow

## Purpose

This document describes how Whatsapp Gateway generates, signs, delivers, and retries webhook events.

Webhook delivery is the primary mechanism used to communicate asynchronous state changes to backend systems.

## Webhook Overview

Webhook events are generated for:

- Inbound messages
- Own messages sent from another linked device (`message.from_me`, opt-in: delivered only to subscriptions whose `events` list it; an empty filter does not include it)
- Inbound media
- Outbound message status updates
- Queue events
- Failed dispatch events

Webhook delivery is asynchronous and independent from the original API request lifecycle.

### `message.from_me` (opt-in)

When the account owner sends a message from the phone, WhatsApp Web or desktop, the gateway emits `message.from_me` with the same flat fields as `message.incoming` plus `from_me: true`, `to` and `to_addressing_mode`. `from` is the account's own phone-number JID; `to` is the other party and is present only for one-to-one chats. Only user content is emitted (text, media, contact, location, poll). Media is never downloaded: `media.hosted` is `false` and `media.url` is absent. The event is never written to the `GET /message/incoming` buffer, and it is not built or published at all unless a subscription lists it.

## Event Generation

Webhook events are triggered when:

- A new inbound message is received
- An outbound message changes state
- A message fails to send
- A message enters or leaves queue state

Each event contains structured metadata including:

- Event type
- Message identifier
- Timestamp
- Related device/session reference
- Status information (if applicable)

The gateway ensures event generation is consistent with internal state transitions stored in the database.

## Payload Construction

Webhook payloads are constructed as structured JSON objects.

Payload includes:

- Event name
- Message metadata
- Sender or recipient information
- Status details (if applicable)
- Internal tracking identifiers

The payload schema remains stable across versions unless explicitly documented.

### Media Download Behavior

The behavior of media in webhook payloads is controlled by the `WEBHOOK_MEDIA_DOWNLOAD_ENABLED` environment variable.

#### When `WEBHOOK_MEDIA_DOWNLOAD_ENABLED=true` (Recommended)

When media download is enabled, the gateway automatically:

1. Downloads incoming media (images, videos, audio, documents, stickers) from WhatsApp
2. Stores the media in the configured storage provider (S3 or local filesystem)
3. Includes a `media` object in the webhook payload with `hosted: true` and a `url` pointing to the stored media

The declared MIME type and size are checked first: an unsupported type or a declared size above `WEBHOOK_MEDIA_MAX_FILE_SIZE_BYTES` is not downloaded. `mime_type` is normalized (`audio/ogg; codecs=opus` becomes `audio/ogg`, so voice notes are re-hosted). When the media is not hosted, `hosted` is `false`, `error` says why (`too_large`, `unsupported_type`, `download_failed`), and `url` is WhatsApp's encrypted URL only when `WEBHOOK_MEDIA_FALLBACK_TO_WHATSAPP_URL=true` (the default).

**Example media payload:**
```json
{
  "media": {
    "type": "image",
    "mime_type": "image/jpeg",
    "size": 16026,
    "hosted": true,
    "url": "https://s3.amazonaws.com/bucket/media/msg_abc123",
    "caption": "Check this out!"
  }
}
```

**Security Benefits:**
- Presigned S3 URLs are time-limited (24h expiry) and cryptographically signed
- Public local URLs are served from your controlled infrastructure
- Access can be revoked by deleting the stored media
- No dependency on WhatsApp's temporary, unauthenticated URLs

#### When `WEBHOOK_MEDIA_DOWNLOAD_ENABLED=false`

When media download is disabled, the gateway:

1. Does NOT download incoming media from WhatsApp
2. Still includes a `media` object for media messages (image/video/audio/document/sticker), with `mime_type`, `size`, `hosted: false` (no `error`), and, when `WEBHOOK_MEDIA_FALLBACK_TO_WHATSAPP_URL=true`, a `url` pointing to WhatsApp's temporary, encrypted URL instead of a stored URL
3. Does not persist or re-host the media: the media object is still present, only its `url` differs

**Example text message payload:**
```json
{
  "type": "text",
  "text": "Hello, this is a test message."
}
```

**Example media message payload (no media object):**
```json
{
  "type": "image",
  "message_id": "msg_abc123",
  "timestamp": 1625247600,
  "from": "6281234567890@s.whatsapp.net",
  "chat": "6281234567890@s.whatsapp.net"
}
```

**Trade-offs:**
- Smaller webhook payloads (no media data)
- Faster webhook delivery (no download/upload overhead)
- Media is not persisted (only available via WhatsApp's temporary URL for 5 minutes)
- Backend must implement its own media download logic if needed
- WhatsApp URLs are unauthenticated and pose security risks if intercepted

**Recommendation:**

For production deployments, enable `WEBHOOK_MEDIA_DOWNLOAD_ENABLED=true` for improved security and reliability. The storage provider (S3 or local) should be configured with appropriate access controls and lifecycle policies.

## Signature Generation (HMAC)

Each webhook request includes a signature header.

The signature is generated using:

- Configured shared secret
- HMAC algorithm
- Raw request body

The receiving backend must:

- Extract the signature header
- Recompute HMAC using the shared secret
- Compare signature values securely

### Timestamped signature (V2)

Every delivery also carries, next to the unchanged `X-Webhook-Signature`:

```
X-Webhook-Timestamp: 1765245600
X-Webhook-Signature-V2: sha256=<hex of HMAC-SHA256(secret, "1765245600" + "." + raw_body)>
```

The timestamp is Unix seconds taken when that attempt is made, so retries and dead-letter replays carry a fresh one. The key is the same as for `X-Webhook-Signature` (an unsigned subscription signs with an empty key). Receiver rule: recompute V2 over `timestamp + "." + raw body`, compare in constant time, and reject when the timestamp is more than 300 seconds from your clock. That rejects a captured request replayed later.

```python
import hmac, hashlib, time

def verify_webhook_v2(raw_body: bytes, ts_header: str, sig_header: str, secret: str, tolerance=300) -> bool:
    if not sig_header.startswith("sha256=") or abs(time.time() - int(ts_header)) > tolerance:
        return False
    expected = hmac.new(secret.encode(), ts_header.encode() + b"." + raw_body, hashlib.sha256).hexdigest()
    return hmac.compare_digest(expected, sig_header[len("sha256="):])
```

Requests with invalid signatures must be rejected.

Webhook signature validation is mandatory for secure deployments.

### Verifying Webhook Signatures

If you provided an `hmac_secret`, webhook requests will include an `X-Webhook-Signature` header of the form `sha256=<hex_signature>`, where the signature is the HMAC-SHA256 of the **raw request body**. Verify it like this:

> The header is `X-Webhook-Signature` (not `X-Signature`) and includes the `sha256=` prefix: strip it before comparing. Compute the HMAC over the **raw bytes**, not a re-serialized object.

**Python Example:**
```python
import hmac
import hashlib

def verify_webhook(raw_body: bytes, signature_header: str, secret: str) -> bool:
    if not signature_header.startswith("sha256="):
        return False
    expected = hmac.new(secret.encode(), raw_body, hashlib.sha256).hexdigest()
    received = signature_header[len("sha256="):]
    return hmac.compare_digest(expected, received)
```

**Node.js Example:**
```javascript
const crypto = require('crypto');

function verifyWebhook(rawBody, signatureHeader, secret) {
  if (!signatureHeader.startsWith('sha256=')) return false;
  const expected = crypto.createHmac('sha256', secret).update(rawBody).digest('hex');
  const received = signatureHeader.slice('sha256='.length);
  return crypto.timingSafeEqual(Buffer.from(expected), Buffer.from(received));
}
```

**Go Example:**
```go
package main

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"strings"
)

func verifyWebhook(rawBody []byte, signatureHeader, secret string) bool {
	if !strings.HasPrefix(signatureHeader, "sha256=") {
		return false
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(rawBody)
	expected := hex.EncodeToString(mac.Sum(nil))
	received := strings.TrimPrefix(signatureHeader, "sha256=")
	return subtle.ConstantTimeCompare([]byte(expected), []byte(received)) == 1
}
```

### `reply_to` on incoming messages

When a message quotes an earlier message, the payload (and the `GET /message/incoming` entry) carries `reply_to`:

```json
"reply_to": { "id": "3EB0C767D26A1B2E", "sender": "6281200000001@s.whatsapp.net", "from_me": true, "text": "Stoknya ada kak" }
```

- `id`: the quoted message id. Match it against the `message_id` a send call returned.
- `sender`: the quoted message's sender as WhatsApp gave it (phone-number or `@lid`), without device part. Omitted when unknown.
- `from_me`: `true` when this account sent the quoted message (matched against both its phone-number JID and its LID).
- `text`: first 200 characters of the quoted text or caption; omitted when it has neither.

`reply_to` is absent when nothing is quoted.

### Reactions, edits, deletions and protocol traffic

These arrive inside `message.incoming` with their own `type`:

| `type` | Extra fields |
|---|---|
| `reaction` | `reaction: { emoji, target_id, target_from_me }`. `target_from_me` is true when the reacted-to message was sent by this account; an empty `emoji` means the reaction was removed |
| `revoke` | `target_id`: the message deleted for everyone |
| `edit` | `target_id`, and `text` with the new text or caption when the edit is textual |
| `unknown` | `raw_type`: the protobuf field name of the content (e.g. `liveLocationMessage`, poll votes, button replies) |

Protocol traffic that is not a message (disappearing-mode toggles, key shares, history sync notices, bare key-distribution envelopes) produces no webhook and no `/message/incoming` entry.

### `addressing_mode` on incoming webhooks

Incoming-message webhooks include an `addressing_mode` field alongside `from`:

- `"pn"`: `from` is a callable `@s.whatsapp.net` phone number.
- `"lid"`: the only available identifier was an opaque `@lid` (typically a group LID-only participant). Do **not** assume `from` is dialable; treat it as an opaque sender key.

## Delivery Process

Webhook delivery follows this sequence:

1. Construct payload
2. Generate HMAC signature
3. Send HTTP POST request to configured endpoint
4. Await HTTP response

A successful webhook delivery is defined as receiving a successful HTTP status code within the configured timeout.

```mermaid
flowchart TD
    A[State change in gateway] --> B[Construct JSON payload]
    B --> C[Generate HMAC signature]
    C --> D[HTTP POST to backend endpoint]
    D --> E{2xx within timeout?}
    E -- Yes --> F[Delivered]
    E -- No --> G{Retries remaining?}
    G -- Yes --> H[Wait backoff]
    H --> D
    G -- No --> I[Stop: no further attempts]
```

## Retry Policy

If webhook delivery fails due to:

- Network error
- Timeout
- Non-success HTTP status
- Backend unavailability

The gateway initiates retry attempts.

Retry behavior:

- Retries are limited to a configured maximum attempt count.
- Retries occur sequentially.
- Each retry attempt is recorded internally.

After maximum retry count is reached:

- Delivery attempts stop.
- No further automatic recovery is attempted.

Dead-letter queue handling depends on the delivery mode. In direct mode (default), the gateway does not provide dead-letter queue handling for webhook failures: delivery simply stops after the retry limit is reached. In queue (RabbitMQ) mode, webhook deliveries that exhaust their retries are routed to a dedicated dead-letter queue (`whatsapp.dlq.webhooks.delivery`), which a consumer drains for observability and manual follow-up.

## Failure Scenarios

Possible failure conditions:

- Backend endpoint unavailable
- Signature mismatch rejection
- Timeout during delivery
- Internal error during payload generation

In these scenarios:

- The gateway logs the failure.
- Retry mechanism applies.
- Final state reflects exhausted retries when limit reached.

## Ordering Guarantees

The gateway does not guarantee strict global ordering of webhook events.

Ordering may be influenced by:

- Queue mode
- Concurrency
- Retry timing

Backend systems should not rely on strict ordering without additional sequencing logic.

## Idempotency Expectations

Webhook events may be retried.

Backend systems must implement idempotency safeguards to avoid duplicate processing.

The gateway does not embed idempotency enforcement at the webhook layer.

## Security Boundary

Webhook endpoint security relies on:

- HMAC signature verification
- HTTPS transport
- Backend access control

The gateway does not enforce mutual TLS by default.

Security hardening should be implemented at infrastructure level if required.

## Observability

Operators should monitor:

- Webhook failure rates
- Retry frequency
- Backend response latency
- Maximum retry exhaustion events

Webhook reliability directly impacts system synchronization between the gateway and backend.
