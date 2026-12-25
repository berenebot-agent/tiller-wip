# Changelog

All notable changes to Tiller Router are recorded here. This project follows
semantic versioning conventions where practical; while the version is `0.x`,
the API and deployment behavior may still change between minor releases before
a stable `1.0`.

## [Unreleased]

### Changed

- OAuth provider cards that are disconnected or need signing in again now show a
  red status badge and grey out the cached quota bars.

## [0.1.4] - 2026-12-10

### Upgrade notes

- **Back up the data directory and encryption key first** if you have not
  already. Migrations run automatically at startup, so a backup is the rollback
  path.
- No database schema changes since `0.1.3` and no configuration changes are
  required, so existing installations upgrade in place.
- Existing security controls and hosted-mode requirements remain unchanged.
- Docker users: `docker pull ghcr.io/dellarb/tiller-router:0.1.4`.

### Fixed

- First-run setup and login now work behind HTTPS-terminating reverse proxies
  such as Nginx Proxy Manager and Caddy without additional Tiller configuration.
- Reduced password-manager interference with provider credentials, API keys,
  search boxes and configuration fields.

### Tests

- Added regression tests for reverse-proxy authentication and password-manager
  compatibility.

## [0.1.3] - 2026-12-07

### Upgrade notes

- **Back up the data directory and encryption key first** if you have not
  already. Migrations run automatically at startup, so a backup is the rollback
  path.
- No database schema changes since `0.1.2` and no configuration changes, so
  existing installations upgrade in place.
- Telemetry is off until an administrator enables it, and `DO_NOT_TRACK=1`
  keeps it off. The QuollCall dependency raises two direct dependencies (see
  Dependencies below); nothing else moves.
- Docker users: `docker pull ghcr.io/dellarb/tiller-router:0.1.3`.

### Added

