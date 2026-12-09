# Security Considerations

This page outlines critical security considerations and warnings for using the WhatsApp Gateway safely and responsibly.

## CRITICAL WARNING

**THE WHATSAPP GATEWAY MUST ALWAYS BE WRAPPED BY A PROPER BACKEND SERVICE**

**DO NOT directly integrate this gateway with end-user applications or expose it to the public internet without a protective backend layer.**

## Major Security Concern: JWT Token Vulnerability

### The Problem

There is a critical security design consideration you must understand:

**If you generate two JWT tokens for the same phone number, BOTH tokens can access the WhatsApp account once either token successfully logs in.**

### Example Scenario

```
1. User A registers phone number "6281234567890"
   → Receives JWT Token 1

2. User B registers the SAME phone number "6281234567890"
   → Receives JWT Token 2

3. User A logs into WhatsApp using Token 1
   → User A can now send/receive messages

4. ⚠️ SECURITY ISSUE: User B can ALSO access the same WhatsApp
   session using Token 2, even though User A logged in!
```

### Why This Happens

The gateway associates JWT tokens with phone numbers, not with individual sessions. Once a phone number is authenticated with WhatsApp, ANY valid JWT token for that phone number can access the WhatsApp session.

### Security Implications

This design means:
- Multiple users could potentially control the same WhatsApp account
- Unauthorized access is possible if JWT tokens are not properly managed
- No session isolation between different token holders for the same phone number

## Required Protection: Backend Wrapper

To mitigate these security risks, you **MUST** implement a proper backend service that:

### 1. Controls Token Generation

Your backend should:
- **Authenticate users properly** before allowing them to register
- **Implement strict authorization** to prevent unauthorized phone number registration
- **Track which users are authorized** for which phone numbers
- **Prevent duplicate registrations** for the same phone number from different users
- **Invalidate or revoke tokens** when users should no longer have access

**Example Backend Logic:**
```python
# DON'T allow anyone to register any phone number
def register_whatsapp(user_id, phone_number):
    # WRONG - No authorization check
    # return gateway.register(phone_number)
    
    # RIGHT - Verify user owns this phone number
    if not verify_user_owns_phone(user_id, phone_number):
        raise Unauthorized("You don't own this phone number")
    
    # Check if phone is already registered to another user
    if is_phone_registered_to_another_user(phone_number, user_id):
        raise Conflict("Phone number already registered")
    
    # Only then register with gateway
    token = gateway.register(phone_number)
    store_token_mapping(user_id, phone_number, token)
    return token
```

### 2. Implements Access Control

Your backend must:
- **Validate user identity** before proxying requests to the gateway
- **Ensure users can only access their own phone numbers**
- **Log all access attempts** for auditing
- **Implement rate limiting** to prevent abuse

**Example Backend Proxy:**
```python
@app.post("/send-message")
def send_message(user_id, phone_number, recipient, message):
    # Verify user is authorized for this phone number
    if not user_authorized_for_phone(user_id, phone_number):
        raise Forbidden("Not authorized for this phone number")
    
    # Get the stored JWT token for this user's phone
    jwt_token = get_user_gateway_token(user_id, phone_number)
    
    # Proxy the request to gateway
    return gateway.send_message(jwt_token, recipient, message)
```

### 3. Manages Session Lifecycle

Your backend should:
- **Track active sessions** per user
- **Implement session timeouts**
- **Force logout** when users should lose access
- **Monitor for suspicious activity** (e.g., same phone number accessed from multiple IPs)

### 4. Secures Webhooks

Your backend must:
- **Verify webhook signatures** using the HMAC secret
- **Validate the source** of webhook requests
- **Route webhook events** only to authorized users
- **Sanitize webhook data** before processing

Each subscription carries its **own** HMAC secret. The gateway stores it
encrypted at rest and **never returns it** — `GET /webhook` exposes only a
`has_hmac` boolean per subscription. A subscription registered without a secret
is delivered **unsigned** (empty signature key); if you require signatures,
always register a secret and reject unsigned deliveries at your receiver.

