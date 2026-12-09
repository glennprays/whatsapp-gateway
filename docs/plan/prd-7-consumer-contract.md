# PRD 7: Consumer Contract (what an automated backend needs from the webhook side)

> Review draft. Follows the structure of PRD 0 to 6. Implementation detail is in [`blueprints/8-consumer-contract.md`](./blueprints/8-consumer-contract.md). Grounded in the source at commit `88ee93b` (tag `v0.16.1`).

## Progress

| Handle | Change | Effort | Ban-risk | Agreed | Status |
|---|---|---|---|---|---|
| WAGA-2 | `message.from_me` event (messages sent from the phone or WhatsApp Web) | M | none | yes | ☑ |
| WAGA-1 | `WEBHOOK_PRIVATE_ALLOWLIST` for private webhook targets | M | none | yes | ☑ |
| WAGA-4 | Media: MIME normalization, `hosted` and `error`, honor the fallback key, check before download | M | none | yes (a, b), new (c, d) | ☑ |
| WAGA-3 | `reply_to` quoted context on incoming messages | S | none | yes | ☐ |
| WAGA-7 | Inbound parse gaps: `reaction`, `revoke`, `edit`, drop protocol traffic, `raw_type` | M | none | new | ☐ |
| WAGA-5 | `X-Webhook-Timestamp` and `X-Webhook-Signature-V2` | S | none | yes | ☐ |
| WAGA-6 | `Retry-After` on pacing and read-budget 429s | S | none | new | ☐ |
| WAGA-0 | `GET /meta` capability discovery | S | none | new | ☐ |

Status legend as in [`README.md`](./README.md). "Agreed" says whether the owner already approved the change in the Parley design session. "New" items came out of reading the source afterwards and need a yes or no in "Decisions for Review".

## Problem Statement

The gateway is meant to sit under a backend that automates conversations. The first such backend, Parley (an AI customer service agent), was designed against the 0.16.0 source. Doing that exposed places where a correct consumer cannot be built, or can only be built with guesswork:

1. **The consumer cannot see what the account owner sends from the phone.** `HandleEvent` drops every own message (`handler.go:83`). An automated replier therefore talks over a human who is already answering. This is the single most damaging gap for any auto-reply use.
2. **The gateway and its consumer cannot share a private network.** Webhook targets that resolve to private addresses are refused at registration and at delivery, with no way to opt in. A `docker-compose` with both services, or local development, needs a public tunnel. The restriction is also not documented anywhere.
3. **Media payloads do not say whether the URL is usable.** On any failure `media.url` silently becomes the raw WhatsApp URL, which points to encrypted bytes. The key that should control this (`WEBHOOK_MEDIA_FALLBACK_TO_WHATSAPP_URL`) is read by no code. Voice notes are never re-hosted because their MIME type carries a parameter. Oversized and unsupported files are downloaded in full before they are rejected.
4. **A reply loses its reference.** When a customer answers a specific earlier message, the payload does not say which one.
5. **Reactions, edits and deletions look like unknown messages.** They arrive as `message.incoming` with `type: "unknown"`. A consumer that answers unknown content with "I cannot open this" ends up replying to a thumbs-up. Protocol traffic that is not a message at all takes the same path.
6. **Webhook signatures can be replayed.** The HMAC covers the body only.
7. **A rate-limited client has to parse English.** The wait time of a pacing rejection exists only inside the error text.
8. **A consumer cannot ask what the gateway supports.** It has to probe.

None of these is business logic. Each is about the gateway reporting faithfully what WhatsApp delivered, or about operating it safely next to its consumer. That keeps the work inside the system boundary ("transport and session only").

## Solution

Eight small, independent changes, each additive and backward compatible:

- A new opt-in event `message.from_me`.
- An explicit allowlist for private webhook targets, default empty.
- Media metadata that states the outcome (`hosted`, `error`), a normalized MIME type, a fallback key that works, and a cheap check before downloading.
- `reply_to` on incoming messages.
- Real types for reactions, edits and deletions, no webhook for protocol traffic, and `raw_type` on what remains unknown.
- A second, timestamped signature header next to the existing one.
- `Retry-After` where the wait is known.
- `GET /meta` listing version and active features.

No migration, one new config key, no change to anything sent to WhatsApp.

## User Stories

