# Telemetry, privacy and feedback

Tiller Router can send **optional** technical statistics about an installation,
and lets signed-in users send feedback from inside the app. Both use
[QuollCall](https://github.com/dellarb/quollcall), a small open-source collector
operated by HGO Labs at **`https://telemetry.hgolabs.com`**.

Telemetry tells us how many installations exist, which versions and platforms
they run, roughly how much routing and fallback are used, and how often
providers fail. It describes the **installation**, not the people or clients
using it. It is **pseudonymous installation telemetry**, not anonymous: see
[Installation identity](#installation-identity).

## Consent

Telemetry is **off until the installation administrator turns it on.** The
installation is in one of three states:

| State | Behaviour |
| --- | --- |
| Undecided (new install, or an upgrade from a version without telemetry) | Nothing is sent. A banner offers the choice to the administrator. |
| Enabled: usage metadata (level 2) | Reports are sent as described below. |
| Enabled: install count only (level 1) | Only the common fields and the envelope are sent: no `metrics` and no `errors`. |
| Disabled | Nothing is sent automatically. The banner does not return. |

A stored consent whose level is neither the legacy encoding (no level, read as
usage metadata, as it was when given) nor `1` or `2` is not trusted: it reads
as undecided, nothing is sent and the banner asks again.

Who decides:

| Deployment | Who sees the banner and can change the choice | Where |
| --- | --- | --- |
| Self-hosted (`TILLER_MODE` unset or `local`) | The administrator signed in to the console | Settings → **Privacy & Telemetry** |
| Hosted (`TILLER_MODE=hosted`) | Only the platform administrator | Platform console → **Telemetry** |

- In hosted mode, tenants never see the banner and have no route to read the
  status, the metric preview or the aggregate counts, or to change the choice
  (`/api/admin/telemetry` is not registered in hosted mode;
  `/api/platform/telemetry` requires the platform session).
- Management API tokens cannot read or change telemetry: the endpoints accept
  the administrator's browser session (with its CSRF token) only.
- The banner offers **Count my install**, **Share usage metadata**, and
  **Don’t share data**. Choosing **Don’t share data** saves the choice to keep
  automatic reporting off. **View collected data** opens telemetry settings,
  where you can review the data and change your choice.
- The decision is stored in `<TILLER_DATA_DIR>/telemetry-consent.json`, not in
  the database, tenant settings or the browser, so it survives restarts,
  browser changes and ordinary upgrades. A decline is never asked again.
- The banner is not shown while `DO_NOT_TRACK` is set (see below). The settings
  page still shows the status and the choice.
- If a release **materially expands** what is collected, it raises the consent
  policy version (currently `1`). Consent given under an older policy then stops
  reporting and the banner asks again. Ordinary releases do not ask again.
- Before consent, Tiller Router makes **no** request to QuollCall, generates no
  identity, does no proof of work and runs no metric provider. The in-memory
  process counters (below) still count from server start, though, so the first
  report after enabling can include activity from before consent.
- At startup, stored consent is honoured only if Tiller Router can rewrite the
  consent file. If it cannot, a later withdrawal could not be saved either, so
  reporting is held off and the settings page says so until telemetry is
  enabled again with a writable data directory.

### Withdrawing consent

Choose **Disable telemetry** on the Privacy & Telemetry page. The decision is
saved and applied immediately. Any report in progress is cancelled where
possible, and nothing further is sent automatically. A report the collector has
already received cannot be recalled, and Tiller Router has no remote-deletion
control. Previously submitted data expires under the collector's retention
policy, described below.

Concurrent changes are applied one at a time, so the saved choice, the settings
page and the reporting client always agree on the last decision.

If the withdrawal **cannot be saved** (for example the disk is full or the data
directory is read-only), reporting still stops immediately and the settings
page shows "Disabled — not saved yet" with a warning. Tiller Router then:

1. deletes the stored consent file if it can (a missing file reads as "no
   decision", which sends nothing and shows the banner again after a restart);
2. retries saving the withdrawal every minute and once more at shutdown;
3. at the next startup, does not report under stored consent it cannot rewrite.

The remaining gap: if neither the save nor the deletion works and the server
restarts after the data directory becomes writable again, the old consent
still applies. The settings page, the error in the log and the step above make
this visible; disable telemetry again after such a restart.

### `DO_NOT_TRACK`

Setting `DO_NOT_TRACK=1` or `DO_NOT_TRACK=true` in the server environment
**forces automatic reporting off**, whatever the stored choice, and hides the
consent banner. The settings page explains when the override is active.
Explicit feedback still works.

## What an automatic report contains

The first report is sent when telemetry is enabled. After that, reports are
sent every **24 hours** (plus up to an hour of random jitter), plus one when the application
version changes. The consent banner and the Privacy & Telemetry page show a
**live preview of each option**: the exact `data` object **Count my install**
and **Share usage metadata** would send, side by side and independent of the
current choice, so either can be reviewed before it is granted or widened.
They are built with the SDK's `PreviewTelemetry`. Building the preview does not contact the collector, create
an identity or compute a proof of work; its session identifier is shown as
zeros.

### Data object

| Field | Meaning |
| --- | --- |
| `consent_level`, `consent_version` | `1` (install count only) or `2` (usage metadata), and the consent policy version (currently `1`) |
| `session_id` | Random identifier for this server process. It changes on every restart. |
| `environment` | `self-hosted` or `hosted`, from `TILLER_MODE` |
| `deployment` | Deployment method when known: the Docker image sets `docker` |
| `platform` | Operating system and CPU architecture, e.g. `linux/amd64` |
| `uptime_seconds` | Seconds since the server process started |
| `metrics`, `errors` | The application metrics below |

### Envelope (added only when a report is actually transmitted)

| Field | Meaning |
| --- | --- |
| `product` | `tiller-router` |
| `version` | The semantic release version (e.g. `0.2.0`) for release images; otherwise the build commit, otherwise the version label (`dev`), normalised |
| `public_key` | The **persistent pseudonymous installation identifier** (see below) |
| `timestamp`, `submission_id` | Send time and a random per-submission identifier |
| `proof` | Proof of work, used as an anti-abuse measure |
| signature header | Ed25519 signature over the request |

The collector also sees the server's IP address when it connects. QuollCall uses
IP addresses in memory for abuse controls and does not store them.

### Application metrics

All values are **installation-wide totals**. In hosted mode they cover every
account together; nothing is reported per account, user, client key, provider,
model or route, and there is one installation identity for the whole platform.

Recommended aggregations use only modes QuollCall supports (`latest`, `sum`,
`average`, `counter_delta`, `percentage`). Every metric applies to both
self-hosted and hosted deployments.

| Field | Type | Resets on restart | Meaning and counting boundary | Recommended aggregation |
| --- | --- | --- | --- | --- |
| `providers_configured` | gauge | no (read at report time) | Upstream providers configured | `sum` or `average` of each installation's latest in-window value |
| `providers_enabled` | gauge | no | Configured providers that are enabled | `sum` or `average` |
| `clients_configured` | gauge | no | API clients (client keys), enabled or not | `sum` or `average` |
| `routing_profiles_configured` | gauge | no | Virtual models (routing profiles) | `sum` or `average` |
| `fallback_routes_configured` | gauge | no | Virtual models using ordered fallback routing | `sum` or `average` |
| `requests_total` | process counter | yes | Logical client requests finished (see below) | `counter_delta`, persistent counter **off** |
| `requests_successful` | process counter | yes | Logical requests that ended with a 2xx response and no error | `counter_delta`, persistent counter off |
| `requests_failed` | process counter | yes | Logical requests that ended with an error, excluding client cancellations | `counter_delta`, persistent counter off |
| `fallback_requests_total` | process counter | yes | Logical requests that moved past their first routing target at least once | `counter_delta`, persistent counter off |
| `fallback_successful_total` | process counter | yes | Logical requests that needed fallback and still succeeded | `counter_delta`, persistent counter off |
| `provider_attempts_total` | process counter | yes | Upstream provider calls, including retries and fallback attempts; skipped targets are not attempts | `counter_delta`, persistent counter off |

Error categories (`errors` object) are process counters that reset on restart.
They have no aggregation setting: QuollCall's error series always use
counter-delta rules.

| Error category | Counts |
| --- | --- |
| `provider_timeout` | Provider attempts that timed out (no response, a stalled response, or HTTP 408/504) |
| `provider_unavailable` | Provider attempts that could not connect or got another 5xx response |
| `provider_authentication_failed` | Provider attempts rejected with 401/403, and targets skipped because their provider sign-in needs reconnecting |
| `provider_rate_limited` | Provider attempts rejected with 429 |
| `all_providers_failed` | Logical requests to a multi-target virtual model where every target failed or was skipped (client cancellations excluded) |
| `internal_error` | Logical requests Tiller Router could not route because of its own failure (database error or locked provider credentials) |

Counting semantics:

- A **logical request** is one call to `/v1/chat/completions`,
  `/v1/responses` or `/v1/messages` that names a model: the same boundary as an
  Activity row. It is counted exactly once, when the request finishes, however
  many provider attempts, cooldown skips or fallbacks it took and whether or not
  it streamed. Requests rejected before a model is read (bad JSON, oversized
  body) and hosted requests rejected by a plan limit are not counted.
- `requests_total − requests_successful − requests_failed` is the number of
  requests the client cancelled or abandoned. Client cancellation is never
  counted as a provider failure, and a failed attempt caused by the client
  ending the request adds no error category.
- **Provider attempts** are upstream calls recorded in a request's attempt list.
  An attempt the router repaired itself (stale OAuth credentials refreshed, then
  retried) still counts as an attempt but adds no error category, matching
  Tiller's own target-health accounting. Failure classes without a category
  (for example a stream read error or an upstream 400) are not reported.
- **Gauges** are counts read from small configuration tables at report time. If
  the read fails, the gauges are omitted rather than reported as zero.
- **Process counters** start at zero when the server starts and are held in
  memory only: recording one is a few atomic increments, with no database
  write and no read of request logs or bodies. Use `session_id` to tell
  sessions apart; values are cumulative within a session. The persisted
  hosted plan counters (`usage_counters`) are not used: they are per account
  and per month, exist only for hosted plans, and count admissions rather than
  outcomes.
- Process counters count **whatever the consent state**: they start with the
  process, not with consent. The first report after telemetry is enabled can
  therefore include aggregate activity from before it was enabled. Nothing is
  transmitted before consent. With `counter_delta` and persistent counters off,
  QuollCall treats a session's first report as a baseline, so that earlier
  activity does not count as an increment.
- A boolean "fallback enabled" is not sent: fallback is configured per virtual
  model, so `fallback_routes_configured` reports it as a count instead.

### Never collected

Prompts or completions, system instructions, request or response bodies, tool
calls or results, API keys or authentication tokens, client names or
identifiers, provider credentials, account identifiers or URLs, custom model
names, tenant identifiers, email addresses or other user information, raw
errors, stack traces or provider responses, request logs, financial or billing
records, and individual token usage. This initial version also sends no
per-model or per-provider usage and no aggregate token counts.

## Installation identity

On the **first permitted transmission** (an enabled report or a feedback
submission), the QuollCall SDK creates an Ed25519 key pair and stores it with
its proof and scheduling state under
`<TILLER_DATA_DIR>/quollcall/tiller-router/` (mode `0600`). The public key is
the installation identifier. It lets the collector count installations and link
one installation's reports over time. It is **pseudonymous, not anonymous**. It
is not derived from hardware or other system details. A hosted platform has a
single identity; tenants, accounts, providers and clients never get their own.

Keep the directory on upgrades and moves (it is inside the data volume). To
reset the identity deliberately (or after cloning an installation), stop Tiller
Router and delete that directory. Deleting it does not remove data already held
by the collector. Database backups do not include it.

## Feedback

The **Feedback** button in the console header (in **Settings** on phones)
and the hosted footer link open a dialog with email and GitHub links and a
**Submit feedback** form. Every signed-in console user can use it, including
hosted tenants:

- Category: General feedback, Feature request or Bug report (`general`,
  `feature_request`, `bug`)
- Optional subject (up to 200 characters)
- Message (required, up to 5,000 characters)
- Optional reply email. It is never pre-filled from your account.
- Optional **basic technical context**: only `environment`, `platform` and
  `deployment`, listed with their current values under the checkbox
  (`deployment` appears only when set)

The form is sent to this Tiller Router server (`POST /api/admin/feedback`,
signed-in session plus CSRF token), which relays it with the SDK's
`SendFeedback`. Your browser never contacts the collector. Each submission also
carries the application version and the persistent pseudonymous installation
identifier (creating it on first use) with a signature, timestamp and proof of
work, so the first submission can take a little longer.

Feedback is a separate explicit action. It works whether telemetry is enabled
or disabled, **does not enable telemetry**, runs no metric provider and
attaches no usage statistics, logs, files or configuration. Submissions are
limited to 5 per person per hour (keyed by the signed-in user, not the
account, so switching accounts does not reset it), and the SDK allows at most
4 in flight at once. A successful send replaces the form with a confirmation.
Closing the dialog returns to the same console tab. If delivery cannot be
confirmed, for example because the connection drops, the form keeps your
message and warns that it may already have been received before you send it
again. Feedback messages and reply addresses are never logged.

## Retention

QuollCall keeps telemetry snapshots and feedback for **365 days** by default.
An inactive identity expires once it has no retained snapshots. See the
[QuollCall privacy policy](https://github.com/dellarb/quollcall/blob/main/docs/privacy.md)
for details, including backups and abuse-control records.

## Configuration

| Variable | Default | Purpose |
| --- | --- | --- |
| `DO_NOT_TRACK` | unset | `1` or `true` forces automatic reporting off and hides the banner |
| `TILLER_TELEMETRY_DEPLOYMENT` | `docker` in the image | Optional deployment label (lowercase letters, digits, `-`, `_`) |

The collector URL is fixed in the application. An invalid deployment label is
omitted with a warning in the log. Telemetry and feedback are never on the
request path: if the collector is unreachable or the client cannot start,
Tiller Router starts, routes and shuts down normally.

## Local state

| Path | Contents |
| --- | --- |
| `<TILLER_DATA_DIR>/telemetry-consent.json` | The consent decision and the policy version it covers |
| `<TILLER_DATA_DIR>/quollcall/tiller-router/` | SDK identity, proof and scheduling state, created on first permitted transmission |