**Example Webhook Handler:**
```python
@app.post("/webhook/whatsapp")
def handle_webhook(request):
    # Verify HMAC signature (header: X-Webhook-Signature, format: "sha256=<hex>")
    signature = request.headers.get('X-Webhook-Signature')
    if not verify_hmac(request.body, signature, WEBHOOK_SECRET):
        raise Unauthorized("Invalid signature")
    
    # Parse the event
    event = parse_webhook_event(request.body)
    
    # Route to appropriate user based on phone number
    user = get_user_by_phone(event['phone_number'])
    if user:
        notify_user(user, event)
```

## Additional Security Best Practices

### 1. Environment Security

- **Never commit secrets** to version control
- **Use environment variables** for all sensitive configuration
- **Rotate secrets regularly** (JWT secret, HMAC keys, etc.)
- **Use different secrets** for development and production
- **Restrict access** to the `.env` file on production servers

### 2. Network Security

- **Never expose the gateway directly** to the public internet
- **Use a reverse proxy** (Nginx, Apache) with proper SSL/TLS
- **Implement IP whitelisting** if possible
- **Use VPC or private networks** in cloud environments
- **Enable firewall rules** to restrict access

#### Reverse Proxy & Forwarded Headers (HTTP 463)

> **Two unrelated things are numbered 463.** This section is about the
> **load-balancer HTTP status**. If you are chasing a log line that reads
> `failed to send message: server returned error 463`, that is a **WhatsApp
> message-send nack**, not an HTTP status and nothing to do with proxies — see
> [Reach-out time lock](#reach-out-time-lock-whatsapp-send-error-463) below.

`HTTP 463 (too many forwarded IP addresses)` is returned by the **load balancer**,
not by the gateway — it fires when the inbound `X-Forwarded-For` header carries
more IPs than the LB permits (commonly 30, AWS/GCP L7 style). It happens when a
long proxy chain (Cloudflare → nginx → LB → gateway) each *appends* to the header,
or when a client sends a pre-populated / spoofed `X-Forwarded-For` that keeps
growing.

**Fix it at the edge, not in the gateway:**

- At the **outermost trusted proxy**, *reset/replace* `X-Forwarded-For` with the
  real client IP rather than appending to whatever the client sent
  (e.g. nginx `proxy_set_header X-Forwarded-For $remote_addr;`, or Cloudflare's
  `CF-Connecting-IP`). This is the definitive fix for 463.
- **Keep the proxy chain short** — every hop that appends adds an IP.
- On the gateway, set **`TRUSTED_PROXIES`** to your immediate hop(s) and
  (optionally) **`PROXY_HEADER`** so `c.IP()` resolves the real client from a
  trusted source. With `TRUSTED_PROXIES` empty the gateway trusts no proxy and a
  spoofed `X-Forwarded-For` is ignored, but this does **not** prevent the LB-level
  463 — that must be handled at the edge.

#### Reach-out time lock (WhatsApp send error 463)

`failed to send message: server returned error 463` is a **nack from WhatsApp on
an outbound message** — the reach-out time lock
(`NackCallerReachoutTimelocked`). WhatsApp requires a privacy token (`tctoken`)
before an account may open a conversation with someone it has no prior history
with, and rate-limits accounts that reach out to strangers. It is enforcement,
not a fault, and it lifts on its own.

The gateway answers it with **`429 Too Many Requests`**, so treat it as a
back-off signal:

- **Do not retry the same recipient in a loop.** Retrying is what escalates the
  enforcement toward a full temporary ban.
- Subscribe to **`session.reachout_timelocked`** (fields: `is_active`,
  `enforcement_type`, `time_enforcement_ends`) to learn about the restriction
  proactively instead of inferring it from failed sends. `is_active: false` is
  emitted when the lock lifts.

**It is most likely to bite a freshly-paired number**, which has no conversation
history and therefore no tokens. To avoid it:

- **Warm the account before bulk outreach** — let recipients message it first,
  or start with numbers that already have history.
- Keep the outbound pacer enabled (`OUTBOUND_PACE_*`); its per-recipient cap and
  token bucket are the main defence against tripping this at all.
- Do not treat a newly-registered number as immediately usable for cold sends.

### 3. Database Security

- **Encrypt the database** at rest (especially for PostgreSQL)
- **Use strong database passwords**
- **Enable SSL/TLS** for database connections
- **Restrict database access** to gateway application only
- **Regular backups** of WhatsApp session data
- **Monitor for unauthorized access**

### 4. JWT Token Security

- **Use strong JWT secrets** (minimum 32 characters, cryptographically random)
- **Set appropriate token expiration** (balance security vs. usability)
- **Implement token refresh mechanism** in your backend
- **Consider token revocation** for compromised accounts
- **Never expose JWT tokens** in URLs or logs
- **Store tokens securely** in your backend (encrypted if possible)
- **Mint short-lived tokens** — the gateway intentionally does **not** revoke JWTs on logout (revocation is the wrapping backend's job, per the threat model in §"Gateway Must Be Wrapped"). A token stays valid until natural expiry, so the backend should mint short-lived tokens (or rotate the token on logout) for sensitive deployments. `JWT_TOKEN_DURATION_MINUTES` is clamped to 1..525600 (24h..1y); out-of-range values reset to the 24h default.

### 5. Webhook Security

- **Webhook targets are SSRF-guarded.** A webhook URL whose host resolves to a private address (loopback, `10.0.0.0/8`, `172.16.0.0/12`, `192.168.0.0/16`, unique-local IPv6) is refused at registration and at delivery; the dialed address is re-checked after DNS resolution and redirects are not followed. This stops a leaked JWT from turning the gateway into a probe of your internal network.
- **Private targets are opt-in.** `WEBHOOK_PRIVATE_ALLOWLIST` (default empty) names the private hostnames, CIDRs or IPs you trust, for example the Docker service of your backend. Keep it as narrow as possible: an allowlisted hostname is trusted whatever it resolves to. Link-local addresses (`169.254.0.0/16`, `fe80::/10`, cloud metadata) are blocked for every target and cannot be allowlisted; an overlapping entry, including `0.0.0.0/0`, stops startup.
- **Always use HMAC verification** for webhooks
- **Use HTTPS endpoints** for webhook URLs
- **Validate payload structure** before processing
- **Implement replay attack protection**: verify `X-Webhook-Signature-V2` (HMAC over `X-Webhook-Timestamp + "." + body`) and reject timestamps more than 300 seconds old
- **Rate limit webhook processing**
- **Log all webhook events** for auditing

### 6. Logging and Monitoring

Implement comprehensive logging:
- **Authentication attempts** (successful and failed)
- **API access patterns** (unusual activity detection)
- **Webhook deliveries** (success and failures)
- **Error conditions** (for debugging and security monitoring)
- **Token generation events**

**Important:** 
- Never log JWT tokens, passwords, or HMAC secrets
- Sanitize logs to remove sensitive data
- Implement log rotation and retention policies

### 7. Swagger Documentation

- **Disable Swagger in production** (`ENABLE_SWAGGER=false`)
- If enabled in production:
  - Use **strong credentials** for Swagger access
  - Change default username/password from `.env.example`
  - Consider IP whitelisting for documentation access
  - Monitor access to documentation endpoints

### 8. Recipient Addressing

- **Pass E.164 numbers only.** The gateway does **not** normalize national-format or
  leading-zero numbers (e.g. `0812…`, `00812…`) — it has no caller-country context and will
  address them literally, delivering to the wrong number. Normalizing to E.164 is the wrapping
  backend's responsibility (consistent with "the gateway must be wrapped").
- **`@lid` is best-effort.** A `@lid` recipient (a privacy-preserving linked id, e.g. from a
  group participant) is **not guaranteed dialable** — delivery works only when a signal
  session / PN mapping already exists. Do not treat a `@lid` as a phone number.
- The `chat` field accepts group JIDs (`@g.us`); ensure your access control (below) authorizes
  the account for the groups it sends into.

### 9. Admin / Metrics Plane

- The admin plane (`GET /admin/sessions`, `/admin/sessions/{phone}`, `/metrics`) is served at
  the **ROOT path** and is **operator-only, cross-tenant** — any caller with the bearer sees
  **every** account (masked). It is **NOT** for tenants. Keep it on a private network / behind
  your reverse proxy, never on the public edge.
- **Dark by default.** With `ADMIN_API_SECRET` unset, the routes are **not registered** and
  return `404` — deliberately not a `401`, so an unconfigured plane never confirms it exists.
  Set a strong, random `ADMIN_API_SECRET` (e.g. `openssl rand -base64 32`) before enabling.
- The bearer is compared with `crypto/subtle.ConstantTimeCompare`. `/metrics` additionally
  requires `METRICS_ENABLED=true` and is unreachable without the secret.
- Metrics **never** label by phone number (bounded cardinality); per-account detail is only on
  the bearer-gated `/admin/sessions`. The inventory is **per-instance** — behind a load balancer,
  scrape/inspect each node.

### 10. Group & Community Mutations (ban risk)

Group/community mutations are the **highest-ban-risk** surface: mass-adding strangers to groups
and mass-joining via invite links are exactly the automated-abuse patterns WhatsApp bans for. The
gateway ships these gated **default-safe**, and the wrapping backend should keep them that way
unless it has verified consent for the specific action.

- **Master toggle, hidden when off.** `GROUP_MANAGEMENT_ENABLED` (default `true`) gates the entire
  mutation/invite/join-request/community surface. When `false` those routes are **not registered**
  → `404` (never `403`), so a disabled surface never confirms it exists. Reads stay up.
- **Bulk add and mass-join now default ON, covered by pacing.** `GROUP_ADD_PARTICIPANTS_ENABLED`
  (default `true`) allows `POST /group/participants action=add` and add-on-create;
  `GROUP_JOIN_VIA_LINK_ENABLED` (default `true`) allows `POST /group/join`. These bulk-op vectors
  were previously gated off as an interim measure; the outbound pacer + ban gate (see below) now cap
  their rate and halt them under a ban, so the gates default on. Set either to `false` to
  **hard-disable** that vector (`403`, before any server call) — do so if your backend cannot verify
  the target consented to be added or the join is human/paced.
- **Batch cap.** `GROUP_MAX_PARTICIPANTS_PER_REQUEST` (default `256`) bounds a single batch; the
  gateway rejects oversized batches with `400` before hitting WhatsApp.
- **Self-guard.** Removing/promoting/demoting your own number is rejected (`400`); use
  `POST /group/leave`. Partial per-participant failures are a `200` with `results[]`, so a single
  privacy-blocked or non-member entry never masquerades as a whole-request success.
- **Non-admin actions surface as `403`.** The server rejects admin-only mutations by a non-admin;
  the gateway maps that to `403` — do not retry-loop.

### 11. Outbound Pacing & Ban Safety

A single in-process **outbound pacer** governs **every** outbound WhatsApp action — all `POST
/message/*` sends, react/edit/delete, mark-read, typing/presence, and all group/community mutations
— in **both** direct and queue modes. It is the primary defence against the send-rate patterns
WhatsApp bans for, in three ordered layers:

- **Ban gate (auto-resume).** While the account is under a WhatsApp temporary ban (read from the
  persisted `session_status` store) every outbound action is rejected with `429` until the ban
  expires; it resumes automatically. When no explicit `ban_expires_at` is known, a fallback hold of
  `OUTBOUND_PACE_BAN_DEFAULT_HOLD_SECONDS` (default 3600) applies.
- **Per-recipient hard cap.** More than `OUTBOUND_PACE_PER_RECIPIENT_REQUESTS` (default 10) actions
  to the **same** recipient within `OUTBOUND_PACE_PER_RECIPIENT_WINDOW_SECONDS` (default 60) is
  rejected with `429` — never paced or queued.
- **Per-account token-bucket pace.** A sustained `OUTBOUND_PACE_RATE_PER_SECOND` (default 1/s) with
  burst `OUTBOUND_PACE_BURST` (default 5). In `pace` mode (the default) an over-budget call
  **blocks/waits** up to `OUTBOUND_PACE_MAX_WAIT_SECONDS` (default 30) plus jitter for a token and
  only `429`s if none frees up; in `reject` mode it `429`s immediately.

This **replaces** the earlier best-effort per-account action cap that throttled mark-read/typing/
react. It is also why the group bulk-add and join-via-link gates now default on — pacing plus the
ban gate cover the bulk-op ban risk (both remain toggleable to `false` to hard-disable).

> **The pacer is per gateway instance (single-node), not distributed.** Each node enforces its own
> budget; a multi-instance deployment does **not** share one ceiling. For a cluster-wide outbound
> limit, put an external limiter in front or route sends through the RabbitMQ queue. When
> `OUTBOUND_PACE_ENABLED=false` the pacer is bypassed entirely and only the fallback reject-only
> `MESSAGE_RATE_LIMIT_*` limiter applies.

## Encryption and Data Protection

### HMAC Master Key

The `WHATSAPP_WEBHOOK_HMAC_ENCRYPTION_MASTER_KEY` is critical:
- **Protects webhook HMAC secrets** at rest in the database
- **Must be 32 hexadecimal characters** (16 bytes for AES-128)
- **Generate using**: `openssl rand -hex 16`
- **Never change** without migrating existing data (will make encrypted secrets unreadable)
- **Backup securely** before rotating

### Data at Rest

- WhatsApp session data is stored in the configured database
- Consider encrypting:
  - Database files (SQLite)
  - Database connections (PostgreSQL with SSL)
  - Filesystem where database files reside
  - Backup storage

### Data in Transit

- Always use HTTPS/TLS for:
  - API communication with the gateway
  - Webhook delivery URLs
  - Database connections (PostgreSQL)
- Configure TLS properly:
  - Use modern TLS versions (1.2+)
  - Strong cipher suites
  - Valid certificates from trusted CAs

## 🚦 Deployment Recommendations

### Development Environment

```
✅ SQLite database
✅ Swagger enabled
✅ Detailed logging
✅ Development secrets
❌ Public internet exposure
```

### Production Environment

```
✅ PostgreSQL database with SSL
✅ Strong, unique secrets
✅ Backend wrapper for access control
✅ Webhook HMAC verification
✅ Comprehensive monitoring
✅ Regular security audits
✅ Network isolation (VPC/private network)
❌ Direct public access
❌ Swagger documentation (or very restricted)
❌ Default credentials
```

## Security Checklist

Before deploying to production, ensure:

- [ ] Gateway is behind a secure backend wrapper
- [ ] Strong, unique secrets for all configuration values
- [ ] PostgreSQL database with SSL enabled
- [ ] Webhook HMAC verification implemented
- [ ] JWT tokens managed securely in your backend
- [ ] Swagger documentation disabled or heavily restricted
- [ ] HTTPS/TLS enabled for all communication
- [ ] Network access restricted (firewall/VPC)
- [ ] Comprehensive logging and monitoring in place
- [ ] Regular backup strategy implemented
- [ ] Incident response plan documented
- [ ] Security audit completed
- [ ] Team trained on security best practices

## What to Do If Compromised

If you suspect a security breach:

1. **Immediately rotate all secrets**:
   - JWT_SECRET
   - SECRET_KEY
   - WHATSAPP_WEBHOOK_HMAC_ENCRYPTION_MASTER_KEY
   - Database passwords

2. **Force logout all sessions**:
   - Call `/logout` endpoint for all registered numbers
   - Clear the database if necessary

3. **Audit access logs**:
   - Review all authentication attempts
   - Check for unusual API usage patterns
   - Examine webhook delivery logs

4. **Notify affected users**:
   - Inform users of the potential breach
   - Request they re-authenticate

5. **Review and patch**:
   - Identify the vulnerability
   - Apply security patches
   - Update security measures

## Additional Resources

- [OWASP API Security Top 10](https://owasp.org/www-project-api-security/)
- [JWT Best Practices](https://tools.ietf.org/html/rfc8725)
- [Webhook Security Best Practices](https://webhooks.fyi/security/overview)

## Reporting Security Issues

If you discover a security vulnerability in the WhatsApp Gateway:

1. **Do NOT open a public issue**
2. Contact the maintainers privately
3. Provide detailed information about the vulnerability
4. Allow time for a fix before public disclosure

---

## Final Warning

**This gateway is a powerful tool but must be used responsibly. Always prioritize security and never expose it directly to end users. Implement a proper backend wrapper with authentication, authorization, and access control.**

The maintainers of this gateway are not responsible for security breaches resulting from improper deployment or usage.

---

[← Back to Home](Home.md)