1. As a backend that auto-replies, I want to be told when the account owner sends a message from the phone, so that I stop replying in that conversation.
2. As a backend that auto-replies, I want that event only if I ask for it, so that an existing integration that treats every message webhook as incoming does not start answering its own owner.
3. As an operator, I want to run the gateway and my backend in one Docker network, so that I do not need a public URL for an internal webhook.
4. As an operator, I want private targets to stay blocked unless I name them, so that a compromised API token cannot make the gateway call internal services.
5. As a security reviewer, I want cloud metadata addresses to be impossible to allow, so that a careless allowlist cannot expose instance credentials.
6. As a consumer, I want `media.hosted` to tell me whether `media.url` can be fetched, so that I never download encrypted bytes or guess from the hostname.
7. As a consumer, I want to know why media is not hosted (`too_large`, `unsupported_type`, `download_failed`), so that I can tell the user something useful.
8. As a consumer, I want voice notes to be re-hosted like other audio, so that I can transcribe them.
9. As an operator, I want `WEBHOOK_MEDIA_FALLBACK_TO_WHATSAPP_URL=false` to actually remove the raw URL, so that the setting matches its documentation.
10. As an operator, I want the gateway not to download a 100 MB video it is going to reject, so that a stranger cannot make it burn bandwidth and memory.
11. As a consumer, I want to know which message a customer replied to, so that "yang ini berapa?" has a referent.
12. As a consumer, I want a reaction to arrive as a reaction, so that I do not answer a thumbs-up with an error message.
13. As a consumer, I want deletions and edits to name the message they change, so that I can update my copy.
14. As a consumer, I do not want webhooks for protocol traffic that is not a message, so that my logs and my handling stay clean.
15. As a consumer, I want what is still unknown to carry the protobuf field name, so that I can see what real users send and prioritize support.
16. As a webhook receiver, I want a timestamp inside the signed data, so that I can reject a captured request replayed later.
17. As a webhook receiver on the old scheme, I want the existing header unchanged, so that I do not have to deploy anything.
18. As an API client, I want a `Retry-After` header on pacing rejections, so that I back off for the right time without parsing prose.
19. As a consumer, I want to read the gateway's version and feature list in one call, so that I can enable features without probing.

## Implementation Decisions

### Event and filter semantics (WAGA-2)

- `message.from_me` joins `WebhookEventCatalog`.
- It is an **opt-in event**: `EventMatches("", "message.from_me")` is `false`. This is a deliberate exception to "empty filter means all events" and it must be documented next to that rule. The break risk named in `ROADMAP.md` section 3.3 (a consumer that parses every webhook as an incoming message) is acute here: such a consumer would reply to the owner's own messages.
- Only user content is emitted. Own reactions, edits, deletions and protocol traffic are not.
- The payload reuses the incoming builder, stays flat, and adds `from_me`, `to`, `to_addressing_mode`.
- No media download for own messages. The owner already has the file, and downloading it would add WhatsApp traffic for no consumer need.
- Queue mode and direct mode behave the same. The event name is derived from `Info.IsFromMe` in both.

### Webhook target policy (WAGA-1)

- One env key, parsed once at startup, wrong entries fail startup.
- Hostname entries trust the name. This is what Docker service names need, where the address is not known in advance. CIDR entries trust a range.
- Link-local ranges can never be allowed. An entry that overlaps them stops startup, `0.0.0.0/0` included. Link-local addresses stay blocked for allowlisted hostnames too.
- Enforced at registration, at the direct-delivery pre-check and in the dialer, so the three existing checks stay consistent.

### Media (WAGA-4)

- Sentinel errors in the downloader (ADR 0002 style) let the payload builder set `error` without string matching.
- `mime_type` in the payload becomes the normalized value. This is a visible change for a consumer that compared the raw string with parameters. It is listed under "Changed" in the changelog.
- The fallback key keeps its default (`true`), so no deployment changes behavior unless it sets the key.
- The pre-download check uses declared values and never replaces the post-download size check.

### Quoted context (WAGA-3)

- Read from `ContextInfo` of whichever content carries it.
- `sender` is reported as WhatsApp gave it, without device part. No extra lookup to turn a LID into a phone number: the consumer can match by `id`.
- `text` is a convenience capped at 200 characters. The gateway still stores nothing.

### Inbound parse gaps (WAGA-7)