- Opt-in pseudonymous installation telemetry through QuollCall (operated by HGO
  Labs). It is off until the installation administrator enables it from a
  non-blocking consent banner or Settings → Privacy & Telemetry (the platform
  console's Telemetry tab in hosted mode; tenants cannot see or change it).
  Reports contain configuration counts, logical request, fallback and
  provider-attempt counters and fixed error categories, never prompts, bodies,
  keys, model names or tenant data. The page lists every field and previews the
  next report. `DO_NOT_TRACK=1` forces it off. See `docs/TELEMETRY.md`.
- Two telemetry consent modes: **Count my install** (a random install ID, app
  version and basic platform details, with no metrics or error counts) or
  **Share usage metadata** (the full set). The banner offers both choices and
  **Don’t share data**, which saves the choice to keep sharing disabled.
- The consent banner and settings page preview the exact report each option
  would send, a stored consent with an unsupported level fails closed (reads as
  undecided), and the Feedback form lists the exact technical-context fields
  it attaches.
- The Feedback dialog includes email and GitHub links and a server-relayed
  submission form for general feedback, feature requests and bug reports.
  Successful submissions show a confirmation, and closing returns to the
  current tab. Feedback works with telemetry off.

### Changed

- Graceful shutdown is bounded to about 8 seconds: in-flight requests get 3
  seconds after SIGTERM, requests still running (typically long streams) are
  then interrupted, and the Activity writer gets 3 seconds to flush, inside
  Docker's default 10-second stop timeout. Interrupted requests are recorded in
  Activity as `interrupted_shutdown` (shown as "interrupted by shutdown", not as
  a client hang-up) and answered with `503`. Stream-time-limit and
  account-suspension errors likewise return their real HTTP statuses (`504` and
  `403`) instead of `502`.
- Self-hosted Settings → Logging shows Activity storage sizes (total, detailed
  error bodies, message bodies and other) with a one-click clear for each
  category. Sizes are measured once and cached, shown immediately with a
  spinner while they are recalculated, and the previous figures are kept if a
  recalculation fails. Local mode only; clearing is scoped to the current
  account's rows.
- A non-streaming Chat Completions request that is served by a Messages or
  Responses upstream now returns `content` as a string (or `null` for
  tool-call-only replies) instead of a content-part array, which strict
  clients such as litellm rejected.
- Provider model filters ("Show retired") now default to hiding retired models.
- Hosted: the Umami integration can send a `tiller_page_load` event for each
  counted page load, and page-path reporting inside the analytics frame is
  fixed. The frame loads its bootstrap inline under a hash-restricted CSP.
- The container image now sets `TILLER_TELEMETRY_DEPLOYMENT=docker`, the
  deployment label it reports with telemetry and feedback context.

### Fixed

- Non-streaming requests served by an upstream that always streams are fully
  aggregated before a response is committed, so an empty or stream-error
  upstream response can use ordered fallback or return a real error. Omitted
  `stream` flags stay on the JSON path for SDK callers.
- A valid provider OAuth token keeps being served when an early refresh fails
  (for example a transient token-endpoint error), and refresh recovery is bound
  to the current connection and the credential the provider actually rejected.
- Activity: duplicate error boxes in the history table, mobile cards and Live
  Activity pane are gone, the reasoning-omitted notice is a compact marker, and
  mobile Live Activity cards fit one row. Queued Activity bodies are capped in
  memory so a burst of large captured bodies cannot exhaust it.
- Mobile permission groups collapse and expand correctly, and a cancelled
  passkey sign-in now says so clearly.

### Dependencies

- Adding the QuollCall SDK (v0.1.0-rc2) raises `modernc.org/sqlite` to v1.63.0
  and `golang.org/x/crypto` to v0.59.0, with their transitive set
  (`golang.org/x/sys` v0.50.0, `modernc.org/libc` v1.80.1,
  `modernc.org/memory` v1.12.1, `github.com/mattn/go-isatty` v0.0.24,
  `github.com/ncruces/go-strftime` v1.1.0, `github.com/dustin/go-humanize`
  v1.1.0).

### Documentation

- Guides are renamed to upper-case names and simplified:
  `docs/BACKUP-RESTORE.md`, `docs/MANAGEMENT-API.md` and
  `docs/CLIENT-INTEGRATIONS.md`. The internal history-rewrite note and
  provider-terms review are removed from the tree.
- Telemetry policy leads with plain-language privacy commitments
  (`docs/TELEMETRY.md`).
- The README describes opt-in telemetry just below the usage section, and its
  guide links point at the renamed files.

## [0.1.2] - 2026-11-30

### Upgrade notes

- **Back up the data directory and encryption key first.** No database schema
  changes since `0.1.1` and no configuration changes; existing installations
  upgrade in place with automatic migrations.
- Docker users: `docker pull ghcr.io/dellarb/tiller-router:0.1.2`.

### Added

- **Provider cards lead with quota meters.** Live quota now sits directly under
  the card header as full-width meters: limit name and reset time on the left,
  a large used percentage on the right, and a bar that turns amber at 75% and
  red at 90%. Model count, API types and catalogue refresh age move to a quiet
  footer line, so the card keeps its size. Reset copy reads "resets in 2h 17m"
  instead of the ambiguous "2h 17m left".

### Changed

- **OAuth refresh failures are classified instead of retried blindly.** A
  provider whose stored credential already needs reconnecting is skipped up
  front with a `provider_oauth_*` failure class rather than being called again,
  and on a direct route that now answers `503` with the same fixed class
  instead of a generic upstream error. The virtual chain falls through to the
  next candidate.
- **One token exchange serves concurrent callers.** Requests that meet an
  expired credential at the same time share a single token-endpoint call, and a
  rotation completed by another caller can satisfy a request still holding the
  old token, so a rejected credential no longer triggers a second exchange.
- Provider OAuth inference recovery and refresh failures now log a fixed
  outcome reason (`not_connected`, `reconnect_required`, `unavailable`,
  `timeout`, `cancelled`, `superseded`, `error`) with account, provider and
  client request IDs, and never the credential itself.
- Provider OAuth dialog spacing is improved.

### Fixed

- Provider catalogue refresh recovers after a transient token failure instead
  of leaving the provider stuck as unavailable.
- Concurrent rotations are serialised per account and provider, and a refresh
  superseded by another caller reports `superseded` rather than overwriting the
  newer credential.

### Security

- **The analytics frame is sandboxed and source-checked.** The frame assigned
  an untrusted query value to `script.src`, guarded only by an HTTPS check
  (CodeQL `js/xss`, alert 15). Its CSP now carries `sandbox allow-scripts`, so
  the document keeps an opaque origin even when opened top-level, and it serves
  an inert page with no script element unless the source exactly matches the
  stored script URL of an enabled integration. The console always passes the
  stored value.

## [0.1.1] - 2026-11-24

### Upgrade notes

- **Back up the data directory and encryption key first.** Migrations run
  automatically at startup; a backup is the rollback path.
- The only schema change since `0.1.0` is migration `057` (body logging). No
  configuration changes are needed.

### Added

- **Opt-in capture of full request and response bodies.** Detailed logging can
  now capture messages for successful requests as well as errors, through a
  global default plus a per-client override (`log_all_bodies`: `inherit`,
  `always` or `never`). Body capture is off by default in every mode; enabling
  Activity logging on its own does not start storing bodies.
- **Captured bodies in Activity.** Opening Activity details loads the request
  and response bodies, including for direct and fallback requests, on desktop
  and mobile. The management Activity list API returns body-presence flags;
  fetch the bodies at `GET /api/admin/activity/{id}/bodies` or through CSV
  export.
- Hosted Settings links to the Privacy Policy alongside the opt-in body logging
  controls.
- Provider details are tracked in browser history (`#providers/<id>`), so Back
  and a reload return to that provider instead of the list.

### Changed

- The per-IP signup budget is 20 attempts per hour (was 5). The per-email budget
  stays at 5 per hour, which is the limit that bounds mailbox flooding and is
  not shared between unrelated users.
- Console login is challenged with Turnstile on every attempt when the console
  shares the public port, and never when it is served on its own
  `TILLER_PLATFORM_PORT` listener, where the widget is not mounted at all.

### Fixed

- **An omitted `stream` field now means non-streaming.** An OpenAI SDK caller
  that left `stream` out was handed raw SSE frames whenever the target protocol
  streams (Codex Responses always does), so SDKs returned a string instead of a
  `ChatCompletion` and consumers reported "no choices". An omitted field now
  takes the same path as `"stream": false`; only an explicit `true` relays
  incrementally.
- **Every Activity failure renders as a clickable error box.** Pre-attempt
  failures (`model_not_found`, `protocol_unavailable`,
  `virtual_model_unavailable`) and ordered-fallback requests used to show a bare
  red class name with no model, status or drill-down, and a rendered attempt
  sequence hid the request-level error. Failures now show model name, a
  one-line summary and full details (class, provider message, bodies, status,
  latency), consistently in the table, mobile cards and Live Activity.
- Admin assets are served with a content-derived `ETag` and honour
  `If-None-Match`, so a rebuilt console cannot run a stale cached bundle against
  a newer API until a hard reload.
- Activity CSV export buffers captured bodies one row at a time instead of for
  the whole export.

### Security

- **A refused login no longer extends the lockout window.** `allowAttempt`
  re-armed the window on every refused call, in a branch that short-circuited
  before the expiry check, so a client that kept retrying — or a shared egress
  address such as an office NAT or VPN — could be denied indefinitely. The
  window is now anchored at the key's first attempt; refusals neither count nor
  move its end.
- **Hosted body logging stays opt-in for both scopes.** The account-wide and
  per-client body settings both default to off, and `SECURITY.md` records what
  capture stores, how retention applies and that CSV export includes it.

## [0.1.0] - 2026-11-20

First non-prerelease version, ending the `0.1.0` beta series. Tiller Router is
still pre-`1.0`: the management API, migrations and provider compatibility
surface may change between minor releases, and breaking changes will be called
out here.

This section covers everything since `0.1.0-beta.5`. Betas 6 to 10 were
published without their own changelog sections; their release notes are on
GitHub:
[beta.6](https://github.com/dellarb/tiller-router/releases/tag/v0.1.0-beta.6),
[beta.7](https://github.com/dellarb/tiller-router/releases/tag/v0.1.0-beta.7),
[beta.8](https://github.com/dellarb/tiller-router/releases/tag/v0.1.0-beta.8),
[beta.9](https://github.com/dellarb/tiller-router/releases/tag/v0.1.0-beta.9),
[beta.10](https://github.com/dellarb/tiller-router/releases/tag/v0.1.0-beta.10).

### Upgrade notes

- **Back up the data directory and encryption key first.** Migrations run
  automatically at startup, and starting an older binary against a newer
  schema is refused by default, so a backup is the rollback path.
- Coming from beta.10 or later: the only schema change is migration `056`
  (hosted traffic totals); no configuration changes are needed.
- Coming from an earlier beta: read the upgrade notes of each GitHub beta
  release you skip. The ones that need action are hosted-only:
  `TILLER_PLATFORM_ADMIN_PASSWORD` must be at least 16 characters (beta.9),
  hosted signup sets the password on the email-verification page (beta.9), a
  dedicated platform console port must be firewalled or VPN-restricted
  (beta.10), and management API discovery renamed `request_body_bytes` to
  `admin_request_body_bytes` (beta.10).
- Docker users following `:latest` now receive stable releases only (see
  below).

### Known limitations

- **Burst limits on non-streaming responses.** At most 32 non-streaming upstream
  responses are buffered at once, process-wide. Beyond that, an attempt fails
  immediately instead of queuing, and the client receives
  `502 upstream_response_too_large` even though the response was not too
  large. In load testing this first appeared above 40 concurrent
  non-streaming requests; streaming requests are not affected. A retryable
  "busy" status is planned.
- **First burst after a restart.** Until the client-key verification cache
  warms, a burst of new connections can receive
  `429 authentication_temporarily_unavailable` with `Retry-After: 1`. SDKs
  that retry 429 recover automatically.

### Release and container images

- **Stable release tags publish stable images.** `v0.1.0`-style tags now pass
  the release workflow and publish `0.1.0`, `v0.1.0`, `0.1`, `stable` and
  `latest`. Prerelease tags (`-alpha.N`, `-beta.N`, `-rc.N`) publish their
  version tag and `alpha`/`beta` channel tag only and **no longer move
  `latest`**, so `ghcr.io/dellarb/tiller-router:latest` now always means the
  newest stable release. Use `:beta` to follow prereleases. Stable GitHub
  releases take their notes from this file.

### Security

- **Account-link start is no longer a password oracle.**
  `POST /api/auth/google/link/start` called `identity.VerifyPassword` directly
  instead of the shared `reauthenticateSensitive` helper, so a session cookie
  could confirm the account password at full request rate with a distinct
  correct/incorrect answer, while every other password prompt was locked out
  after five failures. It now inherits the shared 5-failure, 15-minute lockout,
  and a correct password is refused exactly like a wrong one while locked. A
  guessed password was worth more than the guess itself: it authorised this same
  route to attach an attacker-controlled identity, which disables password
  sign-in and survives session revocation.

- **The per-account console budget now covers every console route.** It was
  charged at each `handleManage` registration, so the token lifecycle routes,
  the account export, password change and the audit view — all registered with
  the plain authentication wrapper — could be called in a loop for free while
  doing bcrypt and full-table work. The charge now happens in
  `requireAdmin`/`requireUser`, and the `requireManage` cookie path no longer
  charges a second time. The numbers are unchanged (60/min per account, 10/min
  for whole-table reports).

- **Console write bodies are bounded and admitted.** Management writes applied a
  32 MiB cap but never acquired the request-body admission gate, so a modest
  burst of large admin bodies was held in memory with no admission check. Writes
  now pass through the per-account inference gate and the cap is 4 MiB.

- **The 10-token-per-account cap is atomic.** The count was read and the row
  inserted as separate statements, so a concurrent burst overshot the cap. The
  count is now part of the `INSERT`; the cap is one of the compensating controls
  for minting tokens without step-up, so it has to be exact.

- **Operator diagnostics are registered only on the listener that issues the
  operator credential.** `/api/admin/debug/memory` (and the pprof prefix when
  `TILLER_DEBUG_PPROF` is set) sat on the public mux behind
  `requirePlatform`, so a console cookie authenticated a customer-origin request
  and enabling pprof would have published heap dumps there. They now live with
  the platform routes, and 404 on the customer origin.

- **The console's non-Secure cookie is an accepted, visible downgrade.** When
  the dedicated console listener is reached without TLS or a trusted
  `X-Forwarded-Proto: https`, its session cookie cannot be `Secure`. That is kept
  deliberately (refusing it would turn a proxy misconfiguration into a console
  outage for a VPN-only deployment), but it is no longer silent: the console
  shows a banner, the server logs the peer, and `GET /api/platform/session`
  reports `console_insecure`. `SECURITY.md` records the residual. A same-origin
  rejection on console login now logs the cause instead of only returning 400.

- **Outbound block list covers the remaining special-use ranges.**
  `192.88.99.0/24` (deprecated 6to4 relay anycast), `2001:2::/48` (IPv6
  benchmarking) and `3fff::/20` (documentation) are global-unicast and were
  dialable.

- **Third-party analytics runs in an isolated frame.** The vendor script is no
  longer injected into the console document. It loads in
  `/analytics-frame.html`, embedded as a sandboxed iframe (`allow-scripts` only,
  so no `allow-same-origin`), which gives it an opaque origin: it cannot read
  the console's DOM or cookies, and its `/api/...` requests are cross-origin and
  uncredentialed. The operator's analytics origin is also removed from the
  console's own Content-Security-Policy — that policy keeps
  `script-src 'self'` and `connect-src 'self'` — and appears only in the frame's
  dedicated policy. Previously a compromised analytics script shared the
  dashboard document and could call the API with the user's session. Behaviour
  is unchanged for operators: analytics remains consent-gated and still
  measures signed-in console traffic.

- **Provider upstream URLs are locked for fixed-vendor and OAuth types.** Their
  Base URL is read-only (API: `base_url_locked`), so a stored credential cannot
  be redirected to another host. Types whose URL is the point of the type
  (`generic-openai`, `vllm`, Azure OpenAI, Bedrock, Cloudflare) stay editable,
  but moving to a different host now requires `confirm_credential_reset` and
  clears the stored credential in the same update; the edit form accepts a
  replacement credential in the same save. The notification webhook's stored
  Authorization header is likewise dropped when the webhook host changes
  without a replacement header.
- **Platform console on its own port.** Hosted deployments can set
  `TILLER_PLATFORM_PORT` to serve `/platform` and `/api/platform/*` on a
  separate listener (published to a VPN or loopback only); the main listener
  returns 404 for them. When unset the console stays on the main port with a
  startup warning and an in-console banner.

### Added

- **Hosted management API rate-limit headers.** Token responses carry
  `X-RateLimit-Limit/Remaining/Reset`; a `429` sets an accurate `Retry-After`
  (seconds until the window ends) and a body with `limit`, `window_seconds` and
  `retry_after`. The per-account budget is now a fixed window, so refused
  requests no longer extend the block.
- **Self-documenting management API, on local and hosted.** `/api/admin`
  (guide), `/api.json` (discovery) and the new `/api/openapi.json` (OpenAPI 3.1)
  are generated from the routes the server registers, so they cannot drift —
  catalogue-template routes, previously missing from the guide, are now listed.
  Hosted instances serve them too, with the hosted limits. New
  `docs/MANAGEMENT-API.md` is the GitHub-facing guide. The discovery field
  `request_body_bytes` is renamed `admin_request_body_bytes` (it only describes
  admin JSON requests), and `offset_max` is added.
- **Management API tokens in hosted mode.** Hosted customers can now create
  `mt-tr-` tokens under Settings → Management API. Hosted tokens are stricter
  than local ones: new tokens default to a 30-day expiry (no expiry is
  allowed), access is capped at read/write, each account may hold 10, and all of
  an account's tokens share a 60 requests/minute budget. Suspending or deleting
  the account revokes tokens immediately; "sign out everywhere" asks whether to
  revoke them too (password resets leave them alone). A security email is sent
  when a token is created.
- **Per-client detailed error body logging.** Each client key now carries its
  own mode for detailed error content: *inherit* (the default, follow the
  account-wide Detailed Error Logging setting), *always* (capture failed request
  and provider error bodies even when the account setting is off) or *never*
  (never capture them, even when the account setting is on). A client set to
  *never* keeps its request metadata but stores no body content. Hosted mode
  rejects *always*, as it does account-wide.
- **Live request rows on Activity.** A scrolling table beneath the graph shows
  one row per logging-enabled request, filling in its target, outcome, latency,
  and token metadata. Running requests stay above completed requests; completed
  rows leave the live view after 30 seconds without deleting Activity history.
  A clickable Fallback badge expands the ordered attempt chain, including skips,
  and holds the row until collapsed. Mobile uses the same request-level cards.
  The view starts fresh on navigation, reconciles missed updates after connection
  loss, and caps unexpanded completed rows at 200 with an omission notice.
  Live updates contain metadata only; detailed error bodies remain in the
  existing authenticated Activity history, never in the live feed.
- **First-party hosted traffic totals.** Platform Settings gains a server-side
  totals switch, separate from browser analytics and off by default. When
  enabled, Platform Overview shows daily UTC counts of landing/login, privacy
  and terms page loads and of self-service account creations, kept for 90
  days. Only the date, metric and count are stored. Hosted mode only; see
  `docs/ADVANCED.md`.
- **Upstream GitHub link in the console top bar.**

### Changed

- **Detailed error logging is now opt-in in hosted mode too.** Hosted accounts
  could not enable it at all, so a provider error whose message was something
  like "HTTP 400: Bad Request" left nothing to diagnose — the upstream body was
  simply never stored. The account switch and the per-client
  `inherit`/`always`/`never` override now behave identically in local and
  hosted mode, still defaulting to off, still bounded to 1 MiB, still
  admin-gated. With both switches off (the default) hosted persists no body
  content, exactly as before; capture happens only when the account operator
  asks for it. Stored bodies contain prompt content and appear in Activities
  and CSV exports, and turning the setting off does not purge bodies already
  stored.
- **Quieter usage cells.** Every token cell (Clients, Providers → Models,
  Virtual models, mobile model cards and Activity history) now shows the cache
  share and cost as bare figures — `484.85 Mtok` over `97%  $1.02` — instead of
  repeating "cached" and "est." on every row. The meaning moved into each
  figure's tooltip, with an assistive-text word retained, and the unit now sits
  tight against its number instead of being pushed away by the wider lower row.
  Provider cards drop the same "est." suffix.
- **Activity graph readability.** Increase lane headings and node labels to
  17px, secondary labels to 14px, and adjust text bounds and row spacing to
  keep graph lines clear of the larger labels. Inline Fallback buttons match
  the height and corner radius of their adjacent resolved-model boxes.
- **Activity widescreen layout.** At viewport widths of 1900px and above,
  Activity uses the available page width to show the graph beside the live
  request table, including on 1920×1080 displays. Smaller desktop layouts stay
  stacked and mobile keeps its cards. Resolved models use the same green/red
  outcome boxes as Activity history, with the Fallback button inline on the
  right of the model box.

### Fixed

- **OAuth token refresh no longer races.** Refresh writes are fenced so a
  stalled refresh cannot overwrite newer credentials. A caller that arrives
  after a refresh has already completed re-reads the token, so it no longer
  starts a second, redundant upstream refresh. Forced refreshes (operator
  refresh, reconnect probe) still always reach the provider.
- **Provider-card refresh spinner no longer sticks.** Returning to Providers
  could leave a card showing "Refreshing" after the check had finished.
- **Console touch and input fixes.** Catalogue-editor switches toggle on tap
  and have a larger touch target, completed switch clicks are honoured, and
  search boxes no longer offer browser autofill history.
- **Platform console route matching.** Only the platform console's own entry
  routes are served as the console.
- **Third-party licence files match the shipped modules.** The image now
  derives licence file names and versions from the Go module graph, so the
  bundled notices cannot drift from the dependencies actually compiled in.
- **Cache invalidation no longer signs other tenants out.** Client-key,
  management-token and customer/platform session caches fenced every
  verification with one process-wide counter, so rotating a key or logging out
  in one account failed a concurrent cache miss in another closed as a 401
  (and charged that account's brute-force limiter). Mutations now mark only
  the credential, user or account they touch; a verification fails closed only
  when its own principal changed after it began. A transient database error
  during sliding renewal keeps the existing session expiry instead of signing
  the user out. `TILLER_TRUSTED_PROXY` accepts a comma-separated list, so a CDN
  in front of the reverse proxy no longer collapses per-IP limits onto edge
  addresses.
- **Transactions retry SQLite snapshot contention.** A read-then-write
  transaction that loses its WAL snapshot to a concurrent commit fails with
  `SQLITE_BUSY_SNAPSHOT`, which `busy_timeout` does not retry. `RunTx` and the
  Activity write transaction now retry that class of error a few times with
  jittered backoff instead of surfacing an immediate failure on the request
  path.
- **OAuth redirect callbacks are bound to the starting browser.** `/auth/callback`
  accepted a leaked `state` from any client; the flow start now sets an
  `HttpOnly` cookie scoped to the callback path and the callback requires it
  before consuming the state. Dormant for now (`claude.RedirectCallbackSupported`
  is false) but safe to enable.
- **Provider-terms record ships with the source tree.**
  The [historical provider terms review](https://github.com/dellarb/tiller-router/blob/9a05820e04a76c9fbd492ee6399073abef375b39/docs/provider_terms_review.md) was moved under `repo/docs/`, matching the code
  comments that reference it.
- **Prompt-cache percentage across provider accounting conventions.** Stored
  `input_tokens` now always means the whole prompt: Anthropic's uncached
  Messages count has its cache read/write tokens folded in at ingestion, while
  OpenAI- and DeepSeek-style totals were already inclusive. The cache share is
  `cache_read / input_tokens` everywhere (Activity rows and the usage
  aggregates), preventing provider-convention double counting. Estimated costs
  subtract the cache counts uniformly. Historical rows retain their original
  values because upstream accounting provenance was not recorded; cache-creation
  metrics alone do not prove exclusive input accounting.
- **Translated Chat stream cache details.** Usage frames now include
  `prompt_tokens_details.cached_tokens` when the Messages upstream reports
  cache reads, including an explicit zero.
- **Observable reasoning-history degradation.** Responses encrypted history
  routed to Messages is omitted instead of rejecting the request. Discarded
  assistant reasoning is flagged even without tool calls, persisted as the
  metadata-only `reasoning_stripped` Activity field, shown in history, and
  included in Activity/account CSV exports. Signed Claude details remain intact.

### Removed

- **Bulk revoke control in Settings → Management API.** The "Revoke browser-managed
  tokens" card is gone, along with its confirmation copy; individual tokens keep
  their Rotate and Delete actions. `POST /api/admin/api-tokens/revoke-all` remains
  available for scripts.

## [0.1.0-beta.5] - 2026-10-12

Fifth public beta. Adds headless administration over the management API,
Activity export improvements, and provider correctness fixes for Codex and
DeepSeek.

### Added

- **Management API tokens (local mode).** Settings → Management API lets you
  mint `mt-tr-` bearer tokens that drive the same JSON REST API the dashboard
  uses, so scripts and agents (for example a Hermes agent) can manage providers,
  models, virtual routes, client keys, settings, and monitoring without a
  browser session. Each token carries per-area access with escalating levels —
  read ⊂ write ⊂ delete — across Providers, Virtual models, Client keys,
  Settings, and Monitoring. Tokens are bcrypt-hash-only and shown once; they
  support optional expiry, rotation, revocation, and revoke-all. Token
  management itself is browser-only (a token can only introspect itself), and
  backup export, identity operations, setup, debug endpoints, and the live SSE
  stream are never token-reachable. Local mode only; hosted instances have no
  token routes. A built-in usage guide is served at `/api/admin` (and `/api`) —
  rendered HTML for people, `text/markdown` for agents that request it — and the
  one-time secret dialog links straight to it. A machine-readable discovery
  document is served at `/api.json` (or `/api` with `Accept: application/json`).
- **Headless embedding bootstrap.** Setting `TILLER_ADMIN_API_KEY` (or
  `TILLER_ADMIN_API_KEY_FILE`) seeds a single full-power management token named
  `boot-admin` at boot, so a host application can run Tiller as an embedded LLM
  gateway and provision it entirely over the API with no browser. The seed is
  never logged; rotating the env value and restarting replaces and immediately
  invalidates the previous credential. Local mode only; a seed key counts as a
  configured instance for first-run setup purposes.

### Changed

- **Codex models now advertise their real context ceiling.** Discovery reads
  `max_context_window` and prefers it over the client session default
  (`context_window`), falling back when the backend omits the max. Six of the
  seven Codex models move from a 272000 advertised context to 872000, so Codex
  clients (opencode, CodexUI, Hermes) compact later. Note that sessions crossing
  272K input tokens fall into OpenAI's 2x input / 1.5x output billing tier.
- **Activity export.** "Export CSV" is right-aligned next to "Clear activity",
  the export dialog gains a custom from/to date range alongside the 24h/7d/30d/All
  presets, and the Global activity card has its own account-wide export via
  `GET /api/admin/activity/export`.
- **Usage API.** `GET /api/admin/usage` (and the live SSE snapshot) now includes a
  `client_key_names {id: name}` map so client-keyed aggregates can be labelled in
  one request instead of cross-referencing `/api/admin/client-keys`.
- **Activity export token provenance (breaking).** Token counts now carry their
  source. The Activity CSV replaces the single `input_tokens_estimated` boolean
  with `input_tokens_source` and `output_tokens_source`, each `provider` (the
  upstream reported it) or `estimated` (a local heuristic used because the
  provider omitted usage), or blank when the request recorded no count of that
  kind. `/api/admin/usage` replaces `tokens_estimated` with `client_token_sources`,
  `virtual_token_sources`, and `real_token_sources`, each splitting a group's
  input total into `reported` and `estimated` windows (1h/24h/7d). **This is a
  breaking change to the export and usage envelope** — the old
  `input_tokens_estimated` column and `tokens_estimated` field are removed. Token
  totals are unchanged: they still include estimated counts; the source fields
  only make the mix transparent so an export can separate provider-reported
  accounting from local estimates. The `estimated_cost_micros` /
  `provider_cost_micros` cost provenance is unaffected, and its cost-side count
  field is renamed internally (`CostWindows.EstimatedRows`) purely to stop the
  name colliding with the new token-side term.

### Fixed

- **DeepSeek reasoning round-trip.** DeepSeek ignores OpenRouter's
  `reasoning.enabled` object and, with tools present, requires `reasoning_content`
  on every prior assistant turn. Requests carrying a foreign history failed with
  HTTP 400. The router now maps the toggle onto DeepSeek's native `thinking.type`,
  back-fills an empty `reasoning_content` where it is missing, and classifies any
  remaining round-trip 400 as `reasoning_roundtrip_required` (request-shaped, so
  it no longer cools a healthy target).
- **Ollama Cloud quota.** The adapter probes `/api/balance` first (the current
  subscription-window shape) and falls back to the legacy `/api/usage` shapes, so
  the provider card works on either build. The quota poller also warms its cache
  on boot and retries a failed provider on the short retry cadence.
- **Bootstrap token lifecycle.** The env-seeded `boot-admin` token is explicitly
  environment-managed: browser/API lifecycle mutations return
  `409 environment_managed_token`, bulk revocation excludes it and reports the
  exclusion, and the UI hides its lifecycle controls.
- **Exclusive bearer authentication.** An `Authorization` header always selects
  bearer authentication, even when its value is empty, and never falls back to
  cookie auth.

## [0.1.0-beta.4] - 2026-10-09

Fourth public beta. Re-publishes the 0.1.0-beta.3 feature set with a release-gate
fix so the multi-architecture image and `latest` tag publish correctly, plus the
changes below accumulated since beta.3.

### Added

- **DNS resolver fallback.** When the configured DNS transport or servers fail,
  the router can retry resolution against an ordered fallback list (Cloudflare
  then Google by default) via `TILLER_DNS_FALLBACK_SERVERS`. Valid replies —
  including NXDOMAIN and empty answers — never fall through; only transport or
  server failures do. Set to `off` to disable, or to a comma-separated list of
  `IP`/`IP:port` resolvers to override.

### Changed

- **First-run docs and compose simplification.** README first-run guidance now
  points at the browser setup wizard as the primary path, and the compose example
  is trimmed accordingly.

### Fixed

- **Quota reset countdown over 24h.** Reset windows longer than a day now render
  as `Nd Yh left` instead of a large hour count (e.g. `30h 0m left`).
- **Release gate failing on the hosted pprof config test.** The test wrote to
  the default `/data` directory, which is not writable on the CI runner, so the
  `v0.1.0-beta.3` release gate failed at `go test` and the image-publish job was
  skipped — `latest` stayed pinned to beta.2. The test now uses `t.TempDir()`.
- **CI masking non-zero test/vet/build exits.** The `go test`, `go vet`, and
  `go build` steps piped output through `tee` without `pipefail`, so a failing
  step reported `tee`'s success. CI now fails correctly on a red gate.

## [0.1.0-beta.3] - 2026-10-05

Third public beta. Highlights: a hosted multi-tenant product shell with plans
and quotas, passkeys and a unified local/hosted operator identity, first-run
setup for self-hosted installs, thin Go and Python gateway clients, and a
security-hardening pass from the pre-SaaS release review.

### Added

- **Local first-run setup.** A local instance started without
  `TILLER_USERNAME`/`TILLER_PASSWORD` now boots instead of failing: the first
  visitor gets a one-time setup page to create the administrator credential
  (8+ characters, argon2id hash-only) and is signed straight into a guided
  onboarding wizard. With no admin configured, `GET /api/runtime` reports
  `setup_required` and the router logs a warning each boot until the instance
  is claimed. The setup endpoint is same-origin checked, per-IP rate-limited,
  and one-shot (404 after the claim). After setup, the reused hosted onboarding
  wizard (provider → client key → optional virtual route → connect snippet)
  auto-opens with the same completion semantics as hosted. Environment
  credentials still skip setup entirely and now hide the wizard, matching the
  previous env-admin experience.
- **DB-backed local admin credential.** Local login verifies the stored
  credential (argon2id) instead of comparing environment strings. Environment
  values seed/override it at boot (rewriting the hash and revoking sessions);
  the wizard writes it directly, so a wizard-created credential survives
  restarts with no environment set. The administrator username is persisted
  for display (`platform_settings.admin_username`).

- **Thin Go and Python gateway clients** under `clients/`, using Tiller's public
  HTTP interface or an explicit OpenRouter profile. Includes normalized catalogs
  and tri-state capability filters, native Chat/images/tools/JSON/reasoning
  requests, streaming with terminal-error detection, usage and safe errors,
  shared fixtures, runnable examples, installed-wheel tests and real Tiller HTTP
  integration coverage.
- **Optional consent-gated hosted analytics.** The platform dashboard can enable
  web analytics for hosted pages (Umami primary; Plausible or a custom https
  script URL). Disabled by default. When enabled, the script is requested only
  after the visitor accepts the bottom consent banner, and the operator's origin
  is added to the hosted Content-Security-Policy. Consent is stored client-side;
  no server-side analytics collection is added. Matomo is not supported.
- **Hosted product shell (private alpha).** The hosted product now has plan
  entitlements (creation limits, concurrent-stream and monthly-request limits,
  Activity retention clamp), all enforced only in hosted mode and operator-
  tunable from the platform dashboard. A first-run setup wizard (provider →
  target → client key → curl snippet) opens on first hosted login. Completion is
  derived from Activity (a successful routed request), from an account being
  configured with at least one provider and at least one client key, or from the
  user skipping setup — after which the wizard stops auto-opening and its
  top-bar "Get started" button is removed. Email verification now signs the user
  straight in.
- **Published legal pack.** First-draft Terms of Service and Privacy Policy are
  embedded in the binary, seeded at startup, editable from the platform
  dashboard, and served publicly (e.g. `/legal/terms`). The Terms incorporate
  the acceptable-use rules; the Privacy Policy documents the subprocessors and
  the security/data-handling posture. Signup requires an explicit Terms
  acceptance recorded with a timestamp.
- **Account data export.** Hosted customers can download an account-scoped ZIP
  containing their configuration, Activity metadata, and audit history. Provider
  credentials and client secrets are never included.
- **`security.txt`** served at `/security.txt` and `/.well-known/security.txt`,
  and an AGPL source/version link in the hosted footer.
- **Load-test harness** (`tests/load/loadtest.py`) that measures sustained
  request rate, failure count, and router latency percentiles against a mock
  upstream without spending provider credits.
- **Hosted Account page.** A hosted-only Account tab in Settings lets customers
  view their identity, change password, change email (verify-new-first with a
  warning to the current address), sign out everywhere, and delete their account
  instantly. All sensitive actions re-authenticate with the current password,
  passkey assertion, or Google proof.
- **Hosted passkeys (WebAuthn).** Passwordless-capable passkey sign-in and
  registration on hosted deployments with a `TILLER_PUBLIC_URL` (RPID is its
  hostname, origin is the public origin; local mode has no passkey endpoints).
  Users can register multiple discoverable passkeys, rename and remove them from
  the Account page, and make a passkey their only sign-in method (refused when
  removing the last method would lock the account out). Passkey-only accounts
  re-authenticate sensitive operations (change password, change email, delete
  account) with an assertion instead of a password, and can still recover via
  email password reset if every device is lost. Synced passkeys (iCloud
  Keychain, Google Password Manager, Windows Hello) are supported: the
  backup-eligible/backup-state flags and transports round-trip through storage.
  Attestation is not requested and no extensions are used. The login and
  account ceremony endpoints are rate-limited, body-bounded, same-origin, and
  (for the authenticated half) CSRF-protected; the management endpoints refuse
  when passkeys are not configured. Notices and license copies updated
  (go-webauthn v0.18.2 and its transitive set).
- **Durable transactional mail outbox.** Signup, verification, password-reset,
  and email-change messages are queued in the same transaction that creates the
  one-time token and delivered by a retrying background worker. The one-time
  token is encrypted at rest and scrubbed on send, and dead letters surface on
  the platform dashboard. The delivery log shows the actual delivery time,
  counts successful sends as attempts, and displays Brevo message IDs for
  provider-side delivery correlation.
- **Activity living-pane graph.** The Activity view now renders live request
  legs as a graph (self-hosted D3, no CDN) with an active-only pane, per-client
  legs, and click-through from graph nodes into the request dialog. Cooldown
  state is shown inline.
- **Sanitized upstream provider errors surfaced.** Upstream failures now
  surface a sanitized, actionable error instead of an opaque failure.
- **Provider logos and a searchable provider picker.** Provider cards and the
  Add provider flow show locally served brand marks (self-hosted LobeHub
  `@lobehub/icons-static-svg` SVGs, no CDN, plus an original in-house mark for
  the generic OpenAI-compatible type) keyed by provider type, covering every
  catalogued provider type and falling back to a readable monogram only for
  unknown or future types. Adding a provider now opens an enlarged,
  searchable, keyboard-operable catalogue picker that shows the full logo grid
  (commonly used types first) with auth/protocol context, then advances to the
  existing configuration fields; editing an existing provider is unchanged.

### Hardened (pre-SaaS release review: docs/pre_saas_release_review.md)

- **Server-side enforcement of hosted provider-terms decisions (TR-001).**
  Provider types marked `HostedDisabled` (today: `opencode-free`) are rejected
  by the provider-create endpoint in hosted mode, not just hidden in the hosted
  add-provider UI — a direct API call can no longer create a type an
  operator's provider-terms review has disabled. Local mode is unchanged.
- **Bounded request/response buffering (TR-002).** The inference body cap
  drops from 32 MiB to 8 MiB (≈2 M tokens of text — beyond every model's
  context window, so no legitimate request is affected), the process-wide
  body-read gate from 256 to 64 concurrent reads, the non-streaming upstream
  response cap from 64 MiB to 16 MiB, and a new global gate admits at most 32
  concurrently buffered non-streaming responses (holding each slot until the
  buffered body is closed). Worst-case aggregate buffering is now ~1 GiB
  instead of unbounded, so a single client-key flood can no longer OOM the
  container. Oversized requests get the same `request_too_large` 400 as
  before, with the limit named in the message.
- **Hourly hosted notification budget (TR-004).** In hosted mode one account
  may deliver at most 30 webhook notifications per rolling hour across all
  events. The per-event cooldown for routing events is unchanged; this closes
  the unbounded-rate relay through client-key create/delete cycles (whose
  events are deliberately cooldown-exempt). Local mode keeps unthrottled
  admin events. Excess deliveries are dropped best-effort and logged.
- **Signup mail bound per address (TR-005).** The signup endpoint (password
  and Google paths) now also charges a 5/hour per-address fixed window,
  HMAC-keyed like the login limiter, so rotating source IPs cannot turn
  signup verification mail into a mail cannon against a single mailbox.
- **Abandoned-signup reclamation (TR-005).** Never-verified (`pending`)
  accounts older than 30 days are swept by the hourly maintenance pass:
  the pending account, its user row, its legal acceptance record, and its
  unsent mail are removed. Verified/active/suspended/deleting accounts are
  never touched. Without this, a public service would accumulate abandoned
  signups (and their unique-email hold) indefinitely.
- **Tenant-configuration audit trail (TR-014).** Provider create/update/
  delete/credential-replace/refresh and OAuth connect/disconnect, client-key
  create/update/rotate/delete/permission changes, virtual group/model
  create/update/delete, manual model add/delete, and settings updates now
  write account-scoped audit events with actor, target, and field names —
  never secret values (credentials, client-key plaintext, webhook URLs, or
  the notification auth header). The `http request` log line also carries the
  pseudonymous `account_id` and authenticated principal kind, so an operator
  can correlate a request with the account it served.
- **Per-account live-SSE cap (TR-007).** The dashboard live stream admits at
  most 8 concurrent connections per account (a constant DoS bound, not a plan
  entitlement); the 9th is refused with a `429` before any SSE headers are
  written, and a freed slot is reusable.
- **HSTS on hosted deployments (TR-008).** Hosted responses send
  `Strict-Transport-Security: max-age=31536000` (no `includeSubDomains`).
  Local mode, which serves plain HTTP on the LAN by design, never sends it.
- **Shorter platform-operator session lifetime (TR-010).** The hosted
  platform console session now defaults to a 12 h sliding window instead of
  the 30-day customer default, configurable via `TILLER_PLATFORM_SESSION_TTL`.
- **Free-plan monthly default (TR-003).** The `free` plan now defaults to a
  finite 20,000 requests/month (migration 050, applied conditionally so an
  operator-set cap is preserved). The cap remains operator-adjustable from the
  platform dashboard, effective immediately; `-1` still means unlimited.
- **Load harness large-body probe (TR-011).** `tests/load/loadtest.py` gained
  `--body-bytes`, and `docs/load_test.md` now carries public-beta pass criteria
  plus probes for the review's admission controls (body-read gate, concurrent-
  stream cap, live-SSE cap, multi-account isolation). Regression tests pin the
  hosted `HostedDisabled` provider rejection and the inference buffer budget.

### Fixed

- **Local admin credential change no longer breaks login.** Changing
  `TILLER_USERNAME` after the local operator row existed updated only the
  password hash, leaving the synthetic email bound to the old username; the new
  username was rejected before the password was checked, and the legacy
  fallback could not re-materialise the row (`EnsureLocalOperator` returned
  `ErrLocalOperatorExists`). The boot-time sync now updates the synthetic
  username/email, the credential hash, and the auth generation together (a
  no-op when nothing changed), so `TILLER_USERNAME`/`TILLER_PASSWORD` behave as
  the documented seed/override/recovery path again. Regression: boot as A,
  restart the same database as B/password B — B works, A does not, and A's
  session is revoked.
- **Local → hosted conversion no longer collides after a local boot.** A local
  install that had materialised its operator `users` row owned `LocalAccountID`,
  so hosted bootstrap's `owner_user_id IS NULL` claim failed with
  `ErrBootstrapCollision` and startup aborted. Bootstrap now recognises the
  local operator row and converts **that same user in place** — preserving
  `users.id` (so registered passkeys survive), replacing the synthetic
  `@local.invalid` email with the supplied hosted email, and re-hashing the
  credential with hosted bare-password semantics. Regression: register a passkey
  in local mode, reopen the database in hosted mode, then verify hosted password
  login, preserved tenant data, passkey login under the same RP/origin, and an
  idempotent hosted restart.
- **Notification budget panic on first delivery (TR-004 follow-up).** The
  per-account hourly notification budget dereferenced a nil entry for an
  account's first delivery — and again after its entry aged out of the window —
  panicking the fire-and-forget delivery goroutine. That panic is unrecovered
  and would have terminated the whole process, so any hosted account that
  enabled notifications and triggered a webhook event could crash the service.
  The budget now allocates the entry on first use. Unit tests cover first
  delivery, budget exhaustion and window expiry, and per-account isolation.
- **Restored the Google signup per-IP throttle.** `completeGoogleSignup` lost
  its per-IP signup limiter when the per-address budget was added; it now
  charges both the IP and the proved-email budgets, matching the password
  signup path.
- **Silent mismatch between hosted customer bootstrap and the environment.**
  `TILLER_USERNAME`/`TILLER_PASSWORD` on a fresh hosted install are ignored by
  design (they are one-time migration input for an existing local database, and
  `database.Open` records the completed bootstrap before the store is asked), but
  nothing said so: the operator saw only `Invalid email or password` at the login
  screen, which points at the password rather than the configuration. The router
  now warns when those variables are set on a fresh hosted install, and logs an
  info line when an existing local account is converted into a verified hosted
  customer, so both branches of the decision are observable at startup. No
  behavior changed in either case.
- **Hosted Codex subscription sign-in.** Codex now connects with OpenAI's
  device authorization flow (the flow `codex login --device-auth` uses for
  remote/headless clients) instead of the browser PKCE flow. The PKCE flow's
  redirect URI must be the registered loopback callback, which a hosted router
  cannot receive; OpenAI rejected the hosted URL with its generic
  `unknown_error` page and sign-in never completed. Device authorization
  exchanges through OpenAI's own registered device callback, so it works from a
  hosted server with no client registration. Claude subscription sign-in keeps
  the existing paste-back flow.
- **Hosted release-readiness paths.** Hosted SPA entry URLs now retain their
  requested flow without redirects or initialization errors; verification
  resend/reset recovery, hosted account search/paging, deletion retry, and
  local-only backup boundaries are complete. Platform settings now validate and
  persist atomically, OAuth disconnects cannot be undone by stale work, Activity
  cleanup and shutdown are durable, audit retention runs independently, trusted
  proxy login limits are consistent, bootstrap/signup email validation is strict,
  and active cached sessions renew their persisted expiry.
- **Ordered fallback now survives empty or errored 2xx streams.** A target that
  returns HTTP 200 but delivers an explicit upstream stream error, or ends
  without any assistant output before client-visible bytes, is treated as a
  failed attempt so the chain advances to the next configured target. Both new
  classes (`upstream_stream_error`, `empty_response`) also open a target
  cooldown. Previously Tiller committed to the first 2xx header and relayed the
  empty response to the client, so a broken upstream could stall the whole
  chain.
- **Codex / SSE robustness.** Preserved upstream SSE negotiation, exact SSE
  accept handling, streaming keepalives, and resolution of UI reasoning aliases
  to wire efforts.
- **Activity pane correctness.** No more phantom middle-lane routes for direct
  real-model requests; orphan models, graph stalls, and skipped-leg rendering
  fixed; models added after the pane loads now resolve; redundant real-model
  sublabels dropped and long labels wrap.
- **Parallel requests from one client key no longer collapse.** Live
  in-flight activity is now tracked per (client key, route) instead of per
  client key alone, so an OpenCode/Tiller client running two routes at once
  (for example `main` → Claude and `coding` → Codex) keeps both virtual-model
  spinners and both Activity graph legs lit. The client status roundel still
  consumes a folded per-client aggregate. Previously a second concurrent route
  overwrote the first route's identity on the single per-client ticket.
- **Admin dialog guards.** Stale entity submits no longer close a reopened
  dialog; search fields aligned across views; activity dialog scroll resets on
  open.

### Changed

- **Admin Usage cold-load performance.** Route attribution is indexed
  (migration `027`) and the usage snapshot is cached, removing the cold-load
  lag on the Usage view.
- **Admin pages render before usage loads.** The Real Models, Virtual Models,
  and Clients views no longer block their first paint on the usage/health
  aggregation. Catalogue rows render immediately; token and cache cells show a
  loading spinner until the live SSE snapshot (or the fallback fetch) arrives
  and patches them in place. Previously every view awaited the usage endpoint —
  the slowest call — before rendering anything, and unknown cells were
  indistinguishable from a "no traffic" dash. Because the Real Models table
  defaults to a usage-based sort, it is re-sorted once when usage first arrives
  (honouring the user's current column and direction) so it never sits in
  catalogue order under a "1h ↓" header.
- **Catalogue capability docs.** README documents the limits of catalogue
  capability metadata.

## [0.1.0-beta.2] - 2026-09-08

Second public beta. Highlights: sign in to your existing AI subscriptions,
finer control over reasoning, automatic cooldown of failing fallback targets,
manually added models, and a control panel that updates live.

### Added

- **Subscription sign-in:** connect Codex (ChatGPT), Claude Code, and GitHub
  Copilot accounts directly, alongside API-key providers.
- **Reasoning controls:** choose how much reasoning a model uses, per model and
  per route target, with a clear warning when a target can't honour it.
- **Fallback cooldown:** when a target in an ordered fallback chain keeps
  failing, Tiller temporarily parks it and moves on, then brings it back once
  it recovers. The state is visible live in the control panel.
- **Add your own models:** if discovery doesn't list a model, add it manually
  and Tiller fills in the details it can.
- **Live control panel:** activity, route status, and usage counters update as
  requests happen, with no refresh needed.
- **Optional detailed error logging:** off by default; when enabled, failed
  requests and provider errors are kept (capped in size) to help you debug.
- **Better activity details:** clearer error messages, one row per attempt, and
  click any request to see the full error.
- **OpenCode Free** support, plus OpenCode Zen and Go.

### Changed

- **Easier first run:** a fresh install now works with no manual permission
  steps — Tiller fixes its data directory itself, then runs as a non-root user.
  Stronger lockdown is still available as an opt-in for internet-facing setups.
- New settings for the runtime user, secure admin cookies, and log level.
- A faster, more reliable test suite with clearer logs.

### Fixed

- Reasoning settings now apply correctly across providers and protocols.
- Sign-in and token refresh for subscription providers are more robust.
- Activity now attributes requests and shows errors correctly.
- Failing fallback targets no longer cool down when the client cancels the
  request, and recover as soon as they succeed.
- Virtual targets: retired targets are kept, unavailable targets show a clear
  error instead of crashing, and the target picker behaves better.
- Many control-panel polish fixes.

### Security

- Provider error details are hidden from logs unless you explicitly enable
  detailed error logging.

## [0.1.0-beta.1] - 2026-09-01

Initial public FOSS beta release.

Tiller Router moves from alpha to beta: the routing core, deployment model and
security posture are treated as more settled, with a clear 1.0 path.

### Fixed

- On first launch with a fresh bind-mounted `./data` directory (created as root
  by rootful Docker), startup now logs an actionable one-time remediation
  (`sudo chown -R 65532:65532 ./data`, or `TILLER_UID`/`TILLER_GID` in `.env`)
  instead of the cryptic `open database: chmod /data: operation not permitted`.
  The underlying error now surfaces a detectable
  `ErrDataDirUnwritable` sentinel.

## [0.1.0-alpha.1] - 2026-09-01

Initial public FOSS alpha release.

### Added

- Docker Compose deployment with persistent bind-mounted `./data` storage and
  a minimal non-root runtime image.
- Authenticated admin UI and API for provider, model, client-key, permission,
  virtual-route, activity, usage, and notification management.
- Real and virtual model routing, ordered virtual fallback, route diagnostics,
  and immediate configuration updates.
- OpenAI Chat Completions and Responses, Anthropic Messages, and compatible
  request/response translation where the selected provider supports it.
- Provider descriptors and model discovery for the supported provider families,
  optional models.dev metadata enrichment, and activity JSON/CSV export.
- Hash-only client-key storage, admin sessions with CSRF protection, rate
  limiting, security-conscious request logging, and plain-text webhook
  notifications.
- Compatibility probes for common OpenAI/Anthropic SDK and CLI workflows,
  including restart persistence checks.

### Known limitations

- This is an alpha release: interfaces, provider behavior, and operational
  defaults may change between releases.
- Provider integrations are contract-tested with local mocks; external provider
  accounts and every provider/model combination are not continuously live
  tested. See the provider matrix in the README.
- Provider credential encryption at rest, multi-user/SaaS operation, and
  Kubernetes deployment are outside this release's scope.
- Model capabilities and streaming/tool behavior depend on the selected
  provider and model; verify them before production use.

[Unreleased]: https://github.com/dellarb/tiller-router/compare/v0.1.4...HEAD
[0.1.4]: https://github.com/dellarb/tiller-router/compare/v0.1.3...v0.1.4
[0.1.3]: https://github.com/dellarb/tiller-router/compare/v0.1.2...v0.1.3
[0.1.2]: https://github.com/dellarb/tiller-router/compare/v0.1.1...v0.1.2
[0.1.1]: https://github.com/dellarb/tiller-router/compare/v0.1.0...v0.1.1
[0.1.0]: https://github.com/dellarb/tiller-router/compare/v0.1.0-beta.5...v0.1.0