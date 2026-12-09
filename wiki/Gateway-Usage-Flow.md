# Gateway Usage Flow

This guide explains the complete flow for using the WhatsApp Gateway API, from registration to sending messages and receiving webhooks.

## Overview

The WhatsApp Gateway follows a simple workflow:

1. **Register** - Get a JWT token for accessing the gateway
2. **Login** - Connect to WhatsApp using QR code or pairing code
3. **Configure Webhook** - Set up webhook to receive WhatsApp events
4. **Send/Receive Messages** - Use the API to interact with WhatsApp

## Step 1: Register and Get JWT Token

Before using any gateway endpoint, you must first register to obtain a JWT token.

### Endpoint: `POST /api/v1/register`

**Request Body:**
```json
{
  "phone_number": "6281234567890",
  "secret_key": "your_secret_key"
}
```

**Example using cURL:**
```bash
curl -X POST http://localhost:3000/api/v1/register \
  -H "Content-Type: application/json" \
  -d '{
    "phone_number": "6281234567890",
    "secret_key": "my_secret_key_123"
  }'
```

**Response:**
```json
{
  "token": "eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9..."
}
```

**Important Notes:**
- The `phone_number` should be in international format without '+' or spaces (e.g., "6281234567890" for Indonesia)
- The `secret_key` is your authentication secret (configured in the gateway's environment)
- Save the returned JWT token - you'll need it for all subsequent requests
- The token expires after the duration specified in `JWT_DURATION_MINUTES` (default: 60 minutes)

### Using the JWT Token

Include the JWT token in the `Authorization` header for all subsequent API calls:

```bash
Authorization: Bearer eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9...
```

## Step 2: Login to WhatsApp Account

After registering, you need to authenticate with WhatsApp. There are two methods:

### Method A: QR Code Login

This is the most common method, similar to WhatsApp Web.

#### Endpoint: `POST /api/v1/login/qr_code/{format}`

**Parameters:**
- `format`: Either `json` or `html`

**Example (JSON format):**
```bash
curl -X POST http://localhost:3000/api/v1/login/qr_code/json \
  -H "Authorization: Bearer YOUR_JWT_TOKEN"
```

**Response (JSON):**
```json
{
  "qr_code": "data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAA...",
  "expires_in": 300
}
```

**Example (HTML format):**
```bash
curl -X POST http://localhost:3000/api/v1/login/qr_code/html \
  -H "Authorization: Bearer YOUR_JWT_TOKEN"
```

**Response (HTML):**
```html
<img src='data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAA...'/>
```

**Steps:**
1. Request a QR code from the endpoint
2. Display the QR code (it's a base64-encoded PNG image)
3. Open WhatsApp on your phone → Settings → Linked Devices → Link a Device
4. Scan the displayed QR code
5. Wait for authentication to complete (the QR code expires after 5 minutes)

### Method B: Pairing Code Login

Alternative method using an 8-digit pairing code.

#### Endpoint: `POST /api/v1/login/pair_code`

**Example:**
```bash
curl -X POST http://localhost:3000/api/v1/login/pair_code \
  -H "Authorization: Bearer YOUR_JWT_TOKEN"
```

**Response:**
```json
{
  "pair_code": "12345678",
  "expires_in": 300
}
```

**Steps:**
1. Request a pairing code from the endpoint
2. Open WhatsApp on your phone → Settings → Linked Devices → Link a Device
3. Select "Link with phone number instead"
4. Enter the 8-digit pairing code
5. Wait for authentication to complete (the code expires after 5 minutes)

### Check Login Status

You can check if you're logged in at any time:

#### Endpoint: `GET /api/v1/login/status`

**Example:**
```bash
curl -X GET http://localhost:3000/api/v1/login/status \
  -H "Authorization: Bearer YOUR_JWT_TOKEN"
```

**Response:**
```json
{
  "authenticated": true
}
```

## Step 3: Configure Webhook (Optional but Recommended)

Webhooks allow the gateway to notify your backend when WhatsApp events occur.

### What Events Are Supported?

The gateway sends webhook notifications for:
- **Incoming messages** (`message.incoming`) - When you receive a message on WhatsApp
- **Own messages** (`message.from_me`, opt-in) - When the account owner sends a message from the phone, WhatsApp Web or desktop. Only subscriptions that list `message.from_me` in `events` receive it; an empty filter does not. Use it to pause an auto-replier while a human answers. `from` is the account's own number, `to` is the other party (one-to-one chats only), media is never downloaded (`media.hosted: false`, no `url`). Messages sent through this gateway's API are not echoed.
- **Outbound status** (`message.queued`, `message.sent`, `message.failed`) and **session lifecycle** (`session.*`)

To receive `message.from_me`, register with an explicit filter, for example `"events": ["message.incoming", "message.from_me"]`.

**Note:** For detailed information about webhook payload structure and additional events, refer to the [Swagger documentation](../docs/swagger.yaml).

### Register a Webhook

#### Endpoint: `POST /api/v1/webhook`

**Request Body:**
```json
{
  "url": "https://your-backend.com/webhook/whatsapp",
  "hmac_secret": "optional_secret_for_signature_verification"
}
```

**Example:**
```bash
curl -X POST http://localhost:3000/api/v1/webhook \
  -H "Authorization: Bearer YOUR_JWT_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{
    "url": "https://your-backend.com/webhook/whatsapp",
    "hmac_secret": "my_webhook_secret_123"
  }'
```

**Response:**
```json
{
  "success": true
}
```

**Parameters:**
- `url` (required): Your backend endpoint that will receive webhook notifications
- `hmac_secret` (optional): If provided, the gateway will sign webhook payloads with HMAC for verification

### Webhook Payload

When a WhatsApp event occurs, the gateway will send a POST request to your webhook URL:

**Example Incoming Message Event:**
```json
{
  "event": "message",
  "timestamp": "2024-01-15T10:30:00Z",
  "data": {
    "message_id": "msg_123456",
    "from": "6281234567890@s.whatsapp.net",
    "text": "Hello from WhatsApp!",
    "timestamp": 1705318200
  }
}
```

### Verifying Webhook Signatures

If you provided an `hmac_secret`, webhook requests will include an `X-Webhook-Signature` header of the form `sha256=<hex_signature>`, where the signature is the HMAC-SHA256 of the **raw request body** (before any JSON parsing). Verify it like this:

> ⚠️ The header is `X-Webhook-Signature` (not `X-Signature`), and it includes the `sha256=` prefix — strip it before comparing. Compute the HMAC over the **raw bytes**, not a re-serialized object.

**Python Example:**
```python
import hmac
import hashlib

def verify_webhook(raw_body: bytes, signature_header: str, secret: str) -> bool:
    # signature_header looks like "sha256=<hex>"
    if not signature_header.startswith("sha256="):
        return False
    expected = hmac.new(
        secret.encode(),
        raw_body,  # raw request body bytes
        hashlib.sha256,
    ).hexdigest()
    received = signature_header[len("sha256="):]
    return hmac.compare_digest(expected, received)
```

**Node.js Example:**
```javascript
const crypto = require('crypto');

function verifyWebhook(rawBody, signatureHeader, secret) {
  // signatureHeader looks like "sha256=<hex>"
  if (!signatureHeader.startsWith('sha256=')) return false;
  const expected = crypto
    .createHmac('sha256', secret)
    .update(rawBody) // raw request body bytes / Buffer
    .digest('hex');
  const received = signatureHeader.slice('sha256='.length);
  return crypto.timingSafeEqual(
    Buffer.from(expected),
    Buffer.from(received),
  );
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
	// signatureHeader looks like "sha256=<hex>"
	if !strings.HasPrefix(signatureHeader, "sha256=") {
		return false
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(rawBody) // raw request body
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

- `"pn"` — `from` is a callable `@s.whatsapp.net` phone number.
- `"lid"` — the only available identifier was an opaque `@lid` (typically a group participant whose phone number couldn't be resolved). Do **not** assume `from` is dialable in this case; treat it as an opaque sender key.



### Managing Webhooks

**Get current webhook:**
```bash
curl -X GET http://localhost:3000/api/v1/webhook \
  -H "Authorization: Bearer YOUR_JWT_TOKEN"
```

**Delete webhook:**
```bash
curl -X DELETE http://localhost:3000/api/v1/webhook \
  -H "Authorization: Bearer YOUR_JWT_TOKEN"
```

## Additional Resources

For detailed API specifications and all available endpoints, refer to:
- [Swagger Documentation](../docs/swagger.yaml) - Complete API reference with request/response examples

## Important Notes

1. **Token Management**: JWT tokens expire after the configured duration. Implement token refresh in your backend.
2. **Webhook Reliability**: Ensure your webhook endpoint is always accessible and responds quickly (< 5 seconds).
3. **Rate Limiting**: WhatsApp may rate limit your requests. Implement appropriate backoff strategies.
4. **Phone Number Format**: Always use international format without '+' (e.g., "6281234567890")

## Next Steps

- [Security Considerations](Security-Considerations.md) - **Important security warnings** (must read!)
- [Environment Variables](Environment-Variables.md) - Configure your gateway
- [Development Guide](Development-Guide.md) - Set up your development environment

---

[← Back to Home](Home.md)