- New `type` values inside `message.incoming` instead of new event names. A consumer that switches on `type` already has a default branch, and no subscription filter has to change.
- Protocol traffic other than deletions and edits is dropped before the buffer, the queue and the webhook.
- `raw_type` is the protobuf field name of the content, for the cases that stay `unknown`.

### Signature (WAGA-5)

- Additive headers. The V2 input is `timestamp + "." + body`, the same construction widely used by payment and developer platforms, so receivers can reuse existing verification code.
- The timestamp is per attempt. Dead-letter replays are therefore valid for receivers with a tolerance window.

### Rate limit header (WAGA-6)

- The duration travels in a typed error from the usecase to the HTTP layer. Message texts do not change.
- One helper writes error responses and sets the header. Used at least by the message and group handlers and by the global error handler.

### Capability discovery (WAGA-0)

- New route under `BasePath`, JWT-protected. The feature list is one slice in one file. Strings are stable identifiers.

### Config additions

| Key | Default |
|---|---|
| `WEBHOOK_PRIVATE_ALLOWLIST` | `""` |

### Contract sketches

Full shapes are in blueprint section 1. Short form:

```jsonc
// message.from_me (only for subscriptions that list it)
{ "event": "message.from_me", "from_me": true, "message_id": "...", "timestamp": 1765245600,
  "from": "<own jid>", "addressing_mode": "pn", "chat": "<conversation>",
  "to": "<other party>", "to_addressing_mode": "pn", "is_group": false, "type": "text", "text": "..." }

// message.incoming additions
{ "reply_to": { "id": "...", "sender": "...", "from_me": true, "text": "..." },
  "media": { "type": "audio", "mime_type": "audio/ogg", "size": 18234, "hosted": true, "url": "..." } }
{ "type": "reaction", "reaction": { "emoji": "👍", "target_id": "...", "target_from_me": true } }
{ "type": "revoke", "target_id": "..." }
{ "type": "edit", "target_id": "...", "text": "..." }
{ "type": "unknown", "raw_type": "liveLocationMessage" }
```

```
X-Webhook-Signature: sha256=<HMAC(secret, body)>                      (unchanged)
X-Webhook-Timestamp: 1765245600
X-Webhook-Signature-V2: sha256=<HMAC(secret, "1765245600." + body)>
```

## Edge Cases

Listed with their expected behavior in blueprint section 7. The ones that shaped the design:

- An "all events" subscription must not start receiving own messages.
- A message sent through the API must not come back as `message.from_me` (to be confirmed live, blueprint section 9).
- Own messages to groups and status are emitted like incoming ones are today. Filtering stays with the consumer.
- A quoted message sent under the account's LID must still report `from_me: true`.
- The declared file size is sender-controlled, so it can only be used to skip work, never to skip the real check.
- An allowlisted hostname is matched exactly. `parley.evil.example` does not match `parley`.
- A dead-letter replay hours later must still verify under V2.

## Error Semantics

| Situation | Result |
|---|---|
| Unparsable or link-local entry in `WEBHOOK_PRIVATE_ALLOWLIST` | process refuses to start, message names the entry |
| `POST /webhook` with a private target that is not allowlisted | 400 as today, same message |
| `POST /webhook` with `message.from_me` on a build without WAGA-2 | 400 unknown event (this is how a consumer probes) |
| Media not hosted | never an HTTP error. `media.hosted: false` plus `media.error` |
| Pacing or read-budget rejection | 429, unchanged body, plus `Retry-After` |
| Reach-out time lock, WhatsApp IQ 419 or 429 | 429 as today, no `Retry-After` |
| `GET /meta` without a valid token | 401 |

No new error codes. No change to existing status codes or bodies.

## Testing Decisions

- Every change starts with failing tests. The list is in blueprint section 8.
- No test needs a live client. Payload building, classification, the target policy, signing and error mapping are pure or can be driven with `httptest`.
- What only a paired device can prove is in the live checklist (blueprint section 9) and is ticked once before release.
- Existing tests that encode today's behavior and must be extended, not deleted: `TestEventMatches`, `TestIsKnownEvent`, `TestDispatcherSelectionSet`, `TestBuildWebhookPayloadMediaFailureFields`, the replay signature assertion in `webhook_dead_letter_test.go`, and the landing-page event chips in `cmd/docs-gen/main_test.go`.
- A route-versus-OpenAPI guard is not part of PRD 7: five existing routes are undocumented and would fail it.

