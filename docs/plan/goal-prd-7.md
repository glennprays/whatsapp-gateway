# GOAL: PRD 7, consumer contract

Implement the eight changes of `docs/plan/prd-7-consumer-contract.md` in this repository (the WhatsApp gateway), following `docs/plan/blueprints/8-consumer-contract.md`. Ship them as release 0.17.0.

## What done looks like

- All eight handles are committed on `dev`, each with its tests: WAGA-2 (`message.from_me`), WAGA-1 (`WEBHOOK_PRIVATE_ALLOWLIST`), WAGA-4 (media `hosted` and `error`, MIME normalization, working fallback key, check before download), WAGA-3 (`reply_to`), WAGA-7 (`reaction`, `revoke`, `edit`, no webhook for protocol traffic, `raw_type`), WAGA-5 (timestamped signature), WAGA-6 (`Retry-After`), WAGA-0 (`GET /meta`).
- With no new configuration and no change on the consumer side, behavior is identical to 0.16.0, except the documented ones: reactions, edits and deletions get real types, protocol traffic no longer produces webhooks, and `media.mime_type` is normalized.
- `go build ./...`, `go vet ./...` and `go test ./...` pass.
- Every doc surface in blueprint section 10 is updated, `docs/openapi.yaml` is at 0.27.0, `CHANGELOG.md` has the 0.17.0 section, the PRD progress table is ticked per handle and the tracker row once at the end.

## Read first

1. `docs/plan/prd-7-consumer-contract.md` (what and why, decisions for review)
2. `docs/plan/blueprints/8-consumer-contract.md` (grounding with file and line, contracts, ordered edit list, tests)
3. `CONTEXT.md`, `docs/adr/0002-whatsmeow-error-sentinels.md`, `docs/plan/docs-surface-matrix.md`
4. `docs/ui/assets/docs/getting-started/system-boundary.md` and `design-principles.md`

## Rules

- One commit per handle on `dev`, in the order given: WAGA-2, WAGA-1, WAGA-4, WAGA-3, WAGA-7, WAGA-5, WAGA-6, WAGA-0. One pull request `dev` to `main` at the end. Do not merge it, do not tag.
- Tests first. For each handle write the failing tests listed in blueprint section 8, then implement. Do not delete existing tests: extend the ones the blueprint names.
- The line numbers in the blueprint are from commit `88ee93b` (tag `v0.16.1`). Open the files and confirm before editing.
- Confirm every whatsmeow name in the module cache of the pinned version before using it (blueprint section 2).
- Additive only. No existing field, header, status code, error text or default changes, except where the PRD says so explicitly.
- Stay inside the system boundary: transport and session only. No business logic, no message store.
- Secure by default: the allowlist is empty by default, `message.from_me` is opt-in, link-local targets can never be allowed.
- Keep `BuildWebhookPayload` the single payload authority for direct and queue mode. Keep `toIncomingMessage` in step for `type` values and `reply_to`.
- If constructor signatures outside `internal/whatsapp` change, run `make generate` for Wire. The blueprint avoids this by passing config-derived values inside `NewManager`.
- Docs are part of done. Update them in the same pull request as the code.
- No em dashes or en dashes in new text.

## Decisions for review

The PRD lists twelve decisions, all ticked by the owner. Implement the ticked option. Do not wait for an answer.

## Do not stop early

Do not stop after a plan or after one handle. Stop only when all eight are committed, the pull request is open and the checks above pass, or when blocked by something only a human can do.

The live checklist (blueprint section 9) needs a paired WhatsApp device. You cannot do it. When everything else is done, report the checklist as open, with the exact steps for the owner.

If the blueprint and the code disagree, the code wins: record the difference in the pull request description and continue with the intent of the PRD.
