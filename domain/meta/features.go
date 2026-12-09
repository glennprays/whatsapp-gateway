// Package meta holds the capability list served by GET /meta.
package meta

// Features returns the stable feature identifiers active in this process, in
// a fixed order. Never rename an identifier: consumers switch on them.
// webhook.private_allowlist is listed only when WEBHOOK_PRIVATE_ALLOWLIST is set.
func Features(privateAllowlist bool) []string {
	f := []string{
		"event.message.from_me",
		"incoming.reply_to",
		"media.hosted",
		"incoming.kinds",
		"webhook.signature_v2",
		"send.retry_after",
	}
	if privateAllowlist {
		f = append(f, "webhook.private_allowlist")
	}
	return f
}