## Decisions for Review

Each has a recommendation. Tick or overrule.

- [x] **Event name.** `message.from_me` (recommended: says exactly what it is) or `message.outgoing` (reads like API sends, which are `message.sent`).
- [x] **Opt-in rule.** Deliver `message.from_me` only when listed (recommended) or also to empty filters like every other event. The second is simpler to explain and unsafe for existing auto-repliers.
- [x] **Own messages in groups and status.** Emit and let the consumer filter (recommended, same as incoming) or restrict the event to one-to-one chats.
- [x] **Hostname entries in the allowlist.** Trust the name whatever it resolves to (recommended, needed for Docker service names) or accept CIDR entries only.
- [x] **`reply_to.text`.** Include a 200 character excerpt (recommended) or ids only.
- [x] **WAGA-4 c.** Make the dead fallback key effective (recommended) or remove the key like `HTTP_ORIGIN`.
- [x] **WAGA-4 d.** Check declared size and type before downloading (recommended).
- [x] **WAGA-7 shape.** New `type` values inside `message.incoming` (recommended, smallest change) or new events (`message.reaction`, `message.revoked`, `message.edited`) in the style of roadmap initiative 1.
- [x] **WAGA-7 protocol traffic.** Drop it (recommended) or keep emitting it as `unknown` with `raw_type: "protocolMessage"`.
- [x] **WAGA-0 placement.** New `GET /meta` behind JWT (recommended) or a `features` array added to the existing public `GET /health`, which already returns `version`.
- [x] **Release.** Ship all eight as 0.17.0 (recommended, one OpenAPI bump to 0.27.0) or release in two steps (WAGA-2, 1, 4 first).
- [x] **Allowlist entry overlapping link-local: fail startup** (`0.0.0.0/0` included).

## Doc Surfaces

Per change in blueprint section 10. Summary against `docs-surface-matrix.md`:

| openapi.yaml | llms.txt | env docs | docs/ui pages | Security wiki | CHANGELOG | SDK | MCP |
|---|---|---|---|---|---|---|---|
| events enum, `IncomingMessageMediaInfo`, `IncomingWebhookPayload`, new from-me payload, signature headers, `Retry-After`, `/meta`; bump to 0.27.0 | event list with opt-in rule, payload fields, V2 verification, env key, `/meta`; add the missing `session.reachout_timelocked` | `WEBHOOK_PRIVATE_ALLOWLIST` in wiki, `.env.example`, `CLAUDE.md`; fallback key comment | `architechture/webhook-flow.md`, `configuration/environment-variables.md`, `configuration/storage-configuration.md`, `installation/docker-deployment.md`, `security/important-security-consideration.md`, `getting-started/feature-matrix.md`, `landing.html` event chips | SSRF restriction (new section, it is undocumented today), allowlist, V2 signature and replay window | ✓ under Added, Changed, Fixed | trails (PRD 5): event, fields, V2 verify, `Retry-After`, `Meta()` | no change required |

## Out of Scope

- Delivery, read and played receipts, calls, undecryptable messages (roadmap initiative 1).
- A durable message store. `reply_to.text` is taken from the incoming message itself.
- Poll votes, live location updates, button and list replies as first-class types. They stay `unknown` and become visible through `raw_type`.
- Downloading or re-hosting media of own messages.
- Any change to pacing limits, to `EventMatches` for existing events, or to the idempotency contract.
- SDK and MCP updates (PRD 5 and 6).
- JWT revocation (declined in `ROADMAP.md` section 5).

## Dependencies & Sequencing

- No dependency on unshipped work. Everything builds on the multi-URL subscriptions, the event catalog and the unified payload builder that shipped by 0.16.0.
- Order: WAGA-2, WAGA-1, WAGA-4, WAGA-3, WAGA-7, WAGA-5, WAGA-6, WAGA-0. WAGA-0 goes last so its feature list matches what was merged. WAGA-3 and WAGA-7 touch the same builder and are easiest back to back.
- WAGA-3 and WAGA-7 close the "inbound-parse gaps" listed in `ROADMAP.md` section 9 (reply context and reactions). Contacts-array and live location stay open.
- One changelog section, one release (0.17.0), one OpenAPI bump (0.27.0).
- The consumer (Parley) detects each feature at runtime and runs without all of them, so nothing here blocks it. WAGA-2 is the one its demo depends on.
