# Production full upstream integration ? 2026-12-18

Baseline: `c2eb650ddb334fe9fcf01c57f883f9dc641f93f0` (origin/production).
Upstream: `ranxi2001/sub2api`, production `ea1035087be12e91659a45cc7ce001cc2d16981d` (2.30.1).
The merge includes upstream history rather than a selective patch import.

## Local behavior retained

- GPT catalogs advertise none, minimal, low, medium, high, xhigh, max and ultra. Live and synchronized capability refreshes cannot narrow that list. GPT-6.3 Astra retains medium as its local default.
- Locally declared GPT image inputs survive upstream catalog refreshes. New upstream audio support is retained where the selected account/protocol supports it. Image support alone does not imply original-detail support for GPT-6.2/6.3.
- GPT and Claude group identity filtering retains tool instructions, unknown identities, user content and group-managed prompts. Both management fields, persistence, authentication snapshots and HTTP/WS middleware remain wired.
- Dedicated web search bindings remain available. Without a binding, search selects an eligible supporting account in the group. Search-disabled and search-only modes retain their separate semantics.
- Configured same-account retries, disconnect cancellation, bounded draining, metering and per-attempt accounting remain active. Chat selection reuses the current retry context while retaining composite platform exclusions.
- Full replay history, exact tool call IDs, custom/freeform tools, namespace conversion, compaction and finite immutable-history projections are retained. Configured tool-result 5xx retries pin the account, request, credentials, model and egress.
- The local `disabled` reasoning mapping remains OpenAI-only. Existing custom billing/cache TTL/UltraFast controls remain present. Ordinary estimated balance reservations remain disabled by default; tests of reservation behavior opt in explicitly.
- Existing custom-menu embedded-page token integration remains compatible; stale URL tokens are replaced with the current token. The upstream OAuth application integration is also included.
- Pool mode retains the local default of no persistent cooldown. Model-not-found failover remains independent of writing account cooldown state.

## Upstream integration decisions

- Anthropic explicitly enabled payload passthrough follows upstream's raw request/response semantics and does not replay the POST. Stop/top-k compatibility retries remain on the compatibility forwarder. Administrators relying on compatibility rewriting should use the compatibility path instead of raw payload passthrough.
- An authoritative successful Responses terminal supersedes a provisional bare error. Buffered tools discarded with the provisional failure remain private.
- Foreign provider file IDs are rejected before conversion; validated DeepSeek file IDs are preserved on its native protocol paths. URL images, supported documents, cache controls and error tool results retain their carriers.
- Model-detection resources retain the upstream bytes and checksums. Exact gitattributes prevent Windows newline conversion of hash-verified assets.
- Ent files were regenerated from the combined schema. Migration filenames remain unchanged because migration history identifies full filenames, not numeric prefixes alone.

## Validation evidence

Detailed baseline, upstream, merged and rollback command outputs are stored in the external verification directory referenced by VERIFICATION.txt. Full suite results must be interpreted against both unmodified baselines; Windows filesystem, Unix-socket and existing fixture failures are recorded rather than represented as a clean suite.
This integration does not deploy the server or execute production database migrations.
