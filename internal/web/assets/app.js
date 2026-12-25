import { LiveStream } from './live.js';
import { LiveRequests } from './live-requests.js';
const PROVIDER_LOGOS = {
  openai: '/media/providers/openai.svg', 'codex-subscription': '/media/providers/codex.svg',
  anthropic: '/media/providers/anthropic.svg', 'claude-subscription': '/media/providers/claude-code.svg',
  'github-copilot': '/media/providers/github-copilot.svg', gemini: '/media/providers/gemini.svg',
  deepseek: '/media/providers/deepseek.svg', zai: '/media/providers/zai.svg',
  'azure-openai': '/media/providers/azure.svg', 'bedrock-api-key': '/media/providers/bedrock.svg',
  groq: '/media/providers/groq.svg', mistral: '/media/providers/mistral.svg',
  xai: '/media/providers/xai.svg', together: '/media/providers/together.svg',
  fireworks: '/media/providers/fireworks.svg', cerebras: '/media/providers/cerebras.svg',
  perplexity: '/media/providers/perplexity.svg', 'huggingface': '/media/providers/huggingface.svg',
  'cloudflare-ai': '/media/providers/cloudflare.svg', 'alibaba-qwen': '/media/providers/qwen.svg',
  minimax: '/media/providers/minimax.svg', commandcode: '/media/providers/commandcode.svg',
  'generic-openai': '/media/providers/generic-openai.svg', vllm: '/media/providers/vllm.svg',
  'lm-studio': '/media/providers/lm-studio.svg', 'llama-cpp': '/media/providers/llama-cpp.svg',
  openrouter: '/media/providers/openrouter.svg', 'opencode-zen': '/media/providers/opencode.svg',
  'opencode-go': '/media/providers/opencode.svg', 'opencode-free': '/media/providers/opencode.svg',
  'ollama-local': '/media/providers/ollama.svg', 'ollama-cloud': '/media/providers/ollama.svg',
  'nvidia-nim': '/media/providers/nvidia.svg',
};
function providerMark(type, label, className = '') {
  const path = PROVIDER_LOGOS[type];
  const initials = String(label || type || 'Provider').trim().split(/\s+/).slice(0, 2).map(word => word[0]).join('').toUpperCase();
  return `<span class="provider-mark ${h(className)}${path ? '' : ' provider-mark-fallback'}" aria-hidden="true">${path ? `<img src="${path}" alt="" loading="lazy">` : ''}<span class="provider-mark-initials">${h(initials || 'P')}</span></span>`;
}
// CSP forbids inline handlers, so provider logo load failures are handled by a
// document-level capture listener: a failed image is dropped and the monogram
// takes over. The listener is registered once at module scope.
document.addEventListener('error', event => {
  const image = event.target;
  if (!(image instanceof HTMLImageElement)) return;
  const mark = image.closest('.provider-mark');
  if (!mark) return;
  image.remove();
  mark.classList.add('provider-mark-fallback');
}, true);
const $ = (selector, root = document) => root.querySelector(selector);
const $$ = (selector, root = document) => [...root.querySelectorAll(selector)];
const state = { csrf: '', view: 'clients', providers: [], models: [], groups: [], virtualModels: [], clients: [], permissionData: null, providerTypes: [], usage: null, usageAt: 0, usageReady: false, planInfo: null, planInfoAt: 0, liveRequests: {}, liveRoutes: {}, liveLegs: {}, mobileActivity: [], loadToken: 0, platformTab: 'overview', platformUsersOffset: 0, platformUsersSearch: '', platformUsersLoadToken: 0, platformAuditOffset: 0, platformPlans: [], platformPlanData: [] };
let runtimeMode = 'local';
let hostedAuthOptions = {};
// runtimeSetupRequired is true on a local first-run instance with no admin
// credential: the setup form replaces the login form. runtimeWizardEnabled is
// false for env-admin local installs, which skip onboarding entirely.
let runtimeSetupRequired = false;
let runtimeWizardEnabled = false;
// CAPTCHA_GATED_CONTROLS names the buttons that stay inert until the Turnstile
// challenge for the mounted view is solved, so a visitor cannot spend a click
// (or a rate-limit attempt) on a submit that is guaranteed to fail. Buttons are
// released again the moment a token arrives; expired/error callbacks re-lock
// them. Views without a mounted widget are never affected, so deployments
// without Turnstile keep their exact current behaviour.
//
// The platform console is "optional": its challenge is mounted from the
// /api/platform/session 401 payload (the operator console never reads
// /api/auth/options), so mountOptionalAuthCaptcha turns it on only when the
// server reports it. Once mounted it behaves like any other gated view.
const CAPTCHA_GATED_CONTROLS = {
  'signup-form': { action: 'signup', buttons: ['#signup-form button[type="submit"]'] },
  'forgot-form': { action: 'recovery', buttons: ['#forgot-form button[type="submit"]'] },
  'platform-login-form': { action: 'platform_login', optional: true, buttons: ['#platform-login-form button[type="submit"]'] },
};
// platformCaptcha holds the challenge settings the console's session probe
// reports. Kept separate from hostedAuthOptions because the console does not
// load (and must not assume) the customer-app auth-options payload.
let platformCaptcha = { enabled: false, site_key: '' };
// runtimePasskeysEnabled is true on a local install that has WebAuthn
// configured (TILLER_PUBLIC_URL set). It gates the passkey sign-in button and
// the Account passkeys card, mirroring hosted's auth-options payload. It is
// refreshed whenever the login card is painted (see refreshAuthOptions), not
// just at boot: logout returns to the login card in-session with no reload, so
// a boot-only flag would hide the button until the user refreshed.
let runtimePasskeysEnabled = false;
// accountEmailForDelete holds the signed-in email for the delete confirmation
// modal (the modal requires it to be typed exactly). googleReauthConfirmedAt is
// the time a fresh Google confirmation completed; the backend one-shot token
// lives five minutes, so the delete card treats it as valid for the same window.
let accountEmailForDelete = '';
let googleReauthConfirmedAt = 0;
let accountGoogleLinked = false;
const googleReauthValid = () => Date.now() - googleReauthConfirmedAt < 5 * 60 * 1000;
let signupEmail = '';
let captchaWidgetID = null;
let captchaAction = '';
let captchaToken = '';
let captchaGeneration = 0;
let captchaScriptPromise = null;
const mobileVirtualDrafts = new Map();
const mobileVirtualExpanded = new Set();
// routeActivity derives a virtual route's spinner state from the per
// (client, route) tickets ("any ticket with this route"). OR-folds active +
// streaming so two clients — or one client with parallel requests on this
// route — keep the spinner lit until all drain, and the streaming label
// survives if any stream is in flight. Returns null when quiet so the existing
// activity?.active optional-chaining keeps working. Deliberately unmemoized:
// O(rows × tickets) is trivial at admin-UI scale, and a cache here would risk
// stale spinners.
const routeActivity = routeID => {
  let out = null;
  for (const req of Object.values(state.liveRoutes)) {
    if (req.routeID !== routeID || req.active <= 0) continue;
    out = { active: 1, streaming: Math.max(out?.streaming || 0, req.streaming || 0) };
  }
  return out;
};
// routeTicketKey joins the live-ticket map key the same way the backend does
// (client id + NUL + route id). The composite key keeps concurrent requests
// from one client key on different routes distinct.
const routeTicketKey = (clientID, routeID) => `${clientID}\u0000${routeID || ''}`;
const sortState = { column: '1h', direction: 'desc' };
let drawerProviderID = '';
let drawerModelSearch = '';
let providerSearchValue = '';
const SORT_DEFAULTS = { canonical: 'asc', provider: 'asc', '1h': 'desc', '24h': 'desc', '7d': 'desc' };
// MODEL_USAGE_SORTS names the model-table sort columns whose ordering depends on
// the usage envelope. The catalogue renders before usage arrives, so a usage
// sort is only meaningful once usage lands — at which point the rows must be
// re-sorted (see modelsResortPending / renderModels).
const MODEL_USAGE_SORTS = new Set(['1h', '24h', '7d']);
// modelsResortPending records that usage first became available while a
// usage-sorted model drawer may still be in catalogue order.
let modelsResortPending = false;
const collapsedModels = new Set(); const collapsedVirtual = new Set(); const collapsedClients = new Set(); const collapsedPermissionGroups = new Set(); const collapsedPermissionSections = new Set();
// ICON holds the few UI glyphs the control panel draws inline. One stroke
// weight and one 16px grid, so every action icon reads as the same family
// (the nav icons live as <symbol>s in index.html).
const svgIcon = d => `<svg class="ui-icon" viewBox="0 0 16 16" aria-hidden="true" focusable="false"><path d="${d}"/></svg>`;
const ICON = { up: svgIcon('M8 12.5v-9M4.5 7 8 3.5 11.5 7'), down: svgIcon('M8 3.5v9M4.5 9 8 12.5 11.5 9'), close: svgIcon('M4 4l8 8M12 4l-8 8'), check: svgIcon('M3.5 8.5 6.5 11.5 12.5 4.5') };
// Disclosure chevrons are drawn in CSS (.group-arrow, .permission-collapse) and
// rotated from aria-expanded, so the glyph text is intentionally empty.
const GROUP_ARROW = { up: '', down: '' };
const MODEL_EXPAND_BATCH_SIZE = 20;
const groupRevealFrames = new WeakMap();
const h = value => String(value ?? '').replace(/[&<>'"]/g, char => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', "'": '&#39;', '"': '&quot;' })[char]);
const date = value => value ? new Intl.DateTimeFormat(undefined, { dateStyle: 'medium', timeStyle: 'short' }).format(new Date(value)) : 'Never';
// Coarse relative age for the live requests table's Age column. Deliberately
// rounded to a single unit: the cell refreshes every second, so seconds-only
// precision past a minute would just add flicker. `ms` is the elapsed time the
// live panel already computed against the server clock offset.
const relativeAge = ms => {
  const s = Math.max(0, Math.floor((Number(ms) || 0) / 1000));
  if (s < 60) return `${s} sec ago`;
  const m = Math.floor(s / 60);
  if (m < 60) return `${m} min ago`;
  const hr = Math.floor(m / 60);
  if (hr < 24) return `${hr}h ago`;
  return `${Math.floor(hr / 24)}d ago`;
};
// tokLoadingInner is the placeholder shown in a token cell before the usage /
// health envelope has arrived. It is deliberately distinct from the "—" empty
// state: "—" means "no traffic recorded" and only appears once usage is known,
// so a slow first load reads as "still coming" rather than "no data". The
// spinner is transform-only (compositor-friendly) and aria-hidden, because the
// loading state can briefly cover thousands of cells at once; the wrapper
// carries aria-busy instead of each cell being a live region. It is transient:
// the first usage snapshot replaces it.
const tokLoadingInner = '<span class="tok-loading" aria-hidden="true"><span class="tok-loading-spin"></span></span>';
// fmtCost renders a micro-dollar cost (1e-6 USD) as a short USD string. Small
// amounts keep enough precision to be useful ($0.0004), larger ones round to
// cents. null/undefined renders nothing.
const fmtCost = (micros) => {
  if (micros == null || isNaN(micros)) return '';
  const usd = micros / 1e6;
  if (usd === 0) return '$0';
  if (usd < 0.01) return `$${usd.toFixed(4)}`;
  if (usd < 1) return `$${usd.toFixed(3)}`;
  return `$${usd.toFixed(2)}`;
};
// renderTokInner returns the inner markup of a .tok cell (no <span class="tok">
// wrapper). Both initial render (tok) and live patching (patchTokenCell) build
// their DOM from this single source so the .tok element is never re-wrapped and
// transitions between loading, populated, and empty states keep consistent
// structure. cost is an optional estimated spend in micro-dollars.
// fmtTok renders a usage total in one consistent unit (Mtok) so columns compare
// at a glance. The unit is split out so the number can sit in tabular figures.
const fmtTok = (tokens) => ({ n: (Number(tokens || 0) / 1e6).toFixed(2), unit: 'Mtok' });
const fmtCount = (v) => (v == null ? '—' : Number(v).toLocaleString());
const renderTokInner = (tokens, pct, loading = false, cost = null) => {
  if (loading) return tokLoadingInner;
  if (!tokens && pct == null && cost == null) return '—';
  const t = fmtTok(tokens);
  // Two independent flex lines — amount + unit on top, cache share and cost
  // below. A shared grid would size the first column from the widest item in
  // either row, pushing the unit away from its number. The words "cached" and
  // "est." are never repeated per row: their meaning lives in each figure's
  // title, with an .sr-only word so assistive tech still hears it.
  const amount = tokens ? `<span class="tok-amt"><b>${t.n}</b><small>${t.unit}</small></span>` : '';
  // Cache share and cost are shown only when known: "n.a." placeholders on
  // every row were noise that hid the numbers people actually scan for.
  const cache = (pct != null && !isNaN(pct))
    ? `<span class="cache-hit" title="${Math.round(pct)}% of input tokens served from the provider cache"><b>${Math.round(pct)}%</b><span class="sr-only">cached</span></span>`
    : '';
  const costText = fmtCost(cost);
  const costEl = costText ? `<span class="tok-cost" title="Estimated from published model prices — not a billing figure"><b>${costText}</b><span class="sr-only">estimated</span></span>` : '';
  const meta = (cache || costEl) ? `<span class="tok-meta">${cache}${costEl}</span>` : '';
  return `${amount}${meta}`;
};

// tokenBreakdownTitle builds the tooltip for a token cell from the per-type
// breakdown map (input/output/cache_read/cache_creation UsageWindows).
const tokenBreakdownTitle = (types, window) => {
  if (!types) return '';
  const b = Object.fromEntries(['input', 'output', 'cache_read', 'cache_creation'].map(k => [k, types[k]?.[window]]));
  const n = v => Number(v || 0).toLocaleString();
  return `input ${n(b.input)} · output ${n(b.output)} · cache read ${n(b.cache_read)} · cache write ${n(b.cache_creation)}`;
};
// estimatedMark returns the "est." suffix for a client whose totals include a
// locally-estimated input count (the provider omitted usage). It reads the
// per-source split: any estimated input tokens in the widest window flag the
// row. Reported-only clients get no suffix.
const estimatedMark = (clientId) => {
  const src = state.usage?.client_token_sources?.[clientId];
  const est = src?.estimated?.['7d'];
  return est ? ' <span class="est-mark" title="Totals include locally estimated token counts because the provider did not report usage">est.</span>' : '';
};
// A cell is "loading" only while the usage envelope is unknown AND this cell has
// no value yet. Once any snapshot/fetch has landed (usageReady), absent data is
// a genuine empty state ("—").
const tokLoading = (tokens, pct, cost = null) => !state.usageReady && !tokens && pct == null && !cost;
const tok = (tokens, pct, window, cost = null, breakdown = null) => {
  const loading = tokLoading(tokens, pct, cost);
  const title = tokenBreakdownTitle(breakdown, window);
  return `<span class="tok" data-window="${window}"${title ? ` title="${h(title)}"` : ''}${loading ? ' aria-busy="true"' : ''}>${renderTokInner(tokens, pct, loading, cost)}</span>`;
};
const rowCache = (row) => {
  const inp = row.input_tokens;
  const output = row.output_tokens;
  const cache = row.cache_read_input_tokens;
  // input_tokens is the whole prompt for every provider: Anthropic's uncached
  // input has its cache read/creation counts folded in at ingestion, and
  // OpenAI-style prompts already include cached tokens. The cache share is
  // therefore cached / prompt, with no provider-specific adjustment here.
  const pct = (cache != null && inp > 0) ? Math.round(cache / inp * 100) : null;
  const line = pct == null
    ? ''
    : `<span class="cache-hit" title="${pct}% of input tokens served from the provider cache"><b>${pct}%</b><span class="sr-only">cached</span></span>`;
  const exact = row.provider_cost_micros;
  const cost = exact ?? row.estimated_cost_micros;
  const costLine = cost == null ? '' : `<span class="tok-cost" title="Estimated from published model prices — not a billing figure"><b>${exact == null ? '~' : ''}${fmtCost(cost)}</b>${exact == null ? '<span class="sr-only">estimated</span>' : ''}</span>`;
  if (inp == null && output == null) return '<span class="activity-tokens"><span class="meta-line">—</span></span>';
  const est = row.input_tokens_source === 'estimated' ? '~' : '';
  return `<span class="activity-tokens" title="Input / output tokens"><b>${est}${fmtCount(inp)}</b><small>in</small> <b>${fmtCount(output)}</b><small>out</small>${line}${costLine}</span>`;
};
const VIEWS = ['providers', 'virtual', 'clients', 'activity', 'settings'];
const viewFromHash = () => { const raw = (location.hash.replace(/^#\/?/, '') || 'clients'); const v = raw.split('/')[0]; return v === 'models' ? 'providers' : VIEWS.includes(v) ? v : 'clients'; };
const providerFromHash = () => { const match = location.hash.match(/^#providers\/([^/]+)$/); if (!match) return ''; try { return decodeURIComponent(match[1]); } catch { return ''; } };
const activityTabFromHash = () => { const parts = location.hash.replace(/^#\/?/, '').split('/'); return parts[0] === 'activity' && parts[1] === 'history' ? 'history' : 'live'; };
const settingsTabFromHash = () => { const parts = location.hash.replace(/^#\/?/, '').split('/'); return parts[0] === 'settings' && parts[1] ? parts[1] : ''; };

async function api(path, options = {}) {
  const headers = new Headers(options.headers || {});
  if (options.body && !(options.body instanceof FormData)) headers.set('Content-Type', 'application/json');
  if (state.csrf && options.method && !['GET', 'HEAD'].includes(options.method)) headers.set('X-CSRF-Token', state.csrf);
  const response = await fetch(path, { credentials: 'same-origin', ...options, headers });
  const type = response.headers.get('content-type') || '';
  const payload = type.includes('json') ? await response.json().catch(() => ({})) : null;
  if (!response.ok) {
    if (response.status === 401 && !path.endsWith('/session')) showLogin();
    const error = new Error(payload?.error?.message || `Request failed (${response.status})`);
    error.code = payload?.error?.code;
    error.status = response.status;
    error.data = payload;
    throw error;
  }
  return payload;
}

// loadUsage returns the usage/health envelope, reusing a recently received one
// (from a prior fetch or an SSE snapshot) inside USAGE_REUSE_MS. On a first
// page load the SSE baseline snapshot and the view's parallel fetches would
// otherwise each request /api/admin/usage back-to-back; this collapses them.
// Concurrent callers within a tick also share a single in-flight request.
const USAGE_REUSE_MS = 2000;
let usageInFlight = null;
// markUsageReady flips token cells from the loading spinner to real values (or
// the "—" empty state) on the first usage arrival, and flags a one-time re-sort
// of the model table if it was rendered under a usage sort before usage was
// known. Idempotent: later snapshots do not re-sort, matching the pre-existing
// "sort at render, patch values live" behaviour.
function markUsageReady() {
  if (state.usageReady) return;
  state.usageReady = true;
  modelsResortPending = true;
}
// usageHasCostKeys reports whether a cached envelope carries the cost/type
// fields added after the first usage envelope shipped. An envelope missing them
// (e.g. an older SSE baseline) must not suppress the real fetch, or cost/token
// breakdowns would stay blank until the next unrelated refresh.
const usageHasCostKeys = usage => usage && (usage.real_cost !== undefined || usage.client_cost !== undefined || usage.client_tokens !== undefined);
async function loadUsage() {
  if (usageHasCostKeys(state.usage) && Date.now() - state.usageAt < USAGE_REUSE_MS) return state.usage;
  if (usageInFlight) return usageInFlight;
  usageInFlight = api('/api/admin/usage').then(usage => {
    state.usage = usage; state.usageAt = Date.now(); markUsageReady();
    return usage;
  }).finally(() => { usageInFlight = null; });
  return usageInFlight;
}

// deferUsage keeps usage off the view's critical render path. Catalogue views
// paint from their own (fast) fetches immediately; the usage/health envelope
// then arrives either via the SSE baseline snapshot or this fallback fetch, and
// reconcileLive patches the token/health cells in place. Errors are ignored:
// the SSE snapshot is the primary source, this is the degraded-mode fallback.
function deferUsage() {
  loadUsage().then(() => reconcileLive()).catch(() => {});
}

// PLAN_REUSE_MS bounds how long a cached plan snapshot (caps + usage) is
// trusted for the create-button guard. Caps change rarely, but usage moves on
// every create/delete, so those paths force a refresh rather than waiting this
// out. The guard is advisory: the store create transaction stays the only
// authority, and a raced create still returns 409 limit_exceeded.
const PLAN_REUSE_MS = 60000;
let planInfoInFlight = null;
// loadPlanSnapshot fetches GET /api/auth/account/plan — the same payload the
// Account settings tab renders. It is a hard no-op outside hosted mode, where
// plan limits are never enforced, and errors are swallowed: this only feeds an
// advisory UI hint and must never block a create.
function loadPlanSnapshot(force = false) {
  if (runtimeMode !== 'hosted') return Promise.resolve(null);
  if (!force && state.planInfo && Date.now() - state.planInfoAt < PLAN_REUSE_MS) return Promise.resolve(state.planInfo);
  if (planInfoInFlight) return planInfoInFlight;
  planInfoInFlight = api('/api/auth/account/plan').then(info => {
    state.planInfo = info; state.planInfoAt = Date.now();
    return info;
  }).catch(() => state.planInfo).finally(() => { planInfoInFlight = null; });
  return planInfoInFlight;
}
// capReached reports whether a capped resource is at (or past) its plan cap. A
// missing snapshot, a non-numeric cap, or an unlimited (-1) cap is never
// "reached", so the guard degrades to today's behaviour whenever the snapshot
// is unavailable.
function capReached(kind) {
  const limit = state.planInfo?.limits?.[`max_${kind}`], used = state.planInfo?.usage?.[kind];
  if (typeof limit !== 'number' || limit === -1 || typeof used !== 'number') return false;
  return used >= limit;
}
const CAP_NOUNS = { providers: 'provider', client_keys: 'client key', virtual_models: 'virtual model' };
// capNotice renders the click-time refusal. Phrasing matches the server's 409
// limit_exceeded message so the preflight and the race backstop read alike.
function capNotice(kind) {
  const noun = CAP_NOUNS[kind] || 'resource';
  const label = noun.charAt(0).toUpperCase() + noun.slice(1);
  const limit = state.planInfo?.limits?.[`max_${kind}`], used = state.planInfo?.usage?.[kind];
  return `${label} limit reached — your plan allows ${limit} ${noun}${limit === 1 ? '' : 's'} and you have ${used}. Delete one to add another.`;
}
function authView(name) {
  hideBoot();
  $('#login-shell').hidden = false;
  ['login-form','signup-form','signup-done','forgot-form','forgot-done','verify-panel','reset-form','platform-login-form','google-consent-form','google-link-confirm-form','setup-form'].forEach(id => { const el = $('#' + id); if (el) el.hidden = id !== name; });
  const loginCard = $('.login-card'); if (loginCard) loginCard.classList.toggle('is-platform', name === 'platform-login-form');
  const hosted = runtimeMode === 'hosted';
  $('#hosted-auth-links').hidden = !hosted || name !== 'login-form';
  $('#show-signup').hidden = !hosted || name !== 'login-form' || !hostedAuthOptions.signup_enabled;
  const googleSignIn = hosted && name === 'login-form' && !!hostedAuthOptions.google_enabled;
  $('#google-signin-button').hidden = !googleSignIn;
  const passkeyAvailable = hosted ? !!hostedAuthOptions.passkeys_enabled : !!runtimePasskeysEnabled;
  const passkeySignIn = name === 'login-form' && passkeyAvailable && !!window.__passkeySupported;
  const passkeyBtn = $('#passkey-signin'); if (passkeyBtn) { passkeyBtn.hidden = !passkeySignIn; passkeyBtn.disabled = false; }
  const passkeyStatus = $('#passkey-signin-status'); if (passkeyStatus) { passkeyStatus.textContent = ''; passkeyStatus.className = 'setting-tip'; }
  stopResendTicks();
  if (googleSignIn) setupGoogleSignIn();
  ['resend-login-verification', 'resend-signup-verification', 'verify-email-wrap', 'resend-verification', 'reset-login'].forEach(id => { const el = $('#' + id); if (el) el.hidden = true; });
  const action = name === 'signup-form' ? 'signup' : name === 'forgot-form' ? 'recovery' : '';
  // Only the customer auth views own the challenge mount: clear it for them and
  // leave the console's challenge alone (showAuthCaptcha('') would tear down a
  // widget the console session probe just mounted).
  if (!CAPTCHA_GATED_CONTROLS[name]?.optional) showAuthCaptcha(action);
  syncAuthCaptchaGate();
}
// mountOptionalAuthCaptcha mounts the challenge for a view whose settings are
// reported by the server (the platform console) rather than by
// /api/auth/options. A session probe that reports nothing configured leaves the
// view exactly as it was, so an installation without Turnstile is unaffected.
function mountOptionalAuthCaptcha(name, settings) {
  const config = CAPTCHA_GATED_CONTROLS[name];
  if (!config?.optional) return;
  const enabled = !!settings?.turnstile_enabled && !!settings?.turnstile_site_key;
  platformCaptcha = { enabled, site_key: enabled ? String(settings.turnstile_site_key) : '' };
  showAuthCaptcha(enabled ? config.action : '');
  // The probe resolved after the view painted, so apply the gate now rather
  // than waiting for the next submit to discover it.
  syncAuthCaptchaGate();
}
// UI_SESSION_HINT is a purely presentational, client-side flag: when set, the
// next boot paints the app skeleton instead of the login card while the session
// probe resolves. It never carries identity or a token and is never consulted
// for an auth decision — the session endpoint remains the sole authority.
const UI_SESSION_HINT = 'tiller_ui_session';
function hideBoot() { const boot = $('#boot-shell'); if (boot) boot.hidden = true; }
function showBootSkeleton() { const boot = $('#boot-shell'); if (boot) boot.hidden = false; }
function setSessionHint(on) { try { if (on) localStorage.setItem(UI_SESSION_HINT, '1'); else localStorage.removeItem(UI_SESSION_HINT); } catch { /* storage unavailable */ } }
function sessionHint() { try { return localStorage.getItem(UI_SESSION_HINT) === '1'; } catch { return false; } }
function isPlatformRoute(path = location.pathname) { return path === '/platform' || path === '/platform/'; }
function showLogin() { hideBoot(); $('#app').hidden = true; $('#platform-shell').hidden = true; $('#legal-shell').hidden = true; closeFeedback(); $('#account-delete-shell').hidden = true; $('#account-google-link-shell').hidden = true; $('#login-shell').hidden = false; state.csrf = ''; setSessionHint(false); const platform = runtimeMode === 'hosted' && isPlatformRoute(); const setup = runtimeMode === 'local' && runtimeSetupRequired; authView(platform ? 'platform-login-form' : setup ? 'setup-form' : 'login-form'); const hash = platform || providerFromHash() ? location.hash : ''; history.replaceState(null, '', platform ? `/platform${hash}` : (runtimeMode === 'hosted' ? `/login${hash}` : `/${hash}`)); liveStop(); refreshAuthOptions(); }
// refreshAuthOptions re-reads what the login card greys in or out (passkey and
// Google sign-in, signup, Turnstile) and repaints it. The flags it refreshes
// come from /api/runtime and /api/auth/options, which used to be fetched once in
// initialise(). Logout returns to the login card without a reload, so that
// boot-only fetch left the passkey button hidden (it is gated on
// runtimePasskeysEnabled) until the page was refreshed. Runs after showLogin()
// has painted, then repaints authView in place if the login card is on screen.
// Declarations only — showLogin() calls this before they scroll past.
let runtimeProbeDone = false;
let authOptionsRefreshing = false;
async function refreshAuthOptions() {
  if (!runtimeProbeDone || authOptionsRefreshing) return;
  authOptionsRefreshing = true;
  try {
    if (runtimeMode === 'hosted') {
      // The platform console has its own sign-in form; /api/auth/options is a
      // customer-app route and 404s there.
      if (isPlatformRoute()) return;
      try { hostedAuthOptions = await api('/api/auth/options'); } catch { hostedAuthOptions = {}; }
    } else {
      let runtime;
      try { runtime = await fetch('/api/runtime', { credentials: 'same-origin' }).then(res => res.json()); } catch { return; }
      runtimeSetupRequired = Boolean(runtime.setup_required);
      runtimeWizardEnabled = Boolean(runtime.wizard_enabled);
      runtimePasskeysEnabled = Boolean(runtime.passkeys_enabled);
    }
    applyAccountTabVisibility();
  } finally {
    authOptionsRefreshing = false;
  }
  // Repaint only if the login card is still the visible surface: a user who
  // typed their password and signed in while the probe was in flight must not
  // have authView() yank the app off screen.
  if ($('#login-shell').hidden || !$('#app').hidden || !$('#platform-shell').hidden) return;
  const name = ['login-form','signup-form','signup-done','forgot-form','forgot-done','verify-panel','reset-form','platform-login-form','google-consent-form','google-link-confirm-form'].find(id => { const el = $('#' + id); return el && !el.hidden; });
  if (name) authView(name);
}
// The signed-in identity in the top bar is the shortcut into Settings →
// Account. Account is hosted-only, so in self-hosted mode the control stays
// disabled and renders as plain text rather than as a dead link.
function renderIdentity(session) {
  const identity = $('#admin-name');
  const hosted = runtimeMode === 'hosted';
  identity.textContent = session.username || session.email;
  identity.disabled = !hosted;
  identity.title = hosted ? 'Account settings' : '';
}
function showApp(session) { hideBoot(); state.csrf = session.csrf_token; setSessionHint(true); renderIdentity(session); $('#login-shell').hidden = true; $('#platform-shell').hidden = true; $('#legal-shell').hidden = true; closeFeedback(); $('#account-delete-shell').hidden = true; $('#account-google-link-shell').hidden = true; $('#app').hidden = false; $('#app-footer').hidden = runtimeMode !== 'hosted'; if (providerFromHash()) { history.replaceState(history.state, '', '/' + location.hash); state.view = 'providers'; } liveStart(); navigate(state.view, { fromLocation: true }); if (runtimeMode === 'hosted') { renderFooterFeedback(); refreshWizardButton(true); loadPlanSnapshot(); } else { refreshTelemetryBanner('local'); if (runtimeWizardEnabled) refreshWizardButton(true); } }
function showAccountDeleteConfirmation({ email, google, passkey = false }) {
  hideBoot();
  $('#app').hidden = true; $('#login-shell').hidden = true; $('#platform-shell').hidden = true; $('#legal-shell').hidden = true; closeFeedback(); $('#account-google-link-shell').hidden = true;
  $('#account-delete-shell').hidden = false;
  $('#account-delete-confirm-form').hidden = false;
  $('#account-delete-confirm-email').value = '';
  $('#account-delete-confirm-password').value = '';
  const passwordNeeded = !google && !passkey;
  $('#account-delete-confirm-password-row').hidden = !passwordNeeded;
  $('#account-delete-confirm-password').required = passwordNeeded;
  $('#account-delete-confirm-error').textContent = '';
  $('#account-delete-confirm-form').dataset.email = email;
  $('#account-delete-confirm-form').dataset.google = google ? '1' : '0';
  $('#account-delete-confirm-form').dataset.passkey = passkey ? '1' : '0';
  $('#account-delete-page-copy').textContent = `This permanently deletes ${email}, including the account, provider credentials, client keys, and activity history. Audit history is retained.`;
  $('#account-delete-confirm-email').focus();
}
// showGoogleLinkPrompt offers to attach the Google identity the visitor just
// proved, now that they have authenticated to the existing account with their
// password. It deliberately gates the app behind the choice: linking changes
// how the account authenticates, so it is a decision, not a dismissible toast.
let pendingGoogleLinkSession = null;
function showGoogleLinkPrompt(session) {
  pendingGoogleLinkSession = session;
  hideBoot();
  $('#app').hidden = true; $('#login-shell').hidden = true; $('#platform-shell').hidden = true; $('#legal-shell').hidden = true; closeFeedback(); $('#account-delete-shell').hidden = true;
  $('#account-google-link-shell').hidden = false;
  $('#account-google-link-error').textContent = '';
  const button = $('#account-google-link-confirm');
  button.disabled = false;
  button.focus();
}
// finishGoogleLinkPrompt is the non-linking exit: the visitor authenticated
// legitimately, so declining must land them in the app, not back at login.
function finishGoogleLinkPrompt() {
  const session = pendingGoogleLinkSession;
  pendingGoogleLinkSession = null;
  $('#account-google-link-shell').hidden = true;
  if (session) showApp(session);
  else showLogin();
}
// flash shows a transient status message. The operator console is a separate
// shell from the customer app, so it carries its own banner: pick whichever one
// is currently mounted, otherwise a platform save reports success into a
// hidden container and the operator sees nothing.
function flashTarget() {
  const platform = $('#platform-shell');
  if (platform && !platform.hidden) {
    const box = $('#platform-flash');
    if (box) return box;
  }
  return $('#flash');
}
function flash(message, kind = 'success') {
  const box = flashTarget();
  if (!box) return;
  box.textContent = message;
  box.className = `flash flash-${kind}`;
  box.hidden = false;
  clearTimeout(flash.timer);
  flash.timer = setTimeout(() => box.hidden = true, 5000);
}
function errorMessage(error, fallback = 'The operation could not be completed.') {
  const message = error?.message || fallback;
  // The API may attach a value-free detail naming the field that failed (see
  // adminErrorDetail). Surface it so a rejected save explains itself.
  const detail = error?.data?.error?.detail;
  return detail ? `${message} (${detail})` : message;
}

function loadTurnstileScript() {
  if (window.turnstile) return Promise.resolve();
  if (!captchaScriptPromise) {
    captchaScriptPromise = new Promise((resolve, reject) => {
      const script = document.createElement('script');
      script.src = 'https://challenges.cloudflare.com/turnstile/v0/api.js?render=explicit';
      script.async = true; script.defer = true;
      script.onload = () => window.turnstile ? resolve() : reject(new Error('Security check failed to load.'));
      script.onerror = () => reject(new Error('Security check failed to load.'));
      document.head.appendChild(script);
    });
  }
  return captchaScriptPromise;
}

const AUTH_CAPTCHA_PENDING_HINT = 'Complete the security check to continue.';
// captchaSettingsFor is the Turnstile configuration for an action: the customer
// auth views read /api/auth/options, the platform console reads its session
// probe. Synchronous, so a mount is decided before showAuthCaptcha yields.
function captchaSettingsFor(action) {
  if (action === 'platform_login') return platformCaptcha.enabled ? platformCaptcha : null;
  return hostedAuthOptions.turnstile_enabled ? { enabled: true, site_key: hostedAuthOptions.turnstile_site_key } : null;
}
const captchaConfiguredFor = action => !!captchaSettingsFor(action);
async function showAuthCaptcha(action) {
  const wrap = $('#auth-captcha-wrap');
  if (!wrap) return;
  const settings = action ? captchaSettingsFor(action) : null;
  // Bumped before any await so a later mount invalidates an earlier one: a
  // slow teardown must not wipe a widget mounted while it was awaiting.
  const generation = ++captchaGeneration;
  if (!settings || !action) {
    captchaGeneration++; captchaToken = ''; captchaAction = '';
    if (captchaWidgetID !== null && window.turnstile) window.turnstile.remove(captchaWidgetID);
    captchaWidgetID = null; $('#auth-captcha').replaceChildren(); wrap.hidden = true;
    syncAuthCaptchaGate();
    return;
  }
  if (captchaAction === action && captchaWidgetID !== null) { wrap.hidden = false; syncAuthCaptchaGate(); return; }
  captchaAction = action; captchaToken = ''; captchaWidgetID = null;
  if (window.turnstile && $('#auth-captcha').dataset.widget) window.turnstile.remove($('#auth-captcha').dataset.widget);
  $('#auth-captcha').replaceChildren(); delete $('#auth-captcha').dataset.widget;
  wrap.hidden = false;
  const status = wrap.querySelector('.meta-line');
  if (status) { status.textContent = AUTH_CAPTCHA_PENDING_HINT; status.classList.remove('is-error'); }
  syncAuthCaptchaGate();
  try {
    await loadTurnstileScript();
    if (generation !== captchaGeneration) return;
    captchaWidgetID = window.turnstile.render('#auth-captcha', {
      sitekey: settings.site_key, action,
      callback: token => { captchaToken = token; captchaAction = action; syncAuthCaptchaGate(); },
      'expired-callback': () => { captchaToken = ''; syncAuthCaptchaGate(); },
      'error-callback': () => { captchaToken = ''; syncAuthCaptchaGate(); },
    });
    $('#auth-captcha').dataset.widget = captchaWidgetID;
    syncAuthCaptchaGate();
  } catch (error) {
    if (generation !== captchaGeneration) return;
    if (status) { status.textContent = errorMessage(error, 'Security check failed to load.'); status.classList.add('is-error'); }
    // A challenge that cannot load would otherwise lock the visitor out of a
    // page that may still work: never trap them behind a missing script.
    syncAuthCaptchaGate({ failed: true });
  }
}

// authCaptchaGate resolves the current view's gated controls, or null when no
// gated form is visible (sign-in, setup, platform console, done screens).
function authCaptchaGate() {
  const wrap = $('#auth-captcha-wrap');
  let view = null;
  for (const id of Object.keys(CAPTCHA_GATED_CONTROLS)) { const el = $('#' + id); if (el && !el.hidden) { view = id; break; } }
  if (!view) return null;
  const config = CAPTCHA_GATED_CONTROLS[view];
  const mounted = !!(wrap && !wrap.hidden && captchaWidgetID !== null && captchaAction === config.action);
  const solved = mounted && captchaAction === config.action && !!captchaToken;
  return { config, locked: mounted && !solved };
}

// syncAuthCaptchaGate is idempotent: it reconciles the gated buttons with the
// current challenge state and leaves them alone when no widget is mounted.
// failed releases the lock so a broken Turnstile script degrades to today's
// behaviour (the request is still verified server-side).
function syncAuthCaptchaGate({ failed = false } = {}) {
  const gate = authCaptchaGate();
  if (!gate) return;
  const locked = gate.locked && !failed;
  for (const selector of gate.config.buttons) {
    const button = $(selector);
    if (!button) continue;
    // Never fight an in-flight submit: it owns the disabled flag itself.
    if (button.dataset.captchaLock !== '1' && button.disabled) continue;
    button.disabled = locked;
    button.setAttribute('aria-disabled', String(locked));
    if (locked) button.dataset.captchaLock = '1'; else delete button.dataset.captchaLock;
  }
}

function authCaptchaToken(action) {
  if (!captchaConfiguredFor(action)) return '';
  if (captchaAction !== action || !captchaToken) {
    showAuthCaptcha(action);
    throw new Error('Complete the security check, then try again.');
  }
  return captchaToken;
}

function resetAuthCaptcha(action) {
  if (!captchaConfiguredFor(action) || captchaAction !== action) return;
  captchaToken = '';
  if (captchaWidgetID !== null && window.turnstile) window.turnstile.reset(captchaWidgetID);
  syncAuthCaptchaGate();
}

$('#login-form').addEventListener('submit', async event => {
  event.preventDefault(); $('#login-error').textContent = '';
  const formElement = event.currentTarget; const form = new FormData(formElement); const button = $('button[type="submit"]', formElement); button.disabled = true;
  try { const path = runtimeMode === 'hosted' ? '/api/auth/login' : '/api/admin/session'; const body = runtimeMode === 'hosted' ? { email: form.get('username'), password: form.get('password') } : { username: form.get('username'), password: form.get('password') }; const session = await api(path, { method: 'POST', body: JSON.stringify(body) }); formElement.reset(); if (session.pending_google_link) { showGoogleLinkPrompt(session); return; } showApp(session); }
  catch (error) { $('#login-error').textContent = errorMessage(error, 'Login failed.'); if (error.code === 'email_not_verified') exposeResend('#resend-login-verification', '#login-form [name="username"]', '#login-error'); }
  finally { button.disabled = false; }
});
$('#logout').addEventListener('click', async () => { try { await api(runtimeMode === 'hosted' ? '/api/auth/session' : '/api/admin/session', { method: 'DELETE' }); } finally { showLogin(); } });

// First-run setup: create the local admin credential. The endpoint only exists
// while the instance is unconfigured; on success it mints a session, so the
// claimer lands straight in the app and the onboarding wizard takes over.
$('#setup-form').addEventListener('submit', async event => {
  event.preventDefault();
  const formElement = event.currentTarget;
  const form = new FormData(formElement);
  const error = $('#setup-error');
  const button = $('#setup-submit');
  error.textContent = '';
  if (form.get('password') !== form.get('confirm')) { error.textContent = 'Passwords do not match.'; return; }
  button.disabled = true;
  try {
    const session = await api('/api/admin/setup', { method: 'POST', body: JSON.stringify({ username: form.get('username'), password: form.get('password') }) });
    runtimeSetupRequired = false;
    formElement.reset();
    showApp(session);
  } catch (err) {
    error.textContent = errorMessage(err, 'Setup failed.');
  } finally {
    button.disabled = false;
  }
});

// Interstitial controls. "Link Google and continue" starts the authenticated
// link flow; the session already carries the short-lived link grant, so no
// password re-entry is required. "Not now" simply enters the app.
$('#account-google-link-skip').addEventListener('click', () => finishGoogleLinkPrompt());
$('#account-google-link-confirm').addEventListener('click', async () => {
  const button = $('#account-google-link-confirm');
  $('#account-google-link-error').textContent = '';
  button.disabled = true;
  try {
    const result = await api('/api/auth/google/link/start', { method: 'POST', body: JSON.stringify({ current_password: '' }) });
    location.assign(result.redirect_url);
  } catch (error) {
    button.disabled = false;
    $('#account-google-link-error').textContent = errorMessage(error, 'Google linking is temporarily unavailable.');
  }
});
// Account settings → Link Google. Reached deliberately, so the password is
// requested here and the normal start path takes it.
$('#account-google-link-card-form').addEventListener('submit', async event => {
  event.preventDefault();
  const form = new FormData(event.currentTarget);
  const button = $('button[type="submit"]', event.currentTarget);
  const errorEl = $('#account-google-link-card-error');
  errorEl.textContent = '';
  button.disabled = true;
  try {
    const result = await api('/api/auth/google/link/start', { method: 'POST', body: JSON.stringify({ current_password: form.get('current_password') }) });
    location.assign(result.redirect_url);
  } catch (error) {
    errorEl.textContent = errorMessage(error, 'Could not start Google linking.');
  } finally {
    button.disabled = false;
  }
});

function showAuthError(id, error, fallback) { const el = $('#' + id); if (el) el.textContent = errorMessage(error, fallback); }
async function resendVerification(email, target) {
  const captcha_token = authCaptchaToken('recovery');
  let result;
  try { result = await api('/api/auth/verification/resend', { method: 'POST', body: JSON.stringify({ email, captcha_token }) }); }
  finally { resetAuthCaptcha('recovery'); }
  $(target).textContent = result.message || 'If the address can receive mail, a verification message will arrive shortly.';
  $(target).style.color = 'var(--green)';
}
function exposeResend(target, emailInput, messageTarget) {
  const button = $(target); if (!button) return;
  button.hidden = false;
  const onCaptchaDue = () => showAuthCaptcha(hostedAuthOptions.turnstile_enabled ? 'recovery' : '');
  button.onclick = async () => {
    const email = String($(emailInput).value || '');
    button.disabled = true;
    try { await resendVerification(email, messageTarget); markVerificationSent(email); syncResendButton(button, email, onCaptchaDue); }
    catch (error) { showAuthError(messageTarget.replace('#', ''), error, 'Could not resend verification email.'); button.disabled = false; }
  };
  syncResendButton(button, String($(emailInput).value || ''), onCaptchaDue);
}
// Verification resends are throttled for 60s per address so one click cannot
// fire a burst of mail, and so the post-signup screen stays locked even though
// the signup request already sent the first message. Deadlines are keyed by the
// address (matching the server's per-email limit) and kept outside the DOM, so
// switching auth views resumes the remaining time instead of restarting it.
// The Turnstile widget renders RESEND_CAPTCHA_LEAD_SECONDS before the button
// returns, giving the challenge time to solve so the next send is one click.
const RESEND_COOLDOWN_MS = 60000;
const RESEND_CAPTCHA_LEAD_SECONDS = 10;
const resendDeadlines = new Map();
const resendTicks = new Map();
function resendKey(email) { return String(email || '').trim().toLowerCase(); }
function markVerificationSent(email) { resendDeadlines.set(resendKey(email), Date.now() + RESEND_COOLDOWN_MS); }
function resendSecondsLeft(email) { return Math.max(0, Math.ceil(((resendDeadlines.get(resendKey(email)) || 0) - Date.now()) / 1000)); }
function resendLabel(button) { if (!button.dataset.resendLabel) button.dataset.resendLabel = button.textContent; return button.dataset.resendLabel; }
function stopResendTick(button) {
  if (!button) return;
  const timer = resendTicks.get(button);
  if (timer) { clearInterval(timer); resendTicks.delete(button); }
  delete button.dataset.resendCaptcha;
  button.textContent = resendLabel(button);
  button.disabled = false;
}
function stopResendTicks() { for (const button of [...resendTicks.keys()]) stopResendTick(button); }
function syncResendButton(button, email, onCaptchaDue) {
  if (!button) return;
  const left = resendSecondsLeft(email);
  resendLabel(button);
  if (left <= 0) { stopResendTick(button); if (onCaptchaDue) onCaptchaDue(); return; }
  button.disabled = true;
  button.textContent = `Send again in ${left}s`;
  if (left > RESEND_CAPTCHA_LEAD_SECONDS) delete button.dataset.resendCaptcha;
  else if (onCaptchaDue && !button.dataset.resendCaptcha) { button.dataset.resendCaptcha = '1'; onCaptchaDue(); }
  if (!resendTicks.has(button)) resendTicks.set(button, setInterval(() => syncResendButton(button, email, onCaptchaDue), 1000));
}
$('#show-signup').onclick = () => authView('signup-form');
$('#show-forgot-password').onclick = () => authView('forgot-form');
$('#show-login-from-signup').onclick = () => authView('login-form');
$('#signup-done-login').onclick = () => authView('login-form');
$('#show-login-from-forgot').onclick = () => authView('login-form');
$('#forgot-done-login').onclick = () => authView('login-form');
// exposeSignupResend wires the resend button on the post-signup inbox screen.
// The address is captured at submit time (signupEmail) because the done panel
// has no email input of its own.
function exposeSignupResend() {
  const button = $('#resend-signup-verification'); if (!button) return;
  button.hidden = false;
  const onCaptchaDue = () => showAuthCaptcha(hostedAuthOptions.turnstile_enabled ? 'recovery' : '');
  button.onclick = async () => {
    button.disabled = true;
    try { await resendVerification(signupEmail, '#signup-done-error'); markVerificationSent(signupEmail); syncResendButton(button, signupEmail, onCaptchaDue); }
    catch (error) { showAuthError('signup-done-error', error, 'Could not resend verification email.'); button.disabled = false; }
  };
  syncResendButton(button, signupEmail, onCaptchaDue);
}
$('#signup-form').addEventListener('submit', async event => {
  event.preventDefault(); const formElement = event.currentTarget; const form = new FormData(formElement);
  if (form.get('accept_terms') !== 'on') { showAuthError('signup-error', { message: 'Please agree to the Terms of Service to continue.' }, 'Signup failed.'); return; }
  try {
    const captcha_token = authCaptchaToken('signup');
    await api('/api/auth/signup', { method: 'POST', body: JSON.stringify({ email: form.get('email'), accept_terms: true, captcha_token }) });
    signupEmail = String(form.get('email') || '');
    // The signup request itself queued the verification mail, so the inbox
    // screen opens already counting down instead of offering a fresh send.
    markVerificationSent(signupEmail);
    formElement.reset();
    $('#signup-done-message').textContent = 'If the address can receive mail, a verification message will arrive shortly.';
    authView('signup-done');
    exposeSignupResend();
  } catch (error) { showAuthError('signup-error', error, 'Signup failed.'); } finally { resetAuthCaptcha('signup'); syncAuthCaptchaGate(); }
});
$('#forgot-form').addEventListener('submit', async event => { event.preventDefault(); const form = new FormData(event.currentTarget); try { const captcha_token = authCaptchaToken('recovery'); const result = await api('/api/auth/password-reset/request', { method: 'POST', body: JSON.stringify({ email: form.get('email'), captcha_token }) }); $('#forgot-done-message').textContent = result.message || 'If the address belongs to an account, a password-reset message will arrive shortly.'; authView('forgot-done'); } catch (error) { showAuthError('forgot-error', error, 'Recovery failed.'); } finally { resetAuthCaptcha('recovery'); syncAuthCaptchaGate(); } });
// === GOOGLE IDENTITY SERVICES ===
// The "Sign in with Google" button and the One Tap account chooser are rendered
// by Google's own script so the branding and in-page account popup are the ones
// users recognise. The script is only loaded in hosted mode when Google is
// configured (the hosted CSP allows accounts.google.com); if it fails to load,
// email/password sign-in still works. The Google-issued credential is verified
// server-side, which is why this path does not use the Turnstile widget (One
// Tap cannot be gated behind a pre-flight captcha).
let gsiScriptPromise = null;
let gsiInitialized = false;
let googlePromptIssued = false;
function loadGsiScript() {
  if (window.google?.accounts?.id) return Promise.resolve();
  if (!gsiScriptPromise) {
    gsiScriptPromise = new Promise((resolve, reject) => {
      const script = document.createElement('script');
      script.src = 'https://accounts.google.com/gsi/client';
      script.async = true; script.defer = true;
      script.onload = () => window.google?.accounts?.id ? resolve() : reject(new Error('Google sign-in failed to load.'));
      script.onerror = () => reject(new Error('Google sign-in failed to load.'));
      document.head.appendChild(script);
    });
  }
  return gsiScriptPromise;
}
// setupGoogleSignIn renders the official button and requests One Tap once.
// Subsequent re-shows are idempotent; prompt() is not re-issued so the
// chooser does not flash in and out on repeated view switches.
async function setupGoogleSignIn() {
  const clientID = hostedAuthOptions.google_client_id;
  const container = $('#google-signin-button');
  if (!clientID || !container) return;
  try { await loadGsiScript(); } catch { return; }
  try {
    if (!gsiInitialized) {
      window.google.accounts.id.initialize({
        client_id: clientID,
        callback: handleGoogleCredential,
        auto_select: false,
        cancel_on_tap_outside: true,
        use_fedcm_for_prompt: true,
      });
      gsiInitialized = true;
    }
    if (!container.dataset.rendered) {
      const width = Math.max(200, Math.min(400, Math.round(container.clientWidth) || 354));
      window.google.accounts.id.renderButton(container, {
        type: 'standard', theme: 'outline', size: 'large',
        text: 'signin_with', shape: 'rectangular', logo_alignment: 'left', width,
      });
      container.dataset.rendered = '1';
    }
     if (!googlePromptIssued) { window.google.accounts.id.prompt(); googlePromptIssued = true; }
  } catch { /* the button/One Tap is best-effort; password sign-in remains */ }
}
async function handleGoogleCredential(response) {
  if (!response?.credential) return;
  $('#login-error').textContent = '';
  try {
    const result = await api('/api/auth/google/gsi', { method: 'POST', body: JSON.stringify({ credential: response.credential }) });
    if (result?.link_required) { $('#google-link-confirm-message').textContent = `A Tiller account already exists for ${result.email}. Link this Google account to sign in to it?`; history.replaceState(null, '', '/login'); authView('google-link-confirm-form'); return; }
    if (result?.link_challenge_required) { history.replaceState(null, '', '/login'); authView('login-form'); $('#login-error').textContent = `A Tiller account already exists for ${result.email}. Sign in with your password to continue, and we will offer to link Google.`; return; }
    if (result?.signup_required) { history.replaceState(null, '', '/login?google_signup=1'); authView('google-consent-form'); return; }
    if (!providerFromHash()) history.replaceState(null, '', '/#clients'); showApp(result);
  } catch (error) { showAuthError('login-error', error, 'Google sign-in could not be completed.'); }
}
$('#google-consent-cancel').onclick = () => { history.replaceState(null, '', '/login'); authView('login-form'); };
$('#google-link-confirm-cancel').onclick = () => { history.replaceState(null, '', '/login'); authView('login-form'); };
$('#google-link-confirm-form').addEventListener('submit', async event => {
  event.preventDefault();
  $('#google-link-confirm-error').textContent = '';
  try {
    const session = await api('/api/auth/google/signup/complete', { method: 'POST', body: JSON.stringify({ link_existing: true }) });
    history.replaceState(null, '', '/#clients'); showApp(session);
  } catch (error) { showAuthError('google-link-confirm-error', error, 'Google could not be linked.'); }
});
$('#google-consent-form').addEventListener('submit', async event => {
  event.preventDefault(); const form = new FormData(event.currentTarget);
  if (form.get('accept_terms') !== 'on') { showAuthError('google-consent-error', { message: 'Please agree to the Terms of Service and Privacy Policy.' }, 'Account creation failed.'); return; }
  try {
    const session = await api('/api/auth/google/signup/complete', { method: 'POST', body: JSON.stringify({ accept_terms: true }) });
    history.replaceState(null, '', '/#clients'); showApp(session);
  } catch (error) { showAuthError('google-consent-error', error, 'Account creation failed.'); }
});
$('#verify-login').onclick = () => authView('login-form');
$('#reset-login').onclick = () => authView('login-form');
$('#reset-form').addEventListener('submit', async event => { event.preventDefault(); const token = new URLSearchParams(location.search).get('token') || ''; const form = new FormData(event.currentTarget); try { await api('/api/auth/password-reset/confirm', { method: 'POST', body: JSON.stringify({ token, password: form.get('password') }) }); $('#reset-error').textContent = 'Password changed. You can sign in now.'; $('#reset-error').style.color = 'var(--green)'; $('#reset-login').hidden = false; } catch (error) { showAuthError('reset-error', error, 'Reset failed.'); } });
$('#platform-login-form').addEventListener('submit', async event => {
  event.preventDefault();
  const form = new FormData(event.currentTarget);
  try {
    const session = await api('/api/platform/session', { method: 'POST', body: JSON.stringify({
      username: form.get('username'), password: form.get('password'),
      // Mounted challenge ⇒ the gate holds this button until it is solved, so the
      // token is present here; a failed submit is re-challenged in the catch.
      captcha_token: authCaptchaToken('platform_login'),
    }) });
    state.csrf = session.csrf_token; setSessionHint(true); hideBoot();
    $('#login-shell').hidden = true; $('#platform-shell').hidden = false;
    showPlatformExposure(session);
    await selectPlatformTab(platformTabFromHash(), { push: false });
  } catch (error) {
    showAuthError('platform-login-error', error, 'Platform login failed.');
    if (error.code === 'captcha_required') await mountOptionalAuthCaptcha('platform-login-form', { turnstile_enabled: true, turnstile_site_key: platformCaptcha.site_key });
    else if (error.code === 'captcha_rejected') resetAuthCaptcha('platform_login');
  }
});
$('#platform-logout').onclick = async () => { try { await api('/api/platform/session', { method: 'DELETE' }); } finally { history.replaceState(null, '', '/platform'); showLogin(); probePlatformLogin(); } };
// probePlatformLogin asks the console what its login card needs to mount. The
// probe always answers 401 by design, so this is the one place where a 401 is
// expected; it never surfaces an error and never disturbs a challenge that is
// already mounted (mountOptionalAuthCaptcha keeps an existing widget).
async function probePlatformLogin() {
  try {
    const settings = await api('/api/platform/session/probe');
    mountOptionalAuthCaptcha('platform-login-form', settings);
  } catch (error) {
    if (error?.data?.turnstile_enabled || error?.data?.turnstile_site_key) mountOptionalAuthCaptcha('platform-login-form', error.data);
  }
}

const PLATFORM_TABS = ['overview', 'users', 'plans', 'mail', 'logs', 'legal', 'settings', 'telemetry'];
function platformTabFromHash() {
  const tab = location.hash.replace(/^#\/?/, '').split('/')[0];
  return PLATFORM_TABS.includes(tab) ? tab : 'overview';
}
function showPlatformExposure(session) {
  const exposed = $('#platform-exposed-banner');
  if (exposed) exposed.hidden = !session?.platform_exposed;
  // A non-Secure console cookie means the transport could not be proven HTTPS.
  // Accepted for a VPN-restricted console (SECURITY.md), never silent.
  const insecure = $('#platform-insecure-banner');
  if (insecure) insecure.hidden = !session?.console_insecure;
  // Hosted installation telemetry consent belongs to the platform admin.
  refreshTelemetryBanner('platform');
}
async function selectPlatformTab(tab, { push = true } = {}) {
  if (!PLATFORM_TABS.includes(tab)) tab = 'overview';
  state.platformTab = tab;
  const hash = `#${tab}`;
  if (location.hash !== hash) {
    if (push) history.pushState(null, '', `/platform${hash}`);
    else history.replaceState(null, '', `/platform${hash}`);
  }
  $$('.platform-tab').forEach(button => {
    const active = button.dataset.platformTab === tab;
    button.classList.toggle('active', active);
    button.setAttribute('aria-selected', String(active));
    button.tabIndex = active ? 0 : -1;
  });
  $$('.platform-panel').forEach(panel => {
    const active = panel.id === `platform-panel-${tab}`;
    panel.classList.toggle('active', active);
    panel.hidden = !active;
  });
  try { await loadPlatformDashboard(tab); }
  catch (error) {
    if (tab === 'overview') setPlatformStatsUnavailable(errorMessage(error, 'Could not load platform statistics.'));
    const errorEl = $(platformErrorElementID(tab));
    if (errorEl) errorEl.textContent = errorMessage(error, `Could not load ${tab}.`);
  }
}
$$('.platform-tab').forEach((button, index, buttons) => {
  button.addEventListener('click', () => selectPlatformTab(button.dataset.platformTab));
  button.addEventListener('keydown', event => {
    if (!['ArrowLeft', 'ArrowRight', 'Home', 'End'].includes(event.key)) return;
    event.preventDefault();
    const next = event.key === 'Home' ? 0 : event.key === 'End' ? buttons.length - 1 : (index + (event.key === 'ArrowRight' ? 1 : buttons.length - 1)) % buttons.length;
    buttons[next].focus();
    selectPlatformTab(buttons[next].dataset.platformTab);
  });
});
window.addEventListener('popstate', () => {
  if (isPlatformRoute() && !$('#platform-shell').hidden) selectPlatformTab(platformTabFromHash(), { push: false });
});
$('#platform-stats-refresh').addEventListener('click', () => loadPlatformDashboard('overview').catch(error => setPlatformStatsUnavailable(errorMessage(error, 'Could not load platform statistics.'))));

async function navigate(view, { fromLocation = false } = {}) {
  const legacyModelsHash = location.hash === '#models';
  if (view === 'models') view = 'providers';
  if ((view !== 'providers' || !fromLocation || !providerFromHash()) && drawerProviderID) closeProviderDrawer(false);
  state.view = view;
  // Preserve the settings sub-tab in the hash; only the base view is rewritten.
  const desiredHash = view === 'providers' && fromLocation && providerFromHash() ? location.hash : view === 'settings' ? ('#settings' + (settingsTabFromHash() && settingsTabFromHash() !== 'routing' ? '/' + settingsTabFromHash() : '')) : view === 'activity' && activityTabFromHash() === 'history' ? '#activity/history' : '#' + view;
  if (location.hash !== desiredHash) {
    if (legacyModelsHash) history.replaceState(null, '', desiredHash);
    else history.pushState(null, '', desiredHash);
  }
  $$('.view').forEach(panel => panel.classList.toggle('active', panel.id === `view-${view}`)); $$('[data-view]').forEach(button => button.classList.toggle('active', button.dataset.view === view));
  try { if (view === 'providers') await loadProviders(); if (view === 'virtual') await loadVirtual(); if (view === 'clients') await loadClients(); if (view === 'activity') { showActivityTab(activityTabFromHash()); await loadActivityView(); } if (view === 'settings') { showSettingsTab(settingsTabFromHash() || settingsTab); await loadSettings(); if (settingsTab === 'account') await loadAccount(); if (settingsTab === 'api') await loadManagementTokens(); if (settingsTab === 'privacy') await loadTelemetry('local'); } }
  catch (error) { flash(errorMessage(error), 'error'); }
  if (view !== 'activity') destroyActivityView();
}
$$('[data-view]').forEach(link => link.addEventListener('click', event => { if (event.metaKey || event.ctrlKey || event.shiftKey || event.altKey) return; event.preventDefault(); navigate(link.dataset.view); }));
// Clicking the identity opens Settings → Account. The hash is written first so
// navigate() resolves the sub-tab from it, keeping deep links and the back
// button working exactly as they do for the settings tabs themselves.
$('#admin-name').addEventListener('click', () => {
  if (runtimeMode !== 'hosted') return;
  if (location.hash !== '#settings/account') history.pushState(null, '', '#settings/account');
  navigate('settings');
});
window.addEventListener('popstate', () => { if (!isPlatformRoute() && !$('#app').hidden) navigate(viewFromHash(), { fromLocation: true }); });
$$('[data-refresh-view]').forEach(button => button.addEventListener('click', () => navigate(button.dataset.refreshView)));
$$('[data-filter-toggle]').forEach(button => button.addEventListener('click', () => {
  const bar = button.closest('[data-filter-bar]');
  const open = bar.classList.toggle('filter-open');
  button.setAttribute('aria-expanded', String(open));
}));
$('#add-client-mobile').onclick = () => openClient();
$('#add-provider-mobile').onclick = () => openProvider();
$('#add-virtual-group-mobile').onclick = () => openVirtualGroup();
$('#add-virtual-model-mobile').onclick = () => openVirtualModel();

let filterTimers = new Map();
function filterInput(selector, callback) { $(selector).addEventListener('input', event => { clearTimeout(filterTimers.get(selector)); filterTimers.set(selector, setTimeout(() => callback(event.target.value), 180)); }); }
filterInput('#provider-search', value => { providerSearchValue = value; loadProviders(value); }); filterInput('#virtual-search', loadVirtual); filterInput('#client-search', loadClients);
$('#show-retired').addEventListener('change', event => { $('#drawer-show-retired').checked = event.target.checked; renderModels(); });
$('#drawer-show-retired').addEventListener('change', event => { $('#show-retired').checked = event.target.checked; renderModels(); });
$('#provider-drawer-close').addEventListener('click', () => { if (history.state?.providerDetail) history.back(); else { history.replaceState(null, '', '#providers'); closeProviderDrawer(); } });
$('#drawer-refresh').addEventListener('click', async () => { if (drawerProviderID) await refreshProvider(drawerProviderID); });
$('#drawer-edit').addEventListener('click', () => { const provider = state.providers.find(item => item.id === drawerProviderID); if (provider) openProvider(provider); });
$('#drawer-delete').addEventListener('click', async () => { if (drawerProviderID) await deleteProvider(drawerProviderID); });
$('#client-group-filter').addEventListener('change', loadClients);

async function loadProviders(search = $('#provider-search').value) {
  const token = ++state.loadToken;
  const [result, types, models] = await Promise.all([api(`/api/admin/providers?limit=200&search=${encodeURIComponent(search || '')}`), state.providerTypes.length ? Promise.resolve({ data: state.providerTypes }) : api('/api/admin/provider-types'), api('/api/admin/models?all=1')]);
  if (token !== state.loadToken) return;
  const term = (search || '').trim().toLowerCase();
  state.providers = result.data; state.providerTypes = types.data; state.models = models.data;
  const requestedProvider = state.view === 'providers' ? providerFromHash() : '';
  if (requestedProvider && !state.providers.some(provider => provider.id === requestedProvider)) {
    for (let offset = 0; ; offset += 200) {
      const page = await api(`/api/admin/providers?limit=200&offset=${offset}`);
      if (token !== state.loadToken || providerFromHash() !== requestedProvider) return;
      const provider = page.data.find(item => item.id === requestedProvider);
      if (provider) { state.providers.push(provider); break; }
      if (page.data.length < 200) break;
    }
  }
  renderModels();
  const matchingProviders = term ? [...new Map([
    ...result.data.filter(provider => provider.name.toLowerCase().includes(term) || typeLabel(provider.type).toLowerCase().includes(term)).map(provider => [provider.id, provider]),
    ...models.data.filter(model => model.canonical_model_id.toLowerCase().includes(term) || model.upstream_model_id.toLowerCase().includes(term)).map(model => [model.provider_id, result.data.find(provider => provider.id === model.provider_id)]).filter(([, provider]) => provider),
  ]).values()] : result.data;
  renderProviders(matchingProviders);
  loadQuota();
  deferUsage();
  if (requestedProvider && !state.providers.some(provider => provider.id === requestedProvider)) { history.replaceState(null, '', '#providers'); if (drawerProviderID) closeProviderDrawer(); flash('Provider not found.', 'error'); }
  else if (requestedProvider && drawerProviderID !== requestedProvider) openProviderDrawer(requestedProvider, false);
  else if (drawerProviderID && !state.providers.some(provider => provider.id === drawerProviderID)) closeProviderDrawer();
  else if (drawerProviderID) {
    const provider = state.providers.find(item => item.id === drawerProviderID);
    $('#provider-drawer-title').textContent = provider.name;
    $('#provider-drawer-meta').textContent = `${provider.available_model_count} available · ${provider.model_count - provider.available_model_count} retired · Refreshed ${date(provider.last_refresh_at)}`;
    $('#drawer-refresh').disabled = false;
    renderModels();
  }
}
function renderProviders(providers = state.providers) {
  $('#providers-empty').hidden = providers.length > 0;
  $('#view-providers').classList.toggle('is-empty', state.providers.length === 0);
  $('#providers-cards').innerHTML = providers.map(providerCard).join('');
  const available = state.providers.reduce((sum, item) => sum + item.available_model_count, 0), retired = state.providers.reduce((sum, item) => sum + item.model_count - item.available_model_count, 0), errors = state.providers.filter(item => item.last_refresh_error).length;
  $('#provider-metrics').innerHTML = metric(state.providers.length, state.providers.length === 1 ? 'Provider' : 'Providers') + metric(available, 'Available models') + metric(retired, 'Retired models') + metric(errors, 'Refresh errors', errors > 0);
  $$('[data-provider-open]').forEach(button => button.onclick = () => openProviderDrawer(button.dataset.providerOpen));
  $$('#providers-cards .provider-card').forEach(card => card.addEventListener('click', event => { if (!event.target.closest('[data-provider-open], summary, a, button, input, select, details')) openProviderDrawer(card.dataset.providerId); }));
}
// oauthProblem names why an enabled OAuth provider cannot serve requests, or ''.
function oauthProblem(provider) {
  if (!provider.enabled || (state.providerTypes || []).find(item => item.type === provider.type)?.auth_mode !== 'oauth') return '';
  if (provider.credential_configured === false) return 'Disconnected';
  if (provider.auth_state === 'reconnect_required') return 'Reconnect needed';
  if (provider.auth_state === 'unavailable') return 'Sign-in failing';
  return '';
}
function providerCard(provider) {
  const problem = oauthProblem(provider);
  const healthy = provider.enabled && !provider.last_refresh_error;
  const stateLabel = provider.enabled ? (provider.last_refresh_error ? 'Refresh error' : 'Enabled') : 'Disabled';
  const retired = provider.model_count - provider.available_model_count;
  const providerLabel = typeLabel(provider.type) || 'Provider';
  const refreshed = provider.last_refresh_at ? relativeAge(Date.now() - Date.parse(provider.last_refresh_at)) : 'Never';
  const usage = providerQuotaHTML(provider) + providerCostHTML(provider);
  return `<article class="provider-card${provider.enabled ? '' : ' provider-card-disabled'}${provider.last_refresh_error ? ' provider-card-error' : ''}" data-provider-id="${h(provider.id)}" data-provider-name="${h(provider.name.toLowerCase())}" data-provider-type="${h(providerLabel.toLowerCase())}">
    <button class="provider-card-browse" type="button" data-provider-open="${h(provider.id)}" aria-label="Browse ${h(provider.name)} models">${providerMark(provider.type, providerLabel, 'provider-card-mark')}<span class="provider-card-identity"><strong>${h(provider.name)}</strong><small>${h(providerLabel)}</small></span>${problem ? badge(false, problem) : badge(healthy, stateLabel, healthy ? 'good' : provider.enabled ? 'warn' : 'neutral')}</button>
    ${provider.last_refresh_error ? `<p class="provider-card-alert">${h(provider.last_refresh_error)}</p>` : ''}
    ${usage ? `<div class="provider-usage">${usage}</div>` : ''}
    <div class="provider-card-facts"><span class="provider-card-models"><b>${h(provider.available_model_count)}</b> ${provider.available_model_count === 1 ? 'model' : 'models'}${retired ? `<small> +${h(retired)} retired</small>` : ''}</span><span class="provider-card-protocols" aria-label="API">${(provider.protocols || []).map(p => `<span class="protocol">${h(p)}</span>`).join('') || '<span class="protocol">default</span>'}</span><span class="provider-card-refreshed" title="Models refreshed ${h(date(provider.last_refresh_at))}">refreshed ${h(refreshed)}</span></div>
  </article>`;
}
const metric = (value, label, alert = false) => `<div class="metric${alert ? ' is-alert' : ''}"><strong>${h(value)}</strong><span>${h(label)}</span></div>`;
// subscriptionProviderTypes have a flat-fee subscription: quota is the right
// signal and a per-token cost would be misleading, so no cost line is shown.
const subscriptionProviderTypes = ['codex-subscription', 'claude-subscription', 'github-copilot', 'ollama-cloud', 'opencode-go'];
const isSubscription = provider => subscriptionProviderTypes.includes(provider.type);
// quotaProviderTypes have a quota endpoint (subscriptions plus plan-tiered
// pay-as-you-go like Z.ai).
const quotaProviderTypes = ['codex-subscription', 'claude-subscription', 'github-copilot', 'zai', 'ollama-cloud', 'commandcode'];

// providerQuotaHTML renders the compact quota block: one line per window with
// the label, an inline bar, the used percentage and a short reset countdown.
// The plan name and freshness line are deliberately omitted to keep the card
// short.
function quotaBar(w, pct) {
  const bar = `<progress max="100" value="${pct}" aria-label="${h(w.label)} quota used"></progress>`;
  if (!Number.isFinite(w.elapsed_percent)) return bar;
  const x = Math.max(0, Math.min(100, w.elapsed_percent));
  return `<div class="quota-track">${bar}<svg aria-hidden="true" width="100%" height="12"><line x1="${x}%" x2="${x}%" y1="0" y2="12" stroke="currentColor" stroke-width="2"/></svg></div>`;
}

function providerQuotaDataHTML(provider) {
  if (!quotaProviderTypes.includes(provider.type)) return '';
  const snap = state.providerQuota?.[provider.id];
  const status = state.providerQuotaStatus?.[provider.id] || {};
  const problem = oauthProblem(provider);
  // Without cached figures, the status line says it instead.
  if (problem && !(snap?.available && snap.windows?.length)) return `<p class="provider-quota-status is-failed">Quota: ${problem === 'Disconnected' ? 'connect' : 'sign in again'} to see usage</p>`;
  // Not-connected is a pre-condition, not a failure: the provider exists but
  // the OAuth sign-in (or API key) has not supplied a credential yet.
  if (!snap || snap.reason === 'not connected' || status.not_connected) return '<p class="provider-quota-status">Quota: connect to see usage</p>';
  if (!snap.available) return `<p class="provider-quota-status is-attention">${h(quotaUnavailableLabel(snap.reason))}</p>`;
  const windows = snap.windows || [];
  if (!windows.length) return '<p class="provider-quota-status">No quota reported</p>';
  const rows = windows.map(w => {
    const pct = w.used_percent == null ? null : Math.max(0, Math.min(100, Number(w.used_percent)));
    const minutes = w.resets_at ? Math.max(0, Math.ceil((new Date(w.resets_at) - Date.now()) / 60000)) : null;
    const reset = minutes == null ? ''
      : minutes >= 1440 ? `resets in ${Math.floor(minutes / 1440)}d ${Math.floor((minutes % 1440) / 60)}h`
      : minutes >= 60 ? `resets in ${Math.floor(minutes / 60)}h ${minutes % 60}m`
      : `resets in ${minutes}m`;
    // A window with no percentage but a remaining amount (e.g. Ollama purchased
    // credit balance, in USD) shows "$N.NN left" instead of a bar; only a window
    // with neither is treated as unlimited.
    let value = '<span class="provider-quota-value is-quiet">Unlimited</span>';
    if (pct != null) value = `<span class="provider-quota-value"><b>${Math.round(pct)}</b>% used</span>`;
    else if (w.remaining != null) value = `<span class="provider-quota-value"><b>$${Number(w.remaining).toFixed(2)}</b> left</span>`;
    // Tone escalates as a window fills so an exhausted limit reads at a glance.
    const tone = pct == null ? '' : pct >= 90 ? ' is-critical' : pct >= 75 ? ' is-warn' : '';
    return `<div class="provider-quota-window${tone}"><div class="provider-quota-head"><span class="provider-quota-label"><strong>${h(w.label)}</strong>${reset ? `<small>${h(reset)}</small>` : ''}</span>${value}</div>${pct == null ? '' : quotaBar(w, pct)}</div>`;
  });
  // Show up to three bars inline (5h/weekly/monthly for plan providers);
  // collapse anything beyond that (e.g. org spend caps) behind a toggle.
  const inline = 3;
  const html = `<div class="provider-quota">${rows.slice(0, inline).join('')}${rows.length > inline ? `<details><summary>${rows.length - inline} more limits</summary>${rows.slice(inline).join('')}</details>` : ''}</div>`;
  // Cached figures outlive a lost sign-in; grey them out so they cannot pass as live.
  return problem ? `<div class="provider-quota-failed">${html}<p class="provider-quota-note">${problem === 'Disconnected' ? 'Reconnect' : 'Sign in again'} to see live usage</p></div>` : html;
}

// quotaUnavailableLabel turns the poller's reason into short card copy. The
// reason explains why a check produced nothing, which is what distinguishes a
// transient upstream blip from a credential the provider rejected.
function quotaUnavailableLabel(reason) {
  switch (reason) {
    case 'credentials unavailable': return 'Quota: sign in again to see usage';
    case 'quota endpoint unavailable': return 'Quota unavailable — retrying';
    case 'quota format unavailable': return 'Quota unavailable';
    case 'no quota adapter': return 'Quota unavailable';
    default: return 'Quota unavailable';
  }
}

// Keep successful data age distinct from the time of a failed poll.
function quotaAge(when) {
  const elapsed = Math.max(0, Math.floor((Date.now() - new Date(when).getTime()) / 60000));
  if (!Number.isFinite(elapsed)) return 'unknown';
  if (elapsed < 1) return 'just now';
  if (elapsed < 60) return elapsed + 'm ago';
  if (elapsed < 1440) return Math.floor(elapsed / 60) + 'h ago';
  return Math.floor(elapsed / 1440) + 'd ago';
}
function providerQuotaHTML(provider) {
  if (!quotaProviderTypes.includes(provider.type)) return '';
  const status = state.providerQuotaStatus?.[provider.id] || {};
  const snapshot = state.providerQuota?.[provider.id];
  const lastSuccess = status.last_success_at || (snapshot?.available ? snapshot.fetched_at : null);
  const age = lastSuccess ? 'last updated ' + quotaAge(lastSuccess) : (status.last_attempt_at ? 'checked ' + quotaAge(status.last_attempt_at) : 'not checked yet');
  // A first check that has not landed yet is "checking", not "refreshing" of
  // a figure that does not exist — the latter reads as a stall that never ends.
  const label = status.refreshing ? (lastSuccess || status.last_attempt_at ? 'Refreshing · ' + age : 'Checking quota…')
    : status.not_connected || snapshot?.reason === 'not connected' ? 'Waiting for connection'
    : status.failed ? 'Check failed · ' + age
    : lastSuccess && oauthProblem(provider) ? 'Last updated ' + quotaAge(lastSuccess)
    : lastSuccess ? 'Updated ' + quotaAge(lastSuccess) : 'Not checked yet';
  const spinner = status.refreshing ? '<span class="provider-quota-spinner" aria-hidden="true"></span>' : '';
  return providerQuotaDataHTML(provider) + '<div class="provider-quota-age" aria-live="polite">' + spinner + h(label) + '</div>';
}

// providerCostHTML renders the router usage cost for pay-per-token providers
// across the same 1h/24h/7d windows the token views use. It is omitted for
// subscriptions, and a window with no costed traffic shows "—".
function providerCostHTML(provider) {
  if (isSubscription(provider)) return '';
  const windows = ['1h', '24h', '7d'];
  const totals = Object.fromEntries(windows.map(w => [w, null]));
  const estimated = Object.fromEntries(windows.map(w => [w, false]));
  for (const model of state.models.filter(m => m.provider_id === provider.id)) {
    const costs = state.usage?.real_cost?.[model.canonical_model_id];
    for (const window of windows) {
      if (costs?.[window] != null) totals[window] = (totals[window] ?? 0) + costs[window];
      if (costs?.estimated?.[window]) estimated[window] = true;
    }
  }
  if (windows.every(w => totals[w] == null)) return '';
  const part = window => totals[window] == null ? `${window} —` : `${window} ${estimated[window] ? '~' : ''}${fmtCost(totals[window])}`;
  return `<div class="provider-cost" title="Estimated from published model prices — not a billing figure"><span>${windows.map(part).join(' · ')}</span></div>`;
}
const badge = (active, label, kind = active ? 'good' : 'bad') => `<span class="badge badge-${kind}">${h(label)}</span>`;
const typeLabel = type => state.providerTypes.find(item => item.type === type)?.label || type;
// signInLabel is the short provider name used in the device dialog's approval
// button ("Login to Codex"). It is a display name only: the registered label
// stays the dialog title, and an unknown type falls back to that label rather
// than guessing from the type string.
const signInLabels = { 'codex-subscription': 'Codex', 'github-copilot': 'GitHub Copilot' };
const signInLabel = type => signInLabels[type] || typeLabel(type);

$('#add-provider').onclick = () => openProvider();
$('#add-provider-empty').onclick = () => openProvider();
$('#add-client-empty').onclick = () => openClient();
$('#add-virtual-empty').onclick = () => (state.groups.length ? openVirtualModel() : openVirtualGroup());
function providerFields(provider) {
  const options = state.providerTypes.map(item => `<option value="${h(item.type)}" ${provider?.type === item.type ? 'selected' : ''}>${h(item.label)}</option>`).join('');
  const selectedProtocols = provider?.protocols || ['chat'];
  const isOAuthEdit = provider && ['codex-subscription','claude-subscription','github-copilot'].includes(provider.type);
  const urlLocked = Boolean(provider && state.providerTypes.find(candidate => candidate.type === provider.type)?.base_url_locked);
  const authSearch = item => item.auth_mode === 'oauth' ? 'oauth' : item.credential_needed ? 'api key' : 'no credential';
  const COMMON_PROVIDERS = ['openai','anthropic','openrouter','gemini','deepseek','github-copilot','ollama-local','generic-openai'];
  const rank = item => { const index = COMMON_PROVIDERS.indexOf(item.type); return index < 0 ? COMMON_PROVIDERS.length : index; };
  const catalogue = [...state.providerTypes].filter(item => runtimeMode !== 'hosted' || !item.hosted_disabled).sort((a, b) => rank(a) - rank(b));
  const typeField = provider
    ? `<label>Provider type <select name="type" disabled required>${options}</select></label>`
    : `<div class="provider-type-picker" data-provider-picker><label for="provider-type-search">Search provider types</label><input id="provider-type-search" type="text" role="searchbox" autocomplete="off" spellcheck="false" data-1p-ignore data-lpignore="true" data-bwignore data-form-type="other" placeholder="Search by name, protocol, or auth method" aria-controls="provider-type-options"><div class="provider-type-options" id="provider-type-options" role="listbox" aria-label="Provider types">${catalogue.map(item => `<button type="button" class="provider-type-option" role="option" aria-selected="false" data-provider-type-option="${h(item.type)}" data-search="${h(`${item.label} ${item.type} ${authSearch(item)} ${(item.protocols || []).join(' ')}`.toLowerCase())}">${providerMark(item.type,item.label,'provider-type-mark')}<span class="provider-type-copy"><strong>${h(item.label)}</strong><small>${item.auth_mode === 'oauth' ? 'OAuth' : item.credential_needed ? 'API key' : 'No credential'} · ${(item.protocols || []).map(h).join(' / ') || 'provider default'}</small></span></button>`).join('')}</div><input type="hidden" name="type" value="" required></div>`;
  return `${typeField}<div class="provider-setup" data-provider-setup ${provider ? '' : 'hidden'}><div class="provider-setup-inner">${provider ? '' : '<button class="btn btn-small btn-secondary" type="button" data-provider-back>← Choose another provider</button>'}<div data-selected-provider></div><label>Provider name <input autocomplete="off" name="name" value="${h(provider?.name || '')}" placeholder="openai-main" pattern="[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?" data-1p-ignore data-lpignore="true" data-bwignore data-form-type="other"><small>Lowercase namespace used in client-facing model IDs. Leave blank to use provider type (e.g. DeepSeek → deepseek).</small></label>
    ${isOAuthEdit ? '' : urlLocked ? `<label>Base URL <input autocomplete="off" name="base_url" type="url" value="${h(provider?.base_url || '')}" disabled data-1p-ignore data-lpignore="true" data-bwignore data-form-type="other"><small>Fixed for this provider type so its credential cannot be sent to another host. Delete and recreate the provider to use a different endpoint.</small></label>` : `<label>Base URL <input autocomplete="off" name="base_url" type="url" value="${h(provider?.base_url || '')}" placeholder="https://api.example.com/v1" required data-1p-ignore data-lpignore="true" data-bwignore data-form-type="other">${provider ? '<small>Changing the host clears the stored credential.</small>' : ''}</label>${provider ? '<label class="confirm-check" data-confirm-host-wrap hidden><input name="confirm_credential_reset" type="checkbox"> <span>Confirm: the stored credential will be cleared. Enter the credential for the new host below.</span></label>' : ''}`}
    ${provider ? '' : '<div data-credential-create><label data-api-credential>API credential <input name="credential" type="password" autocomplete="off" data-1p-ignore data-lpignore="true" data-bwignore data-form-type="other"><small>Write-only. Leave empty only when the provider permits unauthenticated access.</small></label></div>'}
    ${provider && !isOAuthEdit ? `<label data-credential-replace>Replacement credential <input name="credential" type="password" autocomplete="off" placeholder="•••••••• (set)" data-1p-ignore data-lpignore="true" data-bwignore data-form-type="other"><small>A credential is configured. Type a new value to replace it.</small></label>` : ''}
    ${isOAuthEdit ? `<section class="provider-oauth-actions" aria-labelledby="provider-oauth-title">
      <h3 id="provider-oauth-title">OAuth connection</h3>
      <div class="provider-oauth-action">
        <button type="button" class="btn btn-secondary" data-provider-reconnect-btn aria-describedby="provider-reconnect-help">Reconnect</button>
        <small id="provider-reconnect-help">Start a fresh OAuth sign-in. Replaces any saved token for this provider.</small>
      </div>
      <div class="provider-oauth-action">
        <button type="button" class="btn btn-danger" data-provider-disconnect-btn aria-describedby="provider-disconnect-help">Disconnect</button>
        <small id="provider-disconnect-help">Remove the OAuth connection. Provider configuration, models, and routing are preserved.</small>
      </div>
    </section>` : ''}
    <fieldset class="protocol-select" data-protocol-config><legend>Declared native protocols</legend>${['chat','responses','messages'].map(protocol => `<label><input type="checkbox" name="protocol" value="${protocol}" ${selectedProtocols.includes(protocol) ? 'checked' : ''}> ${protocol}</label>`).join('')}<small>Generic providers default to Chat Completions. Declare only surfaces the upstream implements natively.</small></fieldset>
    <label class="toggle-label"><input class="switch" name="enabled" type="checkbox" ${provider?.enabled !== false ? 'checked' : ''}> Provider enabled</label>
    ${provider ? '<label class="confirm-check" data-confirm-wrap hidden><input name="confirm_breaking_change" type="checkbox"> <span>Confirm if the provider name changes; every direct model ID will change.</span></label>' : ''}</div></div>`;
}
async function openProvider(provider = null, onSaved = null) {
  if (!provider && capReached('providers')) { flash(capNotice('providers'), 'error'); return; }
  // The onboarding wizard can open the provider form before any catalogue has
  // been loaded (it auto-opens over the Clients view on a fresh install), so
  // populate the provider-type picker and model list first.
  if (!provider && !state.providerTypes.length) {
    try { await loadProviders(); } catch { /* open anyway; a later reload retries discovery */ }
  }
  // The provider-type picker needs a wider canvas than the standard form
  // dialog so the full logo catalogue fits without a cramped scroll box.
  if (!provider) {
    const dialog = $('#form-dialog');
    dialog.classList.add('provider-picker-dialog');
    dialog.addEventListener('close', () => dialog.classList.remove('provider-picker-dialog'), { once: true });
  }
  openEntity({ eyebrow: provider ? 'EDIT UPSTREAM' : 'REGISTER UPSTREAM', title: provider ? `Edit ${provider.name}` : 'Add provider', fields: providerFields(provider), submit: provider ? 'Save provider' : 'Add & discover', onMount: form => {
    const type = $('[name="type"]', form), setup = $('[data-provider-setup]', form), picker = $('[data-provider-picker]', form), submit = $('#dialog-submit'), protocols = $('[data-protocol-config]', form);
    const showProtocols = () => protocols.hidden = !['generic-openai','vllm'].includes(provider?.type || type.value);
    if (!provider) {
      const search = $('#provider-type-search', form), options = $$('[data-provider-type-option]', form), base = $('[name="base_url"]', form), name = $('[name="name"]', form), credential = $('[name="credential"]', form), credentialWrap = $('[data-credential-create]', form), credentialLabel = $('[data-api-credential]', form);
      const filter = () => options.forEach(option => option.hidden = !option.dataset.search.includes(search.value.trim().toLowerCase()));
      const choose = option => {
        const item = state.providerTypes.find(candidate => candidate.type === option.dataset.providerTypeOption); if (!item) return;
        type.value = item.type; options.forEach(candidate => candidate.setAttribute('aria-selected', String(candidate === option)));
        picker.hidden = true; setup.hidden = false; $$('input,select,textarea,fieldset,button', setup).forEach(control => control.disabled = false); submit.hidden = false; submit.disabled = false;
        $('[data-selected-provider]', form).innerHTML = `${providerMark(item.type,item.label,'provider-selected-mark')}<strong>${h(item.label)}</strong>`;
        if (base && (!base.value || base.dataset.auto === 'true')) { base.value = item.default_base_url || ''; base.dataset.auto = 'true'; }
        name.placeholder = item.type; const oauth = item.auth_mode === 'oauth'; credential.required = Boolean(item.credential_needed) && !oauth; credentialWrap.hidden = item.type === 'opencode-free' || oauth; credentialLabel.hidden = oauth; const baseWrap = base && base.closest('label'); if (baseWrap) baseWrap.hidden = oauth; if (base) base.required = Boolean(item.base_url_required || !item.default_base_url); if (oauth) credential.value = '';
        submit.textContent = oauth ? `Connect with ${item.label}` : 'Add & discover'; showProtocols(); (base && !base.closest('label')?.hidden ? base : name).focus();
      };
      search.addEventListener('input', filter);
      search.addEventListener('keydown', event => { const visible = options.filter(option => !option.hidden); if (event.key === 'ArrowDown' && visible.length) { event.preventDefault(); visible[0].focus(); } if (event.key === 'Enter') { event.preventDefault(); if (visible.length) choose(visible[0]); } });
      options.forEach(option => {
        option.addEventListener('click', () => choose(option));
        option.addEventListener('keydown', event => { const visible = options.filter(candidate => !candidate.hidden), index = visible.indexOf(option); if (event.key === 'ArrowDown' || event.key === 'ArrowUp') { event.preventDefault(); visible[(index + (event.key === 'ArrowDown' ? 1 : visible.length - 1)) % visible.length]?.focus(); } if (event.key === 'Enter' || event.key === ' ') { event.preventDefault(); choose(option); } });
      });
      $('[data-provider-back]', form).addEventListener('click', () => { const baseWrap = $('[name="base_url"]', form)?.closest('label'); if (baseWrap) baseWrap.hidden = false; setup.hidden = true; $$('input,select,textarea,fieldset,button', setup).forEach(control => control.disabled = true); picker.hidden = false; submit.hidden = true; submit.disabled = true; search.focus(); });
      base?.addEventListener('input', () => base.dataset.auto = 'false'); $$('input,select,textarea,fieldset,button', setup).forEach(control => control.disabled = true); submit.hidden = true; submit.disabled = true; filter();
    } else {
      const item = state.providerTypes.find(candidate => candidate.type === provider.type), replace = $('[data-credential-replace]', form);
      if (replace) replace.hidden = provider.type === 'opencode-free' || item?.auth_mode === 'oauth'; showProtocols();
      const reconnect = $('[data-provider-reconnect-btn]', form); if (reconnect) reconnect.onclick = () => { $('#form-dialog').close(); connectProviderOAuth(provider.id); };
      const disconnect = $('[data-provider-disconnect-btn]', form); if (disconnect) disconnect.onclick = () => { $('#form-dialog').close(); disconnectProviderOAuth(provider.id); };
      const name = $('[name="name"]', form), confirm = $('[data-confirm-wrap]', form); const sync = () => { confirm.hidden = name.value === provider.name; if (confirm.hidden) $('[name="confirm_breaking_change"]', form).checked = false; }; name.addEventListener('input', sync); sync();
      const hostInput = $('[name="base_url"]', form), hostWrap = $('[data-confirm-host-wrap]', form), hostOf = value => { try { return new URL(value).host.toLowerCase() + '|' + new URL(value).protocol; } catch { return value; } };
      if (hostInput && hostWrap && !hostInput.disabled) { const syncHost = () => { hostWrap.hidden = hostOf(hostInput.value) === hostOf(provider.base_url || ''); if (hostWrap.hidden) $('[name="confirm_credential_reset"]', form).checked = false; }; hostInput.addEventListener('input', syncHost); syncHost(); }
    }
  }, onSubmit: async form => {
    const values = new FormData(form), rawName = String(values.get('name') || '').trim(), payload = { name: rawName || String(values.get('type') || '').trim(), base_url: values.get('base_url'), enabled: values.get('enabled') === 'on', protocols: values.getAll('protocol') };
    if (provider) { payload.confirm_breaking_change = values.get('confirm_breaking_change') === 'on'; payload.confirm_credential_reset = values.get('confirm_credential_reset') === 'on' || Boolean(values.get('credential')); await api(`/api/admin/providers/${provider.id}`, { method: 'PATCH', body: JSON.stringify(payload) }); if (values.get('credential')) await api(`/api/admin/providers/${provider.id}/credential`, { method: 'PUT', body: JSON.stringify({ credential: values.get('credential') }) }); flash('Provider configuration updated.'); }
    else { payload.type = values.get('type'); payload.credential = values.get('credential'); const result = await api('/api/admin/providers', { method: 'POST', body: JSON.stringify(payload) }); loadPlanSnapshot(true); if (['codex-subscription','claude-subscription','github-copilot'].includes(payload.type)) { $('#form-dialog').close(); await loadProviders(); connectProviderOAuth(result.id, onSaved); return; } flash(result.refresh_error || 'Provider saved and catalogue discovered.', result.refresh_error ? 'info' : 'success'); }
    await loadProviders(); await loadClients(); if (!provider) refreshWizardButton(false); if (onSaved) await onSaved();
  }});
}
async function refreshProvider(id) { const button = $('#drawer-refresh'); if (drawerProviderID === id) button.disabled = true; try { await api(`/api/admin/providers/${id}/refresh`, { method: 'POST' }); flash('Catalogue refresh completed.'); await loadProviders(); await loadClients(); } catch (error) { flash(errorMessage(error), 'error'); await loadProviders(); await loadClients(); } finally { button.disabled = false; } }
 async function connectProviderOAuth(id, onSaved = null) { const provider = state.providers.find(item => item.id === id); const type = provider?.type; try { const result = await api(`/api/admin/providers/${id}/oauth/start`, { method: 'POST' }); if (result.flow === 'device_code') { showDeviceDialog(id, result, type, onSaved); return; } window.open(result.authorization_url, 'tiller-oauth-auth', 'popup,width=520,height=720,resizable=yes,scrollbars=yes'); if (result.callback_mode === 'redirect') { showOAuthRedirectDialog(id, result.authorization_url, type, result.redirect_uri, onSaved); return; } showOAuthCallbackDialog(id, result.authorization_url, type, result.redirect_uri, onSaved); } catch (error) { flash(errorMessage(error), 'error'); } }
 function showDeviceDialog(id, result, type, onSaved = null) { const label = typeLabel(type); openEntity({ eyebrow: label.toUpperCase(), title: `Connect ${label}`, submit: 'Done', fields: `<p>1. Open the ${h(label)} sign-in page.<br>2. Enter this code:<br><strong class="device-code">${h(result.user_code)}</strong><br>3. Approve access, then leave this dialog open.</p><p><button type="button" class="btn btn-secondary" data-copy-device>Copy</button>${result.verification_uri ? ` <a class="btn btn-primary" href="${h(result.verification_uri)}" target="_blank" rel="noopener">Login to ${h(signInLabel(type))}</a>` : ''}</p><p class="oauth-status"><span class="oauth-wait-spin" data-oauth-spinner aria-hidden="true"></span><span data-oauth-status>Waiting for authorization...</span></p>`, onMount: form => { const submit = $('#dialog-submit'); submit.hidden = true; $('[data-copy-device]', form).onclick = () => navigator.clipboard?.writeText(result.user_code); const poll = setInterval(async () => { try { const status = await api(`/api/admin/providers/${id}/oauth/status`); const node = $('[data-oauth-status]', form); if (node) node.textContent = status.status === 'pending' ? 'Waiting for authorization...' : status.status === 'connected' ? label + ' connected.' : (status.error || 'Connection failed.'); if (status.status !== 'pending') { clearInterval(poll); $('[data-oauth-spinner]', form)?.remove(); if (status.status === 'connected') { $('#form-dialog').close(); flash(label + ' connected.'); await loadProviders(); if (onSaved) await onSaved(); } else { submit.hidden = false; } } } catch { /* dialog remains available for transient polling errors */ } }, 2000); form.addEventListener('close', () => clearInterval(poll), { once: true }); }, onSubmit: async () => { await loadProviders(); }}); }
function showOAuthRedirectDialog(id, authorizationURL, type, redirectURI, onSaved = null) { const label = typeLabel(type); openEntity({ eyebrow: label, title: 'Finish sign-in', submit: 'Connect', fields: `<p>1. Finish signing in in the small sign-in window.<br>2. It returns to <code>${h(redirectURI)}</code> automatically. Leave this dialog open.</p><p class="oauth-status"><span class="oauth-wait-spin" data-oauth-spinner aria-hidden="true"></span><span data-oauth-status>Waiting for sign-in...</span></p><label>Authorization URL <textarea autocomplete="off" readonly rows="4" data-1p-ignore data-lpignore="true" data-bwignore data-form-type="other">${h(authorizationURL)}</textarea></label><details><summary>Trouble signing in? Paste the redirected URL instead.</summary><label>Redirected URL <textarea autocomplete="off" name="redirected_url" rows="3" placeholder="${h(redirectURI)}?code=...&state=..." data-1p-ignore data-lpignore="true" data-bwignore data-form-type="other"></textarea></label><small>Copy the complete URL from the sign-in window's address bar and paste it above, then choose Connect.</small></details>`, onMount: form => { const submit = $('#dialog-submit'); submit.hidden = true; const urlField = $('[name="redirected_url"]', form); const syncSubmit = () => { submit.hidden = !String(urlField.value || '').trim(); }; urlField.addEventListener('input', syncSubmit); syncSubmit(); const poll = setInterval(async () => { try { const status = await api(`/api/admin/providers/${id}/oauth/status`); const node = $('[data-oauth-status]', form); if (status.status === 'connected') { if (node) node.textContent = label + ' connected.'; clearInterval(poll); $('[data-oauth-spinner]', form)?.remove(); $('#form-dialog').close(); flash(label + ' connected.'); await loadProviders(); if (onSaved) await onSaved(); return; } if (node && status.status && status.status !== 'pending') { node.textContent = status.error || 'Connection failed. Finish sign-in again, or paste the redirected URL.'; } } catch { /* dialog remains available for transient polling errors */ } }, 2000); form.addEventListener('close', () => clearInterval(poll), { once: true }); }, onSubmit: async form => { const value = String(new FormData(form).get('redirected_url') || '').trim(); if (!value) { throw new Error('Finish sign-in in the popup, or paste the complete redirected URL.'); } await api(`/api/admin/providers/${id}/oauth/callback`, { method: 'POST', body: JSON.stringify({ redirected_url: value }) }); flash(label + ' connected.'); await loadProviders(); if (onSaved) await onSaved(); }}); }
 function showOAuthCallbackDialog(id, authorizationURL, type, redirectURI, onSaved = null) { const label = typeLabel(type); openEntity({ eyebrow: label, title: 'Finish sign-in', submit: 'Connect', fields: `${String(redirectURI).includes('/oauth/code/callback') ? '<p>1. Finish signing in in the small sign-in window.<br>2. The page that follows shows an authorization code. Copy it.<br>3. Paste the code below.</p>' : `<p>1. Finish signing in in the small sign-in window.<br>2. When it redirects to <code>${h(redirectURI)}</code>, copy the complete URL from your browser address bar.<br>3. Paste that URL below. The page may not load; that is expected.</p>`}<p class="oauth-status"><span class="oauth-wait-spin" data-oauth-spinner aria-hidden="true"></span><span data-oauth-status>Waiting for sign-in...</span></p><label>Authorization URL <textarea autocomplete="off" readonly rows="4" data-1p-ignore data-lpignore="true" data-bwignore data-form-type="other">${h(authorizationURL)}</textarea></label><label>Authorization code or redirected URL <textarea autocomplete="off" name="redirected_url" rows="3" required placeholder="code#state" data-1p-ignore data-lpignore="true" data-bwignore data-form-type="other"></textarea></label>`, onMount: form => { const submit = $('#dialog-submit'); submit.hidden = true; form.addEventListener('input', () => { submit.hidden = !String($('[name="redirected_url"]', form).value || '').trim(); }); }, onSubmit: async form => { const value = new FormData(form).get('redirected_url'); await api(`/api/admin/providers/${id}/oauth/callback`, { method: 'POST', body: JSON.stringify({ redirected_url: value }) }); flash(label + ' connected.'); await loadProviders(); if (onSaved) await onSaved(); }}); }
async function deleteProvider(id) {
  const provider = state.providers.find(item => item.id === id);
  const doDelete = async () => {
    try {
      await api(`/api/admin/providers/${id}`, { method: 'DELETE' });
      flash('Provider deleted.');
      loadPlanSnapshot(true);
      await loadProviders();
      await loadClients();
    } catch (error) {
      if (error.status === 409 && error.data?.error?.data) {
        const data = error.data.error.data;
        if (Array.isArray(data.blocked) && data.blocked.length > 0) {
          flash(`Cannot delete ${provider.name}: last target in ${data.blocked.length} chain(s): ${data.blocked.join(', ')}. Repoint those first.`, 'error');
          return;
        }
      }
      flash(errorMessage(error), 'error');
    }
  };
  if (!await confirmAction({ title: `Delete ${provider.name}?`, copy: 'All discovered models and their client permissions will be removed. Non-terminal references in virtual model fallback chains are removed automatically; deletion is blocked while this provider is the last target in any chain.', action: 'Delete provider', typeMatch: provider.name, typeLabel: 'provider name' })) return;
  await doDelete();
}

async function disconnectProviderOAuth(id) { const provider = state.providers.find(item => item.id === id); if (!await confirmAction({ title: `Disconnect ${provider?.name || 'provider'}?`, copy: 'This removes the OAuth connection. Provider configuration, models, and routing are preserved.', action: 'Disconnect', typeMatch: null, typeLabel: '' })) return; try { await api(`/api/admin/providers/${id}/oauth`, { method: 'DELETE' }); flash('Provider disconnected.'); await loadProviders(); } catch (error) { flash(errorMessage(error), 'error'); } }

async function deleteManualModel(id) { const model = state.models.find(item => item.id === id); if (!model || !await confirmAction({ title: `Delete ${model.canonical_model_id}?`, copy: 'This manually-added model will be removed from the provider catalogue.', action: 'Delete model', typeMatch: null, typeLabel: '' })) return; try { await api(`/api/admin/models/${id}`, { method: 'DELETE' }); flash('Manual model deleted.'); await loadProviders(); if (drawerProviderID) await loadModels($('#model-search').value); await loadClients(); } catch (error) { flash(errorMessage(error), 'error'); } }
function manualModelFields(preferredProviderID = '') {
  const providers = state.providers.filter(item => item.enabled);
  const protocols = ['', 'chat', 'responses', 'messages'];
  return `<label>Provider <select name="provider_id" required>${providers.map(provider => `<option value="${h(provider.id)}" ${provider.id === preferredProviderID ? 'selected' : ''}>${h(provider.name)}</option>`).join('')}</select></label>
    <label>Provider-native model ID <input autocomplete="off" name="upstream_model_id" required maxlength="255" placeholder="model-name" data-1p-ignore data-lpignore="true" data-bwignore data-form-type="other"><small>Enter the exact model ID accepted by the provider.</small></label>
    <div class="detect-row"><button type="button" class="btn btn-small btn-secondary" data-detect-model>Detect metadata</button><span class="meta-line">Fills from the provider, then models.dev. Blank fields are detected on save.</span></div>
    <label>Display name <input autocomplete="off" name="display_name" placeholder="Optional" data-1p-ignore data-lpignore="true" data-bwignore data-form-type="other"></label>
    <label>Context length <input autocomplete="off" name="context_length" type="number" min="1" placeholder="Optional" data-1p-ignore data-lpignore="true" data-bwignore data-form-type="other"></label>
    <label>Max output tokens <input autocomplete="off" name="max_output_tokens" type="number" min="1" placeholder="Optional" data-1p-ignore data-lpignore="true" data-bwignore data-form-type="other"></label>
    <label>Native protocol <select name="native_protocol">${protocols.map(protocol => `<option value="${protocol}">${protocol || 'Provider default'}</option>`).join('')}</select><small>Leave as provider default unless the upstream surface is known.</small></label>`;
}
function openManualModel(preferredProviderID = '') {
  if (!state.providers.some(item => item.enabled)) { flash('Add an enabled provider before adding a model.', 'error'); return; }
  openEntity({
    eyebrow: preferredProviderID ? typeLabel(state.providers.find(item => item.id === preferredProviderID)?.type || '') : 'REAL MODEL', title: 'Add manual model', fields: manualModelFields(preferredProviderID), submit: 'Add model',
    onMount: form => {
      const button = $('[data-detect-model]', form);
      if (!button) return;
      button.onclick = async () => {
        const providerID = $('[name="provider_id"]', form).value;
        const upstreamID = $('[name="upstream_model_id"]', form).value.trim();
        $('#dialog-error').textContent = '';
        if (!upstreamID) { $('#dialog-error').textContent = 'Enter the provider-native model ID first.'; return; }
        button.disabled = true; const label = button.textContent; button.textContent = 'Detecting…';
        try {
          const result = await api(`/api/admin/providers/${providerID}/models/lookup?upstream_model_id=${encodeURIComponent(upstreamID)}`);
          const set = (name, value) => { if (value) $('[name="' + name + '"]', form).value = value; };
          set('display_name', result.display_name);
          set('context_length', result.context_length);
          set('max_output_tokens', result.max_output_tokens);
          set('native_protocol', result.native_protocol);
          if (!result.display_name && !result.context_length && !result.max_output_tokens && !result.native_protocol) $('#dialog-error').textContent = 'No metadata found; enter values manually or save to retry detection.';
        } catch (error) { $('#dialog-error').textContent = errorMessage(error, 'Could not detect metadata.'); }
        finally { button.disabled = false; button.textContent = label; }
      };
    },
    onSubmit: async form => {
      const values = new FormData(form);
      const number = name => values.get(name) ? Number(values.get(name)) : null;
      const providerID = values.get('provider_id');
      await api(`/api/admin/providers/${providerID}/models`, { method: 'POST', body: JSON.stringify({ upstream_model_id: values.get('upstream_model_id'), display_name: values.get('display_name'), context_length: number('context_length'), max_output_tokens: number('max_output_tokens'), native_protocol: values.get('native_protocol') }) });
      flash('Manual model added.'); await loadProviders(); if (drawerProviderID) openProviderDrawer(providerID); await loadClients();
    }
  });
}
$('#add-real-model').onclick = () => openManualModel(drawerProviderID);
async function loadModels(search = $('#model-search').value) { drawerModelSearch = (search || '').trim().toLowerCase(); const provider = state.providers.find(item => item.id === drawerProviderID); if (provider) $('#provider-drawer-meta').textContent = `${provider.available_model_count} available · ${provider.model_count - provider.available_model_count} retired · Refreshed ${date(provider.last_refresh_at)}`; renderModels(); deferUsage(); }
function openProviderDrawer(id, push = true) {
  drawerModelSearch = '';
  const provider = state.providers.find(item => item.id === id);
  if (!provider) return;
  drawerProviderID = id;
  const hash = `#providers/${encodeURIComponent(id)}`;
  if (push && location.hash !== hash) history.pushState({ providerDetail: true }, '', hash);
  $('#provider-drawer-title').textContent = provider.name;
  $('#provider-drawer-meta').textContent = `${provider.available_model_count} available · ${provider.model_count - provider.available_model_count} retired · Refreshed ${date(provider.last_refresh_at)}`;
  $('#add-real-model').disabled = !provider.enabled;
  $('#model-search').value = '';
  $('#show-retired').checked = false;
  $('#drawer-show-retired').checked = false;
  $('#provider-drawer').hidden = false;
  $('#provider-drawer').classList.add('open');
  $('#provider-drawer').setAttribute('aria-hidden', 'false');
  $('#provider-drawer').inert = false;
  loadModels('').then(() => { $('#provider-drawer-close').focus(); }).catch(error => flash(errorMessage(error), 'error'));
}
function closeProviderDrawer(restoreFocus = true) {
  $('#provider-drawer').classList.remove('open');
  $('#provider-drawer').setAttribute('aria-hidden', 'true');
  $('#provider-drawer').inert = true;
  $('#provider-drawer').hidden = true;
  drawerProviderID = '';
  $('#show-retired').checked = $('#drawer-show-retired').checked;
  $('#provider-search').value = providerSearchValue;
  if (restoreFocus) $('#provider-search').focus({ preventScroll: true });
}
$('#model-search').addEventListener('input', event => loadModels(event.target.value));
function groupBanner(kind, key, label, note, count, actions = '') { const collapsed = (kind === 'models' ? collapsedModels : kind === 'clients' ? collapsedClients : collapsedVirtual).has(key); const columns = kind === 'virtual' ? 7 : kind === 'clients' ? 7 : 6; const noteMarkup = kind === 'virtual' ? '' : `<span class="meta-line">${h(note)}</span>`; return `<tr class="group-toggle" role="button" tabindex="0" data-group-toggle="${kind}" data-group-key="${h(key)}" data-expanded="${collapsed ? 'false' : 'true'}" aria-expanded="${collapsed ? 'false' : 'true'}"><td colspan="${columns}"><span class="group-arrow">${collapsed ? GROUP_ARROW.down : GROUP_ARROW.up}</span><span class="group-label">${h(label)}</span><span class="count-badge">${h(count)}</span>${noteMarkup}${actions ? `<span class="banner-actions">${actions}</span>` : ''}</td></tr>`; }
document.addEventListener('keydown', event => { const row = event.target.closest?.('.group-toggle'); if (row && event.target === row && (event.key === 'Enter' || event.key === ' ')) { event.preventDefault(); row.click(); } });
function toggleGroup(event) {
  const header = event.currentTarget;
  const pendingFrame = groupRevealFrames.get(header);
  if (pendingFrame !== undefined) cancelAnimationFrame(pendingFrame);
  groupRevealFrames.delete(header);

  const rows = [];
  let next = header.nextElementSibling;
  while (next && !next.classList.contains('group-toggle')) { rows.push(next); next = next.nextElementSibling; }

  const nowExpanded = header.dataset.expanded !== 'true';
  header.dataset.expanded = String(nowExpanded);
  header.setAttribute('aria-expanded', String(nowExpanded));
  $('.group-arrow', header).textContent = nowExpanded ? GROUP_ARROW.up : GROUP_ARROW.down;
  const store = header.dataset.groupToggle === 'models' ? collapsedModels : header.dataset.groupToggle === 'clients' ? collapsedClients : collapsedVirtual;
  const key = header.dataset.groupKey;
  if (nowExpanded) store.delete(key); else store.add(key);

  if (!nowExpanded) {
    rows.forEach(row => row.classList.add('group-row-hidden'));
    return;
  }
  if (header.dataset.groupToggle !== 'models' || rows.length <= MODEL_EXPAND_BATCH_SIZE) {
    rows.forEach(row => row.classList.remove('group-row-hidden'));
    return;
  }

  let index = 0;
  const revealBatch = () => {
    if (!header.isConnected || header.dataset.expanded !== 'true') {
      groupRevealFrames.delete(header);
      return;
    }
    const end = Math.min(index + MODEL_EXPAND_BATCH_SIZE, rows.length);
    for (; index < end; index += 1) rows[index].classList.remove('group-row-hidden');
    if (index < rows.length) groupRevealFrames.set(header, requestAnimationFrame(revealBatch));
    else groupRevealFrames.delete(header);
  };
  revealBatch();
}
const groupRows = (rows, collapsed) => `${rows.map(row => `<tr class="group-row${collapsed ? ' group-row-hidden' : ''}"${row.attr || ''}>${row.html}</tr>`).join('')}`;
// MODEL_SORT_WINDOWS defines the usage-window cascade for each sortable usage
// column: the selected window leads, then each longer window breaks ties, so a
// 1h sort ranks most-used-in-the-last-hour first and falls back to 24h then 7d
// before any non-usage tiebreak. A 7d sort has no shorter-window tiebreak.
const MODEL_SORT_WINDOWS = { '1h': ['1h', '24h', '7d'], '24h': ['24h', '7d'], '7d': ['7d'] };
// compareModelUsage walks the window cascade in order and returns the first
// non-zero comparison (scaled by direction), or 0 when the rows tie on every
// listed window. direction is +1 for ascending, -1 for descending, so a
// descending usage sort uses descending tiebreaks as well.
function compareModelUsage(a, b, windows, direction) {
  for (const window of windows) {
    const delta = ((a.usage?.[window]) || 0) - ((b.usage?.[window]) || 0);
    if (delta !== 0) return direction * delta;
  }
  return 0;
}
function applyModelSort(models) {
  const rows = models.map(model => ({ model, canonical: model.canonical_model_id || '', provider: model.provider_name || '', usage: state.usage?.real_models?.[model.canonical_model_id] || {} }));
  const direction = sortState.direction === 'asc' ? 1 : -1;
  // canonicalAsc is direction-independent: it is the deterministic final
  // tiebreak so exact ties (including all-zero usage) never inherit the API's
  // catalogue order, which shifts as providers refresh.
  const canonicalAsc = (a, b) => a.canonical.localeCompare(b.canonical);
  return rows.sort((a, b) => {
    switch (sortState.column) {
      case 'canonical': return direction * canonicalAsc(a, b);
      case 'provider': return direction * a.provider.localeCompare(b.provider) || canonicalAsc(a, b);
      case '1h':
      case '24h':
      case '7d': return compareModelUsage(a, b, MODEL_SORT_WINDOWS[sortState.column], direction) || canonicalAsc(a, b);
      default: return canonicalAsc(a, b);
    }
  }).map(row => row.model);
}
function cycleModelSort(column) {
  if (sortState.column === column) {
    sortState.direction = sortState.direction === 'asc' ? 'desc' : 'asc';
  } else {
    sortState.column = column;
    sortState.direction = SORT_DEFAULTS[column] || 'asc';
  }
  renderModels();
}
// shownModels is the set the Models table renders: available models (unless
// "show retired" is checked) owned by an enabled provider.
function shownModels() {
  return state.models.filter(item => item.provider_id === drawerProviderID && ($('#show-retired').checked || item.available) && (!drawerModelSearch || item.canonical_model_id.toLowerCase().includes(drawerModelSearch) || item.upstream_model_id.toLowerCase().includes(drawerModelSearch)));
}
 function renderModels() {
   const shown = shownModels();
  $('#models-empty').hidden = shown.length > 0;
  $('#models-empty-mobile').hidden = shown.length > 0;
   const rows = applyModelSort(shown);
   const mobile = window.matchMedia('(max-width: 720px)').matches;
   $('#models-body').innerHTML = mobile ? '' : rows.map(model => `<tr data-model-id="${h(model.id)}"><td><code class="model-id">${h(model.canonical_model_id)}</code></td><td><code class="model-id">${h(model.upstream_model_id)}</code></td><td>${tok(state.usage?.real_models?.[model.canonical_model_id]?.['1h'], state.usage?.real_cache?.[model.canonical_model_id]?.['1h'], '1h', state.usage?.real_cost?.[model.canonical_model_id]?.['1h'])}</td><td>${tok(state.usage?.real_models?.[model.canonical_model_id]?.['24h'], state.usage?.real_cache?.[model.canonical_model_id]?.['24h'], '24h', state.usage?.real_cost?.[model.canonical_model_id]?.['24h'])}</td><td>${tok(state.usage?.real_models?.[model.canonical_model_id]?.['7d'], state.usage?.real_cache?.[model.canonical_model_id]?.['7d'], '7d', state.usage?.real_cost?.[model.canonical_model_id]?.['7d'])}</td><td><div class="actions">${model.origin === 'manual' ? `<button class="btn btn-small btn-danger" data-model-delete="${h(model.id)}">Delete</button>` : ''}<button class="btn btn-small btn-secondary" data-model-activity="${h(model.canonical_model_id)}">Activity</button><button class="btn btn-small btn-secondary" data-model-capabilities="${h(model.id)}">Capabilities</button></div></td></tr>`).join('');
   $('#models-cards').innerHTML = mobile ? rows.map(modelCard).join('') : '';
  const head = $('#models-body').parentElement.querySelector('thead');
  if (head) {
    $$('th', head).forEach(th => {
      if (th.dataset && th.dataset.sort) {
        th.classList.toggle('sort-active', th.dataset.sort === sortState.column);
        th.onclick = () => cycleModelSort(th.dataset.sort);
      }
    });
  }
   if (!mobile) {
     $$('[data-model-activity]', $('#models-body')).forEach(button => button.onclick = () => openModelActivity(state.models.find(item => item.canonical_model_id === button.dataset.modelActivity), 'real'));
     $$('[data-model-capabilities]', $('#models-body')).forEach(button => button.onclick = event => { event.stopPropagation(); openRealModelCapabilities(state.models.find(item => item.id === button.dataset.modelCapabilities)); });
     $$('[data-model-delete]', $('#models-body')).forEach(button => button.onclick = event => { event.stopPropagation(); deleteManualModel(button.dataset.modelDelete); });
   } else {
     $$('[data-mobile-model-toggle]').forEach(button => button.onclick = () => toggleMobileCard(button));
     $$('[data-mobile-model-activity]').forEach(button => button.onclick = () => openModelActivity(state.models.find(item => item.id === button.dataset.mobileModelActivity), 'real'));
     $$('[data-mobile-model-capabilities]').forEach(button => button.onclick = () => openRealModelCapabilities(state.models.find(item => item.id === button.dataset.mobileModelCapabilities)));
     $$('[data-mobile-model-delete]').forEach(button => button.onclick = () => deleteManualModel(button.dataset.mobileModelDelete));
   }
 }
function mobileUsage(model, kind = 'real') {
  const key = model.canonical_model_id;
  const usage = kind === 'virtual' ? state.usage?.virtual_models?.[key] : state.usage?.real_models?.[key];
  const cache = kind === 'virtual' ? state.usage?.virtual_cache?.[key] : state.usage?.real_cache?.[key];
  const cost = kind === 'virtual' ? state.usage?.virtual_cost?.[key] : state.usage?.real_cost?.[key];
  return ['1h', '24h', '7d'].map(window => `<span><small>${window}</small>${tok(usage?.[window], cache?.[window], window, cost?.[window])}</span>`).join('');
}
function modelCard(model) {
  const available = model.available;
  return `<article class="mobile-card model-card" data-mobile-card="${h(model.id)}">
    <button class="mobile-card-head mobile-card-toggle" data-mobile-model-toggle="${h(model.id)}" aria-expanded="false" aria-controls="mobile-model-detail-${h(model.id)}"><span class="mobile-card-heading"><strong>${h(model.canonical_model_id)}</strong><small>${h(model.provider_name)} · ${h(model.upstream_model_id)}</small></span><span class="mobile-card-chevron" aria-hidden="true"></span></button>
    <div class="mobile-card-usage">${mobileUsage(model)}</div>
    <div class="mobile-card-detail" id="mobile-model-detail-${h(model.id)}" hidden><dl class="mobile-detail-grid"><div><dt>Provider</dt><dd>${h(model.provider_name)}</dd></div><div><dt>Native ID</dt><dd><code>${h(model.upstream_model_id)}</code></dd></div><div><dt>Context</dt><dd>${h(capabilityNumber(model.context_length))}</dd></div><div><dt>Max output</dt><dd>${h(capabilityNumber(model.max_output_tokens))}</dd></div></dl><div class="mobile-card-actions"><button class="btn btn-small btn-secondary" data-mobile-model-activity="${h(model.id)}">Activity</button><button class="btn btn-small btn-secondary" data-mobile-model-capabilities="${h(model.id)}">Capabilities</button>${model.origin === 'manual' ? `<button class="btn btn-small btn-danger" data-mobile-model-delete="${h(model.id)}">Delete</button>` : ''}</div></div>
  </article>`;
}
function toggleMobileCard(button) {
  const card = button.closest('[data-mobile-card]');
  const detail = card?.querySelector('.mobile-card-detail');
  if (!detail) return;
  const expanded = detail.hidden;
  const virtualID = button.dataset.mobileVirtualToggle;
  if (virtualID) {
    if (expanded) mobileVirtualExpanded.add(virtualID);
    else mobileVirtualExpanded.delete(virtualID);
  }
  $$('.mobile-card-detail', button.closest('.mobile-card-list') || document).forEach(item => { item.hidden = true; });
  $$('[data-mobile-model-toggle], [data-mobile-virtual-toggle]', button.closest('.mobile-card-list') || document).forEach(item => item.setAttribute('aria-expanded', 'false'));
  detail.hidden = !expanded;
  button.setAttribute('aria-expanded', String(expanded));
}

async function loadVirtual(search = $('#virtual-search').value) {
  const token = ++state.loadToken;
  const [groups, virtualModels, providersResult, modelsResult] = await Promise.all([
    api('/api/admin/virtual-groups?limit=200'), api(`/api/admin/virtual-models?limit=200&search=${encodeURIComponent(search || '')}`), api('/api/admin/providers?limit=200'), api('/api/admin/models?all=1')
  ]);
  if (token !== state.loadToken) return;
  state.groups = groups.data; state.virtualModels = virtualModels.data; state.providers = providersResult.data; state.models = modelsResult.data; renderVirtual(); deferUsage();
}
const RESOLUTION_STALE_MS = 24 * 3600 * 1000;
const RESOLUTION_ICONS = {
  good: '<svg viewBox="0 0 12 12" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M2.5 6.5l2.5 2.5 4.5-5.5"/></svg>',
  bad: '<svg viewBox="0 0 12 12" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" aria-hidden="true"><path d="M3.4 3.4l5.2 5.2M8.6 3.4l-5.2 5.2"/></svg>',
  neutral: '<svg viewBox="0 0 12 12" aria-hidden="true"><circle cx="6" cy="6" r="2.4" fill="currentColor"/></svg>'
};
function resolutionStatus(target) {
  const key = target.provider_model_id || target.target_model_id;
  const legacyKey = `${target.provider_name}/${target.upstream_model_id}`;
  const cooling = state.usage?.target_cooldown?.[key] || state.usage?.target_cooldown?.[legacyKey];
  if (cooling) {
    const label = cooling.origin_error_class
      ? `${cooling.provider}/${cooling.model} failed: ${cooling.origin_error_class}${cooling.origin_error_message ? ` — ${cooling.origin_error_message}` : ''} (in cooldown)`
      : `${cooling.provider}/${cooling.model} failed (in cooldown)`;
    return ['bad', label];
  }
  const health = state.usage?.target_health?.[legacyKey];
  const last = state.usage?.target_last_outcome?.[key]
            || state.usage?.target_last_outcome?.[legacyKey];
  const lastFresh = last?.at && (Date.now() - new Date(last.at).getTime()) <= RESOLUTION_STALE_MS;
  // A recent success always wins. The main page must agree with the green
  // Activity log: one failed fallback attempt must not paint a target
  // unhealthy when the logical request still resolved.
  if (lastFresh && last.is_success) return ['good', 'Resolving successfully'];
  if (health?.success_1h) return ['good', 'Resolved successfully in the last hour'];
  if (health?.failure_1h) return ['bad', 'Failed in the last hour'];
  if (lastFresh) return ['bad', 'Last request failed'];
  if (health?.success_24h) return ['neutral', 'No successful activity in the last hour'];
  return ['neutral', 'No activity recorded'];
}
function resolutionIndicator(target) {
  const status = resolutionStatus(target);
  return `<span class="resolution-indicator resolution-${status[0]}" role="img" aria-label="${h(status[1])}" title="${h(status[1])}">${RESOLUTION_ICONS[status[0]]}<span class="resolution-indicator-spin" aria-hidden="true"></span></span>`;
}
function targetActivityKey(virtualID, targetID) {
  return `${virtualID}\u0000${targetID}`;
}
// Clicking anywhere on a virtual-model row that is not itself a control opens
// that model's settings (delegated once; the tbody survives re-renders).
$('#virtual-body').addEventListener('click', event => {
  if (event.target.closest('button, a, input, select, textarea, label, [data-copy-request-id], .group-toggle')) return;
  if (getSelection()?.toString()) return;
  const row = event.target.closest('tr[data-virtual-id]');
  const model = row && state.virtualModels.find(item => item.id === row.dataset.virtualId);
  if (model) openVirtualModel(model);
});
function renderVirtual() {
  const searching = ($('#virtual-search').value || '').trim().length > 0;
  const byGroup = new Map(); state.virtualModels.forEach(model => { const key = model.group_name || '—'; if (!byGroup.has(key)) byGroup.set(key, []); byGroup.get(key).push(model); });
  const groupNames = searching ? [...byGroup.keys()] : [...new Set([...state.groups.map(g => g.name), ...byGroup.keys()])];
  $('#virtual-empty').hidden = state.virtualModels.length > 0 || (!searching && state.groups.length > 0);
  $('#view-virtual').classList.toggle('is-empty', !searching && state.virtualModels.length === 0 && state.groups.length === 0);
  const html = groupNames.sort((a, b) => a.localeCompare(b)).map(name => {
    const models = byGroup.get(name) || [];
    const grp = state.groups.find(g => g.name === name);
    const collapsed = collapsedVirtual.has(name);
    const broken = models.filter(m => !m.available).length;
    const note = broken ? `${broken} broken target` : (models.length ? 'group' : 'empty group');
    const actions = grp ? `<button class="btn btn-small btn-secondary" data-group-edit="${h(grp.id)}">Edit</button><button class="btn btn-small btn-danger" data-group-delete="${h(grp.id)}">Delete</button>` : '';
    return groupBanner('virtual', name, name, note, `${models.length} model${models.length === 1 ? '' : 's'}`, actions) + groupRows(models.map(model => { const targets = model.targets || []; const summary = targets.length ? `<div class="target-summary">${targets.map((target, index) => `<span class="meta-line" data-target-key="${h(target.provider_model_id || `${target.provider_name}/${target.upstream_model_id}`)}">${index + 1}. ${resolutionIndicator(target)}${h(target.provider_name)}/${h(target.upstream_model_id)}${target.enabled ? '' : ' (disabled)'}</span>`).join('')}</div>` : `<span class="meta-line" data-target-key="${h(model.target_provider_name || '')}/${h(model.target_upstream_model_id || '')}">${resolutionIndicator({provider_name:model.target_provider_name,upstream_model_id:model.target_upstream_model_id})}</span><code class="model-id">${h(model.target_provider_name || '')}/${h(model.target_upstream_model_id || '')}</code>`; return { attr: ` data-virtual-id="${h(model.id)}"`, html: `<td><div class="client-name-line"><span class="status-roundel${model.available ? '' : ' status-roundel-broken'}" role="img" aria-label="${h(model.available ? 'Routable' : 'Broken target')}" title="${h(model.available ? 'Routable' : 'Broken target')}"><span class="status-roundel-spin" aria-hidden="true"></span></span><strong>${h(model.canonical_model_id)}</strong></div><span class="meta-line">${h(model.routing_mode === 'ordered_fallback' ? 'Ordered fallback' : 'Fixed')}</span></td><td></td><td>${summary}</td><td>${tok(state.usage?.virtual_models?.[model.canonical_model_id]?.['1h'], state.usage?.virtual_cache?.[model.canonical_model_id]?.['1h'], '1h', state.usage?.virtual_cost?.[model.canonical_model_id]?.['1h'])}</td><td>${tok(state.usage?.virtual_models?.[model.canonical_model_id]?.['24h'], state.usage?.virtual_cache?.[model.canonical_model_id]?.['24h'], '24h', state.usage?.virtual_cost?.[model.canonical_model_id]?.['24h'])}</td><td>${tok(state.usage?.virtual_models?.[model.canonical_model_id]?.['7d'], state.usage?.virtual_cache?.[model.canonical_model_id]?.['7d'], '7d', state.usage?.virtual_cost?.[model.canonical_model_id]?.['7d'])}</td><td><div class="actions"><button class="btn btn-small btn-secondary" data-model-activity="${h(model.canonical_model_id)}">Activity</button><button class="btn btn-small btn-secondary" data-virtual-capabilities="${h(model.id)}">Capabilities</button><button class="btn btn-small btn-secondary" data-virtual-edit="${h(model.id)}">Settings</button><button class="btn btn-small btn-danger" data-virtual-delete="${h(model.id)}">Delete</button></div></td>` }; }), collapsed);
  }).join('');
   $('#virtual-body').innerHTML = html;
   $('#virtual-empty-mobile').hidden = state.virtualModels.length > 0 || (!searching && state.groups.length > 0);
   $('#virtual-cards').innerHTML = groupNames.sort((a, b) => a.localeCompare(b)).map(name => {
     const models = byGroup.get(name) || [];
     const group = state.groups.find(item => item.name === name);
     return `<section class="mobile-model-group"><div class="mobile-model-group-head"><span>${h(name)}</span><small>${models.length} model${models.length === 1 ? '' : 's'}</small>${group ? `<span class="mobile-model-group-actions"><button class="btn-link" data-mobile-group-edit="${h(group.id)}">Edit</button><button class="btn-link danger-link" data-mobile-group-delete="${h(group.id)}">Delete</button></span>` : ''}</div>${models.map(virtualModelCard).join('')}${models.length ? '' : '<p class="mobile-card-empty">No models in this group.</p>'}</section>`;
   }).join('');
   patchVirtualActivityRows();
  $$('.group-toggle', $('#virtual-body')).forEach(header => header.onclick = toggleGroup);
  $$('[data-model-activity]', $('#virtual-body')).forEach(button => button.onclick = event => { event.stopPropagation(); openModelActivity(state.virtualModels.find(item => item.canonical_model_id === button.dataset.modelActivity), 'virtual'); });
  $('#virtual-body').classList.add('rows-clickable');
  $$('[data-virtual-edit]').forEach(button => button.onclick = () => openVirtualModel(state.virtualModels.find(item => item.id === button.dataset.virtualEdit)));
  $$('[data-virtual-capabilities]').forEach(button => button.onclick = event => { event.stopPropagation(); openCapabilities(state.virtualModels.find(item => item.id === button.dataset.virtualCapabilities)); });
  $$('[data-virtual-delete]').forEach(button => button.onclick = () => deleteVirtualModel(button.dataset.virtualDelete));
  $$('[data-group-edit]').forEach(button => button.onclick = event => { event.stopPropagation(); openVirtualGroup(state.groups.find(item => item.id === button.dataset.groupEdit)); });
   $$('[data-group-delete]').forEach(button => button.onclick = event => { event.stopPropagation(); deleteVirtualGroup(button.dataset.groupDelete); });
   $$('[data-mobile-virtual-toggle]').forEach(button => button.onclick = () => toggleMobileCard(button));
    $$('[data-mobile-virtual-activity]').forEach(button => button.onclick = () => openModelActivity(state.virtualModels.find(item => item.id === button.dataset.mobileVirtualActivity), 'virtual'));
    $$('[data-mobile-virtual-capabilities]').forEach(button => button.onclick = () => openCapabilities(state.virtualModels.find(item => item.id === button.dataset.mobileVirtualCapabilities)));
    $$('[data-mobile-virtual-edit]').forEach(button => button.onclick = () => openVirtualModel(state.virtualModels.find(item => item.id === button.dataset.mobileVirtualEdit)));
    $$('[data-mobile-virtual-delete]').forEach(button => button.onclick = () => deleteVirtualModel(button.dataset.mobileVirtualDelete));
    $$('[data-mobile-target-up]').forEach(button => button.onclick = () => moveMobileVirtualTarget(button.dataset.mobileTargetUp, Number(button.dataset.mobileTargetIndex), -1));
    $$('[data-mobile-target-down]').forEach(button => button.onclick = () => moveMobileVirtualTarget(button.dataset.mobileTargetDown, Number(button.dataset.mobileTargetIndex), 1));
    $$('[data-mobile-target-remove]').forEach(button => button.onclick = () => removeMobileVirtualTarget(button.dataset.mobileTargetRemove, Number(button.dataset.mobileTargetIndex)));
    $$('[data-mobile-target-toggle]').forEach(input => input.onchange = () => toggleMobileVirtualTarget(input.dataset.mobileTargetToggle, Number(input.dataset.mobileTargetIndex), input.checked));
    $$('[data-mobile-target-apply]').forEach(button => button.onclick = () => applyMobileVirtualTargets(button.dataset.mobileTargetApply));
    $$('[data-mobile-target-discard]').forEach(button => button.onclick = () => discardMobileVirtualTargets(button.dataset.mobileTargetDiscard));
    $$('[data-mobile-target-add]').forEach(box => mountMobileVirtualAddPicker(box, state.virtualModels.find(item => item.id === box.dataset.mobileTargetAdd)));
   $$('[data-mobile-group-edit]').forEach(button => button.onclick = () => openVirtualGroup(state.groups.find(item => item.id === button.dataset.mobileGroupEdit)));
   $$('[data-mobile-group-delete]').forEach(button => button.onclick = () => deleteVirtualGroup(button.dataset.mobileGroupDelete));
}

function virtualModelCard(model) {
  const targets = mobileVirtualTargets(model);
  const statusLabel = model.available ? 'Routable' : 'Broken target';
  const routable = targets.filter(target => target.enabled && target.available).length;
  const ordered = model.routing_mode === 'ordered_fallback';
  const draft = mobileVirtualDraftState(model.id);
  const expanded = mobileVirtualExpanded.has(model.id);
  const targetRows = targets.length ? targets.map((target, index) => `<li class="mobile-target-row"><span class="target-index">${String(index + 1).padStart(2, '0')}</span>${resolutionIndicator(target)}<span class="mobile-target-name">${h(target.provider_name)}/${h(target.upstream_model_id)}</span>${ordered ? `<label class="mobile-target-toggle"><span>Use</span><input type="checkbox" class="switch" data-mobile-target-toggle="${h(model.id)}" data-mobile-target-index="${index}" ${target.enabled ? 'checked' : ''} aria-label="Use target ${index + 1}"></label><span class="mobile-target-actions"><button type="button" data-mobile-target-up="${h(model.id)}" data-mobile-target-index="${index}" ${index === 0 ? 'disabled' : ''} aria-label="Move target ${index + 1} up">${ICON.up}</button><button type="button" data-mobile-target-down="${h(model.id)}" data-mobile-target-index="${index}" ${index === targets.length - 1 ? 'disabled' : ''} aria-label="Move target ${index + 1} down">${ICON.down}</button><button type="button" data-mobile-target-remove="${h(model.id)}" data-mobile-target-index="${index}" ${targets.length <= 1 ? 'disabled' : ''} aria-label="Remove target ${index + 1}">${ICON.close}</button></span>` : ''}${target.enabled ? '' : '<small>disabled</small>'}</li>`).join('') : `<li><span class="target-index">01</span><span>No target configured</span></li>`;
  const addModelControl = ordered ? `<label class="mobile-target-add-wrap"><span>Add model</span><div class="combobox mobile-target-add-combobox" data-mobile-target-add="${h(model.id)}"><input type="text" name="filter_query" autocomplete="${COMBINED_PICKER_AUTOCOMPLETE}" placeholder="Search available model…" aria-label="Add model to fallback queue" data-1p-ignore data-lpignore="true" data-bwignore data-form-type="other"><input type="hidden"></div></label>` : '';
  return `<article class="mobile-card virtual-model-card" data-mobile-card="${h(model.id)}">
    <button class="mobile-card-head mobile-card-toggle" data-mobile-virtual-toggle="${h(model.id)}" aria-expanded="${expanded}" aria-controls="mobile-virtual-detail-${h(model.id)}"><span class="status-roundel${model.available ? '' : ' status-roundel-broken'}" role="img" aria-label="${h(statusLabel)}"></span><span class="mobile-card-heading"><strong>${h(model.canonical_model_id)}</strong><small>${h(model.routing_mode === 'ordered_fallback' ? 'Ordered fallback' : 'Fixed route')}</small></span><span class="virtual-routable-count">${routable} routable</span><span class="mobile-card-chevron" aria-hidden="true"></span></button>
    <div class="mobile-card-usage">${mobileUsage(model, 'virtual')}</div>
    <div class="mobile-card-detail" id="mobile-virtual-detail-${h(model.id)}"${expanded ? '' : ' hidden'}><div class="mobile-target-list"><div class="mobile-target-list-head"><p class="mobile-card-label">${ordered ? 'Fallback order' : 'Target'}</p>${ordered ? '<small>Move, disable, or remove targets here. Changes stay pending until Apply.</small>' : ''}</div><ol>${targetRows}</ol>${addModelControl}${ordered ? '<div class="mobile-target-pending-actions"><button class="btn btn-small btn-primary" type="button" data-mobile-target-apply="' + h(model.id) + '" ' + (draft?.dirty ? '' : 'disabled') + '>Apply changes</button><button class="btn btn-small btn-secondary" type="button" data-mobile-target-discard="' + h(model.id) + '" ' + (draft?.dirty ? '' : 'disabled') + '>Discard</button></div>' : ''}</div><dl class="mobile-detail-grid"><div><dt>Context</dt><dd>${h(capabilityNumber(model.context_length))}</dd></div><div><dt>Max output</dt><dd>${h(capabilityNumber(model.max_output_tokens))}</dd></div></dl><div class="mobile-card-actions"><button class="btn btn-small btn-secondary" data-mobile-virtual-activity="${h(model.id)}">Activity</button><button class="btn btn-small btn-secondary" data-mobile-virtual-capabilities="${h(model.id)}">Capabilities</button><button class="btn btn-small btn-secondary" data-mobile-virtual-edit="${h(model.id)}">Edit settings</button><button class="btn btn-small btn-danger" data-mobile-virtual-delete="${h(model.id)}">Delete</button></div></div>
  </article>`;
}

function mobileVirtualTargets(model) {
  const draft = mobileVirtualDrafts.get(model.id);
  if (draft) return draft.targets;
  const targets = (model.targets || []).map(target => ({ ...target }));
  mobileVirtualDrafts.set(model.id, { targets, dirty: false });
  return targets;
}

function mobileVirtualDraftState(modelID) {
  return mobileVirtualDrafts.get(modelID);
}

function mobileVirtualAddOptions(model, targets) {
  const providerEnabled = new Map(state.providers.map(provider => [provider.id, provider.enabled]));
  const used = new Set(targets.map(target => target.provider_model_id));
  return state.models
    .filter(item => item.available && providerEnabled.get(item.provider_id) !== false && !used.has(item.id))
    .sort((a, b) => `${a.provider_name}/${a.upstream_model_id}`.localeCompare(`${b.provider_name}/${b.upstream_model_id}`))
    .map(item => ({ id: item.id, label: `${item.provider_name} / ${item.upstream_model_id}` }));
}

function mountMobileVirtualAddPicker(root, model) {
  if (!model) return;
  const input = $('input[type="text"]', root);
  const hidden = $('input[type="hidden"]', root);
  const options = mobileVirtualAddOptions(model, mobileVirtualTargets(model)).map(option => ({ value: option.id, label: option.label, match: option.label }));
  combobox({ input, hidden, options, placeholder: 'Search available model…', onSelect: option => addMobileVirtualTarget(model.id, option.value), minWidth: 260 });
}

function markMobileVirtualDraftDirty(modelID) {
  const draft = mobileVirtualDrafts.get(modelID);
  if (!draft) return;
  draft.dirty = true;
  renderVirtual();
}

function addMobileVirtualTarget(modelID, providerModelID) {
  const model = state.virtualModels.find(item => item.id === modelID);
  const targetModel = state.models.find(item => item.id === providerModelID);
  if (!model || model.routing_mode !== 'ordered_fallback' || !targetModel) return;
  const targets = mobileVirtualTargets(model);
  if (targets.length >= 16) {
    flash('The admin UI supports up to 16 targets.', 'info');
    renderVirtual();
    return;
  }
  if (targets.some(target => target.provider_model_id === providerModelID)) {
    flash('That model is already in the fallback chain.', 'info');
    renderVirtual();
    return;
  }
  targets.push({
    provider_model_id: targetModel.id,
    provider_name: targetModel.provider_name,
    upstream_model_id: targetModel.upstream_model_id,
    enabled: true,
    available: targetModel.available,
  });
  mobileVirtualExpanded.add(modelID);
  markMobileVirtualDraftDirty(modelID);
}

async function persistMobileVirtualTargets(modelID, targets) {
  const model = state.virtualModels.find(item => item.id === modelID);
  if (!model) return;
  const buttons = $$(`[data-mobile-card="${CSS.escape(modelID)}"] button, [data-mobile-card="${CSS.escape(modelID)}"] input`);
  buttons.forEach(button => { button.disabled = true; });
  try {
    await api(`/api/admin/virtual-models/${modelID}`, {
      method: 'PATCH',
      body: JSON.stringify({ targets: targets.map(target => ({ provider_model_id: target.provider_model_id, enabled: target.enabled !== false })) })
    });
    flash('Fallback targets updated. New requests use the new order immediately.');
    mobileVirtualDrafts.delete(modelID);
    await loadVirtual();
  } catch (error) {
    flash(errorMessage(error), 'error');
    renderVirtual();
  }
}

function moveMobileVirtualTarget(modelID, index, direction) {
  const model = state.virtualModels.find(item => item.id === modelID);
  if (!model || model.routing_mode !== 'ordered_fallback') return;
  const targets = mobileVirtualTargets(model);
  const next = index + direction;
  if (index < 0 || next < 0 || next >= targets.length) return;
  [targets[index], targets[next]] = [targets[next], targets[index]];
  mobileVirtualExpanded.add(modelID);
  markMobileVirtualDraftDirty(modelID);
}

function toggleMobileVirtualTarget(modelID, index, enabled) {
  const model = state.virtualModels.find(item => item.id === modelID);
  if (!model || model.routing_mode !== 'ordered_fallback') return;
  const targets = mobileVirtualTargets(model);
  if (!targets[index]) return;
  targets[index].enabled = enabled;
  if (!targets.some(target => target.enabled)) {
    targets[index].enabled = true;
    flash('Keep at least one fallback target enabled.', 'info');
    renderVirtual();
    return;
  }
  mobileVirtualExpanded.add(modelID);
  markMobileVirtualDraftDirty(modelID);
}

function removeMobileVirtualTarget(modelID, index) {
  const model = state.virtualModels.find(item => item.id === modelID);
  if (!model || model.routing_mode !== 'ordered_fallback') return;
  const targets = mobileVirtualTargets(model);
  if (targets.length <= 1) return;
  targets.splice(index, 1);
  mobileVirtualExpanded.add(modelID);
  markMobileVirtualDraftDirty(modelID);
}

async function applyMobileVirtualTargets(modelID) {
  const draft = mobileVirtualDraftState(modelID);
  if (!draft?.dirty) return;
  await persistMobileVirtualTargets(modelID, draft.targets);
}

function discardMobileVirtualTargets(modelID) {
  mobileVirtualDrafts.delete(modelID);
  renderVirtual();
}

function patchVirtualActivityRows() {
  $$('tr[data-virtual-id]', $('#virtual-body')).forEach(row => {
    const model = state.virtualModels.find(item => item.id === row.dataset.virtualId);
    if (!model) return;
    const roundel = $('.status-roundel', row);
    if (!roundel) return;
    roundel.classList.toggle('status-roundel-broken', !model.available);
    patchVirtualSpinner(row, routeActivity(model.id));
  });
}

function patchVirtualSpinner(row, activity) {
  const roundel = $('.status-roundel', row);
  if (!roundel) return;
  const model = state.virtualModels.find(item => item.id === row.dataset.virtualId);
  if (!model) return;
  if (!model.available) {
    roundel.classList.remove('status-roundel-active');
    roundel.setAttribute('aria-label', 'Broken target');
    roundel.title = 'Broken target';
    return;
  }
  const active = activity?.active > 0;
  const streaming = active && activity?.streaming > 0;
  roundel.classList.toggle('status-roundel-active', active);
  const label = streaming ? 'Streaming response' : active ? 'Waiting for upstream response' : 'Routable';
  roundel.setAttribute('aria-label', label);
  roundel.title = label;
}

function clientRoundelLabel(client, activity) {
  if (!client.enabled) return 'Disabled';
  const active = activity?.active > 0;
  const streaming = active && activity?.streaming > 0;
  return streaming ? 'Streaming response' : active ? 'Waiting for upstream response' : 'Enabled';
}

function applyClientRoundel(roundel, client, activity) {
  if (!roundel) return;
  if (!client.enabled) {
    roundel.classList.remove('status-roundel-active');
    roundel.classList.add('status-roundel-broken');
  } else {
    roundel.classList.remove('status-roundel-broken');
    roundel.classList.toggle('status-roundel-active', activity?.active > 0);
  }
  const label = clientRoundelLabel(client, activity);
  roundel.setAttribute('aria-label', label);
  roundel.title = label;
}

function patchClientActivityRows() {
  $$('tr[data-client-id]', $('#clients-body')).forEach(row => {
    const client = state.clients.find(item => item.id === row.dataset.clientId);
    if (!client) return;
    const roundel = $('.status-roundel', row);
    if (!roundel) return;
    roundel.classList.toggle('status-roundel-broken', !client.enabled);
    applyClientRoundel(roundel, client, state.liveRequests[client.id]);
  });
  $$('.client-card[data-client-id]', $('#clients-cards')).forEach(card => {
    const client = state.clients.find(item => item.id === card.dataset.clientId);
    if (!client) return;
    const roundel = $('.status-roundel', card);
    if (!roundel) return;
    roundel.classList.toggle('status-roundel-broken', !client.enabled);
    applyClientRoundel(roundel, client, state.liveRequests[client.id]);
  });
}

function patchClientRoundelRow(row) {
  const client = state.clients.find(item => item.id === row.dataset.clientId);
  if (!client) return;
  applyClientRoundel($('.status-roundel', row), client, state.liveRequests[client.id]);
}

const capabilityNumber = value => value ? new Intl.NumberFormat().format(value) : 'Not reported';
const capFlag = value => value === true ? '✓' : value === false ? '✗' : '—';
const capFlags = c => `<span class="capability-flag" title="Tool calling">T ${capFlag(c.supports_tools)}</span><span class="capability-flag" title="Vision (image input)">V ${capFlag(c.supports_vision)}</span><span class="capability-flag" title="Reasoning">R ${capFlag(c.supports_reasoning)}</span><span class="capability-flag" title="Structured output">S ${capFlag(c.supports_structured_output)}</span>`;
const capabilityValue = value => value == null || value === '' ? 'Not reported' : h(value);
const capabilityList = (values, empty = 'Not reported') => Array.isArray(values) && values.length ? values.map(value => `<span class="capability-chip">${h(value)}</span>`).join('') : `<span class="capability-muted">${empty}</span>`;
const capabilityState = value => value == null ? 'Not reported' : value ? 'Yes' : 'No';
const capabilityBound = value => value == null ? 'No limit reported' : new Intl.NumberFormat().format(value);
function reasoningCapabilities(caps) {
  if (!caps) return `<section class="reasoning-capabilities" data-reasoning-state="unknown" aria-label="Reasoning capabilities"><div class="reasoning-heading"><p class="section-label">Reasoning controls</p><strong>Not reported</strong></div><p class="meta-line">The upstream did not report configurable reasoning metadata.</p></section>`;
  const options = Array.isArray(caps.options) ? caps.options : [];
  const thinkingModes = Array.isArray(caps.thinking_modes) ? caps.thinking_modes : [];
  const hasToggle = options.some(option => option.type === 'toggle');
  const selectors = options.length ? options.map(option => {
    if (option.type === 'effort') {
      const aliases = caps.effort_aliases || {};
      const values = (option.values || []).map(value => aliases[value] ? `${value} → ${aliases[value]}` : value);
      return `<div class="reasoning-detail"><small>Effort values</small><div class="capability-chips">${capabilityList(values, 'Any value')}</div></div>`;
    }
    if (option.type === 'toggle') return '';
    if (option.type === 'budget_tokens') return `<div class="reasoning-detail"><small>Token budget</small><div class="reasoning-bounds"><span>Minimum <b>${capabilityBound(option.min)}</b></span><span>Maximum <b>${capabilityBound(option.max)}</b></span></div></div>`;
    return `<div class="reasoning-detail"><small>${h(option.type || 'Selector')}</small><strong>Supported</strong></div>`;
  }).filter(Boolean).join('') : '';
  const hasSelectors = options.length > 0 || thinkingModes.length > 0;
  return `<section class="reasoning-capabilities" data-reasoning-state="known" aria-label="Reasoning capabilities"><div class="reasoning-heading"><p class="section-label">Reasoning controls</p><strong>${hasSelectors ? 'Configurable selectors' : 'No configurable selectors'}</strong></div><div class="reasoning-selector-grid">${hasSelectors ? (selectors || `<div class="reasoning-detail"><small>Selector summary</small><strong>Thinking modes reported</strong></div>`) : `<div class="reasoning-empty"><strong>No configurable selectors</strong><span class="meta-line">The source reported reasoning metadata, but no selectable controls.</span></div>`}</div><div class="reasoning-meta-grid"><div class="reasoning-detail"><small>Toggle support</small><strong>${hasToggle ? 'Supported' : 'Not supported'}</strong></div><div class="reasoning-detail"><small>Thinking modes</small><div class="capability-chips">${capabilityList(thinkingModes)}</div></div><div class="reasoning-detail"><small>Default effort</small><strong>${capabilityValue(caps.default_effort)}</strong></div><div class="reasoning-detail"><small>Mandatory</small><strong>${capabilityState(caps.mandatory)}</strong></div><div class="reasoning-detail"><small>Default enabled</small><strong>${capabilityState(caps.default_enabled)}</strong></div><div class="reasoning-detail reasoning-detail-wide"><small>Accepted parameter names</small><div class="capability-chips">${capabilityList(caps.parameters)}</div></div></div></section>`;
}
async function refreshProviderCatalogues(providerIDs) {
  for (const providerID of [...new Set(providerIDs.filter(Boolean))]) await api(`/api/admin/providers/${providerID}/refresh`, { method: 'POST' });
}
function openCapabilities(model) {
  const targets = model.targets || [];
  const usable = targets.filter(target => target.enabled && target.available);
  const contexts = usable.map(target => target.context_length).filter(value => value > 0);
  const outputs = usable.map(target => target.max_output_tokens).filter(value => value > 0);
  const effectiveContext = contexts.length ? Math.min(...contexts) : null;
  const effectiveOutput = outputs.length ? Math.min(...outputs) : null;
  $('#capabilities-title').textContent = `${model.canonical_model_id} capabilities`;
  $('#refresh-capabilities').dataset.kind = 'virtual';
  $('#refresh-capabilities').dataset.modelId = model.id;
  $('#capabilities-content').innerHTML = `<section class="capability-effective"><p class="section-label">Aggregate advertised to clients (Hermes + /v1)</p><div class="capability-grid"><div><small>Context window</small><strong>${capabilityNumber(effectiveContext)}</strong></div><div><small>Max output</small><strong>${capabilityNumber(effectiveOutput)}</strong></div></div><div class="capability-flags">${capFlags(model)}</div>${reasoningCapabilities(model.reasoning_capabilities)}<p class="capability-note">An individual fallback target may use its provider default when it does not support a selector from the aggregate.</p></section><section class="capability-targets"><p class="section-label">Fallback targets</p>${targets.length ? targets.map((target, index) => `<article class="capability-target"><div class="capability-target-head"><div><strong>${String(index + 1).padStart(2, '0')} · ${h(target.provider_name)}/${h(target.upstream_model_id)}</strong><span class="meta-line">${target.native_protocol ? h(target.native_protocol) : 'Provider default'} · ${target.enabled && target.available ? 'eligible' : h(target.warning || 'not eligible')}</span></div><div class="capability-values"><span><small>Context</small><b>${capabilityNumber(target.context_length)}</b></span><span><small>Output</small><b>${capabilityNumber(target.max_output_tokens)}</b></span></div></div><div class="capability-flags">${capFlags(target)}</div>${reasoningCapabilities(target.reasoning_capabilities)}</article>`).join('') : '<p class="meta-line">No targets configured.</p>'}</section><p class="form-error" id="capabilities-refresh-error" role="alert"></p>`;
  $('#capabilities-dialog').showModal();
}
function openRealModelCapabilities(model) {
  if (!model) return;
  $('#capabilities-title').textContent = `${model.canonical_model_id} capabilities`;
  $('#refresh-capabilities').dataset.kind = 'real';
  $('#refresh-capabilities').dataset.modelId = model.id;
  const modalities = (list) => list && list.length ? h(list.join(', ')) : 'Not reported';
  $('#capabilities-content').innerHTML = `<section class="capability-effective"><p class="section-label">Advertised to clients (Hermes + /v1)</p><div class="capability-grid"><div><small>Context window</small><strong>${capabilityNumber(model.context_length)}</strong></div><div><small>Max output</small><strong>${capabilityNumber(model.max_output_tokens)}</strong></div></div><div class="capability-flags">${capFlags(model)}</div>${reasoningCapabilities(model.reasoning_capabilities)}</section><section class="capability-targets"><p class="section-label">Upstream model</p><article class="capability-target"><div class="capability-target-head"><div><strong>${h(model.provider_name)}/${h(model.upstream_model_id)}</strong><span class="meta-line">${model.native_protocol ? h(model.native_protocol) : 'Provider default'} · ${model.available ? 'available' : 'retired'} · first seen ${date(model.first_seen_at)}</span></div><div class="capability-values"><span><small>Input</small><b>${modalities(model.input_modalities)}</b></span><span><small>Output</small><b>${modalities(model.output_modalities)}</b></span></div></div></article></section><p class="form-error" id="capabilities-refresh-error" role="alert"></p>`;
  $('#capabilities-dialog').showModal();
}
$('#refresh-capabilities').onclick = async () => {
  const button = $('#refresh-capabilities');
  const modelId = button.dataset.modelId;
  button.disabled = true; $('#capabilities-refresh-error').textContent = '';
  try {
    if (button.dataset.kind === 'real') {
      const model = state.models.find(item => item.id === modelId);
      if (!model) return;
      await refreshProviderCatalogues([model.provider_id]);
      await loadProviders();
      if (drawerProviderID) await loadModels($('#model-search').value);
      $('#capabilities-dialog').close();
      openRealModelCapabilities(state.models.find(item => item.id === modelId) || model);
    } else {
      const model = state.virtualModels.find(item => item.id === modelId);
      if (!model) return;
      await refreshProviderCatalogues((model.targets || []).map(target => target.provider_id));
      await loadVirtual();
      $('#capabilities-dialog').close();
      openCapabilities(state.virtualModels.find(item => item.id === model.id) || model);
    }
  } catch (error) { $('#capabilities-refresh-error').textContent = errorMessage(error, 'Could not refresh target capabilities.'); }
  finally { button.disabled = false; }
};
$('#close-capabilities').onclick = $('#done-capabilities').onclick = () => $('#capabilities-dialog').close();
$('#add-virtual-group').onclick = () => openVirtualGroup(); $('#add-virtual-model').onclick = () => openVirtualModel();
function openVirtualGroup(group = null) { openEntity({ eyebrow: 'VIRTUAL NAMESPACE', title: group ? `Rename ${group.name}` : 'Create virtual group', fields: `<label>Group name <input autocomplete="off" name="name" value="${h(group?.name || '')}" pattern="[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?" placeholder="virtual" required data-1p-ignore data-lpignore="true" data-bwignore data-form-type="other"><small>Lowercase slug. Shares the provider namespace.</small></label>${group ? '<label class="confirm-check" data-confirm-wrap hidden><input name="confirm" type="checkbox"> <span>I understand that every model ID in this group will change.</span></label>' : ''}`, submit: group ? 'Rename group' : 'Create group', onMount: group ? form => { const nameInput = $('[name="name"]', form), wrap = $('[data-confirm-wrap]', form); const sync = () => { wrap.hidden = nameInput.value === group.name; if (wrap.hidden) { const cb = $('[name="confirm"]', form); if (cb) cb.checked = false; } }; nameInput.addEventListener('input', sync); sync(); } : null, onSubmit: async form => { const values = new FormData(form); if (group) await api(`/api/admin/virtual-groups/${group.id}`, { method: 'PATCH', body: JSON.stringify({ name: values.get('name'), confirm_breaking_change: values.get('confirm') === 'on' }) }); else await api('/api/admin/virtual-groups', { method: 'POST', body: JSON.stringify({ name: values.get('name') }) }); flash(group ? 'Virtual group renamed.' : 'Virtual group created.'); await loadVirtual(); } }); }
async function deleteVirtualGroup(id) { const group = state.groups.find(item => item.id === id); if (!await confirmAction({ title: `Delete group ${group.name}?`, copy: 'Only empty virtual groups can be deleted.', action: 'Delete group', typeMatch: group.name, typeLabel: 'group name' })) return; try { await api(`/api/admin/virtual-groups/${id}`, { method: 'DELETE' }); flash('Virtual group deleted.'); await loadVirtual(); } catch (error) { flash(errorMessage(error), 'error'); } }
// Position a combobox list within the visual viewport, opening upward when there
// isn't enough room below (e.g. the mobile virtual keyboard is open). The list is
// position:fixed, so coordinates are viewport-relative.
function positionComboboxList(list, input, minWidth) {
  const box = input.getBoundingClientRect();
  const vv = window.visualViewport;
  const vvTop = vv ? vv.offsetTop : 0;
  const vvBottom = vv ? vvTop + vv.height : window.innerHeight;
  const vvWidth = vv ? vv.width : window.innerWidth;
  let width = Math.min(Math.max(box.width, minWidth || 0), vvWidth - 16);
  let left = Math.min(box.left, Math.max(8, vvWidth - width - 8));
  // On phones, widen the fixed list to span its dialog so long
  // provider/model labels aren't truncated to the input's grid column.
  if (vvWidth <= 720) {
    const host = input.closest('dialog');
    if (host) {
      const hb = host.getBoundingClientRect();
      width = Math.min(Math.max(width, hb.width), vvWidth - 16);
      left = Math.max(8, Math.min(hb.left, vvWidth - width - 8));
    }
  }
  const spaceBelow = vvBottom - box.bottom - 8;
  const spaceAbove = box.top - vvTop - 8;
  const openUp = spaceBelow < 200 && spaceAbove > spaceBelow;
  const avail = openUp ? spaceAbove : spaceBelow;
  const maxH = Math.max(80, Math.min(360, avail));
  list.style.maxHeight = `${maxH}px`;
  list.style.left = `${left}px`;
  list.style.width = `${width}px`;
  if (openUp) {
    // Anchor the list's bottom just above the input; it grows upward, capped to
    // the space above (so it stays within the visual viewport).
    list.style.top = 'auto';
    list.style.bottom = `${window.innerHeight - box.top + 3}px`;
  } else {
    list.style.top = `${box.bottom + 3}px`;
    list.style.bottom = 'auto';
  }
}
// COMBINED_PICKER_AUTOCOMPLETE is the autofill-suppressing token applied to
// every combobox search field. Browsers ignore an unrecognised token (so they
// never offer to save or fill a password), and password-manager heuristics key
// off login-ish names/hints rather than this value.
const COMBINED_PICKER_AUTOCOMPLETE = 'tiller-picker';
function combobox({ input, hidden, options, placeholder, onSelect, onEnter, minWidth }) {
  const list = document.createElement('ul'); list.className = 'combobox-list'; list.setAttribute('role', 'listbox'); list.hidden = true;
  // Every combobox is a model/route picker rendered inside a dialog that may
  // also contain a password field. Give it a non-credential name and a
  // nonsense autocomplete token so browsers and password managers never treat
  // it as a login username box: `autocomplete="off"` alone still earns a save
  // prompt, while an unknown token is ignored and suppresses the heuristic.
  input.setAttribute('name', input.getAttribute('name') || 'filter_query');
  input.setAttribute('role', 'combobox'); input.setAttribute('aria-autocomplete', 'list'); input.setAttribute('aria-expanded', 'false'); input.setAttribute('autocomplete', COMBINED_PICKER_AUTOCOMPLETE); input.setAttribute('spellcheck', 'false'); input.setAttribute('data-1p-ignore', ''); input.setAttribute('data-lpignore', 'true'); input.setAttribute('data-bwignore', ''); input.setAttribute('data-form-type', 'other'); input.placeholder = placeholder || 'Type to filter…';
  input.parentNode.appendChild(list);
  let items = [], active = -1, open = false;
  const close = () => { open = false; list.hidden = true; input.setAttribute('aria-expanded', 'false'); active = -1; };
  const render = (showAll = false) => {
    const term = showAll ? '' : input.value.trim().toLowerCase();
    items = options.filter(opt => !term || opt.label.toLowerCase().includes(term));
    list.innerHTML = items.map((opt, i) => `<li role="option" data-i="${i}" ${i === active ? 'aria-selected="true"' : ''} ${opt.disabled ? 'aria-disabled="true"' : ''}>${h(opt.label)}${opt.muted ? '<small> — retired</small>' : ''}${opt.disabled ? '<small> — unavailable</small>' : ''}</li>`).join('');
    positionComboboxList(list, input, minWidth);
    list.hidden = !items.length; open = !list.hidden; input.setAttribute('aria-expanded', String(open));
    if (active >= items.length) active = items.length - 1;
  };
  const select = i => { const opt = items[i]; if (!opt || opt.disabled) return false; hidden.value = opt.value; input.value = opt.label; onSelect?.(opt); close(); return true; };
  input.addEventListener('input', () => {
    if (hidden.value && !options.some(o => o.value === hidden.value && o.label === input.value)) hidden.value = '';
    if (!hidden.value) {
      const typed = input.value;
      const matches = options.filter(o => !o.disabled && o.match && o.match === typed);
      if (matches.length === 1) {
        const matchIndex = options.indexOf(matches[0]);
        hidden.value = options[matchIndex].value;
        active = matchIndex;
        render();
        return;
      }
    }
    active = -1; render();
  });
  input.addEventListener('click', () => { if (open) close(); else render(true); });
  input.addEventListener('keydown', event => {
    if (!open && (event.key === 'ArrowDown' || event.key === 'ArrowUp')) { event.preventDefault(); render(true); return; }
    if (event.key === 'ArrowDown') { event.preventDefault(); active = Math.min(active + 1, items.length - 1); render(); }
    else if (event.key === 'ArrowUp') { event.preventDefault(); active = Math.max(active - 1, 0); render(); }
    else if (event.key === 'Enter') { event.preventDefault(); const target = active >= 0 ? active : (items.length ? 0 : -1); if (target >= 0 && select(target)) onEnter?.(); }
    else if (event.key === 'Escape') { close(); }
  });
  list.addEventListener('mousedown', event => { event.preventDefault(); const li = event.target.closest('li[data-i]'); if (li) select(Number(li.dataset.i)); });
  input.addEventListener('blur', () => setTimeout(close, 120));
  return { setOptions: next => { options = next; items = options; if (hidden.value && !options.some(o => o.value === hidden.value)) { hidden.value = ''; input.value = ''; } active = -1; close(); }, select };
}
function virtualModelFields(model) {
  const groupOptions = state.groups.map(group => `<option value="${h(group.id)}" ${model?.group_id === group.id ? 'selected' : ''}>${h(group.name)}</option>`).join('');
  const groupField = state.groups.length ? `<label>Virtual group <select name="group_id" ${model ? 'disabled' : ''} required>${groupOptions}</select></label>` : `<label>New virtual group <input autocomplete="off" name="group_name" value="${h(model?.group_name || 'virtual')}" pattern="[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?" placeholder="virtual" required data-1p-ignore data-lpignore="true" data-bwignore data-form-type="other"><small>No group exists yet; this creates one.</small></label>`;
  return `<div class="row">${groupField}<label>Virtual model name <input autocomplete="off" name="name" value="${h(model?.name || '')}" placeholder="coding" required data-1p-ignore data-lpignore="true" data-bwignore data-form-type="other"><small>Stable client-facing identity.</small></label></div><label>Routing mode <select name="routing_mode"><option value="fixed" ${model?.routing_mode !== 'ordered_fallback' ? 'selected' : ''}>Fixed</option><option value="ordered_fallback" ${model?.routing_mode === 'ordered_fallback' ? 'selected' : ''}>Ordered fallback</option></select></label><small class="fallback-hint" data-fallback-hint hidden>Targets run from top to bottom. Turn a target off to skip it, or use the arrows to change its priority.</small><div class="routing-targets" data-fixed-target></div><div class="routing-targets" data-fallback-targets hidden></div><button class="btn btn-small btn-secondary target-add" type="button" data-target-add hidden>+ Add target</button>${model ? '<label class="confirm-check" data-confirm-wrap hidden><input name="confirm" type="checkbox"> <span>Confirm if changing the virtual model name; this is a breaking client-facing rename.</span></label>' : ''}`;
}
function openVirtualModel(model = null, onSaved = null) { if (!model && capReached('virtual_models')) { flash(capNotice('virtual_models'), 'error'); return; } if (!state.models.length) { flash('Discover at least one real model before creating a virtual route.', 'info'); return; } let availableOptions = []; const dialog = $('#form-dialog'); if (model) { dialog.classList.add('virtual-settings-dialog'); dialog.addEventListener('close', () => dialog.classList.remove('virtual-settings-dialog'), { once: true }); } openEntity({ eyebrow: model ? 'ROUTING POLICY' : 'NEW STABLE IDENTITY', title: model ? `Edit ${model.canonical_model_id}` : 'Create virtual model', fields: virtualModelFields(model), submit: model ? 'Apply' : 'Create route', onMount: form => {
  const fixed = $('[data-fixed-target]', form), fallback = $('[data-fallback-targets]', form), mode = $('[name="routing_mode"]', form), addButton = $('[data-target-add]', form), hint = $('[data-fallback-hint]', form);
  const providerEnabled = new Map(state.providers.map(item => [item.id, item.enabled]));
  const options = state.models.filter(item => item.available && providerEnabled.get(item.provider_id) !== false).map(item => ({ value:item.id, label:`${item.provider_name} / ${item.upstream_model_id}`, match:item.upstream_model_id })); availableOptions = options;
  const targets = model?.targets?.length ? model.targets : [{provider_model_id:model?.target_model_id,enabled:true}];
  const makePicker = (target, row = null) => { const box = document.createElement('div'); box.className='combobox'; box.innerHTML='<input type="text" name="filter_query" autocomplete="'+COMBINED_PICKER_AUTOCOMPLETE+'" placeholder="Type a provider or model name…" data-1p-ignore data-lpignore="true" data-bwignore data-form-type="other"><input type="hidden" name="target_model" required>'; const input=$('input[type="text"]',box), hidden=$('input[type="hidden"]',box); const pickerOptions=[...options]; const stale=target?.provider_model_id && !options.some(item=>item.value===target.provider_model_id); if(stale){ const label=target?.provider_name&&target?.upstream_model_id?`${target.provider_name} / ${target.upstream_model_id}`:target.provider_model_id; pickerOptions.unshift({value:target.provider_model_id,label:`Unavailable · ${label}`,disabled:true}); } const picker=combobox({ input, hidden, options:pickerOptions, placeholder:'Type a provider or model name…' }); picker.setOptions(pickerOptions); const found=options.find(item=>item.value===target?.provider_model_id); if(found) picker.select(options.indexOf(found)); else if(stale){ hidden.value=target.provider_model_id; input.value=pickerOptions[0].label; } else if(!target?.provider_model_id && options.length){ picker.select(0); } const original=target?.provider_model_id||null; input.addEventListener('focus',()=>{ if(input.value||hidden.value){ input.value=''; hidden.value=''; } }); input.addEventListener('blur',()=>{ if(hidden.value) return; if(original){ const idx=options.findIndex(item=>item.value===original); if(idx>=0) picker.select(idx); else { hidden.value=original; input.value=pickerOptions[0].label; } } }); const wrap=document.createElement('div'); wrap.className='combobox-wrap'; wrap.append(box); if(stale){ const err=document.createElement('small'); err.className='target-error'; err.textContent='Remove or replace unavailable model'; wrap.append(err); } return wrap; };
  const updateControls = () => { const rows=$$('.target-row',fallback); rows.forEach((row,index)=>{ $('.target-index',row).textContent=String(index+1).padStart(2,'0'); $('[data-target-up]',row).disabled=index===0; $('[data-target-down]',row).disabled=index===rows.length-1; }); };
   const addFallback = (target = {}) => { const row=document.createElement('div'); row.className='target-row'; const enableLabel=document.createElement('label'); enableLabel.className='target-enable'; enableLabel.title='Enable this target during fallback'; enableLabel.innerHTML='<span class="target-toggle-copy">Use</span>'; const enable=document.createElement('input'); enable.type='checkbox'; enable.className='switch'; enable.checked=target.enabled!==false; enable.setAttribute('aria-label','Enable target'); enableLabel.append(enable); row.append(Object.assign(document.createElement('span'),{className:'target-index'}),makePicker(target),enableLabel); const actions=document.createElement('div'); actions.className='target-actions'; actions.innerHTML='<button type="button" data-target-up title="Move target up" aria-label="Move target up"><span class="target-action-glyph">'+ICON.up+'</span><span class="target-action-text">Up</span></button><button type="button" data-target-down title="Move target down" aria-label="Move target down"><span class="target-action-glyph">'+ICON.down+'</span><span class="target-action-text">Down</span></button><button type="button" data-target-remove title="Remove target" aria-label="Remove target"><span class="target-action-glyph">'+ICON.close+'</span><span class="target-action-text">Remove</span></button>'; $('[data-target-up]',actions).onclick=()=>{ const previous=row.previousElementSibling; if(previous) { fallback.insertBefore(row,previous); updateControls(); } }; $('[data-target-down]',actions).onclick=()=>{ const next=row.nextElementSibling; if(next) { fallback.insertBefore(next,row); updateControls(); } }; $('[data-target-remove]',actions).onclick=()=>{ if($$('.target-row',fallback).length>1) { row.remove(); updateControls(); } }; row.append(actions); fallback.append(row); updateControls(); };
   fixed.append(makePicker(targets[0])); targets.forEach(addFallback); const syncMode=()=>{ const ordered=mode.value==='ordered_fallback'; fixed.hidden=ordered; fallback.hidden=!ordered; addButton.hidden=!ordered; hint.hidden=!ordered; }; mode.onchange=syncMode; syncMode(); addButton.onclick=()=>{ if($$('.target-row',fallback).length<16) addFallback(); else flash('The admin UI supports up to 16 targets.', 'info'); };
  const nameInput = $('[name="name"]', form); if (model) { const wrap = $('[data-confirm-wrap]', form); const sync = () => { wrap.hidden = nameInput.value === model.name; if (wrap.hidden) { const cb = $('[name="confirm"]', form); if (cb) cb.checked = false; } }; nameInput.addEventListener('input', sync); sync(); }
  }, onSubmit: async form => { const values = new FormData(form); const ordered=values.get('routing_mode')==='ordered_fallback'; const rows=ordered ? $$('.target-row',form) : [ $('[data-fixed-target]',form) ];   const targets=rows.map(row=>({provider_model_id:$('[name="target_model"]',row).value,enabled:ordered ? !!row.querySelector('.target-enable input')?.checked : true})); if(targets.some(target=>!target.provider_model_id)) throw new Error('Choose a target model.'); if(targets.some(target=>target.provider_model_id && !availableOptions.some(o=>o.value===target.provider_model_id))) throw new Error('Replace the unavailable target model before saving.'); const payload = { name: values.get('name'), routing_mode: values.get('routing_mode'), targets }; if (model) { if(!ordered) payload.fixed_target_id=targets[0].provider_model_id; payload.confirm_breaking_change = values.get('confirm') === 'on'; await api(`/api/admin/virtual-models/${model.id}`, { method: 'PATCH', body: JSON.stringify(payload) }); $('#form-dialog').close(); flash('Virtual routing updated. New requests use the new target immediately.'); } else { const groupID = values.get('group_id'); if (groupID) payload.group_id = groupID; else payload.group_name = values.get('group_name'); await api('/api/admin/virtual-models', { method: 'POST', body: JSON.stringify(payload) }); loadPlanSnapshot(true); $('#form-dialog').close(); flash('Virtual route created.'); } await loadVirtual(); await loadClients(); if (onSaved) await onSaved(payload.name); } }); }
async function deleteVirtualModel(id) { const model = state.virtualModels.find(item => item.id === id); if (!await confirmAction({ title: `Delete ${model.canonical_model_id}?`, copy: 'Clients using this stable identity will receive model-not-found after deletion.', action: 'Delete virtual model' })) return; try { await api(`/api/admin/virtual-models/${id}`, { method: 'DELETE' }); flash('Virtual model deleted.'); loadPlanSnapshot(true); await loadVirtual(); await loadClients(); } catch (error) { flash(errorMessage(error), 'error'); } }

async function loadClients() {
  const token = ++state.loadToken;
  const search = $('#client-search').value, group = $('#client-group-filter').value;
  // One request (one unit of the account's console budget) instead of five.
  const view = await api(`/api/admin/clients-view?search=${encodeURIComponent(search || '')}&group=${encodeURIComponent(group || '')}`);
  const result = view.client_keys, models = view.models, virtual = view.virtual_models, providers = view.providers, templates = view.templates;
  if (token !== state.loadToken) return;
  state.clients = result.data; state.models = models.data; state.virtualModels = virtual.data; state.providers = providers.data; state.templates = templates.data;
  renderClientGroupFilter();
  renderClients();
  deferUsage();
}
function renderClientGroupFilter() {
  const select = $('#client-group-filter');
  const current = select.value;
  const groups = [...new Set(state.clients.map(c => c.group).filter(Boolean))].sort();
  select.innerHTML = '<option value="">All groups</option>' + groups.map(g => `<option value="${h(g)}">${h(g)}</option>`).join('');
  select.value = groups.includes(current) ? current : '';
}
function singleTargetOptions(client = null) {
  const providerEnabled = new Map(state.providers.map(item => [item.id, item.enabled]));
  const options = [
    ...state.virtualModels.filter(item => item.available).map(item => ({ value:`virtual:${item.id}`, kind:'virtual', id:item.id, label:`Virtual · ${item.canonical_model_id}`, canonical:item.canonical_model_id })),
    ...state.models.filter(item => item.available && providerEnabled.get(item.provider_id) !== false).map(item => ({ value:`real:${item.id}`, kind:'real', id:item.id, label:`Real · ${item.canonical_model_id}`, canonical:item.canonical_model_id }))
  ];
  if (client?.single_target_id && !options.some(item => item.kind === client.single_target_type && item.id === client.single_target_id)) options.unshift({ value:`${client.single_target_type}:${client.single_target_id}`, kind:client.single_target_type, id:client.single_target_id, label:`${client.single_target_type === 'virtual' ? 'Virtual' : 'Real'} · ${client.single_target_canonical || 'Unavailable target'}`, canonical:client.single_target_canonical || 'Unavailable target', disabled:true });
  return options.sort((a,b) => a.label.localeCompare(b.label));
}
function mountSingleTargetPicker(root, client, onChange = null, onEnter = null, prefill = true) {
  const input = $('input[type="text"]', root), hidden = $('input[type="hidden"]', root), options = singleTargetOptions(client);
  const currentValue = client?.single_target_id ? `${client.single_target_type}:${client.single_target_id}` : '';
  const picker = combobox({ input, hidden, options, placeholder:'Search real or virtual models…', onSelect:onChange, onEnter });
  if (prefill) {
    const current = options.find(item => item.value === currentValue);
    if (current) { hidden.value = current.value; input.value = current.label; }
  }
  return picker;
}
function mountInlineRoutePicker(root, client) {
  const box = $('[data-inline-route]', root);
  const input = $('input[type="text"]', box), hidden = $('input[type="hidden"]', box);
  const confirm = $('[data-route-confirm]', root), tick = $('[data-route-tick]', root), cancel = $('[data-route-cancel]', root);
  const options = singleTargetOptions(client);
  const currentValue = client?.single_target_id ? `${client.single_target_type}:${client.single_target_id}` : '';
  const original = options.find(item => item.value === currentValue);
  let pending = null;
  combobox({ input, hidden, options, placeholder:'Search real or virtual models…', minWidth:420, onSelect: opt => { pending = opt.value; confirm.hidden = false; } });
  if (original) { hidden.value = original.value; input.value = original.label; }
  // Focusing a pre-filled route field blanks it so search filters from the
  // first keystroke; the prior target stays recoverable via the cancel button.
  input.addEventListener('focus', () => { if (input.value || hidden.value) { input.value = ''; hidden.value = ''; } });
  // Clicking out without selecting a model reverts the field to the saved route.
  input.addEventListener('blur', () => {
    if (pending) return;
    if (original) { hidden.value = original.value; input.value = original.label; }
    else { hidden.value = ''; input.value = ''; }
  });
  tick.addEventListener('click', async () => {
    if (!pending) return;
    const split = pending.indexOf(':');
    if (split < 1) return;
    tick.disabled = true;
    try {
      await api(`/api/admin/client-keys/${client.id}`, { method: 'PATCH', body: JSON.stringify({ single_target_type: pending.slice(0, split), single_target_id: pending.slice(split + 1) }) });
      flash('Route updated. New requests use the new target immediately.');
      await loadClients();
    } catch (error) { flash(errorMessage(error), 'error'); tick.disabled = false; }
  });
  cancel.addEventListener('click', () => {
    pending = null; confirm.hidden = true;
    if (original) { hidden.value = original.value; input.value = original.label; }
    else { hidden.value = ''; input.value = ''; }
  });
}
// openRoutePicker is the mobile card's quick route change: a target-only
// dialog with the current target pre-selected, instead of the full client
// Settings dialog. It PATCHes just the binding — name and other settings are
// untouched — and new requests use the new target immediately.
function openRoutePicker(client) {
  const dialog = $('#form-dialog');
  // Mobile: render as a bottom sheet that stays above the virtual keyboard.
  dialog.classList.add('route-picker-dialog');
  dialog.addEventListener('close', () => dialog.classList.remove('route-picker-dialog'), { once: true });
  openEntity({
    eyebrow: 'CHANGE ROUTE',
    title: `Route · ${client.name}`,
    fields: `<div class="route-picker-intro"><span class="client-card-label">Current route</span><strong>${h(client.single_target_canonical || 'Unavailable target')}</strong><small>Choose an available real or virtual target. New requests use the new target immediately.</small></div><label>New target <div class="combobox" data-single-target><input type="text" name="filter_query" autocomplete="${COMBINED_PICKER_AUTOCOMPLETE}" data-1p-ignore data-lpignore="true" data-bwignore data-form-type="other"><input type="hidden" name="single_target" required></div><small>Search by provider, model, or canonical model ID.</small></label>`,
    submit: 'Apply route',
    onMount: form => {
      // Start empty and focused so the user can type ahead from the first
      // keystroke, like the desktop inline route box.
      mountSingleTargetPicker($('[data-single-target]', form), client, null, null, false);
    },
    onSubmit: async form => {
      const selected = String(new FormData(form).get('single_target') || ''), split = selected.indexOf(':');
      if (split < 1) throw new Error('Choose an available real or virtual target.');
      await api(`/api/admin/client-keys/${client.id}`, { method: 'PATCH', body: JSON.stringify({ single_target_type: selected.slice(0, split), single_target_id: selected.slice(split + 1) }) });
      flash('Route updated. New requests use the new target immediately.');
      await loadClients();
    }
  });
}
// Keep the mobile route picker (a bottom sheet) above the virtual keyboard.
// The Visual Viewport API reports the keyboard as a shrink of the visual
// viewport; we lift the dialog so it stays above the keyboard. The combobox
// dropdown itself is repositioned by positionComboboxList (see below).
function positionRoutePickerAboveKeyboard() {
  const dialogs = [$('#form-dialog'), $('#permissions-dialog')].filter(Boolean).filter(dialog => dialog.classList.contains('route-picker-dialog') || dialog.classList.contains('permissions-dialog'));
  if (!dialogs.length) return;
  const vv = window.visualViewport;
  if (!vv) return;
  const viewportTop = vv.offsetTop || 0;
  const viewportBottom = viewportTop + vv.height;
  const keyboardOpen = window.innerHeight - viewportBottom > 80 || window.innerHeight - vv.height > 80;
  dialogs.forEach(dialog => {
    if (keyboardOpen) {
      // Android may resize either the visual viewport or the layout viewport.
      // Anchoring both edges to the visual viewport handles both variants and
      // keeps the dialog footer above the IME instead of underneath it.
      dialog.style.top = `${viewportTop + 8}px`;
      dialog.style.bottom = `${Math.max(8, window.innerHeight - viewportBottom + 8)}px`;
      dialog.style.height = `${Math.max(220, vv.height - 16)}px`;
      dialog.style.maxHeight = `${Math.max(220, vv.height - 16)}px`;
      dialog.style.margin = '0';
    } else {
      dialog.style.top = '';
      dialog.style.bottom = '';
      dialog.style.height = '';
      dialog.style.maxHeight = '';
      dialog.style.margin = '';
    }
  });
}
if (window.visualViewport) {
  window.visualViewport.addEventListener('resize', positionRoutePickerAboveKeyboard);
  window.visualViewport.addEventListener('scroll', positionRoutePickerAboveKeyboard);
  window.addEventListener('resize', positionRoutePickerAboveKeyboard);
  // Reposition any open combobox list when the keyboard opens/closes so it stays
  // within the visual viewport (e.g. the mobile route picker's dropdown).
  const repositionOpenLists = () => {
    document.querySelectorAll('.combobox-list:not([hidden])').forEach(list => {
      const input = list.parentElement?.querySelector('input[type="text"]');
      if (input) positionComboboxList(list, input);
    });
  };
  window.visualViewport.addEventListener('resize', repositionOpenLists);
  window.visualViewport.addEventListener('scroll', repositionOpenLists);
}
// catalogueLabel names a Catalogue client's model set: its linked template, or
// Custom for a client with its own permissions.
function catalogueLabel(client) { return client.template_id ? `Template · ${client.template_name}` : 'Custom selection'; }
function clientCard(client) {
  const statusDot = `<span class="status-roundel${client.enabled ? '' : ' status-roundel-broken'}" role="img" aria-label="${client.enabled ? 'Enabled' : 'Disabled'}" title="${client.enabled ? 'Enabled' : 'Disabled'}"><span class="status-roundel-spin" aria-hidden="true"></span></span>`;
  const routeSummary = client.type === 'single'
    ? `<code class="model-id">${h(client.single_target_canonical || 'Unavailable target')}</code>`
    : `<span class="meta-line">Catalogue — ${client.template_id ? `template ${h(client.template_name)}` : 'custom model permissions'}</span>`;
  const quickAction = client.type === 'single'
    ? `<button class="client-route-button" data-client-route="${h(client.id)}" aria-label="Change route for ${h(client.name)}"><span>Current model</span><strong>${h(client.single_target_canonical || 'Unavailable target')}</strong><i aria-hidden="true"></i></button>`
    : `<button class="client-permission-button" data-client-models="${h(client.id)}" aria-label="Manage permissions for ${h(client.name)}"><span>Catalogue</span><strong>${h(catalogueLabel(client))}</strong><i aria-hidden="true"></i></button>`;
  return `<article class="client-card" data-client-id="${h(client.id)}">
    <button class="client-card-head" data-card-toggle="${h(client.id)}" aria-expanded="false" aria-controls="client-detail-${h(client.id)}">
      ${statusDot}
      <span class="client-card-heading"><span class="client-card-name">${h(client.name)}</span></span>
      <span class="client-card-chevron" aria-hidden="true"></span>
    </button>
    <div class="client-card-quick-actions">${quickAction}</div>
    <div class="client-card-detail" id="client-detail-${h(client.id)}" hidden>
      <div class="client-card-route-panel"><div class="client-card-field-head"><span class="client-card-label">Route</span><span class="client-card-kind">${client.type === 'single' ? 'Single target' : 'Catalogue access'}</span></div><div class="client-card-route">${routeSummary}</div></div>
      <div class="client-card-actions">
        <button class="btn btn-small btn-secondary" data-client-activity="${h(client.id)}">Activity</button>
        <button class="btn btn-small btn-secondary" data-client-rotate="${h(client.id)}">Rotate</button>
        <button class="btn btn-small btn-secondary" data-client-edit="${h(client.id)}">Settings</button>
        <button class="btn btn-small btn-danger" data-client-delete="${h(client.id)}">Delete</button>
      </div>
      <div class="client-card-secondary">
        <div class="client-card-field"><span class="client-card-label">Description</span><span>${h(client.description || 'No description')}</span></div>
        <div class="client-card-field"><span class="client-card-label">Fingerprint</span><code class="secret-fingerprint">sk-tr-••••••••.${h(client.fingerprint)}</code></div>
        <div class="client-card-field"><span class="client-card-label">Created</span><span>${date(client.created_at)}</span></div>
        ${client.rotated_at ? `<div class="client-card-field"><span class="client-card-label">Rotated</span><span>${date(client.rotated_at)}</span></div>` : ''}
        <div class="client-card-field"><span class="client-card-label">Type</span><span>${client.type === 'single' ? 'Single' : 'Catalogue'}</span></div>
        ${client.group ? `<div class="client-card-field"><span class="client-card-label">Group</span><span>${h(client.group)}</span></div>` : ''}
      </div>
    </div>
  </article>`;
}
function clientRow(client) {
  const routeCell = client.type === 'single'
    ? `<div class="client-route-picker" data-client-id="${h(client.id)}"><div class="combobox" data-inline-route><input type="text" name="filter_query" autocomplete="${COMBINED_PICKER_AUTOCOMPLETE}" aria-label="Route for ${h(client.name)}" data-1p-ignore data-lpignore="true" data-bwignore data-form-type="other"><input type="hidden"></div><div class="route-confirm" data-route-confirm hidden><button class="route-confirm-tick" data-route-tick type="button" title="Apply new route" aria-label="Apply new route">${ICON.check}</button><button class="route-confirm-cancel" data-route-cancel type="button" title="Cancel" aria-label="Cancel route change">${ICON.close}</button></div></div>`
    : `<button class="route-button" data-client-models="${h(client.id)}" aria-label="Manage models for ${h(client.name)}"><span>Catalogue</span><strong>${h(catalogueLabel(client))}</strong><i aria-hidden="true"></i></button>`;
  return { attr: ` data-client-id="${h(client.id)}"`, html: `<td class="primary-cell"><div class="client-name-line"><span class="status-roundel${client.enabled ? '' : ' status-roundel-broken'}" role="img" aria-label="${client.enabled ? 'Enabled' : 'Disabled'}" title="${client.enabled ? 'Enabled' : 'Disabled'}"><span class="status-roundel-spin" aria-hidden="true"></span></span><strong>${h(client.name)}</strong>${estimatedMark(client.id)}</div><small>${h(client.description || 'No description')}</small></td><td>${routeCell}</td><td>${tok(state.usage?.client_keys?.[client.id]?.['1h'], state.usage?.client_cache?.[client.id]?.['1h'], '1h', state.usage?.client_cost?.[client.id]?.['1h'], state.usage?.client_tokens?.[client.id])}</td><td>${tok(state.usage?.client_keys?.[client.id]?.['24h'], state.usage?.client_cache?.[client.id]?.['24h'], '24h', state.usage?.client_cost?.[client.id]?.['24h'], state.usage?.client_tokens?.[client.id])}</td><td>${tok(state.usage?.client_keys?.[client.id]?.['7d'], state.usage?.client_cache?.[client.id]?.['7d'], '7d', state.usage?.client_cost?.[client.id]?.['7d'], state.usage?.client_tokens?.[client.id])}</td><td><div class="actions"><button class="btn btn-small btn-secondary" data-client-activity="${h(client.id)}">Activity</button><button class="btn btn-small btn-secondary" data-client-rotate="${h(client.id)}">Rotate</button><button class="btn btn-small btn-secondary" data-client-edit="${h(client.id)}">Settings</button><button class="btn btn-small btn-danger" data-client-delete="${h(client.id)}">Delete</button></div></td>` };
}
function renderClients() {
  $('#clients-empty').hidden = state.clients.length > 0;
  $('#view-clients').classList.toggle('is-empty', state.clients.length === 0 && !$('#client-search').value && !$('#client-group-filter').value);
  const mobileByGroup = new Map();
  state.clients.forEach(client => {
    const group = client.group || 'default';
    if (!mobileByGroup.has(group)) mobileByGroup.set(group, []);
    mobileByGroup.get(group).push(client);
  });
  $('#clients-cards').innerHTML = [...mobileByGroup.entries()].sort((a, b) => a[0].localeCompare(b[0])).map(([group, clients]) => `<section class="client-group-section"><div class="client-group-section-head"><span>${h(group)}</span><small>${clients.length} client${clients.length === 1 ? '' : 's'}</small></div>${clients.map(clientCard).join('')}</section>`).join('');
  const byGroup = new Map();
  state.clients.forEach(client => { const g = client.group || 'default'; if (!byGroup.has(g)) byGroup.set(g, []); byGroup.get(g).push(client); });
  $('#clients-body').innerHTML = [...byGroup.entries()].sort((a, b) => a[0].localeCompare(b[0])).map(([group, clients]) => {
    const singles = clients.filter(c => c.type === 'single').length;
    const catalogues = clients.length - singles;
    const note = singles && catalogues ? `${catalogues} catalogue · ${singles} single` : singles ? `${singles} single` : `${catalogues} catalogue`;
    const collapsed = collapsedClients.has(group);
    return groupBanner('clients', group, group, note, `${clients.length}`, '') + groupRows(clients.map(clientRow), collapsed);
  }).join('');
  patchClientActivityRows();
  $$('.group-toggle', $('#clients-body')).forEach(header => header.onclick = toggleGroup);
  $$('[data-inline-route]').forEach(box => mountInlineRoutePicker(box.closest('.client-route-picker'), state.clients.find(item => item.id === box.closest('.client-route-picker').dataset.clientId)));
  $$('[data-client-models]').forEach(button => button.onclick = () => openPermissions(state.clients.find(item => item.id === button.dataset.clientModels)));
  $$('[data-client-route]').forEach(button => button.onclick = () => openRoutePicker(state.clients.find(item => item.id === button.dataset.clientRoute)));
  $$('[data-client-activity]').forEach(button => button.onclick = () => openActivity(state.clients.find(item => item.id === button.dataset.clientActivity))); $$('[data-client-rotate]').forEach(button => button.onclick = () => rotateClient(button.dataset.clientRotate)); $$('[data-client-edit]').forEach(button => button.onclick = () => openClient(state.clients.find(item => item.id === button.dataset.clientEdit))); $$('[data-client-delete]').forEach(button => button.onclick = () => deleteClient(button.dataset.clientDelete));
}
// Mobile card accordion: tapping a card head expands its detail in place,
// closing any other open card (one open at a time). Action buttons inside the
// detail are not inside the head, so their clicks bubble past this handler.
$('#clients-cards').addEventListener('click', event => {
  const head = event.target.closest('[data-card-toggle]');
  if (!head) return;
  const card = head.closest('.client-card');
  const detail = card.querySelector('.client-card-detail');
  const wasOpen = !detail.hidden;
  $$('.client-card-detail', $('#clients-cards')).forEach(d => { d.hidden = true; });
  $$('[data-card-toggle]', $('#clients-cards')).forEach(b => b.setAttribute('aria-expanded', 'false'));
  if (!wasOpen) { detail.hidden = false; head.setAttribute('aria-expanded', 'true'); }
});
$('#add-client').onclick = () => openClient();
function openClient(client = null, onSaved = null, defaultType = null) {
  if (!client && capReached('client_keys')) { flash(capNotice('client_keys'), 'error'); return; }
  const dialog = $('#form-dialog');
  dialog.classList.add('client-form-dialog');
  dialog.addEventListener('close', () => dialog.classList.remove('client-form-dialog'), { once: true });
  const selectedType = client?.type || defaultType;
  const singleFields = `<section data-single-fields ${client?.type === 'single' ? '' : 'hidden'}><label>Client-facing model name <input autocomplete="off" name="single_model_name" value="${h(client?.single_model_name || 'main')}" pattern="[A-Za-z0-9._~-](?:[A-Za-z0-9._~/-]{0,253}[A-Za-z0-9._~-])?" required data-1p-ignore data-lpignore="true" data-bwignore data-form-type="other"><small>This is the only model identity exposed to the client.</small></label><label>Target <div class="combobox" data-single-target><input type="text" name="filter_query" autocomplete="${COMBINED_PICKER_AUTOCOMPLETE}" data-1p-ignore data-lpignore="true" data-bwignore data-form-type="other"><input type="hidden" name="single_target" required></div><small>Search and select an available real or virtual model.</small></label>${client ? '<label class="confirm-check" data-single-confirm hidden><input name="confirm_model_name_change" type="checkbox"> <span>I understand changing this client-facing name may require client reconfiguration.</span></label>' : ''}</section>`;
  const typeField = `<label>Type <select name="type"><option value="catalogue" ${selectedType === 'catalogue' ? 'selected' : ''}>Catalogue — Choose which real and virtual models the client can access</option><option value="single" ${selectedType !== 'catalogue' ? 'selected' : ''}>Single — Expose one model to the client and route all requests to that single model</option></select></label>`;
  // A new Catalogue client picks its model access here: a saved template links
  // immediately, All models grants everything, and Custom opens the model
  // screen after the one-time secret closes. Existing clients keep the
  // template-or-Custom choice on the catalogue screen — switching a live
  // client to a template overwrites its custom matrix, which must be seen
  // before it is saved. The onboarding wizard passes onSaved and keeps its own
  // all/subset step, so the control is create-only and non-wizard.
  const templates = state.templates || [];
  const catalogueAccessField = !client && !onSaved ? `<label data-catalogue-access-field hidden>Catalogue access <select name="catalogue_access"><option value="custom">Custom — choose models after creating</option><option value="all">All models — every model in the current catalogue</option>${templates.map(t => `<option value="template:${h(t.id)}">Template · ${h(t.name)}</option>`).join('')}</select><small>${templates.length ? 'Saved catalogues are managed from Catalogue templates.' : 'No saved catalogues yet — choose Custom or All models.'}</small></label>` : '';
  // Settings only links to the catalogue screen for an existing Catalogue client.
  const catalogueField = client?.type === 'catalogue' ? `<div class="settings-catalogue" data-catalogue-fields><button class="btn btn-small btn-secondary" type="button" data-open-catalogue>${h(catalogueLabel(client))} · Manage models</button></div>` : '';
  // Each client can inherit, enable, or disable either account-level opt-in.
  const bodyLog = client?.log_error_bodies || 'inherit';
  const bodyLogField = `<fieldset class="client-body-log"><legend>Log error bodies</legend><div class="client-body-log-options">${[['inherit', 'Account default'], ['always', 'On'], ['never', 'Off']].map(([value, label]) => `<label><input type="radio" name="log_error_bodies" value="${value}" ${bodyLog === value ? 'checked' : ''}><span>${label}</span></label>`).join('')}</div></fieldset>`;
  const allBodyLog = client?.log_all_bodies || 'inherit';
  const allBodyLogField = `<fieldset class="client-body-log"><legend>Log all message bodies</legend><div class="client-body-log-options">${[['inherit', 'Account default'], ['always', 'On'], ['never', 'Off']].map(([value, label]) => `<label><input type="radio" name="log_all_bodies" value="${value}" ${allBodyLog === value ? 'checked' : ''}><span>${label}</span></label>`).join('')}</div></fieldset>`;
  const operationalFields = client ? `<label class="toggle-label"><input class="switch" name="logging_enabled" type="checkbox" ${client.logging_enabled ? 'checked' : ''}> Log requests for this client</label>${bodyLogField}${allBodyLogField}<label>Retention (days) <input autocomplete="off" name="retention_days" type="number" min="1" step="1" value="${h(client.retention_days)}" required data-1p-ignore data-lpignore="true" data-bwignore data-form-type="other"><small>Request logs older than this are pruned.</small></label>` : '';
  openEntity({
    eyebrow: client ? 'CLIENT SETTINGS' : 'ISSUE CREDENTIAL',
    title: client ? `Settings · ${client.name}` : 'Create client',
    fields: `<div class="client-name-settings"><label>Client name <input autocomplete="off" name="name" value="${h(client?.name || '')}" placeholder="Hermes Server 3" required data-1p-ignore data-lpignore="true" data-bwignore data-form-type="other"></label>${client ? `<label class="toggle-label"><input class="switch" name="enabled" type="checkbox" ${client.enabled ? 'checked' : ''}> Enabled</label>` : ''}</div><label>Group <input autocomplete="off" name="group" value="${h(client?.group || 'default')}" maxlength="63" placeholder="default" data-1p-ignore data-lpignore="true" data-bwignore data-form-type="other"><small>Optional group to organise client keys visually.</small></label><label>Description <textarea autocomplete="off" name="description" rows="3" placeholder="Workload, owner, or deployment note" data-1p-ignore data-lpignore="true" data-bwignore data-form-type="other">${h(client?.description || '')}</textarea></label>${typeField}${catalogueAccessField}${catalogueField}${singleFields}${operationalFields}`,
    submit: client ? 'Save client' : 'Create & show key',
    onMount: form => {
      const typeSelect = $('[name="type"]', form), fields = $('[data-single-fields]', form), name = $('[name="single_model_name"]', form);
      mountSingleTargetPicker($('[data-single-target]', form), client);
      const catalogueFields = $('[data-catalogue-fields]', form), catalogueAccess = $('[data-catalogue-access-field]', form);
      const syncType = () => { fields.hidden = typeSelect.value !== 'single'; name.required = !fields.hidden; if (catalogueFields) catalogueFields.hidden = typeSelect.value !== 'catalogue'; if (catalogueAccess) catalogueAccess.hidden = typeSelect.value !== 'catalogue'; };
      const catalogueLink = $('[data-open-catalogue]', form);
      if (catalogueLink) catalogueLink.onclick = () => openPermissions(client);
      typeSelect.onchange = syncType;
      syncType();
      if (client?.type === 'single') {
        const wrap = $('[data-single-confirm]', form);
        const syncName = () => { wrap.hidden = name.value === client.single_model_name; if (wrap.hidden) { const cb = $('[name="confirm_model_name_change"]', form); if (cb) cb.checked = false; } };
        name.addEventListener('input', syncName); syncName();
      }
    },
    onSubmit: async form => {
      const values = new FormData(form);
      const payload = { name: values.get('name'), description: values.get('description'), group: values.get('group') };
      const catalogueAccess = !client && !onSaved ? String(values.get('catalogue_access') || 'custom') : '';
      if (client) {
        payload.enabled = values.get('enabled') === 'on';
        payload.logging_enabled = values.get('logging_enabled') === 'on';
        payload.log_error_bodies = values.get('log_error_bodies') || 'inherit';
        payload.log_all_bodies = values.get('log_all_bodies') || 'inherit';
        payload.retention_days = Number(values.get('retention_days'));
        payload.type = values.get('type');
        if (payload.type === 'single') {
          const selected = String(values.get('single_target') || ''), split = selected.indexOf(':');
          if (split < 1) throw new Error('Choose an available real or virtual target.');
          payload.single_model_name = values.get('single_model_name');
          payload.single_target_type = selected.slice(0, split);
          payload.single_target_id = selected.slice(split + 1);
          payload.confirm_model_name_change = values.get('confirm_model_name_change') === 'on';
        }
        await api(`/api/admin/client-keys/${client.id}`, { method: 'PATCH', body: JSON.stringify(payload) });
        flash('Client settings updated.');
      } else {
        const selected = String(values.get('single_target') || ''), split = selected.indexOf(':');
        payload.type = values.get('type');
        if (payload.type === 'single') {
          if (split < 1) throw new Error('Choose an available real or virtual target.');
          payload.single_model_name = values.get('single_model_name');
          payload.single_target_type = selected.slice(0, split);
          payload.single_target_id = selected.slice(split + 1);
        } else if (catalogueAccess.startsWith('template:')) {
          payload.template_id = catalogueAccess.slice('template:'.length);
        }
        const result = await api('/api/admin/client-keys', { method: 'POST', body: JSON.stringify(payload) });
        loadPlanSnapshot(true);
        showSecret(result.secret);
        if (onSaved) await onSaved(result, payload);
        else if (payload.type === 'catalogue') {
          if (catalogueAccess === 'all') {
            // A brand-new key can only be granted All models after it exists.
            try { await enableAllClientModels(result); }
            catch (error) { flash(errorMessage(error, 'The key was created, but All models access could not be granted. Open its catalogue to retry.'), 'error'); }
          } else if (catalogueAccess === 'custom') {
            // Open the model screen once the one-time secret closes, so choosing
            // models is part of creation instead of a trip back to the list.
            const secret = $('#secret-dialog');
            const openCatalogue = () => openPermissions(result);
            if (secret?.open) secret.addEventListener('close', openCatalogue, { once: true });
            else openCatalogue();
          }
        }
        refreshWizardButton(false);
      }
      await loadClients();
    }
  });
}
async function rotateClient(id) { const client = state.clients.find(item => item.id === id); if (!await confirmAction({ title: `Rotate ${client.name}?`, copy: 'The current secret will stop authenticating immediately. Permissions and metadata are preserved.', action: 'Rotate now' })) return; try { const result = await api(`/api/admin/client-keys/${id}/rotate`, { method: 'POST' }); showSecret(result.secret); await loadClients(); } catch (error) { flash(errorMessage(error), 'error'); } }
async function deleteClient(id) { const client = state.clients.find(item => item.id === id); if (!await confirmAction({ title: `Delete ${client.name}?`, copy: 'The client secret will be invalidated immediately and all permissions will be removed.', action: 'Delete client key' })) return; try { await api(`/api/admin/client-keys/${id}`, { method: 'DELETE' }); flash('Client key deleted and invalidated.'); loadPlanSnapshot(true); await loadClients(); } catch (error) { flash(errorMessage(error), 'error'); } }

let permissionsSavedHook = null;
// A direct mouse click on the left half means off and the right half means on.
// The browser has already flipped checked by the time click fires. Cancelling
// restores its prior value without firing input or change for a no-op.
const SWITCH_TAP_TARGETS = '.client-form-dialog input.switch, .permissions-dialog input.switch, .settings-card input.switch';
document.addEventListener('click', event => {
  if (event.pointerType !== 'mouse' || !event.detail) return;
  const input = event.target.closest(SWITCH_TAP_TARGETS);
  if (!input || input.disabled) return;
  const bounds = input.getBoundingClientRect();
  if (event.clientX < bounds.left || event.clientX >= bounds.right ||
      event.clientY < bounds.top || event.clientY >= bounds.bottom) return;
  const position = event.clientX - bounds.left - bounds.width / 2;
  if (Math.abs(position) < 1) return;
  if (input.checked !== (position > 0)) event.preventDefault();
}, true);
// permissionTarget is whose matrix the permissions dialog shows: a client key
// or a catalogue template. A client picks its source at the top of the
// dialog: Custom (its own editable models) or a template, whose models are
// shown read-only because the client mirrors them. The choice only takes
// effect on Save. clientData keeps the client's own matrix so switching back
// to Custom restores it; detaching keeps the current models (copy on detach).
let permissionTarget = null;
function permissionURL(target) { return target.kind === 'template' ? `/api/admin/catalogue-templates/${target.id}/permissions` : `/api/admin/client-keys/${target.id}/permissions`; }
function openPermissions(client, onSaved = null) {
  return openPermissionMatrix({ kind: 'client', id: client.id, name: client.name, templateID: client.template_id || '', templateName: client.template_name || '', wizard: !!onSaved }, onSaved);
}
function openTemplatePermissions(template) {
  return openPermissionMatrix({ kind: 'template', id: template.id, name: template.name, clientCount: template.client_count || 0 });
}
async function openPermissionMatrix(target, onSaved = null) {
  permissionsSavedHook = onSaved;
  try {
    const data = await api(permissionURL(target));
    permissionTarget = { ...target, selected: target.templateID || '', clientData: target.kind === 'client' ? structuredClone(data) : null };
    state.permissionData = data;
    $('#permissions-error').textContent = '';
    
    $('#permissions-title').textContent = `Manage models · ${target.name}`;
    const select = $('#permission-template');
    const showSource = target.kind === 'client' && !target.wizard;
    $('#permission-source').hidden = !showSource;
    if (showSource) select.innerHTML = `<option value="">Custom</option>${(state.templates || []).map(t => `<option value="${h(t.id)}">Template · ${h(t.name)}</option>`).join('')}`;
    select.value = permissionTarget.selected;
    $('#permission-search').value = '';
    syncPermissionSource();
    const dialog = $('#permissions-dialog');
    if (!dialog.open) dialog.showModal();
  }
  catch (error) { flash(errorMessage(error), 'error'); }
}
// syncPermissionSource renders the matrix for the selected source and sets the
// banner, read-only state and Save label to match.
function syncPermissionSource() {
  const target = permissionTarget, sel = target.selected;
  const linked = target.kind === 'client' && !!sel;
  const unchangedLink = linked && sel === target.templateID;
  const template = (state.templates || []).find(t => t.id === sel);
  $('#permissions-dialog').classList.toggle('permissions-readonly', linked);
  $('#permission-linked').hidden = !(target.kind === 'client' && !target.wizard && (linked || target.templateID)) && !(target.kind === 'template' && target.clientCount);
  $('#permission-edit-template').hidden = !linked;
  $('#permission-linked-copy').textContent = target.kind === 'template'
    ? `Used by ${target.clientCount} client${target.clientCount === 1 ? '' : 's'} — saving applies to all of them.`
    : linked ? 'Models follow this template.' : (target.templateID ? 'Saving switches this client to its own models, starting from the current ones.' : '');
  ['#enable-all-permissions', '#disable-all-permissions'].forEach(id => { $(id).disabled = linked; });
  $('#save-permissions').hidden = unchangedLink;
  $('#save-permissions').textContent = linked ? `Use ${template ? template.name : 'template'}` : 'Save catalogue';
  $('#cancel-permissions').textContent = unchangedLink ? 'Close' : 'Cancel';
  renderPermissions();
  applyPermissionFilter($('#permission-search').value);
  if (linked) $$('input.switch, [data-group-enable], [data-group-disable]', $('#permission-groups')).forEach(el => { el.disabled = true; });
}
$('#permission-template').addEventListener('change', async event => {
  const target = permissionTarget, sel = event.target.value;
  $('#permissions-error').textContent = '';
  try {
    state.permissionData = sel ? await api(`/api/admin/catalogue-templates/${sel}/permissions`) : structuredClone(target.clientData);
    target.selected = sel;
    syncPermissionSource();
  } catch (error) { event.target.value = target.selected; $('#permissions-error').textContent = errorMessage(error); }
});
$('#permission-edit-template').onclick = () => {
  const template = (state.templates || []).find(item => item.id === permissionTarget?.selected);
  if (template) openTemplatePermissions(template);
};

// Catalogue templates are saved model selections that Catalogue clients link
// to. state.templates is refreshed with the clients list.
function openTemplates() { renderTemplates(); $('#templates-dialog').showModal(); }
function renderTemplates() {
  const templates = state.templates || [];
  $('#templates-empty').hidden = templates.length > 0;
  $('#template-list').innerHTML = templates.map(t => `<div class="template-row"><div class="template-row-copy"><strong>${h(t.name)}</strong>${t.description ? `<small>${h(t.description)}</small>` : ''}<small>Used by ${t.client_count} client${t.client_count === 1 ? '' : 's'}</small></div><div class="template-row-actions"><button class="btn btn-small btn-secondary" type="button" data-template-models="${h(t.id)}">Edit models</button><button class="btn btn-small btn-secondary" type="button" data-template-rename="${h(t.id)}">Rename</button><button class="btn btn-small btn-danger" type="button" data-template-delete="${h(t.id)}">Delete</button></div></div>`).join('');
  const find = id => templates.find(t => t.id === id);
  $$('[data-template-models]', $('#template-list')).forEach(button => button.onclick = () => openTemplatePermissions(find(button.dataset.templateModels)));
  $$('[data-template-rename]', $('#template-list')).forEach(button => button.onclick = () => openTemplateForm(find(button.dataset.templateRename)));
  $$('[data-template-delete]', $('#template-list')).forEach(button => button.onclick = () => deleteTemplate(find(button.dataset.templateDelete)));
}
async function refreshTemplates() { await loadClients(); if ($('#templates-dialog').open) renderTemplates(); }
function openTemplateForm(template = null) {
  const sources = (state.clients || []).filter(c => c.type === 'catalogue');
  const startField = template ? '' : `<label>Start from <select name="start_from"><option value="empty">Empty — no models enabled</option><option value="all">All models — every model, and new models as they appear</option>${sources.map(c => `<option value="client:${h(c.id)}">Copy of client ${h(c.name)}</option>`).join('')}</select><small>Only the starting selection — you can edit the models next.</small></label>`;
  openEntity({
    eyebrow: 'CATALOGUE TEMPLATE',
    title: template ? `Rename · ${template.name}` : 'Create catalogue template',
    fields: `<label>Template name <input autocomplete="off" name="name" value="${h(template?.name || '')}" maxlength="100" placeholder="Coding agents" required data-1p-ignore data-lpignore="true" data-bwignore data-form-type="other"></label><label>Description <textarea autocomplete="off" name="description" rows="2" placeholder="Who uses it, or what it is for" data-1p-ignore data-lpignore="true" data-bwignore data-form-type="other">${h(template?.description || '')}</textarea></label>${startField}`,
    submit: template ? 'Save template' : 'Create template',
    onSubmit: async form => {
      const values = new FormData(form);
      const payload = { name: values.get('name'), description: values.get('description') };
      if (template) {
        await api(`/api/admin/catalogue-templates/${template.id}`, { method: 'PATCH', body: JSON.stringify(payload) });
        flash('Catalogue template updated.');
        await refreshTemplates();
        return;
      }
      const start = String(values.get('start_from') || 'empty');
      if (start.startsWith('client:')) { payload.start_from = 'client'; payload.source_client_id = start.slice('client:'.length); }
      else payload.start_from = start;
      const result = await api('/api/admin/catalogue-templates', { method: 'POST', body: JSON.stringify(payload) });
      flash('Catalogue template created.');
      await refreshTemplates();
      const created = (state.templates || []).find(t => t.id === result.id);
      // Open the model list once the form dialog has closed.
      if (created) setTimeout(() => openTemplatePermissions(created), 0);
    }
  });
}
async function deleteTemplate(template) {
  const count = template.client_count || 0;
  const names = (state.clients || []).filter(c => c.template_id === template.id).map(c => c.name);
  const who = names.length === count && count ? ` (${names.join(', ')})` : '';
  const copy = count ? `${count} client${count === 1 ? ' uses' : 's use'} this template${who}. ${count === 1 ? 'It' : 'They'} will switch to Custom and keep ${count === 1 ? 'its' : 'their'} current models.` : 'No clients use this template.';
  if (!await confirmAction({ title: `Delete ${template.name}?`, copy, action: 'Delete template' })) return;
  try { await api(`/api/admin/catalogue-templates/${template.id}`, { method: 'DELETE' }); flash('Catalogue template deleted.'); await refreshTemplates(); }
  catch (error) { flash(errorMessage(error), 'error'); }
}
$('#open-templates').onclick = $('#open-templates-mobile').onclick = () => openTemplates();
$('#close-templates').onclick = $('#done-templates').onclick = () => $('#templates-dialog').close();
$('#add-template').onclick = () => openTemplateForm();
// enableAllClientModels gives a freshly-created catalogue key access to every
// currently-available model and turns on the per-group "new models default" so
// future models in those groups are enabled too. Retired models keep whatever
// state they already had, matching the permissions dialog's Enable all action.
async function enableAllClientModels(client) {
  const data = await api(`/api/admin/client-keys/${client.id}/permissions`);
  const defaults = (data.groups || []).map(group => ({ kind: group.kind, group_id: group.id, enabled: true }));
  const permissions = (data.groups || []).flatMap(group => group.models.map(model => ({ kind: model.kind, model_id: model.id, enabled: model.available ? true : model.enabled })));
  await api(`/api/admin/client-keys/${client.id}/permissions`, { method: 'PUT', body: JSON.stringify({ defaults, permissions }) });
}
function renderPermissions() {
  const renderGroup = group => {
    const models = group.models.map(model => `<label class="permission-row ${model.available ? '' : 'retired'}" data-canonical="${h(model.canonical_model_id)}"><code>${h(model.canonical_model_id)}</code><input class="switch" type="checkbox" data-permission-kind="${h(model.kind)}" data-model-id="${h(model.id)}" ${model.enabled ? 'checked' : ''} aria-label="Enable ${h(model.canonical_model_id)}"></label>`).join('');
    const groupActions = group.models.length ? `<div class="permission-group-actions"><label class="toggle-label">New models default <input class="switch" type="checkbox" data-default-kind="${h(group.kind)}" data-group-id="${h(group.id)}" ${group.new_models_enabled ? 'checked' : ''}></label><div class="permission-bulk"><button class="btn btn-small btn-secondary" data-group-enable="${h(group.kind)}:${h(group.id)}" type="button">Enable all</button><button class="btn btn-small btn-secondary" data-group-disable="${h(group.kind)}:${h(group.id)}" type="button">Disable all</button></div></div>` : `<label class="toggle-label">New models default <input class="switch" type="checkbox" data-default-kind="${h(group.kind)}" data-group-id="${h(group.id)}" ${group.new_models_enabled ? 'checked' : ''}></label>`;
    const groupKey = `${group.kind}:${group.id}`;
    const collapsed = collapsedPermissionGroups.has(groupKey);
    const title = group.models.length ? `<div class="permission-group-title"><button class="permission-collapse" data-permission-collapse="${h(groupKey)}" aria-expanded="${collapsed ? 'false' : 'true'}" aria-label="Collapse ${h(group.name)}">${collapsed ? GROUP_ARROW.down : GROUP_ARROW.up}</button><h3>${h(group.name)} <span class="protocol">${h(group.kind)}</span></h3></div>` : `<h3>${h(group.name)} <span class="protocol">${h(group.kind)}</span></h3>`;
    return `<section class="permission-group"><header class="permission-group-head">${title}${groupActions}</header><div class="permission-list${collapsed ? ' permission-list-hidden' : ''}">${models || '<p class="meta-line">No models in this group.</p>'}</div></section>`;
  };
  const renderSection = kind => {
    const groups = state.permissionData.groups.filter(g => g.kind === kind);
    if (!groups.length) return '';
    const collapsed = collapsedPermissionSections.has(kind);
    const label = kind === 'real' ? 'Real models' : 'Virtual models';
    return `<section class="permission-section"><header class="permission-section-head"><button class="permission-collapse" data-permission-section="${h(kind)}" aria-expanded="${collapsed ? 'false' : 'true'}" aria-label="Collapse ${h(label)}">${collapsed ? GROUP_ARROW.down : GROUP_ARROW.up}</button><h3>${h(label)}</h3></header><div class="permission-section-body${collapsed ? ' permission-section-hidden' : ''}">${groups.map(renderGroup).join('')}</div></section>`;
  };
  $('#permission-groups').innerHTML = ['real', 'virtual'].map(renderSection).join('');
  // The search term controls visibility only; it must never mutate permissions.
  // These handlers update the in-memory state before any re-render so unsaved
  // toggles survive filtering. state.permissionData is the single source of truth.
  $$('[data-model-id]', $('#permission-groups')).forEach(input => input.addEventListener('change', () => {
    const model = state.permissionData.groups.flatMap(g => g.models).find(m => m.kind === input.dataset.permissionKind && m.id === input.dataset.modelId);
    if (model) model.enabled = input.checked;
  }));
  $$('[data-group-id]', $('#permission-groups')).forEach(input => input.addEventListener('change', () => {
    const group = state.permissionData.groups.find(g => g.kind === input.dataset.defaultKind && g.id === input.dataset.groupId);
    if (group) group.new_models_enabled = input.checked;
  }));
  $$('[data-group-enable]', $('#permission-groups')).forEach(btn => btn.addEventListener('click', () => bulkSetGroupPermissions(btn.dataset.groupEnable, true)));
  $$('[data-group-disable]', $('#permission-groups')).forEach(btn => btn.addEventListener('click', () => bulkSetGroupPermissions(btn.dataset.groupDisable, false)));
  $$('[data-permission-collapse]', $('#permission-groups')).forEach(btn => btn.addEventListener('click', () => togglePermissionGroup(btn.dataset.permissionCollapse)));
  $$('[data-permission-section]', $('#permission-groups')).forEach(btn => btn.addEventListener('click', () => togglePermissionSection(btn.dataset.permissionSection)));
  // Clicking anywhere on a section or group header toggles collapse, except
  // on the interactive controls inside (arrow, switch, Enable/Disable buttons).
  $$('.permission-section-head', $('#permission-groups')).forEach(head => head.addEventListener('click', (event) => {
    if (event.target.closest('button, input, label.toggle-label')) return;
    togglePermissionSection(head.querySelector('[data-permission-section]').dataset.permissionSection);
  }));
  $$('.permission-group-head', $('#permission-groups')).forEach(head => head.addEventListener('click', (event) => {
    if (event.target.closest('button, input, label.toggle-label')) return;
    const btn = head.querySelector('[data-permission-collapse]');
    if (btn) togglePermissionGroup(btn.dataset.permissionCollapse);
  }));
}
function togglePermissionSection(key) {
  if (collapsedPermissionSections.has(key)) collapsedPermissionSections.delete(key);
  else collapsedPermissionSections.add(key);
  const arrow = document.querySelector(`[data-permission-section="${key}"]`);
  const body = arrow.closest('.permission-section').querySelector('.permission-section-body');
  const collapsed = collapsedPermissionSections.has(key);
  body.classList.toggle('permission-section-hidden', collapsed);
  arrow.textContent = collapsed ? GROUP_ARROW.down : GROUP_ARROW.up;
  arrow.setAttribute('aria-expanded', String(!collapsed));
}
function togglePermissionGroup(key) {
  if (collapsedPermissionGroups.has(key)) collapsedPermissionGroups.delete(key);
  else collapsedPermissionGroups.add(key);
  const arrow = document.querySelector(`[data-permission-collapse="${key}"]`);
  const list = arrow.closest('.permission-group').querySelector('.permission-list');
  const collapsed = collapsedPermissionGroups.has(key);
  list.classList.toggle('permission-list-hidden', collapsed);
  arrow.textContent = collapsed ? GROUP_ARROW.down : GROUP_ARROW.up;
  arrow.setAttribute('aria-expanded', String(!collapsed));
}
function applyPermissionFilter(term) {
  const t = term.toLowerCase();
  $$('.permission-row', $('#permission-groups')).forEach(row => {
    row.hidden = t && !row.dataset.canonical.toLowerCase().includes(t);
  });
  // Hide a provider (group) row when the search matches none of its models,
  // mirroring the Models tab. Search only affects visibility, never permissions.
  $$('.permission-group', $('#permission-groups')).forEach(group => {
    const rows = $$('.permission-row', group);
    group.hidden = t && rows.every(row => row.hidden);
  });
  // Hide a section when the search matches none of its groups.
  $$('.permission-section', $('#permission-groups')).forEach(section => {
    const groups = $$('.permission-group', section);
    section.hidden = t && groups.every(group => group.hidden);
  });
}
$('#permission-search').addEventListener('input', event => applyPermissionFilter(event.target.value));
function bulkSetGroupPermissions(groupKey, enabled) {
  // A per-group bulk action targets only AVAILABLE models in that group
  // (retired/unavailable are preserved), ignoring the active search filter.
  // It mutates only the in-memory checkboxes; nothing touches new_models_enabled.
  const [kind, id] = groupKey.split(':');
  const group = state.permissionData.groups.find(g => g.kind === kind && g.id === id);
  if (!group) return;
  group.models.forEach(model => { if (model.available) model.enabled = enabled; });
  group.models.forEach(model => {
    const cb = document.querySelector(`[data-permission-kind="${model.kind}"][data-model-id="${model.id}"]`);
    if (cb) cb.checked = model.enabled;
  });
}
function bulkSetAllPermissions(enabled) {
  // A global bulk action targets only AVAILABLE models across every group
  // (retired/unavailable are preserved), regardless of the search filter. It
  // mutates only the in-memory checkboxes; nothing touches new_models_enabled.
  state.permissionData.groups.forEach(group => group.models.forEach(model => {
    if (model.available) model.enabled = enabled;
  }));
  state.permissionData.groups.forEach(group => group.models.forEach(model => {
    const cb = document.querySelector(`[data-permission-kind="${model.kind}"][data-model-id="${model.id}"]`);
    if (cb) cb.checked = model.enabled;
  }));
}
$('#enable-all-permissions').onclick = () => bulkSetAllPermissions(true);
$('#disable-all-permissions').onclick = () => bulkSetAllPermissions(false);
$('#close-permissions').onclick = $('#cancel-permissions').onclick = () => { permissionsSavedHook = null; $('#permissions-dialog').close(); };
$('#save-permissions').onclick = async () => {
  const button = $('#save-permissions'), target = permissionTarget;
  button.disabled = true;
  $('#permissions-error').textContent = '';
  try {
    const defaults = state.permissionData.groups.map(group => ({ kind: group.kind, group_id: group.id, enabled: group.new_models_enabled }));
    const permissions = state.permissionData.groups.flatMap(group => group.models.map(model => ({ kind: model.kind, model_id: model.id, enabled: model.enabled })));
    const clientURL = `/api/admin/client-keys/${target.id}`;
    if (target.kind === 'client' && target.selected) {
      await api(clientURL, { method: 'PATCH', body: JSON.stringify({ template_id: target.selected }) });
      flash('Client now uses the template.');
    } else {
      if (target.kind === 'client' && target.templateID) await api(clientURL, { method: 'PATCH', body: JSON.stringify({ template_id: '' }) });
      await api(permissionURL(target), { method: 'PUT', body: JSON.stringify({ defaults, permissions }) });
      flash(target.kind === 'template' ? 'Catalogue template saved.' : 'Client catalogue permissions saved.');
    }
    const hook = permissionsSavedHook; permissionsSavedHook = null;
    $('#permissions-dialog').close();
    await loadClients();
    if (target.kind === 'client' && $('#form-dialog').open) {
      const client = state.clients.find(item => item.id === target.id);
      const link = $('[data-open-catalogue]', $('#form-dialog'));
      if (client && link) link.textContent = `${catalogueLabel(client)} · Manage models`;
    }
    if ($('#templates-dialog').open) renderTemplates();
    if (hook) await hook();
  } catch (error) { $('#permissions-error').textContent = errorMessage(error); }
  finally { button.disabled = false; }
};

const ACTIVITY_PAGE_SIZE = 20;
const ATTEMPT_HYDRATE_CONCURRENCY = 4;

function activityNeedsAttempts(row) { return !row.attempts && !row.attemptsError && (row.attempt_rows > 1 || row.error_text || row.fallback_used); }

// errorClassSummary is the short, human-facing label for a failure class. It is
// the one-liner shown inside the red error box; the full class plus the
// provider's own message live behind the click-through in #error-dialog. Classes
// without an entry fall back to the raw identifier so nothing is ever hidden.
const ERROR_CLASS_SUMMARIES = {
  upstream_timeout: 'Upstream timed out',
  upstream_unreachable: 'Upstream unreachable',
  upstream_read_error: 'Upstream read failed',
  upstream_error: 'Upstream returned an error',
  upstream_stream_error: 'Upstream stream error',
  upstream_stream_incomplete: 'Upstream stream incomplete',
  upstream_stream_eof: 'Upstream stream ended early',
  upstream_response_too_large: 'Response too large',
  empty_response: 'Upstream returned no content',
  model_not_found: 'Model not found',
  model_unavailable: 'Model unavailable',
  virtual_model_unavailable: 'Virtual model unavailable',
  protocol_unavailable: 'Protocol not supported',
  context_limit_exceeded: 'Context window exceeded',
  reasoning_roundtrip_required: 'Reasoning history required',
  unsupported_feature: 'Unsupported feature',
  invalid_request: 'Request rejected',
  translation_error: 'Translation failed',
  database_error: 'Internal database error',
  provider_credentials_locked: 'Provider credentials locked',
  client_cancelled: 'Client cancelled',
  client_timeout: 'Client timed out',
  free_model_requires_keyless: 'Free model needs no key',
  free_tier_rejected: 'Free tier rejected',
  stream_time_limit: 'Stream time limit reached',
  account_suspended: 'Account suspended',
};
function errorClassSummary(cls) {
  if (!cls) return 'Request failed';
  if (ERROR_CLASS_SUMMARIES[cls]) return ERROR_CLASS_SUMMARIES[cls];
  const status = /^http_(\d{3})$/.exec(cls);
  return status ? `HTTP ${status[1]}` : cls;
}
// errorRouteLabel names the target an error is attached to. A request that
// never reached a target (model_not_found, protocol_unavailable, …) is labelled
// with the model the client asked for, which is the name the operator recogises.
function errorRouteLabel(provider, model, fallback) {
  if (provider) return model ? `${provider}/${model}` : provider;
  return fallback || 'router';
}
// Each view owns the details for its rendered nodes.
let errorDetailSeq = 0;
const errorScopes = new Map();
let activeErrorScope;
function createErrorScope(name) {
  const details = new Map();
  errorScopes.set(name, details);
  return {
    details,
    clear() { details.clear(); },
    run(render) {
      const previous = activeErrorScope;
      activeErrorScope = name;
      try { return render(); } finally { activeErrorScope = previous; }
    },
  };
}
const dialogErrors = createErrorScope('dialog');
const globalErrors = createErrorScope('global');
const liveErrors = createErrorScope('live');
function registerErrorDetail(detail) {
  const key = `${activeErrorScope}:${++errorDetailSeq}`;
  errorScopes.get(activeErrorScope).set(key, detail);
  return key;
}
function removeErrorDetails(container, details) {
  container.querySelectorAll('[data-error-key]').forEach(node => details.delete(node.dataset.errorKey));
}
// Captured message bodies are not in list rows (has_*_body flags only). A detail
// carrying {lazy: {row, want}} fetches them when it is opened.
const BODY_SECTIONS = { error: 'Provider error body', request: 'Client request body', response: 'Client response body' };
function lazyBodies(row, want) {
  const available = want.filter(kind => row[`has_${kind}_body`]);
  return available.length ? { row, want: available } : null;
}
function bodySections(bodies, want) {
  return want.filter(kind => bodies[`${kind}_body`] != null).map(kind => `${BODY_SECTIONS[kind]}:\n${bodies[`${kind}_body`]}${bodies[`${kind}_body_truncated`] ? '\n\n[truncated]' : ''}`);
}
// activityErrorBox renders a failure as the same red box the attempt rows use
// (model name + status, click for details). Every Activity error surface goes
// through here — a request-level failure, the mobile card footer, and a failed
// attempt-detail load — so no error is ever shown as bare red text.
function activityErrorBox({ route, status = 'failed', summary, detail, hover, extra = '' }) {
  const text = summary || detail?.body || 'Request failed';
  const title = hover ? ` title="${h(hover)}"` : '';
  const keyAttr = detail ? ` data-error-key="${registerErrorDetail(detail)}"` : '';
  return `<div class="activity-attempt attempt-failed activity-error-box"${keyAttr}${title}><span class="attempt-route"><code class="model-id" title="${h(route)}">${h(route)}</code><span class="attempt-error-summary">${h(text)}</span></span><span class="attempt-status">${h(status)}</span>${extra}</div>`;
}
// requestErrorDetail builds the click-through payload for a request-level
// failure from the Activity row itself (its attempts were never rendered as a
// red box, so the row is the only source of the message).
function requestErrorDetail(row) {
  const route = errorRouteLabel(row.resolved_provider, row.resolved_model, row.requested_model);
  const status = row.http_status ? `HTTP ${row.http_status}` : 'failed';
  const parts = [];
  parts.push(`Error: ${row.error_text}${row.error_message ? ` — ${row.error_message}` : ''}`);
  if (row.http_status) parts.push(`HTTP status: ${row.http_status}`);
  if (row.latency_ms) parts.push(`Latency: ${row.latency_ms} ms`);
  if (row.client_request_id) parts.push(`Request ID: ${row.client_request_id}`);
  return { title: `${route} · ${status}`, body: parts.join('\n\n'), lazy: lazyBodies(row, ['error', 'request', 'response']) };
}
// requestErrorHTML is the red box for a failed request whose attempt rows were
// not rendered, plus any request-level error the attempt rows cannot carry.
// It is rendered in the same region as the attempts so the fallback box
// disappears when the attempt details arrive.
function requestErrorHTML(row, kind) {
  if (!row.error_text) return '';
  const route = errorRouteLabel(row.resolved_provider, row.resolved_model, row.requested_model);
  const summary = errorClassSummary(row.error_text);
  const hover = [row.error_text, row.error_message, row.latency_ms ? `Latency: ${row.latency_ms} ms` : ''].filter(Boolean).join(' · ');
  return `<div class="attempt-sequence${kind === 'card' ? ' history-error' : ''}">${activityErrorBox({ route, summary, detail: requestErrorDetail(row), hover })}</div>`;
}

// activityDetailHTML is the shared "Resolved" cell / card-detail body. The full
// attempt list is rendered here once row.attempts has been backfilled, so both
// the table and the mobile card surface stay identical. Every failure renders as
// a red error box (never bare red text) with the full detail one click away.
function activityDetailHTML(row, kind) {
  const fixedAttempt = row.resolved_provider ? { provider: row.resolved_provider, model: row.resolved_model || '', failure_class: row.error_text, latency_ms: row.latency_ms, http_status: row.http_status, error_message: row.error_message, lazy: { row, want: ['error', 'request', 'response'] }, result: row.http_status >= 200 && row.http_status < 300 ? 'success' : 'failed' } : null;
  // A single failed attempt is already its own red box; anything else (fallback
  // chains, pre-attempt failures) renders the attempt rows plus a request-level
  // box so the request's own outcome is never dropped.
  const singleAttempt = !row.fallback_used && fixedAttempt && row.attempt_rows <= 1;
  const previewFallback = row.fallback_used && !row.attempts?.length && fixedAttempt?.result === 'success' &&
    (row.has_request_body || row.has_response_body);
  const resolved = (singleAttempt || previewFallback) ? `<div class="attempt-sequence">${activityAttemptDetails(fixedAttempt, previewFallback ? Math.max(0, (row.attempt_rows || 1) - 1) : 0, row.reasoning_stripped)}</div>` : '';
  const sequence = singleAttempt ? '' : attemptSequence(row);
  const hasFailedAttempt = row.attempts?.some(attempt => attempt.result === 'failed');
  const error = singleAttempt || hasFailedAttempt ? '' : requestErrorHTML(row, kind);
  const loadError = row.attemptsError ? `<div class="attempt-sequence">${activityErrorBox({ route: errorRouteLabel(row.resolved_provider, row.resolved_model, row.requested_model), status: 'details', summary: row.attemptsError, extra: `<button type="button" class="activity-retry" data-activity-retry="${h(row.id)}">Retry</button>` })}</div>` : '';
  const pending = activityNeedsAttempts(row) ? '<span class="activity-detail-pending" aria-hidden="true">…</span>' : '';
  return `${resolved}${sequence}${error}${loadError}${pending}`;
}
function resolvedActivity(row) { return activityDetailHTML(row, 'table'); }
function activityCardDetail(row) { return activityDetailHTML(row, 'card') + `<div class="history-meta">${rowCache(row)}</div>`; }

// createActivityFeed renders a window of rows immediately, backfills each row's
// attempt details as it scrolls into view (bounded concurrency), and loads
// older pages when the scroll container nears its end. No detail fetch blocks
// the render.
function createActivityFeed(options) {
  const state = options.state;
  state.rows = state.rows || [];
  state.offset = state.offset || 0;
  state.limit = state.limit || ACTIVITY_PAGE_SIZE;
  state.search = state.search || '';
  if (state.hasMore === undefined) state.hasMore = true;
  state.loading = false;
  state.appending = false;
  state.controller = null;
  state.hydrating = new Set();
  state.queued = new Set();
  state.queue = [];
  state.active = 0;
  let rowsIO = null;
  const scrollHosts = new Set();
  const feed = { state, reload: () => load(true), setSearch(value) { state.search = value; state.offset = 0; return load(true); }, loadMore, hydrate };
  const containers = () => (options.containers ? options.containers() : []);
  function observeRows() {
    if (rowsIO) rowsIO.disconnect();
    rowsIO = new IntersectionObserver(entries => {
      entries.forEach(entry => {
        if (!entry.isIntersecting) return;
        rowsIO.unobserve(entry.target);
        const row = state.rows.find(item => item.id === entry.target.dataset.activityRow);
        if (row) hydrate(row);
      });
    }, { rootMargin: '120px' });
    containers().forEach(container => { if (container) $$('[data-activity-row]', container).forEach(el => rowsIO.observe(el)); });
  }
  function onScroll(event) {
    const el = event.currentTarget === window ? document.scrollingElement : event.currentTarget;
    if (!el) return;
    if (el.scrollHeight - el.scrollTop - el.clientHeight > 160) return;
    if (options.scrollGuard && !options.scrollGuard(event.currentTarget)) return;
    loadMore();
  }
  function attachScrollLoading() {
    (options.scrollHosts ? options.scrollHosts() : []).forEach(host => {
      if (!host || scrollHosts.has(host)) return;
      scrollHosts.add(host);
      host.addEventListener('scroll', onScroll, { passive: true });
    });
  }
  function patch(row) {
    options.errors.run(() => {
      containers().forEach(container => {
        if (!container) return;
        $$('[data-activity-resolved]', container).forEach(el => {
          if (el.dataset.activityResolved !== row.id) return;
          removeErrorDetails(el, options.errors.details);
          el.innerHTML = el.dataset.activityDetailKind === 'card' ? activityCardDetail(row) : resolvedActivity(row);
        });
      });
    });
  }
  function hydrate(row) {
    if (!activityNeedsAttempts(row) || state.queued.has(row.id) || state.hydrating.has(row.id)) return;
    state.queued.add(row.id);
    state.queue.push(row);
    pump();
  }
  function pump() {
    while (state.active < ATTEMPT_HYDRATE_CONCURRENCY && state.queue.length) {
      const row = state.queue.shift();
      state.queued.delete(row.id);
      if (row.attempts || state.hydrating.has(row.id)) continue;
      state.hydrating.add(row.id);
      state.active += 1;
      const controller = state.controller;
      api(`/api/admin/activity/${encodeURIComponent(row.id)}/attempts`, { signal: controller?.signal })
        .then(result => { row.attempts = result.data || []; delete row.attemptsError; })
        .catch(error => { if (error.name !== 'AbortError') row.attemptsError = errorMessage(error, 'Could not load attempt details.'); })
        .finally(() => { state.hydrating.delete(row.id); state.active -= 1; if (controller === state.controller) patch(row); pump(); });
    }
  }
  function loadMore() { if (state.loading || state.appending || !state.hasMore) return; state.appending = true; load(false); }
  async function load(reset) {
    if (reset) {
      state.controller?.abort();
      state.controller = new AbortController();
      state.queue.length = 0;
      state.queued.clear();
      state.loading = true;
      state.appending = false;
      state.offset = 0;
      state.rows = [];
      options.render(state);
      observeRows();
      options.resetScroll();
    }
    const signal = state.controller?.signal;
    try {
      const result = await options.fetch(state.offset, state.limit, state.search, signal);
      const fetched = result.data || [];
      state.hasMore = fetched.length > state.limit;
      const page = fetched.slice(0, state.limit);
      state.rows = reset ? page : state.rows.concat(page);
      state.offset = state.rows.length;
      state.loading = false;
      state.appending = false;
      options.showError('');
      if (reset) options.render(state); else options.append(state, page);
      observeRows();
      attachScrollLoading();
    } catch (error) {
      if (error.name === 'AbortError') return;
      state.loading = false;
      state.appending = false;
      if (reset) { state.rows = []; options.render(state); observeRows(); }
      options.showError(errorMessage(error));
    }
  }
  containers().forEach(container => {
    if (!container) return;
    container.addEventListener('click', event => {
      const button = event.target.closest('[data-activity-retry]');
      if (!button) return;
      const row = state.rows.find(item => item.id === button.dataset.activityRetry);
      if (!row) return;
      delete row.attemptsError;
      patch(row);
      hydrate(row);
    });
  });
  return feed;
}

function updateActivityCount(state, selector) { $(selector).textContent = state.loading ? 'Loading…' : (state.rows.length ? `1–${state.rows.length}` : '0 results'); }
function activityTableRow(row, showClient) { return `<tr data-activity-row="${h(row.id)}"><td><span class="meta-line">${date(row.created_at)}</span></td>${showClient ? `<td><strong class="client-name">${h(row.client_name || '')}</strong></td>` : ''}<td>${requestIdentity(row)}</td><td data-activity-resolved="${h(row.id)}" data-activity-detail-kind="table">${resolvedActivity(row)}</td><td><span class="protocol">${h(row.protocol)}</span>${row.streaming ? '<span class="protocol">stream</span>' : ''}</td><td><span class="meta-line">${row.latency_ms} ms</span></td><td>${rowCache(row)}</td><td>${activityRequestID(row)}</td></tr>`; }

const activityState = { kind: '', client: null, modelID: '', modelName: '', rows: [], offset: 0, limit: ACTIVITY_PAGE_SIZE, search: '', hasMore: true, loading: false };
function resetActivityScroll() { $('.activity-table-shell', $('#activity-dialog')).scrollTop = 0; }
function activityFeedURL(kind, client, modelID, offset, limit, search) {
  const base = kind === 'client' ? `/api/admin/client-keys/${client.id}/activity` : kind === 'real' ? `/api/admin/models/${modelID}/activity` : `/api/admin/virtual-models/${modelID}/activity`;
  return `${base}?limit=${limit + 1}&offset=${offset}&search=${encodeURIComponent(search || '')}`;
}
function renderActivity(state) { return dialogErrors.run(() => renderActivityInner(state)); }
function renderActivityInner(state) { dialogErrors.clear(); const showClient = !state.client; $('#activity-client-head').hidden = !showClient; $('#activity-empty').hidden = state.loading || state.rows.length > 0; $('#activity-body').innerHTML = state.loading ? '<tr><td colspan="8"><span class="meta-line">Loading activity…</span></td></tr>' : state.rows.map(row => activityTableRow(row, showClient)).join(''); $('#activity-mobile-body').innerHTML = state.loading ? '<p class="meta-line">Loading activity…</p>' : state.rows.map(row => activityHistoryCard(row, showClient)).join(''); updateActivityCount(state, '#activity-count'); }
function appendActivity(state, page) { return dialogErrors.run(() => appendActivityInner(state, page)); }
function appendActivityInner(state, page) { const showClient = !state.client; const table = $('#activity-body'); const cards = $('#activity-mobile-body'); page.forEach(row => { table.insertAdjacentHTML('beforeend', activityTableRow(row, showClient)); cards.insertAdjacentHTML('beforeend', activityHistoryCard(row, showClient)); }); $('#activity-empty').hidden = state.rows.length > 0; updateActivityCount(state, '#activity-count'); }
const activityFeed = createActivityFeed({
  state: activityState,
  containers: () => [$('#activity-body'), $('#activity-mobile-body')],
  scrollHosts: () => [$('#activity-dialog .activity-table-shell'), $('#activity-mobile-body')],
  resetScroll: resetActivityScroll,
  showError: message => { $('#activity-error').textContent = message; },
  fetch: (offset, limit, search, signal) => api(activityFeedURL(activityState.kind, activityState.client, activityState.modelID, offset, limit, search), { signal }),
  errors: dialogErrors,
  render: renderActivity,
  append: appendActivity,
});
function loadActivity() { if (!activityState.kind) return Promise.resolve(); return activityFeed.reload(); }
async function openActivity(client) {
  activityState.kind = 'client'; activityState.client = client; activityState.modelID = ''; activityState.modelName = ''; activityState.offset = 0; activityState.search = '';
  $('#activity-search').value = '';
  $('#activity-title').textContent = `${client.name} activity`;
  $('#clear-activity').hidden = false;
  const toolbar = $('.activity-toolbar', $('#activity-dialog'));
  let info = $('#activity-client-info');
  if (!info) {
    info = document.createElement('div');
    info.id = 'activity-client-info';
    info.className = 'activity-client-info';
    toolbar.before(info);
  }
  info.innerHTML = `<span class="activity-client-fingerprint">sk-tr-••••••••.${h(client.fingerprint)}</span>  <span>Created ${date(client.created_at)}</span>${client.rotated_at ? `  <span>Rotated ${date(client.rotated_at)}</span>` : ''}`;
  $('#activity-dialog').showModal();
  resetActivityScroll();
  await loadActivity();
}
async function openModelActivity(model, kind) { activityState.kind = kind; activityState.client = null; activityState.modelID = model.id; activityState.modelName = model.canonical_model_id; activityState.offset = 0; activityState.search = ''; $('#activity-search').value = ''; $('#activity-title').textContent = `${model.canonical_model_id} activity`; $('#clear-activity').hidden = true; document.getElementById('activity-client-info')?.remove(); $('#activity-dialog').showModal(); resetActivityScroll(); await loadActivity(); }
function activityAttemptDetails(attempt, index, reasoningStripped = false) {
  const route = `${attempt.provider}/${attempt.model}`;
  const isCooldown = attempt.failure_class === 'cooldown';
  const isSkipped = attempt.result === 'skipped';
  const status = attempt.http_status ? `HTTP ${attempt.http_status}` : (isCooldown ? 'cooldown' : (h(attempt.request_error_text) || h(attempt.result)));
  let cls;
  if (attempt.result === 'success') cls = 'attempt-success';
  else if (attempt.result === 'failed') cls = 'attempt-failed';
  else if (isCooldown) cls = 'attempt-cooldown';
  else cls = 'attempt-neutral';
  let clickAttr = '';
  let hoverAttr = '';
  const lazy = attempt.lazy ? lazyBodies(attempt.lazy.row, attempt.lazy.want) : null;
  if (attempt.result === 'failed') {
    const parts = [];
    if (attempt.error_message) parts.push(attempt.error_message);
    if (attempt.failure_class) parts.push(`Resolver: ${attempt.failure_class}`);
    if (attempt.request_error_text) parts.push(`Request error: ${attempt.request_error_text}${attempt.request_error_message ? ` — ${attempt.request_error_message}` : ''}`);
    if (attempt.error_body) parts.push(`Provider error body:\n${attempt.error_body}${attempt.error_body_truncated ? '\n\n[truncated]' : ''}`);
    if (attempt.latency_ms) parts.push(`Latency: ${attempt.latency_ms} ms`);
    clickAttr = ` data-error-key="${registerErrorDetail({ title: `${route} · ${status}`, body: parts.join('\n\n') || (lazy ? '' : '(no error details)'), lazy })}"`;
    const hover = [attempt.error_message, attempt.latency_ms ? `Latency: ${attempt.latency_ms} ms` : ''].filter(Boolean).join(' · ');
    if (hover) hoverAttr = ` title="${h(hover)}"`;
  } else if (attempt.result === 'success' && lazy) {
    clickAttr = ` data-error-key="${registerErrorDetail({ title: `${route} · ${status}`, body: '', lazy })}"`;
  } else if (isCooldown) {
    clickAttr = ` data-error-key="${registerErrorDetail({ cooldown: { provider: attempt.provider, model: attempt.model, created_at: attempt.created_at }, title: `${route} · cooldown` })}"`;
    hoverAttr = ` title="${h('Cooldown — click for details')}"`;
  } else if (isSkipped) {
    const parts = [];
    if (attempt.error_message) parts.push(attempt.error_message);
    if (attempt.failure_class) parts.push(`Resolver: ${attempt.failure_class}`);
    if (attempt.latency_ms) parts.push(`Latency: ${attempt.latency_ms} ms`);
    clickAttr = ` data-error-key="${registerErrorDetail({ title: `${route} · skipped`, body: parts.join('\n\n') || 'The target was skipped before an upstream request was made.' })}"`;
    hoverAttr = ` title="${h('Skipped — click for details')}"`;
  }
  const warning = reasoningStripped ? `<button type="button" class="activity-reasoning-warning" aria-label="Reasoning history omitted" data-error-key="${registerErrorDetail({ title: 'Reasoning history omitted', body: 'Some earlier reasoning could not be translated into the provider’s format and was omitted. The conversation text and tool calls were preserved.' })}">!</button>` : '';
  return `<div class="activity-attempt ${cls}"${clickAttr}${hoverAttr}><span class="attempt-number">${String(index + 1).padStart(2, '0')}</span><span class="attempt-route"><code title="${h(route)}">${h(route)}</code></span><span class="attempt-status">${status}</span>${warning}</div>`;
}

// Full error text for failed attempts. The complete string lives here keyed by
// the data-error-key rendered above, and is shown in #error-dialog on click. The
// store is rebuilt on every activity render so keys never go stale.
let errorOpenToken = 0;
let cooldownTickId = null;
function clearCooldownTick() { if (cooldownTickId !== null) { clearInterval(cooldownTickId); cooldownTickId = null; } }
function fmtDuration(totalSeconds) { if (totalSeconds <= 0) return '0s'; const s = Math.floor(totalSeconds); const h = Math.floor(s / 3600), m = Math.floor((s % 3600) / 60), sec = s % 60; if (h > 0) return `${h}h ${m}m ${sec}s`; if (m > 0) return `${m}m ${sec}s`; return `${sec}s`; }
function openErrorDetail(key) { const detail = errorScopes.get(key.split(':', 1)[0])?.get(key); if (!detail) return; clearCooldownTick(); const openToken = ++errorOpenToken;
  const retryBodies = $('#retry-error-bodies');
  retryBodies.hidden = true;
  retryBodies.onclick = null;
  if (detail.cooldown) { const route = `${detail.cooldown.provider}/${detail.cooldown.model}`; $('#error-title').textContent = detail.title; $('#copy-error').hidden = !(window.isSecureContext && navigator.clipboard?.writeText); $('#clear-cooldown').hidden = false; $('#error-dialog').showModal();
  const bodyEl = $('#error-body'); $('#error-copy-state').textContent = '';
  bodyEl.textContent = 'Checking cooldown state…';
  const setBody = state => { if (openToken === errorOpenToken) bodyEl.textContent = state; };
  const renderCooling = cool => {
    const ago = cool.ago_seconds + ((Date.now() - cool.fetchedAt) / 1000);
    const rest = cool.restored_in_seconds - ((Date.now() - cool.fetchedAt) / 1000);
    if (rest <= 0) { clearCooldownTick(); renderExpired(); return; }
    const lines = [];
    if (cool.origin_error_class) lines.push(`Original error: ${cool.origin_error_class}${cool.origin_error_message ? ` — ${cool.origin_error_message}` : ''}`);
    if (cool.origin_request_id) lines.push(`Origin request: ${cool.origin_request_id}`);
    lines.push(`Started ${fmtDuration(ago)} ago (${date(cool.started_at)})`);
    lines.push(`Restores in ${fmtDuration(rest)}`);
    setBody(lines.join('\n\n'));
  };
  const renderExpired = () => {
    const lines = [];
    if (detail.cooldown.created_at) lines.push(`Skipped due to cooldown at ${date(detail.cooldown.created_at)}.`);
    lines.push('The cooldown window has since expired.');
    setBody(lines.join('\n\n'));
  };
  const loadStatus = async () => {
    try { const res = await api(`/api/admin/cooldown?provider=${encodeURIComponent(detail.cooldown.provider)}&model=${encodeURIComponent(detail.cooldown.model)}`); if (openToken !== errorOpenToken) return; const cool = { ...res, fetchedAt: Date.now() }; if (cool.cooling) { renderCooling(cool); clearCooldownTick(); cooldownTickId = setInterval(() => renderCooling(cool), 1000); } else { renderExpired(); } } catch (error) { setBody('Could not load cooldown state: ' + errorMessage(error)); }
  };
  $('#clear-cooldown').onclick = async () => { const button = $('#clear-cooldown'); button.disabled = true; try { await api(`/api/admin/cooldown?provider=${encodeURIComponent(detail.cooldown.provider)}&model=${encodeURIComponent(detail.cooldown.model)}`, { method: 'DELETE' }); clearCooldownTick(); renderExpired(); } catch (error) { setBody('Could not clear cooldown: ' + errorMessage(error)); } finally { button.disabled = false; } };
  loadStatus();
  return; }
  const lazy = detail.lazy;
  const body = $('#error-body');
  const compose = extra => [detail.body, ...extra].filter(Boolean).join('\n\n');
  $('#error-title').textContent = detail.title;
  body.textContent = lazy?.row.bodies ? compose(bodySections(lazy.row.bodies, lazy.want)) : detail.body;
  $('#error-copy-state').textContent = '';
  $('#copy-error').hidden = !(window.isSecureContext && navigator.clipboard?.writeText);
  $('#clear-cooldown').hidden = true;
  $('#error-dialog').showModal();
  if (!lazy || lazy.row.bodies) return;

  async function loadBodies() {
    retryBodies.hidden = true;
    body.textContent = compose(['Loading message bodies…']);
    try {
      const bodies = await api(`/api/admin/activity/${encodeURIComponent(lazy.row.id)}/bodies`);
      lazy.row.bodies = bodies;
      if (openToken === errorOpenToken) body.textContent = compose(bodySections(bodies, lazy.want));
    } catch (error) {
      if (openToken !== errorOpenToken) return;
      body.textContent = compose([`Could not load message bodies: ${errorMessage(error)}`]);
      retryBodies.hidden = false;
    }
  }
  retryBodies.onclick = loadBodies;
  loadBodies();
}
document.addEventListener('click', event => { const target = event.target.closest('[data-error-key]'); if (target) openErrorDetail(target.dataset.errorKey); });
$('#copy-error').onclick = async () => { const text = $('#error-body').textContent; const state = $('#error-copy-state'); if (!(window.isSecureContext && navigator.clipboard?.writeText)) return; try { await navigator.clipboard.writeText(text); state.textContent = 'Copied to clipboard.'; } catch { state.textContent = 'Clipboard copy was denied — select the text and press Ctrl/Cmd+C.'; } };
$('#close-error').onclick = $('#done-error').onclick = () => $('#error-dialog').close();
$('#error-dialog').addEventListener('close', () => {
  if ($('#error-dialog').open) return;
  errorOpenToken++;
  clearCooldownTick();
  $('#error-body').textContent = '';
  $('#retry-error-bodies').onclick = null;
});
function attemptSequence(row) {
  if (!row.attempts?.length) return '';
  const lastFailed = row.attempts.map(attempt => attempt.result).lastIndexOf('failed');
  const entries = row.attempts.map((attempt, index) => {
    const finalFailure = index === lastFailed && row.error_text;
    const want = attempt.result === 'success' ? ['request', 'response'] : [];
    if (index === 0 && attempt.result !== 'success') want.push('request');
    if (finalFailure) want.push('response');
    return activityAttemptDetails({
      ...attempt,
      ...(finalFailure ? { request_error_text: errorClassSummary(row.error_text), request_error_message: row.error_message } : {}),
      lazy: { row, want },
    }, index, row.reasoning_stripped && index === row.attempts.length - 1);
  });
  return `<div class="attempt-sequence">${entries.join('')}</div>`;
}
 function requestIdentity(row) { const requestedModel = h(row.requested_model); const requestedTitle = h(row.requested_model); if (row.exposed_model && row.exposed_model !== row.requested_model) { return `<code class="model-id activity-requested-model" title="${requestedTitle}">${requestedModel}</code><br><span class="meta-line activity-exposed-model" title="${h(row.exposed_model)}">map &gt; ${h(row.exposed_model)}</span>`; } return `<code class="model-id activity-requested-model" title="${requestedTitle}">${requestedModel}</code>`; }
function activityRequestID(row) { const id = row.client_request_id || ''; const short = id.length > 8 ? `${id.slice(0, 8)}…` : id; const copyable = id && (window.isSecureContext && navigator.clipboard?.writeText); const attrs = copyable ? ` data-copy-request-id="${h(id)}" role="button" tabindex="0" aria-label="Copy request ID ${h(id)}"` : ''; return `<code class="model-id activity-request-id"${attrs} title="${h(id)}">${h(short)}</code>`; }
async function copyRequestID(button) { const id = button.dataset.copyRequestId; if (!id) return; if (!(window.isSecureContext && navigator.clipboard?.writeText)) return; try { await navigator.clipboard.writeText(id); const original = button.textContent; button.classList.add('copied'); button.textContent = 'Copied'; setTimeout(() => { button.classList.remove('copied'); button.textContent = original; }, 1200); } catch { const range = document.createRange(); range.selectNodeContents(button); const selection = window.getSelection(); selection.removeAllRanges(); selection.addRange(range); button.title = 'Press Ctrl/Cmd+C to copy'; } }
document.addEventListener('click', event => { const target = event.target.closest('[data-copy-request-id]'); if (target) copyRequestID(target); });
document.addEventListener('keydown', event => { if (event.key !== 'Enter' && event.key !== ' ') return; const target = event.target.closest('[data-copy-request-id]'); if (!target) return; event.preventDefault(); copyRequestID(target); });
function activityHistoryCard(row, showClient = true) {
  const status = row.http_status >= 200 && row.http_status < 300 ? 'Succeeded' : `HTTP ${row.http_status || 'error'}`;
  const statusClass = row.http_status >= 200 && row.http_status < 300 ? 'history-success' : 'history-failure';
  const resolved = row.resolved_provider && row.resolved_model ? `${row.resolved_provider}/${row.resolved_model}` : 'No resolved target';
  // Shared detail renderer below includes the request's accounting.
   return `<article class="history-card" data-activity-row="${h(row.id)}"><div class="history-card-head"><span class="history-status ${statusClass}">${h(status)}</span><time>${h(date(row.created_at))}</time></div>${showClient ? `<strong class="history-client">${h(row.client_name || '')}</strong>` : ''}<div class="history-route"><code>${h(row.requested_model)}</code>${row.exposed_model && row.exposed_model !== row.requested_model ? `<small>map → ${h(row.exposed_model)}</small>` : ''}</div><div class="history-resolution"><span>Resolved</span><strong>${h(resolved)}</strong></div><div class="history-meta"><span>${h(row.protocol)}${row.streaming ? ' · stream' : ''}</span><span>${h(row.latency_ms)} ms</span><span>${row.fallback_used ? 'Fallback' : 'Direct'}</span></div><div data-activity-resolved="${h(row.id)}" data-activity-detail-kind="card">${activityCardDetail(row)}</div><div class="history-footer"><span>${activityRequestID(row)}</span></div></article>`;
}
 filterInput('#activity-search', value => { activityFeed.setSearch(value); });
$('#close-activity').onclick = $('#done-activity').onclick = () => $('#activity-dialog').close();
// exportTarget captures which activity feed the export dialog is acting on. It
// is set when the dialog opens (per-client/model dialog, or the global card)
// and read by triggerActivityExport to pick the endpoint and search term.
let exportTarget = { kind: '', client: null, modelID: '', search: '' };
function openExportDialog(target) {
  exportTarget = target;
  $('#export-range-error').textContent = '';
  $('#export-from').value = '';
  $('#export-to').value = '';
  $('#export-dialog').showModal();
}
function triggerActivityExport(params) {
  const base = exportTarget.kind === 'client' ? `/api/admin/client-keys/${exportTarget.client.id}/activity/export` : exportTarget.kind === 'real' ? `/api/admin/models/${exportTarget.modelID}/activity/export` : exportTarget.kind === 'virtual' ? `/api/admin/virtual-models/${exportTarget.modelID}/activity/export` : '/api/admin/activity/export';
  const query = new URLSearchParams(params);
  query.set('search', exportTarget.search || '');
  const a = document.createElement('a');
  a.href = `${base}?${query.toString()}`;
  a.download = '';
  document.body.appendChild(a);
  a.click();
  a.remove();
  $('#export-dialog').close();
}
$('#export-activity').onclick = () => openExportDialog({ kind: activityState.kind, client: activityState.client, modelID: activityState.modelID, search: activityState.search });
$('#export-global-activity').onclick = () => openExportDialog({ kind: '', client: null, modelID: '', search: globalActivityState.search });
$('#clear-activity').onclick = async () => {
  if (activityState.kind !== 'client' || !activityState.client) return;
  if (!await confirmAction({ title: `Clear ${activityState.client.name} activity?`, copy: 'All recorded Activity for this client, including any captured message bodies, will be permanently deleted.', action: 'Clear activity' })) return;
  const button = $('#clear-activity'); button.disabled = true; $('#activity-error').textContent = '';
  try {
    await api(`/api/admin/client-keys/${activityState.client.id}/activity`, { method: 'DELETE' });
    activityState.offset = 0;
    flash('Client activity cleared.');
    await loadActivity();
  } catch (error) { $('#activity-error').textContent = errorMessage(error); }
  finally { button.disabled = false; }
};
$('#close-export').onclick = () => $('#export-dialog').close();
$$('[data-export-period]', $('#export-dialog')).forEach(button => button.onclick = () => triggerActivityExport({ period: button.dataset.exportPeriod }));
// Custom range: the admin picks local calendar days; the browser converts them
// to RFC3339 instants (local midnight start, exclusive local midnight of the
// day after the end) so the bounds line up with the Activity "When" column.
$('#export-custom').onclick = () => {
  const error = $('#export-range-error');
  error.textContent = '';
  const parseDay = value => { const [y, m, d] = value.split('-').map(Number); return new Date(y, m - 1, d); };
  const fromValue = $('#export-from').value;
  const toValue = $('#export-to').value;
  if (!fromValue && !toValue) { error.textContent = 'Choose a start date, an end date, or both.'; return; }
  const params = {};
  if (fromValue) params.from = parseDay(fromValue).toISOString();
  if (toValue) { const end = parseDay(toValue); end.setDate(end.getDate() + 1); params.to = end.toISOString(); }
  if (params.from && params.to && params.from >= params.to) { error.textContent = 'Start date must be before end date.'; return; }
  triggerActivityExport(params);
};

// Global activity is a read-only section in the Settings view, distinct from
// the per-client Activity dialog. It shows metadata across all client keys and
// renders rows through the same helpers as the dialog (activityTableRow(),
// resolvedActivity(), requestIdentity(), rowCache(), background attempt
// hydration) so fallbacks appear identically — the extra Client column is the
// only difference.
const globalActivityState = { rows: [], offset: 0, limit: ACTIVITY_PAGE_SIZE, search: '', hasMore: true, loading: false };
function renderGlobalActivity(state) { return globalErrors.run(() => renderGlobalActivityInner(state)); }
function renderGlobalActivityInner(state) { globalErrors.clear(); $('#global-activity-empty').hidden = state.loading || state.rows.length > 0; $('#global-activity-empty-mobile').hidden = state.loading || state.rows.length > 0; $('#global-activity-body').innerHTML = state.loading ? '<tr><td colspan="8"><span class="meta-line">Loading activity…</span></td></tr>' : state.rows.map(row => activityTableRow(row, true)).join(''); $('#global-activity-cards').innerHTML = state.loading ? '<p class="meta-line">Loading activity…</p>' : state.rows.map(row => activityHistoryCard(row, true)).join(''); updateActivityCount(state, '#global-activity-count'); }
function appendGlobalActivity(state, page) { return globalErrors.run(() => appendGlobalActivityInner(state, page)); }
function appendGlobalActivityInner(state, page) { const table = $('#global-activity-body'); const cards = $('#global-activity-cards'); page.forEach(row => { table.insertAdjacentHTML('beforeend', activityTableRow(row, true)); cards.insertAdjacentHTML('beforeend', activityHistoryCard(row, true)); }); $('#global-activity-empty').hidden = state.rows.length > 0; $('#global-activity-empty-mobile').hidden = state.rows.length > 0; updateActivityCount(state, '#global-activity-count'); }
const globalActivityFeed = createActivityFeed({
  state: globalActivityState,
  containers: () => [$('#global-activity-body'), $('#global-activity-cards')],
  scrollHosts: () => [$('#global-activity-body').closest('.activity-table-shell'), window],
  scrollGuard: host => {
    const shell = $('#global-activity-body').closest('.activity-table-shell');
    const shellVisible = !!shell && shell.clientHeight > 0;
    return host === window ? !shellVisible : shellVisible;
  },
  resetScroll: () => { const shell = $('#global-activity-body').closest('.activity-table-shell'); if (shell) shell.scrollTop = 0; },
  showError: message => { $('#global-activity-error').textContent = message; },
  fetch: (offset, limit, search, signal) => api(`/api/admin/activity?limit=${limit + 1}&offset=${offset}&search=${encodeURIComponent(search || '')}`, { signal }),
  errors: globalErrors,
  render: renderGlobalActivity,
  append: appendGlobalActivity,
});
function loadGlobalActivity() { return globalActivityFeed.reload(); }
filterInput('#global-activity-search', value => { globalActivityFeed.setSearch(value); });



let authHeaderDirty = false;
let authHeaderClear = false;
let activityStorageBusy = false;
let lastActivityCalculatedAt = '';
const activityStoragePath = '/api/admin/activity/storage';
const activityStorageActions = {
  total: {
    action: 'Clear all Activity',
    copy: 'Permanently delete recorded requests, attempts, and captured bodies for all clients. Usage charts based on this history will reset.',
    done: 'Activity cleared.',
  },
  errors: {
    action: 'Clear detailed error bodies',
    copy: 'Permanently delete failed request bodies and upstream error bodies, including fallback attempts. Request and attempt history stays available.',
    done: 'Detailed error bodies cleared.',
  },
  messages: {
    action: 'Clear message bodies',
    copy: 'Permanently delete non-error request bodies and all client response bodies. Failed request bodies are cleared under Detailed error logging.',
    done: 'Message bodies cleared.',
  },
};

function formatActivityBytes(bytes) {
  for (const unit of ['B', 'KiB', 'MiB', 'GiB', 'TiB']) {
    if (bytes < 1024 || unit === 'TiB') {
      return `${bytes.toLocaleString(undefined, { maximumFractionDigits: 1 })} ${unit}`;
    }
    bytes /= 1024;
  }
}

// relativeActivityAge renders a snapshot timestamp as coarse, glanceable age.
// Storage figures are cached and refreshed on a slow cadence, so an exact
// clock time would overstate their precision.
function relativeActivityAge(calculatedAt) {
  const then = Date.parse(calculatedAt);
  if (!Number.isFinite(then)) return 'earlier';
  const seconds = Math.max(0, Math.round((Date.now() - then) / 1000));
  if (seconds < 30) return 'just now';
  if (seconds < 90) return 'a minute ago';
  const minutes = Math.round(seconds / 60);
  if (minutes < 60) return `${minutes} minutes ago`;
  const hours = Math.round(minutes / 60);
  return hours < 24 ? `${hours} ${hours === 1 ? 'hour' : 'hours'} ago` : 'more than a day ago';
}

// activityStorageStatus names when the shown figures were measured, and says so
// when a fresh measurement is still running behind them. The pending form omits
// the "Updated" prefix: the figures on screen are stale by definition, and the
// age is what the reader wants while waiting.
function activityStorageStatus(calculatedAt, pending) {
  if (!calculatedAt) return pending ? 'Updating…' : '';
  const age = relativeActivityAge(calculatedAt);
  return pending ? `${age} · Updating…` : `Updated ${age}`;
}

// paintActivityStorage applies one storage snapshot to the Settings readouts.
function paintActivityStorage(sizes) {
  const bytes = {
    total: sizes.total_bytes,
    errors: sizes.error_body_bytes,
    messages: sizes.message_body_bytes,
    other: sizes.other_bytes,
  };
  $$('[data-clear-logs]').forEach(button => {
    const kind = button.dataset.clearLogs;
    button.disabled = kind === 'total' ? !sizes.has_activity : bytes[kind] === 0;
  });
  Object.entries(bytes).forEach(([kind, value]) => {
    const target = $(`[data-log-size="${kind}"]`);
    // other_bytes is local-only; hosted payloads omit it.
    if (target && typeof value === 'number') target.textContent = formatActivityBytes(value);
  });
}

function setActivityStoragePending(pending) {
  const spinner = $('.log-storage-spinner');
  if (spinner) spinner.hidden = !pending;
}

async function refreshActivityStorage(category) {
  if (runtimeMode === 'hosted' || activityStorageBusy) return;
  activityStorageBusy = true;
  const buttons = $$('[data-clear-logs]');
  const errorBox = $('#activity-storage-error');
  const status = $('#activity-storage-status');
  errorBox.textContent = '';
  buttons.forEach(button => button.disabled = true);
  try {
    if (category) {
      try {
        await api(`${activityStoragePath}/${category}`, { method: 'DELETE' });
        flash(activityStorageActions[category].done);
      } catch (error) {
        errorBox.textContent = errorMessage(error);
      }
    } else {
      // Paint whatever the server already calculated so the panel is populated
      // immediately; measuring the databases is the slow part, so it continues
      // in the background instead of holding the readouts at "Loading…".
      // A 204 (nothing measured yet) comes back from api() as null.
      const cached = await api(`${activityStoragePath}?cached=1`);
      if (cached) {
        paintActivityStorage(cached);
        lastActivityCalculatedAt = cached.calculated_at;
        if (status) status.textContent = activityStorageStatus(cached.calculated_at, true);
      }
    }
    setActivityStoragePending(true);
    const sizes = await api(activityStoragePath);
    paintActivityStorage(sizes);
    lastActivityCalculatedAt = sizes.calculated_at;
    if (status) status.textContent = activityStorageStatus(sizes.calculated_at, false);
  } catch (error) {
    if (!errorBox.textContent) errorBox.textContent = errorMessage(error);
    // Keep the cached snapshot and its age: those figures are stale, not wrong,
    // and blanking them would leave the panel looking broken after one failure.
    if (status) status.textContent = activityStorageStatus(lastActivityCalculatedAt, false);
    if (!$$('[data-log-size]').some(size => size.textContent !== 'Loading…')) {
      $$('[data-log-size]').forEach(size => size.textContent = 'Unavailable');
    }
  } finally {
    setActivityStoragePending(false);
    activityStorageBusy = false;
  }
}

$$('[data-clear-logs]').forEach(button => button.addEventListener('click', async () => {
  const category = button.dataset.clearLogs;
  const { action, copy } = activityStorageActions[category];
  if (await confirmAction({ title: `${action}?`, copy: `${copy} Logging preferences stay in effect.`, action })) {
    await refreshActivityStorage(category);
  }
}));

async function loadSettings() {
  $('#backup-card').hidden = runtimeMode === 'hosted';
  const token = ++state.loadToken;
  const settings = await api('/api/admin/settings');
  if (token !== state.loadToken) return;
  $('[name="default_logging_enabled"]', $('#settings-form')).checked = settings.default_logging_enabled; $('[name="log_error_bodies"]', $('#settings-form')).checked = settings.log_error_bodies; $('[name="log_all_bodies"]', $('#settings-form')).checked = settings.log_all_bodies; $('[name="default_retention_days"]', $('#settings-form')).value = settings.default_retention_days; $('[name="fallback_timeout_seconds"]', $('#fallback-form')).value = settings.fallback_timeout_seconds; $('[name="fallback_cooldown_seconds"]', $('#fallback-form')).value = settings.fallback_cooldown_seconds; const nf = $('#notifications-form'); $('[name="notifications_enabled"]', nf).checked = settings.notifications_enabled; $('[name="notifications_webhook_url"]', nf).value = settings.notifications_webhook_url || ''; $('[name="notifications_event_fallback"]', nf).checked = settings.notifications_event_fallback; $('[name="notifications_event_all_failed"]', nf).checked = settings.notifications_event_all_failed; $('[name="notifications_event_client_key_created"]', nf).checked = settings.notifications_event_client_key_created; $('[name="notifications_event_client_key_deleted"]', nf).checked = settings.notifications_event_client_key_deleted; $('[name="notifications_event_admin_login"]', nf).checked = settings.notifications_event_admin_login; const cooldownInput = $('[name="notifications_cooldown_seconds"]', nf); cooldownInput.value = settings.notifications_cooldown_seconds; const authInput = $('[name="notifications_auth_header"]', nf); authInput.value = ''; authInput.placeholder = settings.notifications_auth_header_set ? '•••••••• (set — leave blank to keep)' : 'Optional, e.g. Bearer <token>'; $('#notifications-auth-note').textContent = settings.notifications_auth_header_set ? 'An Authorization header is configured. Leave blank to keep it; type a new value to replace it.' : ''; $('#clear-notifications-auth').hidden = !settings.notifications_auth_header_set; authHeaderDirty = false; authHeaderClear = false;
}
async function saveSettings() { const settingsForm = $('#settings-form'), fallbackForm = $('#fallback-form'), notificationsForm = $('#notifications-form'); if (!settingsForm.reportValidity() || !fallbackForm.reportValidity() || !notificationsForm.reportValidity()) return; const settingsValues = new FormData(settingsForm), fallbackValues = new FormData(fallbackForm), notificationsValues = new FormData(notificationsForm); const buttons = [$('#save-settings-bottom')]; buttons.forEach(b => b.disabled = true); $('#settings-error').textContent = ''; $('#fallback-error').textContent = ''; $('#notifications-error').textContent = '';   const body = { default_logging_enabled: settingsValues.get('default_logging_enabled') === 'on', default_retention_days: Number(settingsValues.get('default_retention_days')), log_error_bodies: settingsValues.get('log_error_bodies') === 'on', log_all_bodies: settingsValues.get('log_all_bodies') === 'on', fallback_timeout_seconds: Number(fallbackValues.get('fallback_timeout_seconds')), fallback_cooldown_seconds: Number(fallbackValues.get('fallback_cooldown_seconds')), notifications_enabled: notificationsValues.get('notifications_enabled') === 'on', notifications_webhook_url: notificationsValues.get('notifications_webhook_url') || '', notifications_event_fallback: notificationsValues.get('notifications_event_fallback') === 'on', notifications_event_all_failed: notificationsValues.get('notifications_event_all_failed') === 'on', notifications_event_client_key_created: notificationsValues.get('notifications_event_client_key_created') === 'on', notifications_event_client_key_deleted: notificationsValues.get('notifications_event_client_key_deleted') === 'on', notifications_cooldown_seconds: Number(notificationsValues.get('notifications_cooldown_seconds')) }; if (runtimeMode !== 'hosted') { body.notifications_event_admin_login = notificationsValues.get('notifications_event_admin_login') === 'on'; } if (authHeaderDirty) body.notifications_auth_header = notificationsValues.get('notifications_auth_header') || ''; if (authHeaderClear) body.notifications_auth_header = ''; try { await api('/api/admin/settings', { method: 'PUT', body: JSON.stringify(body) }); authHeaderDirty = false; authHeaderClear = false; flash('Settings saved.'); await loadSettings(); } catch (error) { const message = errorMessage(error); $('#settings-error').textContent = message; $('#fallback-error').textContent = message; $('#notifications-error').textContent = message; } finally { buttons.forEach(b => b.disabled = false); } }
$('#save-settings-bottom').addEventListener('click', saveSettings);
$('[name="log_error_bodies"]', $('#settings-form')).addEventListener('change', async event => { try { await api('/api/admin/settings', { method: 'PUT', body: JSON.stringify({ log_error_bodies: event.target.checked }) }); flash(event.target.checked ? 'Detailed error logging enabled.' : 'Detailed error logging disabled.'); } catch (error) { event.target.checked = !event.target.checked; $('#settings-error').textContent = errorMessage(error); } });
$('[name="log_all_bodies"]', $('#settings-form')).addEventListener('change', async event => { try { await api('/api/admin/settings', { method: 'PUT', body: JSON.stringify({ log_all_bodies: event.target.checked }) }); flash(event.target.checked ? 'All message body logging enabled.' : 'All message body logging disabled.'); } catch (error) { event.target.checked = !event.target.checked; $('#settings-error').textContent = errorMessage(error); } });
$('[name="notifications_auth_header"]', $('#notifications-form')).addEventListener('input', () => { authHeaderDirty = true; authHeaderClear = false; });
$('#clear-notifications-auth').addEventListener('click', async () => { const button = $('#clear-notifications-auth'); button.disabled = true; $('#notifications-error').textContent = ''; try { await api('/api/admin/settings', { method: 'PUT', body: JSON.stringify({ notifications_auth_header: '' }) }); authHeaderClear = false; authHeaderDirty = false; $('[name="notifications_auth_header"]', $('#notifications-form')).value = ''; $('#notifications-auth-note').textContent = 'Authorization header cleared.'; $('#clear-notifications-auth').hidden = true; } catch (error) { $('#notifications-error').textContent = errorMessage(error); } finally { button.disabled = false; } });
$('#send-test-notification').addEventListener('click', async () => { const button = $('#send-test-notification'); button.disabled = true; $('#notifications-error').textContent = ''; try { const nf = $('#notifications-form'); const body = { notifications_webhook_url: $('[name="notifications_webhook_url"]', nf).value || '' }; if (authHeaderDirty) body.notifications_auth_header = $('[name="notifications_auth_header"]', nf).value || ''; if (authHeaderClear) body.notifications_auth_header = ''; await api('/api/admin/settings', { method: 'PUT', body: JSON.stringify(body) }); authHeaderDirty = false; authHeaderClear = false; await api('/api/admin/notifications/test', { method: 'POST' }); flash('Test notification delivered.'); } catch (error) { $('#notifications-error').textContent = errorMessage(error); } finally { button.disabled = false; } });
// === MANAGEMENT API TOKENS (local mode) ===
// API tokens address the same REST API the dashboard uses, with per-area
// ceilings: read ⊂ write ⊂ delete. The grid decides which tiers are offered
// per area; the server enforces the ceiling on every request. Token lifecycle
// is browser-only — a token can never mint or edit another token.
const MANAGEMENT_API_AREAS = [
  { key: 'providers', label: 'Providers' },
  { key: 'virtual', label: 'Virtual models' },
  { key: 'client_keys', label: 'Client keys' },
  { key: 'settings', label: 'Settings' },
  { key: 'monitoring', label: 'Monitoring' },
];
const MANAGEMENT_API_TIERS = [
  { key: 'read', level: 1 },
  { key: 'write', level: 2 },
  { key: 'delete', level: 3 },
];
// Settings has no delete operation; Monitoring has no write. A tier that has
// no routes is rendered disabled rather than silently grantable.
const MANAGEMENT_API_AREA_TIERS = { providers: [1, 2, 3], virtual: [1, 2, 3], client_keys: [1, 2, 3], settings: [1, 2], monitoring: [1, 3] };
let managementTokens = [];
let managementScopeReader = null;

function managementScopeGrid(scopes = {}) {
  return `<div class="scope-grid" data-scope-grid>${MANAGEMENT_API_AREAS.map(area => `<div class="scope-row" data-scope-area="${area.key}"><span class="scope-area-label">${h(area.label)}</span><div class="scope-tiers">${MANAGEMENT_API_TIERS.map(tier => { const offered = MANAGEMENT_API_AREA_TIERS[area.key].includes(tier.level) && !(runtimeMode === 'hosted' && tier.level > 2); return `<button type="button" class="scope-tier" data-scope-tier="${tier.level}" aria-pressed="false"${offered ? '' : ' disabled'}>${tier.key}</button>`; }).join('')}</div></div>`).join('')}</div>`;
}

// wireManagementScopeGrid paints the escalating toggles: clicking a tier sets
// that area's ceiling (all lower tiers light), and clicking the active ceiling
// drops it one tier. It returns a reader for the granted set.
function wireManagementScopeGrid(form, scopes = {}) {
  const grid = $('[data-scope-grid]', form);
  const ceilings = {};
  Object.entries(scopes || {}).forEach(([area, level]) => { if (Number(level) > 0) ceilings[area] = Number(level); });
  const paint = () => { $$('.scope-row', grid).forEach(row => { const ceiling = ceilings[row.dataset.scopeArea] || 0; $$('.scope-tier', row).forEach(btn => { const on = ceiling >= Number(btn.dataset.scopeTier); btn.classList.toggle('active', on); btn.setAttribute('aria-pressed', String(on)); }); }); };
  grid.addEventListener('click', event => {
    const btn = event.target.closest('.scope-tier');
    if (!btn || btn.disabled) return;
    event.preventDefault();
    const area = btn.closest('.scope-row').dataset.scopeArea;
    const level = Number(btn.dataset.scopeTier);
    const current = ceilings[area] || 0;
    ceilings[area] = current === level ? Math.max(0, current - 1) : level;
    paint();
  });
  paint();
  return () => Object.fromEntries(Object.entries(ceilings).filter(([, level]) => level > 0));
}

function managementScopeBadges(scopes) {
  const parts = MANAGEMENT_API_AREAS.filter(area => (scopes?.[area.key] || 0) > 0).map(area => `${area.label} · ${MANAGEMENT_API_TIERS[scopes[area.key] - 1].key}`);
  return parts.length ? parts.map(part => `<span class="scope-chip">${h(part)}</span>`).join('') : '<span class="meta-line">No access</span>';
}

function managementExpiryFromForm(form) {
  const choice = form.elements.token_expiry.value;
  if (choice === 'custom') { const date = form.elements.token_expiry_custom.value; return date ? `${date}T00:00:00Z` : ''; }
  if (!choice) return '';
  return new Date(Date.now() + Number(choice) * 86400000).toISOString();
}

function managementExpiryField(expiresAt, isEdit = false) {
  const custom = !!expiresAt;
  // Hosted defaults new tokens to 30 days; "Never" stays available.
  const choices = [['', 'Never'], ['30', '30 days'], ['90', '90 days'], ['365', '365 days'], ['custom', 'Custom date…']];
  const selected = custom ? 'custom' : (runtimeMode === 'hosted' && !isEdit ? '30' : '');
  const options = choices.map(([value, label]) => `<option value="${value}"${value === selected ? ' selected' : ''}>${label}</option>`).join('');
  return `<label>Expiry <select name="token_expiry">${options}</select></label><label id="token-expiry-custom-row"${custom ? '' : ' hidden'}>Custom expiry <input autocomplete="off" type="date" name="token_expiry_custom" value="${h(custom ? expiresAt.slice(0, 10) : '')}" data-1p-ignore data-lpignore="true" data-bwignore data-form-type="other"></label>`;
}

function wireManagementExpiry(form) {
  form.elements.token_expiry.addEventListener('change', () => { $('#token-expiry-custom-row', form).hidden = form.elements.token_expiry.value !== 'custom'; });
}

function openCreateApiToken() {
  openEntity({
    eyebrow: 'NEW API TOKEN',
    title: 'Create API token',
    submit: 'Create token',
    fields: `<label>Name <input autocomplete="off" name="token_name" maxlength="100" required placeholder="e.g. Hermes agent" data-1p-ignore data-lpignore="true" data-bwignore data-form-type="other"></label><label>Description <textarea autocomplete="off" name="token_description" rows="2" maxlength="500" placeholder="Optional notes about what uses this token" data-1p-ignore data-lpignore="true" data-bwignore data-form-type="other"></textarea></label>${managementExpiryField('')}<fieldset class="scope-fieldset"><legend>Access</legend><p class="scope-help">Click a level to grant it and everything below: read ⊂ write ⊂ delete.</p>${managementScopeGrid({})}</fieldset>`,
    onMount: form => { managementScopeReader = wireManagementScopeGrid(form, {}); wireManagementExpiry(form); },
    onSubmit: async form => {
      const name = String(form.elements.token_name.value || '').trim();
      if (!name) throw new Error('Give the token a name.');
      const result = await api('/api/admin/api-tokens', { method: 'POST', body: JSON.stringify({ name, description: form.elements.token_description.value || '', scopes: managementScopeReader(), expires_at: managementExpiryFromForm(form) }) });
      showSecret(result.token, { baseUrl: `${location.origin}/api/admin`, baseUrlLabel: 'Management API' });
      flash('API token created.');
      await loadManagementTokens();
    },
  });
}

function openEditApiToken(token) {
  const dialog = $('#form-dialog');
  dialog.classList.add('client-form-dialog');
  dialog.addEventListener('close', () => dialog.classList.remove('client-form-dialog'), { once: true });
  openEntity({
    eyebrow: 'EDIT API TOKEN',
    title: `Edit ${token.name}`,
    submit: 'Save token',
    fields: `<label>Name <input autocomplete="off" name="token_name" maxlength="100" required value="${h(token.name)}" data-1p-ignore data-lpignore="true" data-bwignore data-form-type="other"></label><label>Description <textarea autocomplete="off" name="token_description" rows="2" maxlength="500" data-1p-ignore data-lpignore="true" data-bwignore data-form-type="other">${h(token.description)}</textarea></label><label class="toggle-label"><input class="switch" type="checkbox" name="token_enabled"${token.enabled ? ' checked' : ''}> Enabled</label>${managementExpiryField(token.expires_at || '', true)}<fieldset class="scope-fieldset"><legend>Access</legend><p class="scope-help">Click a level to grant it and everything below: read ⊂ write ⊂ delete.</p>${managementScopeGrid(token.scopes)}</fieldset>`,
    onMount: form => { managementScopeReader = wireManagementScopeGrid(form, token.scopes); wireManagementExpiry(form); },
    onSubmit: async form => {
      const name = String(form.elements.token_name.value || '').trim();
      if (!name) throw new Error('Give the token a name.');
      await api(`/api/admin/api-tokens/${token.id}`, { method: 'PATCH', body: JSON.stringify({ name, description: form.elements.token_description.value || '', scopes: managementScopeReader(), enabled: form.elements.token_enabled.checked, expires_at: managementExpiryFromForm(form) }) });
      flash('API token updated.');
      await loadManagementTokens();
    },
  });
}

async function rotateApiToken(token) {
  if (!await confirmAction({ title: `Rotate ${token.name}?`, copy: 'The current token stops working immediately. Access and settings are preserved and the new token is shown once.', action: 'Rotate token' })) return;
  try {
    const result = await api(`/api/admin/api-tokens/${token.id}/rotate`, { method: 'POST' });
    showSecret(result.token, { baseUrl: `${location.origin}/api/admin`, baseUrlLabel: 'Management API' });
    await loadManagementTokens();
  } catch (error) { flash(errorMessage(error), 'error'); }
}

async function deleteApiToken(token) {
  if (!await confirmAction({ title: `Delete ${token.name}?`, copy: 'The token is invalidated immediately. Anything using it starts failing on its next request.', action: 'Delete token' })) return;
  try { await api(`/api/admin/api-tokens/${token.id}`, { method: 'DELETE' }); flash('API token deleted.'); await loadManagementTokens(); } catch (error) { flash(errorMessage(error), 'error'); }
}

async function loadManagementTokens() {
  if (runtimeMode === 'hosted') return;
  const token = ++state.loadToken;
  $('#api-tokens-error').textContent = '';
  try {
    const result = await api('/api/admin/api-tokens');
    if (token !== state.loadToken) return;
    managementTokens = result.data || [];
    renderManagementTokens();
  } catch (error) {
    if (token !== state.loadToken) return;
    $('#api-tokens-error').textContent = errorMessage(error, 'Could not load API tokens.');
  }
}

function renderManagementTokens() {
  const rows = managementTokens;
  $('#api-tokens-empty').hidden = rows.length > 0;
  $('#api-tokens-table').hidden = rows.length === 0;
  $('#api-tokens-body').innerHTML = rows.map(row => {
    const status = !row.enabled ? 'Disabled' : row.expired ? 'Expired' : 'Active';
    const expires = !row.expires_at ? 'Never' : row.expired ? `Expired ${date(row.expires_at)}` : date(row.expires_at);
    const actions = row.environment_managed ? '<span class="meta-line">Environment-managed</span>' : `<div class="actions"><button class="btn btn-small btn-secondary" data-api-token-edit="${h(row.id)}">Edit</button><button class="btn btn-small btn-secondary" data-api-token-rotate="${h(row.id)}">Rotate</button><button class="btn btn-small btn-danger" data-api-token-delete="${h(row.id)}">Delete</button></div>`;
    return `<tr><td><strong class="token-name">${h(row.name)}</strong>${row.description ? `<span class="meta-line token-description">${h(row.description)}</span>` : ''}</td><td><div class="scope-chips">${managementScopeBadges(row.scopes)}</div></td><td><code class="secret-fingerprint">mt-tr-••••••••.${h(row.fingerprint)}</code></td><td><span class="meta-line">${date(row.created_at)}</span></td><td><span class="meta-line">${expires}</span></td><td><span class="meta-line">${row.last_used_at ? date(row.last_used_at) : 'Never'}</span></td><td><span class="token-status${status === 'Active' ? '' : ' token-status-off'}">${status}</span></td><td>${actions}</td></tr>`;
  }).join('');
}

function managementTokenById(id) { return managementTokens.find(row => row.id === id); }

$('#create-api-token').addEventListener('click', () => openCreateApiToken());
$('#api-tokens-body').addEventListener('click', event => {
  const edit = event.target.closest('[data-api-token-edit]');
  if (edit) { const token = managementTokenById(edit.dataset.apiTokenEdit); if (token) openEditApiToken(token); return; }
  const rotate = event.target.closest('[data-api-token-rotate]');
  if (rotate) { const token = managementTokenById(rotate.dataset.apiTokenRotate); if (token) rotateApiToken(token); return; }
  const remove = event.target.closest('[data-api-token-delete]');
  if (remove) { const token = managementTokenById(remove.dataset.apiTokenDelete); if (token) deleteApiToken(token); }
});

// Settings tabs. Account is gated on hosted/passkeys, Management API on local
// mode; the others carry the existing config cards. The hash reflects the
// sub-tab (#settings/<tab>) so deep links work.
const SETTINGS_TABS = ['account', 'routing', 'logging', 'notifications', 'data', 'api', 'privacy'];
let settingsTab = 'routing';
function showSettingsTab(tab) {
  if (!SETTINGS_TABS.includes(tab) || (tab === 'account' && !accountTabAvailable()) || (tab === 'privacy' && runtimeMode === 'hosted')) tab = 'routing';
  settingsTab = tab;
  $$('.settings-tab').forEach(btn => btn.classList.toggle('active', btn.dataset.settingsTab === tab));
  $$('.settings-panel').forEach(panel => { const active = panel.dataset.settingsPanel === tab; panel.classList.toggle('active', active); panel.hidden = !active; });
  $('#settings-tab-account').hidden = !accountTabAvailable();
  $('#settings-tab-api').hidden = false;
  // Account and Management API actions save themselves; the shared save bar
  // only applies to the config cards.
  $('#settings-tab-privacy').hidden = runtimeMode === 'hosted';
  $('.settings-savebar').hidden = tab === 'account' || tab === 'api' || tab === 'data' || tab === 'privacy';
  if (tab === 'logging' && runtimeMode !== 'hosted') {
    $$('[data-local-log-storage]').forEach(element => element.hidden = false);
    refreshActivityStorage();
  }
}
// accountTabAvailable reports whether the Settings → Account panel applies:
// hosted installs always, and local installs only when passkeys are enabled
// (the only local account surface is passkey management).
function accountTabAvailable() {
  return runtimeMode === 'hosted' || runtimePasskeysEnabled;
}
$$('.settings-tab').forEach(btn => btn.addEventListener('click', () => { showSettingsTab(btn.dataset.settingsTab); const hash = btn.dataset.settingsTab === 'routing' ? '#settings' : `#settings/${btn.dataset.settingsTab}`; if (location.hash !== hash) history.pushState(null, '', hash); if (btn.dataset.settingsTab === 'account') loadAccount(); if (btn.dataset.settingsTab === 'api') loadManagementTokens(); if (btn.dataset.settingsTab === 'privacy') loadTelemetry('local').catch(error => { $('#telemetry-error').textContent = errorMessage(error, 'Could not load telemetry settings.'); }); }));
// The Account tab is hidden until the runtime probe reports whether this is a
// hosted install or a local install with passkeys enabled. applyAccountTabVisibility
// runs once /api/runtime has been parsed (see initialise()).
function applyAccountTabVisibility() {
  $('#settings-tab-account').hidden = !accountTabAvailable();
  $('#settings-tab-privacy').hidden = runtimeMode === 'hosted';
  $('#settings-tab-api').hidden = false;
}

async function loadAccount() {
  if (runtimeMode !== 'hosted') { await loadLocalAccount(); return; }
  try {
    const [profile, usage, plan] = await Promise.all([api('/api/auth/account'), api('/api/admin/usage'), api('/api/auth/account/plan')]);
    $('#account-email').textContent = profile.email;
    $('#account-id').textContent = profile.account_id;
    $('#account-plan').textContent = profile.plan;
    $('#account-status').textContent = profile.account_status;
    $('#account-created').textContent = profile.created_at ? new Date(profile.created_at).toLocaleString() : '—';
    accountEmailForDelete = profile.email;
    const googleEnabled = !!hostedAuthOptions.google_enabled, googleLinked = !!profile.google_linked;
    accountGoogleLinked = googleLinked;
    $('#account-google-card').hidden = !googleLinked;
    $('#account-google-unlink').hidden = !profile.has_password;
    $('#account-google-link-card').hidden = !googleEnabled || googleLinked;
    // Accounts without a usable password (Google-only, passkey-only) cannot
    // type a password to confirm sensitive changes. Google-only accounts get
    // the Google reauth row; a passkey-only account gets a passkey-confirm row.
    const noPassword = !profile.password_enabled;
    const googleOnlyDelete = noPassword && googleLinked;
    const hasPasskey = (profile.passkeys || []).length > 0 && !!profile.passkeys_enabled;
    const passkeyOnly = noPassword && hasPasskey && !googleLinked;
    // A previous successful change collapses the password card to its
    // confirmation; reopening the tab restores the editable form.
    resetPasswordCard();
    $('#account-password-card').hidden = googleLinked;
    $('#account-password-auth-hint').textContent = '';
    $('#account-current-password-row').hidden = passkeyOnly;
    $('#account-current-password').required = !passkeyOnly;
    $('#account-passkey-reauth-row').hidden = !passkeyOnly;
    $('#account-email-passkey-row').hidden = !passkeyOnly;
    $('#account-email-password-row').hidden = googleLinked || passkeyOnly;
    $('#account-email-password').required = !noPassword;
    $('#account-email-password').disabled = noPassword;
    $('#account-delete-password-row').hidden = noPassword;
    $('#account-delete-password').required = profile.password_enabled;
    $('#account-delete-password').disabled = noPassword;
    $('#account-delete-google-row').hidden = !googleOnlyDelete;
    $('#account-delete-google-status').textContent = googleReauthValid()
      ? 'Google confirmed your identity. Click Delete my account to continue.'
      : 'Click Delete my account to confirm with Google, then return here to complete deletion.';
    // Google-linked accounts confirm via Google; a non-Google passkey-only
    // account confirms with an assertion.
    $('#account-delete-passkey-row').hidden = !passkeyOnly;
    $('#account-delete-passkey-status').textContent = 'Click Delete my account, then confirm with your passkey.';
    const windows = usage.client_keys ? Object.values(usage.client_keys) : [];
    const sum = windowKey => windows.reduce((total, w) => total + ((w?.[windowKey]?.tokens ?? w?.[windowKey] ?? 0) || 0), 0);
    const costWindows = usage.client_cost ? Object.values(usage.client_cost) : [];
    const sumCost = windowKey => costWindows.reduce((total, w) => total + ((w?.[windowKey] ?? 0) || 0), 0);
    const metric = (label, value, usd = false) => `<div class="metric${usd ? ' metric-usd' : ''}"><strong>${usd ? '$' + value : Number(value || 0).toLocaleString()}</strong><span>${label}</span></div>`;
    $('#account-usage').innerHTML = [
      metric('1h tokens', sum('1h')),
      metric('24h tokens', sum('24h')),
      metric('7d tokens', sum('7d')),
      metric('24h est. USD', (sumCost('24h') / 1e6).toFixed(2), true),
      metric('7d est. USD', (sumCost('7d') / 1e6).toFixed(2), true),
    ].join('');
    renderPlanCard(plan);
    state.planInfo = plan; state.planInfoAt = Date.now();
    if (window.__renderPasskeysCard) window.__renderPasskeysCard(profile);
  } catch (error) {
    flash(errorMessage(error, 'Could not load account details.'), 'error');
  }
}

// loadLocalAccount renders the local operator's Settings → Account panel. The
// local install is single-operator with no hosted account surface (no plan, no
// email change, no deletion), so only the identity summary and the passkeys
// card are shown; the hosted-only cards are hidden.
async function loadLocalAccount() {
  try {
    const profile = await api('/api/admin/account');
    $('#account-email').textContent = profile.email;
    $('#account-id').textContent = profile.account_id;
    $('#account-plan').textContent = profile.plan;
    $('#account-status').textContent = profile.account_status;
    $('#account-created').textContent = profile.created_at ? new Date(profile.created_at).toLocaleString() : '—';
    ['account-password-card', 'account-google-card', 'account-google-link-card', 'account-delete-form'].forEach(id => { const el = $('#' + id); if (el) el.hidden = true; });
    const planCard = $('#account-plan-card'); if (planCard) planCard.closest('article').hidden = true;
    const usage = $('#account-usage'); if (usage) usage.hidden = true;
    if (window.__renderPasskeysCard) window.__renderPasskeysCard(profile);
  } catch (error) {
    flash(errorMessage(error, 'Could not load account details.'), 'error');
  }
}

// renderPlanCard shows the plan caps and current consumption. A cap of -1 is
// rendered as "Unlimited" rather than a number.
function renderPlanCard(plan) {
  const el = $('#account-plan-card'); if (!el) return;
  const fmt = value => (value === -1 ? 'Unlimited' : String(value));
  const usage = plan.usage || {}; const limits = plan.limits || {};
  const row = (label, used, cap) => `<div class="plan-row"><span class="plan-label">${h(label)}</span><span class="plan-value${cap !== -1 && used >= cap ? ' plan-full' : ''}">${h(used)} / ${h(fmt(cap))}</span></div>`;
  el.innerHTML = [
    row('Providers', usage.providers ?? 0, limits.max_providers ?? -1),
    row('Client keys', usage.client_keys ?? 0, limits.max_client_keys ?? -1),
    row('Virtual models', usage.virtual_models ?? 0, limits.max_virtual_models ?? -1),
    row('Concurrent streams', '—', limits.max_concurrent_streams ?? -1),
    row('Monthly requests', usage.monthly_requests ?? 0, limits.monthly_requests ?? -1),
    `<div class="plan-row"><span class="plan-label">Activity retention</span><span class="plan-value">${h(fmt(limits.activity_retention_days ?? -1))} days</span></div>`,
  ].join('');
}

// renderProviderUsage fills every provider card's usage block from the current
// quota snapshots (state.providerQuota) and usage envelope (state.usage). It is
// called both when quota arrives and when the usage envelope arrives, so cost
// and quota never depend on fetch ordering.
function renderProviderUsage() {
  $$('article.provider-card').forEach(card => {
    const provider = state.providers.find(p => p.id === card.dataset.providerId);
    const usage = $('.provider-usage', card);
    if (provider && usage) usage.innerHTML = providerQuotaHTML(provider) + providerCostHTML(provider);
  });
}

// Cache-first provider quota polling. Follow running checks without making
// further upstream requests: the server enforces a 60-second per-provider floor.
let quotaStatusTimer = null;
let quotaLoading = false;
// Consecutive follow-up reads started while a provider had no usable poll yet
// (refreshing, not connected, or failed with no earlier success). A provider
// added or just connected can start on an unavailable snapshot; this bounds a
// short burst so the card recovers within seconds instead of waiting for the
// 60 s page tick, without polling forever against a genuinely broken endpoint.
let quotaFollowUps = 0;
const quotaFollowUpLimit = 3;
// A live snapshot means the page state moved on, but quota is only fetched on
// navigation and the minute tick. Without this, a card rendered while a check
// was running keeps its "Refreshing" spinner until the next tick even though
// the check finished seconds ago. Re-read at most this often.
const QUOTA_LIVE_REFRESH_MS = 5000;
let quotaFetchedAt = 0;
async function loadQuota() {
  if (quotaLoading || state.view !== 'providers' || document.hidden) return;
  quotaLoading = true;
  try {
    const payload = await api('/api/admin/quota');
    state.providerQuota = payload?.providers || {};
    state.providerQuotaStatus = payload?.poll_status || {};
    quotaFetchedAt = Date.now();
    renderProviderUsage();
  } catch {
    state.providerQuota = state.providerQuota || {};
    state.providerQuotaStatus = state.providerQuotaStatus || {};
    renderProviderUsage();
  } finally {
    quotaLoading = false;
    clearTimeout(quotaStatusTimer);
    quotaStatusTimer = null;
    const statuses = Object.values(state.providerQuotaStatus || {});
    const waiting = statuses.some(status => status.refreshing || status.not_connected ||
      (status.failed && !status.last_success_at));
    if (state.view === 'providers' && !document.hidden && waiting && quotaFollowUps < quotaFollowUpLimit) {
      quotaFollowUps += 1;
      quotaStatusTimer = setTimeout(loadQuota, 2000);
    } else {
      if (!waiting) quotaFollowUps = 0;
    }
  }
}
// refreshQuotaFromLive picks up quota changes the live stream cannot carry
// itself (the SSE envelope has no quota section). It is throttled so a busy
// stream cannot turn into a request per event, and it only fetches while a
// provider is actually waiting on a check — otherwise the plain re-render from
// reconcileLive is enough.
async function refreshQuotaFromLive() {
  if (state.view !== 'providers' || document.hidden) return;
  const statuses = Object.values(state.providerQuotaStatus || {});
  if (!statuses.some(status => status.refreshing)) return;
  if (Date.now() - quotaFetchedAt < QUOTA_LIVE_REFRESH_MS) return;
  await loadQuota();
}
// Refresh eligible providers while their page is visible.
setInterval(() => {
  if (state.view === 'providers' && !document.hidden) loadQuota();
}, 60000);
// Relative age changes without additional network requests.
setInterval(() => {
  if (state.view === 'providers' && !document.hidden) renderProviderUsage();
}, 30000);
document.addEventListener('visibilitychange', () => {
  if (state.view === 'providers' && !document.hidden) loadQuota();
});

// renderQuotaProvider renders one provider's quota snapshot.
function renderQuotaProvider(snap) {
  const name = h(snap.provider_name || snap.provider_id || 'Provider');
  if (!snap.available) {
    return `<div class="plan-row"><span class="plan-label">${name}</span><span class="plan-value">Unavailable${snap.reason ? ` (${h(snap.reason)})` : ''}</span></div>`;
  }
  const plan = snap.plan ? `<span class="plan-label">${name} <small>${h(snap.plan)}</small></span>` : `<span class="plan-label">${name}</span>`;
  const windows = (snap.windows || []).map(w => {
    if (w.used_percent != null) {
      const pct = Math.round(w.used_percent);
      return `<span class="quota-window"><small>${h(w.label)}</small><b>${pct}% used</b></span>`;
    }
    if (w.remaining != null) {
      return `<span class="quota-window"><small>${h(w.label)}</small><b>${Number(w.remaining).toLocaleString()} left</b></span>`;
    }
    return `<span class="quota-window"><small>${h(w.label)}</small><b>—</b></span>`;
  }).join('');
  return `<div class="plan-row quota-row"><span class="plan-label">${plan}</span><span class="quota-windows">${windows}</span></div>`;
}

const feedbackDialog = $('#feedback-dialog');
let feedbackInfoRequest;
function showFeedback(event) {
  if (feedbackDialog.open || feedbackSending) return;
  const form = $('#feedback-form');
  form.reset();
  updateFeedbackCount();
  form.hidden = true;
  $('#feedback-error').textContent = '';
  $('#feedback-status').textContent = '';
  $('#feedback-loading').hidden = false;
  $('#feedback-unavailable').hidden = true;
  $('#feedback-compose').hidden = false;
  $('#feedback-thanks').hidden = true;
  $('#feedback-close').hidden = false;
  event.currentTarget.focus();
  feedbackDialog.showModal();
  feedbackDialog.scrollTop = 0;
  feedbackInfoRequest = new AbortController();
  loadFeedbackInfo(feedbackInfoRequest.signal);
}
function closeFeedback() {
  feedbackInfoRequest?.abort();
  feedbackDialog.close();
}
function dismissFeedback() {
  if (!feedbackSending) closeFeedback();
}
function renderFooterFeedback() {
  $('#footer-feedback').innerHTML = '<button class="btn-link" id="open-feedback-footer" type="button" aria-haspopup="dialog">Feedback — tiller-router@hgolabs.com</button>';
  $('#open-feedback-footer').addEventListener('click', showFeedback);
}
$('#open-feedback').addEventListener('click', showFeedback);
$('#open-feedback-mobile').addEventListener('click', showFeedback);
$('#feedback-close').addEventListener('click', dismissFeedback);
$('#feedback-cancel').addEventListener('click', dismissFeedback);
$('#feedback-done').addEventListener('click', closeFeedback);
feedbackDialog.addEventListener('cancel', event => {
  event.preventDefault();
  dismissFeedback();
});

// ---- Privacy & Telemetry (opt-in QuollCall installation telemetry) ----
// One renderer serves the self-hosted Settings tab (installation admin) and
// the hosted platform console (platform admin). Hosted tenants never see
// either: their console has no telemetry route. The consent decision is
// stored server-side.
const TELEMETRY_SCOPES = {
  local: { api: '/api/admin/telemetry', panel: '#telemetry-panel', error: '#telemetry-error' },
  platform: { api: '/api/platform/telemetry', panel: '#platform-telemetry-panel', error: '#platform-telemetry-error' },
};
function telemetryBanner(scope) { return $(`[data-telemetry-banner="${scope}"]`); }
function telemetryPreviewsHtml(previews) {
  const block = (key, title, note) => previews?.[key] ? `<h4>${title}</h4><p>${note}</p><pre class="telemetry-preview" data-telemetry-preview="${key}">${h(JSON.stringify(previews[key], null, 2))}</pre>` : '';
  return block('count', 'Count my install', 'The install identity and basic technical details only. No usage numbers or error counts.')
    + block('metadata', 'Share usage metadata', 'Everything above plus the feature and error counts listed in the catalogue.');
}
function renderTelemetryBanner(scope, status, previews) {
  const banner = telemetryBanner(scope);
  if (!banner) return;
  banner.hidden = !status?.show_banner;
  $('[data-telemetry-renewal]', banner).hidden = !status?.renewal;
  const details = $('[data-telemetry-banner-previews]', banner);
  if (details) {
    const html = telemetryPreviewsHtml(previews);
    $('[data-telemetry-banner-preview-body]', details).innerHTML = html ? `<p>Exactly the <code>data</code> object each option would send now, built locally without contacting the collector.</p>${html}` : '';
    details.hidden = !html;
  }
}
async function refreshTelemetryBanner(scope) {
  const banner = telemetryBanner(scope);
  if (!banner) return;
  try { const view = await api(`${TELEMETRY_SCOPES[scope].api}?banner=1`); renderTelemetryBanner(scope, view.status, view.previews); }
  catch { banner.hidden = true; }
}
function telemetryStatusLabel(st) {
  if (st.reporting) return [st.level === 1 ? 'Install count only' : 'Usage metadata', 'badge-good'];
  if (st.state === 'enabled') return ['Enabled, not reporting', 'badge-warn'];
  if (st.unsaved) return ['Disabled — not saved yet', 'badge-warn'];
  if (st.state === 'disabled') return ['Disabled', 'badge-neutral'];
  if (st.renewal) return ['Disabled — renewed consent needed', 'badge-warn'];
  return ['Disabled — no decision yet', 'badge-neutral'];
}
function telemetryInterval(hours) { return hours === 24 ? 'Every 24 hours' : `Every ${hours} hours`; }
function renderTelemetryPanel(scope, view) {
  const st = view.status || {};
  const [label, badge] = telemetryStatusLabel(st);
  const hosted = scope === 'platform';
  const warn = text => `<p class="danger-note telemetry-warning">${text}</p>`;
  const warnings = [
    !st.available ? warn(`Telemetry is unavailable on this installation${st.unavailable ? `: ${h(st.unavailable)}` : ''}. Nothing is sent automatically and feedback submission is off. The rest of Tiller Router is unaffected.`) : '',
    st.unsaved ? warn('<b>Your choice to disable telemetry has not been saved.</b> Reporting stopped immediately and nothing more is being sent. Tiller Router removed the stored consent where it could and retries saving the choice every minute and at shutdown. Make the data directory writable. If the server restarts before the choice is saved, check this page and disable telemetry again.') : '',
    st.held ? warn('<b>Reporting is held off.</b> Telemetry was enabled, but the consent file in the data directory could not be updated when the server started, so a later choice to disable it could not be saved either. Nothing is sent. Make the data directory writable, then choose a sharing option again.') : '',
    st.renewal ? warn('The data collected has changed since telemetry was enabled, so reporting has stopped until you review the payload below and enable it again.') : '',
    st.do_not_track ? warn('<b>DO_NOT_TRACK is set</b> in this server\'s environment. Automatic reporting is off regardless of the choice below. Remove the variable and restart to let the choice take effect. Explicit feedback still works.') : '',
  ].join('');
  const enabled = st.state === 'enabled' && !st.held;
  const catalog = (view.catalog || []).map(m => `<tr><td><code>${h(m.Name)}</code></td><td>${h(m.Kind)}</td><td>${h(m.Description)}</td></tr>`).join('');
  const previews = telemetryPreviewsHtml(view.previews);
  $(TELEMETRY_SCOPES[scope].panel).innerHTML = `
    <article class="system-card telemetry-card" data-telemetry-scope="${scope}">
      <h2>Privacy &amp; Telemetry</h2>
      <p>Help improve Tiller Router by sharing optional, pseudonymous technical data about ${hosted ? 'this platform' : 'this installation'}. Telemetry is off until you enable it.</p>
      <p><b>Count my install</b> shares basic technical details. <b>Share usage metadata</b> also includes feature and error counts.</p>
      <p>Reports never include prompts, responses, credentials, model names, personal account information, logs or billing records. The collector can see the server's IP address and link reports from this installation.</p>
      ${warnings}
      <p class="telemetry-status">Status <span class="badge ${badge}" data-telemetry-status>${h(label)}</span></p>
      <p class="form-error" data-telemetry-action-error role="alert"></p>
      <div class="setting-actions telemetry-actions">
        <button class="btn btn-secondary" type="button" data-telemetry-consent="disable"${(st.state === 'disabled' && !st.unsaved) || !st.available ? ' disabled' : ''}>${st.state === 'enabled' ? 'Disable telemetry' : 'Keep disabled'}</button>
        <button class="btn btn-primary" type="button" data-telemetry-consent="count"${(enabled && st.level === 1) || !st.available ? ' disabled' : ''}>Count my install</button>
        <button class="btn btn-primary" type="button" data-telemetry-consent="metadata"${(enabled && st.level !== 1) || !st.available ? ' disabled' : ''}>Share usage metadata</button>
      </div>
      <details class="telemetry-details">
        <summary>Reporting details</summary>
        <dl class="telemetry-facts">
        <dt>Destination</dt><dd><code>${h(st.collector)}</code> (QuollCall, operated by ${h(st.operator)})</dd>
        <dt>Frequency</dt><dd>${h(telemetryInterval(st.interval_hours))}. The first report is sent when telemetry is enabled, and one more each time the application version changes.</dd>
        <dt>Application version</dt><dd><code>${h(st.version || '—')}</code></dd>
        <dt>Environment</dt><dd><code>${h(st.environment)}</code>${st.deployment ? ` · deployment <code>${h(st.deployment)}</code>` : ''} · platform <code>${h(st.platform)}</code></dd>
        <dt>DO_NOT_TRACK</dt><dd>${st.do_not_track ? 'Set — automatic reporting is forced off' : 'Not set'}</dd>
        <dt>Consent policy</dt><dd>Version ${h(st.policy_version)}</dd>
        </dl>
      </details>
    </article>
    <article class="system-card telemetry-card">
      <h2>What is sent</h2>
      <p>Review the data, report preview and privacy policies before choosing what to share.</p>
      <details class="telemetry-details">
      <summary>Report contents and metrics</summary>
      <h3>Excluded from reports</h3>
      <p>Prompts, completions, system instructions, request or response bodies, tool calls, API keys, provider credentials or URLs, model names, client or tenant identifiers, email addresses, logs and billing records are never included.</p>
      <h3>With every report</h3>
      <p>The consent level and policy version, a random session identifier that changes every time the server starts, the environment (<code>self-hosted</code> or <code>hosted</code>), the deployment method when known, the operating system and CPU architecture, process uptime in seconds, and the application metrics below.</p>
      <h3>Envelope, added only at transmission</h3>
      <p>Each transmission is wrapped in a signed envelope carrying the product (<code>tiller-router</code>), the application version, a timestamp, a random submission identifier, a proof of work and a signature, plus a <b>persistent pseudonymous installation identifier</b>: a public key generated on the first permitted transmission and stored under the data directory. It lets the collector count installations and link one installation's reports over time, so it is pseudonymous, not anonymous. The collector also sees the server's IP address when it connects.</p>
      <h3>Application metrics</h3>
      <p>All values are ${hosted ? 'totals across every account on this platform; nothing is broken down per account, user, client, provider or model' : 'installation-wide totals; nothing is broken down per client, provider or model'}. Gauges are counts read from configuration at report time. Process counters start at zero when the server starts, are kept in memory only and reset on restart. They count from server start whatever the telemetry choice, so the first report after enabling can include activity from before you enabled it; nothing is sent before that. Error counters carry a fixed category, never an error message.</p>
      <div class="activity-table-shell"><table class="form-table telemetry-catalog"><thead><tr><th>Field</th><th>Type</th><th>Meaning</th></tr></thead><tbody>${catalog}</tbody></table></div>
      </details>
      <details class="telemetry-details">
      <summary>Preview of each option's report</summary>
      ${previews ? `<p>Exactly the <code>data</code> object each option would send now, so you can review either one before choosing it. Building a preview does not contact the collector, create an identity or compute a proof of work. The session identifier is shown as zeros, and the envelope fields above are added only at transmission.</p>${previews}` : '<p>No preview is available.</p>'}
      </details>
      <details class="telemetry-details">
      <summary>Withdrawing consent and privacy policies</summary>
      <p>Disabling telemetry takes effect immediately: it is saved, any report in progress is cancelled where possible, and no further automatic reports are sent. A report the collector already received cannot be recalled; submitted data expires under the collector's retention policy. Feedback sent through the Feedback form is separate and works whether telemetry is on or off.</p>
      <p><a href="${h(st.privacy_url)}" target="_blank" rel="noopener noreferrer">Tiller Router telemetry and privacy</a> · <a href="${h(st.retention_url)}" target="_blank" rel="noopener noreferrer">QuollCall privacy and retention</a></p>
      </details>
    </article>`;
}
async function loadTelemetry(scope) {
  $(TELEMETRY_SCOPES[scope].error).textContent = '';
  const view = await api(TELEMETRY_SCOPES[scope].api);
  renderTelemetryPanel(scope, view);
  renderTelemetryBanner(scope, view.status);
}
let telemetryConsentBusy = false;
async function setTelemetryConsent(scope, consent, source) {
  if (telemetryConsentBusy) return;
  telemetryConsentBusy = true;
  const banner = source.closest('[data-telemetry-banner]');
  const errorEl = banner ? $('[data-telemetry-banner-error]', banner) : $('[data-telemetry-action-error]', $(TELEMETRY_SCOPES[scope].panel));
  $$('[data-telemetry-consent]').forEach(b => { b.dataset.wasDisabled = b.disabled ? '1' : ''; b.disabled = true; });
  if (errorEl) errorEl.textContent = '';
  try {
    const view = await api(`${TELEMETRY_SCOPES[scope].api}/consent`, { method: 'POST', body: JSON.stringify({ consent }) });
    renderTelemetryBanner(scope, view.status);
  } catch (error) {
    if (error.data?.status) renderTelemetryBanner(scope, error.data.status);
    const message = errorMessage(error, 'The telemetry choice could not be saved.');
    if (banner?.hidden) flash(message, 'error');
    else if (errorEl) errorEl.textContent = message;
  } finally {
    telemetryConsentBusy = false;
    $$('[data-telemetry-consent]').forEach(b => { b.disabled = b.dataset.wasDisabled === '1'; });
    const panel = $(TELEMETRY_SCOPES[scope].panel);
    if (panel && panel.offsetParent !== null) {
      const keep = $('[data-telemetry-action-error]', panel)?.textContent || '';
      try { await loadTelemetry(scope); } catch { /* the error line already explains */ }
      const after = $('[data-telemetry-action-error]', panel);
      if (after && keep) after.textContent = keep;
    }
  }
}
document.addEventListener('click', event => {
  const consent = event.target.closest('[data-telemetry-consent]');
  const holder = consent?.closest('[data-telemetry-banner], [data-telemetry-scope], #telemetry-panel, #platform-telemetry-panel');
  if (!holder) return;
  const scope = holder.dataset.telemetryBanner || holder.dataset.telemetryScope || (holder.id === 'platform-telemetry-panel' ? 'platform' : 'local');
  setTelemetryConsent(scope, consent.dataset.telemetryConsent, consent);
});
// ---- Feedback form ----
// Submitted to this server (session + CSRF), which relays it to QuollCall.
// The browser never contacts the collector. Feedback never changes telemetry.
let feedbackSending = false;
async function loadFeedbackInfo(signal) {
  const form = $('#feedback-form');
  try {
    const info = await api('/api/admin/feedback', { signal });
    if (signal.aborted) return;
    form.hidden = !info.available;
    const fields = (info.fields || []).map(f => `<code>${h(f.name)}</code> = <code>${h(f.value)}</code>`).join(', ');
    $('#feedback-context-fields').innerHTML = fields ? `If checked, exactly these fields are sent with your message: ${fields}. Nothing else is attached.` : '';
    $('#feedback-unavailable').hidden = !!info.available;
  } catch {
    if (!signal.aborted) $('#feedback-unavailable').hidden = false;
  } finally {
    if (!signal.aborted) $('#feedback-loading').hidden = true;
  }
}
function updateFeedbackCount() {
  const n = $('#feedback-form').elements.feedback_message.value.length;
  $('#feedback-message-count').textContent = `${n.toLocaleString()} / 5,000`;
}
$('#feedback-form').elements.feedback_message.addEventListener('input', updateFeedbackCount);
$('#feedback-form').addEventListener('submit', async event => {
  event.preventDefault();
  if (feedbackSending) return;
  const form = event.currentTarget;
  if (!form.reportValidity()) return;
  const values = new FormData(form);
  feedbackSending = true;
  $('#feedback-submit').disabled = true;
  $('#feedback-close').disabled = true;
  $('#feedback-cancel').disabled = true;
  $('#feedback-error').textContent = '';
  $('#feedback-status').textContent = 'Sending… The first message from an installation can take up to a minute.';
  try {
    await api('/api/admin/feedback', { method: 'POST', body: JSON.stringify({
      type: values.get('feedback_type'), subject: values.get('feedback_subject') || '', message: values.get('feedback_message') || '',
      reply_email: values.get('feedback_reply_email') || '', include_context: values.get('feedback_include_context') === '1',
    }) });
    if (!feedbackDialog.open) return;
    $('#feedback-compose').hidden = true;
    $('#feedback-close').hidden = true;
    $('#feedback-thanks').hidden = false;
    $('#feedback-done').focus();
  } catch (error) {
    // The form keeps everything typed so it can be sent again.
    $('#feedback-status').textContent = '';
    $('#feedback-error').textContent = errorMessage(error, 'Your feedback could not be sent. Your message is kept so you can try again.');
  } finally {
    feedbackSending = false;
    $('#feedback-submit').disabled = false;
    $('#feedback-close').disabled = false;
    $('#feedback-cancel').disabled = false;
  }
});
// showLegalDocument renders a published legal document in the full-width legal
// shell. Bodies are plain text (no rich rendering), so they are inserted as
// textContent with preserved whitespace to avoid any injection path.
async function showLegalDocument(slug) {
  $('#login-shell').hidden = true; $('#app').hidden = true; $('#platform-shell').hidden = true;
  closeFeedback(); $('#account-delete-shell').hidden = true; $('#account-google-link-shell').hidden = true;
  $('#legal-shell').hidden = false;
  $('#legal-shell').scrollTop = 0;
  const body = $('#legal-body');
  body.textContent = 'Loading…';
  try {
    const doc = await api(`/api/legal/${encodeURIComponent(slug)}`);
    $('#legal-title').textContent = doc.title;
    $('#legal-updated').textContent = doc.updated_at ? `Last updated ${date(doc.updated_at)}` : '';
    body.textContent = doc.body;
  } catch (error) {
    $('#legal-title').textContent = 'Not found';
    $('#legal-updated').textContent = '';
    body.textContent = errorMessage(error, 'This document is not available.');
  }
}
$('#legal-back').onclick = () => showLogin();

// refreshWizardButton shows/hides the top-bar Get started button based on
// whether onboarding is still outstanding, and auto-opens the wizard on the
// first login when setup is incomplete. It applies to hosted and to local
// installs whose admin came from the first-run wizard; env-admin local installs
// skip onboarding entirely (runtimeWizardEnabled false).
async function refreshWizardButton(autoOpen = false) {
  const enabled = runtimeMode === 'hosted' || (runtimeMode === 'local' && runtimeWizardEnabled);
  if (!enabled) { $('#open-wizard').hidden = true; return; }
  try {
    const status = await api('/api/auth/onboarding');
    const show = Boolean(status.needs_onboarding);
    $('#open-wizard').hidden = !show;
    if (show && autoOpen) openWizard();
  } catch { $('#open-wizard').hidden = true; }
}

const WIZARD_STEPS = ['Provider', 'Client key', 'Virtual route', 'Connect'];
let wizardStep = 0;
const wizardState = { clientType: '', clientName: '', virtualName: '' };

function openWizard() {
  wizardStep = 0;
  wizardState.clientType = ''; wizardState.clientName = ''; wizardState.virtualName = '';
  renderWizard();
  const dialog = $('#wizard-dialog'); if (dialog && !dialog.open) dialog.showModal();
}

// wizardAdvance moves to the next step when an action launched from the wizard
// completes. It is a no-op if the wizard was closed in the meantime.
function wizardAdvance() {
  if (!$('#wizard-dialog')?.open) return;
  if (wizardStep < WIZARD_STEPS.length - 1) { wizardStep++; renderWizard(); }
}

// modelNameForSnippet picks the model identity the Connect step should show: a
// virtual route if one was created, else the Single key's exposed name, else the
// first available real model, else a neutral fallback.
function modelNameForSnippet() {
  if (wizardState.virtualName) return wizardState.virtualName;
  if (wizardState.clientType === 'single' && wizardState.clientName) return wizardState.clientName;
  return state.models.find(model => model.available)?.canonical_model_id || 'main';
}

function renderWizard() {
  const steps = $('#wizard-steps');
  if (steps) steps.innerHTML = WIZARD_STEPS.map((label, index) => `<span class="wizard-step${index === wizardStep ? ' active' : ''}${index < wizardStep ? ' done' : ''}">${h(label)}</span>`).join('');
  const body = $('#wizard-body'); if (!body) return;
  $('#wizard-prev').disabled = wizardStep === 0;
  $('#wizard-next').textContent = wizardStep === WIZARD_STEPS.length - 1 ? 'Done' : 'Continue';
  if (wizardStep === 0) {
    body.innerHTML = `<h3>Connect a provider</h3><p>Add the AI provider you want Tiller to route to. Your credential is encrypted at rest and never shown again.</p><button class="btn btn-primary" id="wizard-add-provider" type="button">Add provider</button><p class="meta-line">${state.providers.length ? h(state.providers.length + ' provider(s) configured.') : 'No providers configured yet.'}</p>`;
    const button = $('#wizard-add-provider'); if (button) button.onclick = () => openProvider(null, wizardAdvance);
  } else if (wizardStep === 1) {
    body.innerHTML = `<h3>Create a client key</h3><p>A client key is the API key your tools use. Tiller shows the secret once. First, choose how much this key can reach.</p><div class="wizard-actions"><button class="btn btn-primary" id="wizard-client-all" type="button">All models</button><button class="btn btn-secondary" id="wizard-client-subset" type="button">Choose models</button></div><p class="meta-line">All models reaches every model, including ones added later. You can change this in the client's settings.</p>`;
    const allButton = $('#wizard-client-all'); if (allButton) allButton.onclick = () => wizardCreateClient('all');
    const subsetButton = $('#wizard-client-subset'); if (subsetButton) subsetButton.onclick = () => wizardCreateClient('subset');
  } else if (wizardStep === 2) {
    body.innerHTML = `<h3>Create a virtual route (optional)</h3><p>Map a stable model name to one or more real models, with ordered fallback if the first target fails.</p><div class="wizard-actions"><button class="btn btn-secondary" id="wizard-add-virtual" type="button">Create virtual route</button></div><p class="meta-line">Optional — continue to use a real model directly.</p>`;
    const button = $('#wizard-add-virtual'); if (button) button.onclick = () => openVirtualModel(null, name => { if (name) wizardState.virtualName = name; wizardAdvance(); });
  } else {
    const modelName = modelNameForSnippet();
    const base = location.origin + '/v1';
    const snippet = `curl ${base}/chat/completions -H "Authorization: Bearer $TILLER_API_KEY" -H "Content-Type: application/json" -d '{"model":"${modelName}","messages":[{"role":"user","content":"Hello"}]}'`;
    body.innerHTML = `<h3>Point your tool at Tiller</h3><p>Use this endpoint and your client key (model name: <code>${h(modelName)}</code>).</p><div class="secret-box"><code>${h(snippet)}</code><button class="btn btn-secondary" id="wizard-copy" type="button">Copy</button></div><p class="meta-line">Setup completes automatically when your first request routes successfully.</p>`;
    const button = $('#wizard-copy'); if (button) button.onclick = () => navigator.clipboard?.writeText(snippet);
  }
}

// wizardCreateClient runs the wizard's access-mode choice against the shared
// client form. "all" grants the new catalogue key every model (current and
// future); "subset" hands off to the permissions dialog and only advances once
// that catalogue is saved. Single keys carry their own target, so the mode is
// ignored for them.
function wizardCreateClient(mode) {
  openClient(null, async (result, payload) => {
    wizardState.clientType = result?.type || '';
    if (wizardState.clientType === 'single') wizardState.clientName = payload?.single_model_name || 'main';
    if (wizardState.clientType === 'catalogue' && mode === 'all') {
      try { await enableAllClientModels(result); } catch (error) { flash(errorMessage(error, 'Could not grant all-model access.'), 'error'); return; }
      wizardAdvance();
    } else if (wizardState.clientType === 'catalogue' && mode === 'subset') {
      // Wait for the one-time secret dialog to close so permissions opens on top
      // of the wizard, not behind the key reveal.
      const secret = $('#secret-dialog');
      if (secret?.open) secret.addEventListener('close', () => openPermissions(result, wizardAdvance), { once: true });
      else openPermissions(result, wizardAdvance);
    } else {
      wizardAdvance();
    }
  }, 'catalogue');
}
$('#wizard-prev').addEventListener('click', () => { if (wizardStep > 0) { wizardStep--; renderWizard(); } });
$('#wizard-next').addEventListener('click', async () => {
  if (wizardStep < WIZARD_STEPS.length - 1) { wizardStep++; renderWizard(); return; }
  $('#wizard-dialog').close();
  await refreshWizardButton(false);
});
$('#wizard-dismiss').addEventListener('click', async () => {
  const button = $('#wizard-dismiss');
  const error = $('#wizard-error');
  button.disabled = true;
  error.textContent = '';
  try {
    await api('/api/auth/onboarding/dismiss', { method: 'POST', body: '{}' });
    $('#wizard-dialog').close(); $('#open-wizard').hidden = true;
  } catch (err) {
    error.textContent = errorMessage(err, 'Could not save your setup preference.');
  } finally {
    button.disabled = false;
  }
});
$('#close-wizard').addEventListener('click', () => $('#wizard-dialog').close());
$('#open-wizard').addEventListener('click', openWizard);
$('#legal-back').addEventListener('click', () => { history.replaceState(null, '', '/login'); showLogin(); });

// resetPasswordCard restores the editable change-password form. After a
// successful change the card collapses to a green confirmation plus a
// sign-in button, so the fields and the submit action have nothing left to do.
function resetPasswordCard() {
  const form = $('#account-password-form'); if (!form) return;
  ['account-current-password-row', 'account-new-password-row'].forEach(id => { const el = $('#' + id); if (el) el.hidden = false; });
  const submit = form.querySelector('button[type="submit"]'); if (submit) submit.hidden = false;
  $('#account-password-signin').hidden = true;
  const note = $('#account-password-error'); if (note) { note.textContent = ''; note.style.color = ''; }
}
$('#account-password-form').addEventListener('submit', async event => {
  event.preventDefault(); const formElement = event.currentTarget; const form = new FormData(formElement); const note = $('#account-password-error'); note.textContent = ''; note.style.color = '';
  try {
    // A passkey-only account confirms with an assertion instead of a password;
    // the one-use grant is spent by the password endpoint server-side.
    const currentPassword = $('#account-current-password-row').hidden ? '' : form.get('current_password');
    if ($('#account-current-password-row').hidden) await window.__confirmWithPasskey();
    await api('/api/auth/account/password', { method: 'POST', body: JSON.stringify({ current_password: currentPassword, new_password: form.get('new_password') }) });
    formElement.reset();
    $('#account-current-password-row').hidden = true;
    $('#account-passkey-reauth-row').hidden = true;
    $('#account-new-password-row').hidden = true;
    const submit = formElement.querySelector('button[type="submit"]'); if (submit) submit.hidden = true;
    $('#account-password-signin').hidden = false;
    note.style.color = 'var(--green)'; note.textContent = 'Password changed. You can sign in now.';
  }
  catch (error) { note.textContent = errorMessage(error, 'Could not update the password.'); }
});
// Signing in again is the point of a password change (other sessions were
// signed out), so the confirmation's action button returns to the login card.
$('#account-password-signin').addEventListener('click', async () => {
  try { await api(runtimeMode === 'hosted' ? '/api/auth/session' : '/api/admin/session', { method: 'DELETE' }); } catch { /* already signed out */ } finally { showLogin(); }
});
$('#account-google-unlink').addEventListener('click', async () => {
  $('#account-google-error').textContent = '';
  try {
    sessionStorage.setItem('googleReauthAction', 'unlink');
    const result = await api('/api/auth/google/reauth/start', { method: 'POST', body: '{}' });
    location.assign(result.redirect_url);
  } catch (error) { sessionStorage.removeItem('googleReauthAction'); $('#account-google-error').textContent = errorMessage(error, 'Could not start Google confirmation.'); }
});
$('#account-email-form').addEventListener('submit', async event => {
  event.preventDefault(); const formElement = event.currentTarget; const form = new FormData(formElement); const note = $('#account-email-error'); note.style.color = ''; note.textContent = '';
  try {
    if (accountGoogleLinked) {
      sessionStorage.setItem('googleReauthAction', 'email');
      sessionStorage.setItem('googleReauthEmail', String(form.get('new_email') || ''));
      const reauth = await api('/api/auth/google/reauth/start', { method: 'POST', body: '{}' });
      location.assign(reauth.redirect_url);
      return;
    }
    // Passkey-only accounts confirm with an assertion instead of a password.
    if (!$('#account-email-passkey-row').hidden) await window.__confirmWithPasskey();
    const result = await api('/api/auth/account/email', { method: 'POST', body: JSON.stringify({ new_email: form.get('new_email'), password: form.get('password') }) }); formElement.reset(); note.style.color = 'var(--green)'; note.textContent = result.message || 'Check the new address for a confirmation link.';
  }
  catch (error) { sessionStorage.removeItem('googleReauthAction'); sessionStorage.removeItem('googleReauthEmail'); note.textContent = errorMessage(error, 'Could not start the email change.'); }
});
$('#account-revoke-sessions').addEventListener('click', async () => {
  const button = $('#account-revoke-sessions'); $('#account-sessions-error').textContent = '';
  const revoke = async revokeTokens => { await api('/api/auth/account/sessions/revoke-all', { method: 'POST', body: JSON.stringify({ revoke_tokens: revokeTokens }) }); showLogin(); };
  button.disabled = true;
  try {
    // Tokens keep working across sign-out unless the user opts to revoke them.
    const tokens = (await api('/api/admin/api-tokens').catch(() => ({ data: [] }))).data || [];
    if (!tokens.length) { await revoke(false); return; }
    button.disabled = false;
    openEntity({
      eyebrow: 'SIGN OUT EVERYWHERE',
      title: 'Sign out all sessions?',
      submit: 'Sign out everywhere',
      fields: `<p>This signs out every browser session, including this one. Your ${tokens.length} API token${tokens.length === 1 ? '' : 's'} keep working unless you revoke them too.</p><label class="toggle-label"><input class="switch" type="checkbox" name="revoke_tokens"> Also revoke all API tokens <span class="meta-line">Recommended if you suspect a token or device is compromised.</span></label>`,
      onSubmit: async form => { await revoke(form.elements.revoke_tokens.checked); },
    });
  }
  catch (error) { $('#account-sessions-error').textContent = errorMessage(error, 'Could not sign out sessions.'); button.disabled = false; }
});
$('#account-export').addEventListener('click', async event => {
  event.preventDefault(); $('#account-export-error').textContent = '';
  try {
    const response = await fetch('/api/auth/account/export', { credentials: 'same-origin' });
    if (!response.ok) { const payload = await response.json().catch(() => ({})); throw new Error(payload?.error?.message || `Export failed (${response.status})`); }
    const blob = await response.blob();
    const url = URL.createObjectURL(blob); const link = document.createElement('a');
    link.href = url; link.download = `tiller-account-export-${new Date().toISOString().slice(0, 10)}.zip`;
    document.body.appendChild(link); link.click(); link.remove(); URL.revokeObjectURL(url);
  } catch (error) { $('#account-export-error').textContent = errorMessage(error, 'Could not export your data.'); }
});
$('#account-delete-form').addEventListener('submit', async event => {
  event.preventDefault(); const form = new FormData(event.currentTarget); $('#account-delete-error').textContent = '';
  if (accountGoogleLinked && !googleReauthValid()) {
    try {
      sessionStorage.setItem('googleReauthAction', 'delete');
      const result = await api('/api/auth/google/reauth/start', { method: 'POST', body: '{}' });
      location.assign(result.redirect_url);
    } catch (error) {
      sessionStorage.removeItem('googleReauthAction');
      $('#account-delete-error').textContent = errorMessage(error, 'Could not start Google confirmation.');
    }
    return;
  }
  if (accountGoogleLinked) {
    showAccountDeleteConfirmation({ email: accountEmailForDelete, google: true });
    return;
  }
  const passkeyConfirm = !$('#account-delete-passkey-row').hidden;
  showAccountDeleteConfirmation({ email: accountEmailForDelete, google: false, passkey: passkeyConfirm });
});

$('#account-delete-cancel').addEventListener('click', () => {
  $('#account-delete-shell').hidden = true;
  $('#app').hidden = false;
  if (sessionStorage.getItem('googleReauthAction') === 'delete') sessionStorage.removeItem('googleReauthAction');
  state.view = 'settings';
  showSettingsTab('account');
  history.replaceState(null, '', '/#settings/account');
});

$('#account-delete-confirm-form').addEventListener('submit', async event => {
  event.preventDefault();
  const form = new FormData(event.currentTarget);
  const formElement = event.currentTarget;
  const email = formElement.dataset.email || '';
  const google = formElement.dataset.google === '1';
  const passkey = formElement.dataset.passkey === '1';
  const button = $('button[type="submit"]', formElement);
  const typedEmail = String(form.get('confirm') || '').trim();
  $('#account-delete-confirm-error').textContent = '';
  if (typedEmail.toLowerCase() !== email.trim().toLowerCase()) {
    $('#account-delete-confirm-error').textContent = 'Enter the account email exactly to confirm deletion.';
    return;
  }
  button.disabled = true;
  try {
    if (passkey) await window.__confirmWithPasskey();
    const result = await api('/api/auth/account', { method: 'DELETE', body: JSON.stringify({ confirm: email, password: google || passkey ? '' : form.get('password') || '' }) });
    sessionStorage.removeItem('googleReauthAction');
    flash(result.message || 'Account deleted.');
    showLogin();
  } catch (error) {
    $('#account-delete-confirm-error').textContent = errorMessage(error, google ? 'Could not delete the account. Start deletion again to confirm with Google.' : 'Could not delete the account. Check your password and try again.');
    if (google) googleReauthConfirmedAt = 0;
    button.disabled = false;
  }
});

let entitySubmit = null;
// Monotonic id for the currently-open entity dialog. A submit captures it and
// only closes/updates the dialog if no newer openEntity() replaced it while the
// request (and its follow-up reloads) were in flight. Without this, a slow
// save's trailing close() shut a dialog the user had already reopened.
let entitySubmitSeq = 0;
function openEntity({ eyebrow, title, fields, submit, onMount, onSubmit }) { const dialog = $('#form-dialog'), form = $('#entity-form'); $('#dialog-title').textContent = title; $('#dialog-fields').innerHTML = fields; $('#dialog-submit').textContent = submit; $('#dialog-submit').disabled = false; $('#dialog-submit').hidden = false; $('#dialog-error').textContent = ''; entitySubmit = onSubmit; entitySubmitSeq += 1; form.onsubmit = handleEntitySubmit; dialog.showModal(); onMount?.(form); setTimeout(() => $('input:not([type="checkbox"]),select,textarea', form)?.focus(), 0); }
async function handleEntitySubmit(event) { const form = event.currentTarget, button = $('#dialog-submit'); if (event.submitter?.value === 'cancel') return; event.preventDefault(); if (!form.reportValidity()) return; const submit = entitySubmit, seq = entitySubmitSeq; button.disabled = true; $('#dialog-error').textContent = ''; try { await submit(form); if (seq === entitySubmitSeq) $('#form-dialog').close(); } catch (error) { if (seq === entitySubmitSeq) $('#dialog-error').textContent = errorMessage(error); } finally { if (seq === entitySubmitSeq) button.disabled = false; } }

function confirmAction({ title, copy, action, breaking = false, typeMatch = null, typeLabel = 'name' }) { return new Promise(resolve => { const dialog = $('#confirm-dialog'), form = $('form', dialog), checkWrap = $('#confirm-check-wrap'), check = $('#confirm-check'), typeWrap = $('#confirm-type-wrap'), typeInput = $('#confirm-type'), typeValue = $('#confirm-type-value'), typeCopy = $('#confirm-type-copy'), typeCopyState = $('#confirm-type-copy-state'), cancel = $('#confirm-cancel'); $('#confirm-title').textContent = title; $('#confirm-copy').textContent = copy; $('#confirm-action').textContent = action; $('#confirm-error').textContent = ''; checkWrap.hidden = !breaking; check.checked = false; typeWrap.hidden = !typeMatch; typeInput.value = ''; typeValue.textContent = typeMatch || ''; typeCopyState.textContent = ''; if (typeMatch) { $('#confirm-type-label').textContent = `Type the ${typeLabel} to confirm`; typeCopy.setAttribute('aria-label', `Copy the ${typeLabel} to confirm`); } cancel.onclick = () => dialog.close('cancel'); typeInput.onkeydown = event => { if (event.key !== 'Enter') return; event.preventDefault(); form.requestSubmit($('#confirm-action')); }; const valid = () => !typeMatch || typeInput.value === typeMatch; const close = event => { dialog.removeEventListener('close', close); resolve(dialog.returnValue === 'confirm' && (!breaking || check.checked) && valid()); }; form.onsubmit = event => { if (event.submitter?.value !== 'confirm') return; if (breaking && !check.checked) { event.preventDefault(); $('#confirm-error').textContent = 'Acknowledge the breaking client-facing change first.'; return; } if (typeMatch && !valid()) { event.preventDefault(); $('#confirm-error').textContent = `Type the ${typeLabel} exactly to confirm.`; } }; dialog.addEventListener('close', close); dialog.showModal(); if (typeMatch) setTimeout(() => typeInput.focus(), 0); }); }

function selectTextContent(selector) { const node = $(selector); const sel = window.getSelection(); sel.removeAllRanges(); const range = document.createRange(); range.selectNodeContents(node); sel.addRange(range); }
function selectSecretText() { selectTextContent('#secret-value'); }
function showSecret(secret, { baseUrl = `${location.origin}/v1`, baseUrlLabel = 'API Base URL' } = {}) { const secure = window.isSecureContext && navigator.clipboard?.writeText; $('#secret-value').textContent = secret; $('#secret-base-url-block').hidden = !baseUrl; $('#secret-base-url-label').textContent = baseUrlLabel; $('#api-base-url').textContent = baseUrl || ''; $('#copy-secret').hidden = !secure; $('#copy-api-base-url').hidden = !secure; $('#copy-state').textContent = ''; $('#api-base-url-copy-state').textContent = ''; $('#secret-dialog').showModal(); if (!secure) { selectSecretText(); $('#copy-state').textContent = 'Key selected — press Ctrl/Cmd+C to copy it.'; $('#api-base-url-copy-state').textContent = 'Select the URL to copy it manually.'; } }
$('#copy-secret').onclick = async () => { const text = $('#secret-value').textContent; const state = $('#copy-state'); if (!(window.isSecureContext && navigator.clipboard?.writeText)) return; try { await navigator.clipboard.writeText(text); state.textContent = 'Copied to clipboard.'; } catch { selectSecretText(); state.textContent = 'Clipboard copy was denied — press Ctrl/Cmd+C to copy it.'; } };
$('#confirm-type-copy').onclick = async () => { const text = $('#confirm-type-value').textContent; const state = $('#confirm-type-copy-state'); try { if (!(window.isSecureContext && navigator.clipboard?.writeText)) throw new Error('clipboard unavailable'); await navigator.clipboard.writeText(text); state.textContent = 'Copied to clipboard.'; } catch { selectTextContent('#confirm-type-value'); state.textContent = 'Clipboard copy was denied — select the text and press Ctrl/Cmd+C.'; } };
$('#copy-api-base-url').onclick = async () => { const text = $('#api-base-url').textContent; const state = $('#api-base-url-copy-state'); if (!(window.isSecureContext && navigator.clipboard?.writeText)) return; try { await navigator.clipboard.writeText(text); state.textContent = 'Base URL copied to clipboard.'; } catch { selectTextContent('#api-base-url'); state.textContent = 'Clipboard copy was denied — press Ctrl/Cmd+C to copy the URL.'; } };
$('#close-secret').onclick = () => { $('#secret-value').textContent = ''; $('#secret-dialog').close(); };

document.addEventListener('keydown', event => { if (event.key === '/' && !['INPUT', 'TEXTAREA', 'SELECT'].includes(document.activeElement.tagName)) { event.preventDefault(); const input = $(`#view-${state.view} input[role="searchbox"]`); input?.focus(); } });

// === ACTIVITY LIVING PANE ===
// The graph module + vendored D3 are lazy-loaded on first entry so other
// views never pay the download/parse cost. d3.min.js is same-origin
// (satisfies `script-src 'self'`); the CDN tag from the mockup is never used.
let activityGraphModule = null;
let activityGraphReady = false;
let activityGraphFailed = false;
// Latest catalogue snapshot for the pane; reassigned on refresh so the node
// click-through always reads current rows rather than the load-time closure.
let activityGraphData = { clients: [], virtualModels: [], models: [] };

// A live delta can reference a model or client added after the pane captured
// its catalogue. On that miss we re-fetch the catalogue and relabel the live
// nodes. The minimum interval bounds fetch frequency when an id the catalogue
// never carries keeps appearing (e.g. beyond the client page limit).
const ACTIVITY_CATALOGUE_MIN_INTERVAL = 5000;
let activityCatalogueRefreshTimer = 0;
let activityCatalogueRefreshing = false;
let activityCatalogueRefreshedAt = 0;
function noteActivityCatalogueMiss(ids) {
  if (!ids || !ids.length) return;
  scheduleActivityCatalogueRefresh();
}
function scheduleActivityCatalogueRefresh() {
  if (activityCatalogueRefreshing || activityCatalogueRefreshTimer) return;
  const wait = Math.max(0, ACTIVITY_CATALOGUE_MIN_INTERVAL - (Date.now() - activityCatalogueRefreshedAt));
  activityCatalogueRefreshTimer = setTimeout(() => {
    activityCatalogueRefreshTimer = 0;
    refreshActivityCatalogue();
  }, wait);
}
async function refreshActivityCatalogue() {
  if (activityCatalogueRefreshing || !activityGraphReady || state.view !== 'activity') return;
  activityCatalogueRefreshing = true;
  try {
    const [clients, virtualModels, models] = await Promise.all([
      api('/api/admin/client-keys?limit=200'),
      api('/api/admin/virtual-models?limit=200'),
      api('/api/admin/models?all=1'),
    ]);
    if (!activityGraphReady || state.view !== 'activity') return;
    activityGraphData = {
      clients: clients.data || [],
      virtualModels: virtualModels.data || [],
      models: models.data || [],
    };
    activityGraphModule.updateCatalogue(activityGraphData);
  } catch {
    // Best-effort: the pane keeps its raw-id fallback until the next miss.
  } finally {
    activityCatalogueRefreshing = false;
    activityCatalogueRefreshedAt = Date.now();
  }
}
async function ensureActivityGraph() {
  if (activityGraphModule) return activityGraphModule;
  if (activityGraphFailed) return null;
  try {
    if (typeof d3 === 'undefined') {
      await new Promise((resolve, reject) => {
        const tag = document.createElement('script');
        tag.src = '/d3.min.js';
        tag.onload = resolve;
        tag.onerror = () => reject(new Error('d3 load failed'));
        document.head.appendChild(tag);
      });
    }
    activityGraphModule = await import('/activity-graph.js');
    return activityGraphModule;
  } catch (error) {
    activityGraphFailed = true;
    flash('Activity graph could not load (D3 failed). The Settings table still works.', 'error');
    return null;
  }
}
// Activity has two panels: Live (graph + live requests) and History (the
// request log). The tab lives in the hash (#activity/history) so
// deep links and the back button work like the Settings tabs.
let activityTab = 'live';
function showActivityTab(tab) {
  activityTab = tab === 'history' ? 'history' : 'live';
  $$('[data-activity-tab]').forEach(btn => { const on = btn.dataset.activityTab === activityTab; btn.classList.toggle('active', on); btn.setAttribute('aria-selected', String(on)); btn.tabIndex = on ? 0 : -1; });
  $$('[data-activity-panel]').forEach(panel => { panel.hidden = panel.dataset.activityPanel !== activityTab; });
  if (activityTab === 'history') loadGlobalActivity();
}
$$('[data-activity-tab]').forEach(btn => btn.addEventListener('click', () => {
  const hash = btn.dataset.activityTab === 'history' ? '#activity/history' : '#activity';
  if (location.hash !== hash) history.pushState(null, '', hash);
  showActivityTab(btn.dataset.activityTab);
}));
$('[role="tablist"][aria-label="Activity views"]').addEventListener('keydown', event => {
  if (event.key !== 'ArrowLeft' && event.key !== 'ArrowRight') return;
  const next = activityTab === 'live' ? 'history' : 'live';
  const btn = $(`[data-activity-tab="${next}"]`);
  btn.click(); btn.focus(); event.preventDefault();
});
async function loadActivityView() {
  liveRequests.start();
  const token = ++state.loadToken;
  const mod = await ensureActivityGraph();
  if (token !== state.loadToken) return;
  if (!mod) return;
  try {
    // Catalogue payloads resolve live deltas into nodes. No providers fetch:
    // provider names arrive inside virtual targets and real models. No
    // activity seed: the pane starts empty and materializes legs from live
    // `activity` deltas only.
    const [clients, virtualModels, models] = await Promise.all([
      api('/api/admin/client-keys?limit=200'),
      api('/api/admin/virtual-models?limit=200'),
      api('/api/admin/models?all=1'),
    ]);
    if (token !== state.loadToken) return;
    activityGraphData = {
      clients: clients.data || [],
      virtualModels: virtualModels.data || [],
      models: models.data || [],
    };
    activityGraphReady = mod.init($('#view-activity'), {
      ...activityGraphData,
    }, {
      onNodeClick: node => openGraphActivity(node, activityGraphData),
    }) === true;
    // Seed currently-hot legs from live state in case deltas were missed
    // while the view was hidden (state keeps the client + leg lanes).
    if (activityGraphReady) noteActivityCatalogueMiss(mod.onSnapshotSeed({ inflight_client_routes: state.liveRoutes, inflight_targets: state.liveLegs }));
    if (activityGraphReady) mod.onCooldowns(state.usage?.target_cooldown || {});
  } catch (error) {
    flash(errorMessage(error), 'error');
  }
}
function openGraphActivity(node, data) {
  const id = node.id.slice(2);
  const item = node.kind === 'client'
    ? data.clients.find(client => client.id === id)
    : node.kind === 'route'
      ? data.virtualModels.find(model => model.id === id)
      : data.models.find(model => model.id === id);
  if (!item) {
    flash('Activity details are no longer available. Refresh the Activity view.', 'error');
    return;
  }
  if (node.kind === 'client') openActivity(item);
  else openModelActivity(item, node.kind === 'route' ? 'virtual' : 'real');
}
function destroyActivityView() {
  liveRequests.stop();
  if (activityGraphModule && activityGraphReady) {
    try { activityGraphModule.destroy(); } catch { /* teardown is best-effort */ }
  }
  activityGraphReady = false;
  if (activityCatalogueRefreshTimer) {
    clearTimeout(activityCatalogueRefreshTimer);
    activityCatalogueRefreshTimer = 0;
  }
}

// === LIVE REFRESH ===
// A single session-lifetime SSE connection pushes outcome deltas (resolution
// icons) and usage snapshots (token/cache counters). DOM writes are suppressed
// while a dialog is open and while the active view does not render the touched
// cells; state is always kept current so a reconcile paint on close/nav is
// instant.
const live = new LiveStream('/api/admin/live', { onAuthFailure: () => showLogin() });
const liveRequests = new LiveRequests($('#view-activity'), { api, h, date, when: relativeAge, requestIdentity, rowCache, errorClassSummary, errorRouteLabel, activityErrorBox: options => liveErrors.run(() => activityErrorBox(options)),
  removeErrorDetails: container => removeErrorDetails(container, liveErrors.details),
});
live.on('request', row => liveRequests.onRequest(row));
live.on('connection', payload => liveRequests.setConnection(payload.state));
let livePendingReconcile = false;
const liveDialogOpen = () => document.querySelector('dialog[open]') !== null;
const liveViewActive = (...views) => views.includes(state.view);

function markChanged(el) {
  if (!el || el.classList.contains('is-flip')) return;
  el.classList.add('is-flip');
  el.addEventListener('animationend', () => el.classList.remove('is-flip'), { once: true });
}

// Patch a single token cell (Mtok + Cache) from the current state. Mutates
// the existing .tok element in place: rebuilds inner HTML when the
// populated/empty structure changes, otherwise only flips the leaves whose
// text or class actually moved. The cell itself is never replaced, so
// repeated updates cannot nest .tok .tok and a token value reverting to
// zero always clears stale Mtok/cache markup.
function patchTokenCell(cell, tokens, pct, cost = null) {
  const row = cell.closest('[data-client-id], [data-model-id], [data-virtual-id]');
  const window = cell.dataset.window;
  let costs;
  if (row?.dataset.clientId) costs = state.usage?.client_cost?.[row.dataset.clientId];
  else if (row?.dataset.modelId) costs = state.usage?.real_cost?.[state.models.find(m => m.id === row.dataset.modelId)?.canonical_model_id];
  else if (row?.dataset.virtualId) costs = state.usage?.virtual_cost?.[state.virtualModels.find(m => m.id === row.dataset.virtualId)?.canonical_model_id];
  if (costs && !costs.estimated?.[window]) cell.dataset.costExact = 'true';
  else delete cell.dataset.costExact;
  // Once usage has arrived, a still-unknown cell is a genuine empty state, not
  // loading. Rebuild from the loading spinner to the "—"/populated structure.
  if (cell.querySelector('.tok-loading')) {
    if (tokLoading(tokens, pct, cost)) return;
    cell.removeAttribute('aria-busy');
    cell.innerHTML = renderTokInner(tokens, pct, false, cost);
    const first = $('b', cell);
    if (first) markChanged(first);
    return;
  }
  const costText = fmtCost(cost);
  const populated = Boolean(tokens) || (pct != null && !isNaN(pct)) || Boolean(costText);
  const numEl = cell.querySelector('.tok-amt > b');
  const cacheEl = $('.cache-hit b', cell);
  const costEl = $('.tok-cost b', cell);
  const hasStructured = Boolean(numEl) || Boolean(cacheEl);
  const cacheKnown = pct != null && !isNaN(pct);
  // When only a cost is present, the structure differs from the token shape;
  // rebuild so the cost line appears without a spurious Mtok/cache block.
  if (populated !== hasStructured || Boolean(costText) !== Boolean(costEl) || cacheKnown !== Boolean(cacheEl) || Boolean(tokens) !== Boolean(numEl)) {
    cell.innerHTML = renderTokInner(tokens, pct, false, cost);
    const newNum = $('b', cell);
    if (newNum) markChanged(newNum);
    const newCache = $('.cache-hit b', cell);
    if (newCache) markChanged(newCache);
    const newCost = $('.tok-cost b', cell);
    if (newCost) markChanged(newCost);
    return;
  }
  if (!populated) return;
  const t = fmtTok(tokens);
  const num = tokens ? t.n : '';
  const cache = cacheKnown ? `${Math.round(pct)}%` : '';
  if (numEl && numEl.textContent !== num) {
    numEl.textContent = num;
    const unitEl = numEl.nextElementSibling;
    if (unitEl && unitEl.tagName === 'SMALL') unitEl.textContent = t.unit;
    markChanged(numEl);
  }
  if (cacheEl && cacheEl.textContent !== cache) {
    cacheEl.textContent = cache;
    // The share is spelled out in the figure's tooltip, so it has to follow the
    // patched value or hover would report the previous snapshot's percentage.
    const cacheWrap = cacheEl.closest('.cache-hit');
    if (cacheWrap) cacheWrap.title = cache ? `${cache} of input tokens served from the provider cache` : '';
    markChanged(cacheEl);
  }
  if (costEl && costEl.textContent !== costText) {
    costEl.textContent = costText;
    markChanged(costEl);
  }
}

// Patch the resolution icon for one target line from the current state.
// Always refresh aria-label and title so the tooltip reflects the current
// sub-state (e.g. "No activity recorded" vs "No activity in 24h" share
// the same "neutral" class). SVG and class are only swapped when the
// resolution status itself changes.
function patchResolution(line, target) {
  const [status, label] = resolutionStatus(target);
  const indicator = $('.resolution-indicator', line);
  if (!indicator) return;
  const cls = `resolution-${status}`;
  const row = line.closest('tr[data-virtual-id]');
  const key = targetActivityKey(row?.dataset.virtualId || '', line.dataset.targetKey);
  const active = state.liveLegs[key]?.active > 0;
  const needsSwap = !indicator.classList.contains(cls) || !$('.resolution-indicator-spin', indicator);
  if (needsSwap) {
    indicator.innerHTML = `${RESOLUTION_ICONS[status]}<span class="resolution-indicator-spin" aria-hidden="true"></span>`;
  }
  indicator.className = `resolution-indicator ${cls}${active ? ' resolution-active' : ''}`;
  indicator.setAttribute('aria-label', active ? 'Target request in flight' : label);
  indicator.setAttribute('title', active ? 'Target request in flight' : label);
}

// Reconcile paint: apply the current state to every live cell in the active
// view. Called on snapshot, on dialog close, and on view navigation.
function reconcileLive() {
  if (liveDialogOpen()) { livePendingReconcile = true; return; }
  livePendingReconcile = false;
  // One-time correction after usage first arrives: a models table rendered under
  // a usage sort while usage was unknown is in catalogue order. Re-sort only if
  // the models view is active and the active sort is usage-based; a
  // canonical/provider sort needs no correction. If the view is elsewhere, drop
  // the flag — the next drawer render uses the current usage snapshot.
  if (modelsResortPending) {
    modelsResortPending = false;
    if (liveViewActive('providers') && $('#provider-drawer').classList.contains('open') && MODEL_USAGE_SORTS.has(sortState.column)) renderModels();
  }
  if (liveViewActive('virtual')) {
    state.virtualModels.forEach(model => {
      const row = $(`tr[data-virtual-id="${CSS.escape(model.id)}"]`);
      if (!row) return;
      (model.targets || []).forEach(target => {
        const key = target.provider_model_id || `${target.provider_name}/${target.upstream_model_id}`;
        const line = $(`[data-target-key="${CSS.escape(key)}"]`, row);
        if (line) patchResolution(line, target);
      });
      const canonical = model.canonical_model_id;
      ['1h', '24h', '7d'].forEach(window => {
        const cell = $(`.tok[data-window="${window}"]`, row);
        if (cell) patchTokenCell(cell, state.usage?.virtual_models?.[canonical]?.[window], state.usage?.virtual_cache?.[canonical]?.[window], state.usage?.virtual_cost?.[canonical]?.[window]);
      });
      patchVirtualSpinner(row, routeActivity(model.id));
    });
  }
  if (liveViewActive('providers')) {
    // Provider-card usage blocks (quota bars + router cost) depend on both the
    // quota snapshots and the usage envelope; re-render them whenever either
    // arrives so ordering never leaves a card blank.
    renderProviderUsage();
    // The envelope carries no quota section, so a check that started or
    // finished since the last quota read is invisible here. Pick it up
    // (throttled) rather than leaving a card on a stale "Refreshing" spinner.
    refreshQuotaFromLive();
    if ($('#provider-drawer').classList.contains('open')) {
      state.models.forEach(model => {
        const row = $(`tr[data-model-id="${CSS.escape(model.id)}"]`);
        if (!row) return;
        const canonical = model.canonical_model_id;
        ['1h', '24h', '7d'].forEach(window => {
          const cell = $(`.tok[data-window="${window}"]`, row);
          if (cell) patchTokenCell(cell, state.usage?.real_models?.[canonical]?.[window], state.usage?.real_cache?.[canonical]?.[window], state.usage?.real_cost?.[canonical]?.[window]);
        });
      });
    }
  }
  if (liveViewActive('clients')) {
    state.clients.forEach(client => {
      const row = $(`tr[data-client-id="${CSS.escape(client.id)}"]`);
      if (row) {
        ['1h', '24h', '7d'].forEach(window => {
          const cell = $(`.tok[data-window="${window}"]`, row);
          if (cell) patchTokenCell(cell, state.usage?.client_keys?.[client.id]?.[window], state.usage?.client_cache?.[client.id]?.[window], state.usage?.client_cost?.[client.id]?.[window]);
        });
        applyClientRoundel($('.status-roundel', row), client, state.liveRequests[client.id]);
      }
      const card = $(`article.client-card[data-client-id="${CSS.escape(client.id)}"]`);
      if (card) {
        ['1h', '24h', '7d'].forEach(window => {
          const cells = $$(`.tok[data-window="${window}"]`, card);
          const values = state.usage?.client_keys?.[client.id]?.[window];
          const caches = state.usage?.client_cache?.[client.id]?.[window];
          cells.forEach(cell => patchTokenCell(cell, values, caches, state.usage?.client_cost?.[client.id]?.[window]));
        });
        applyClientRoundel($('.status-roundel', card), client, state.liveRequests[client.id]);
      }
    });
  }
}

live.on('outcome', payload => {
  if (!state.usage) state.usage = {};
  if (!state.usage.target_last_outcome) state.usage.target_last_outcome = {};
// Only degrading outcomes update main-page target health. A genuine upstream
// failure degrades its target even when a later fallback served the request;
// skipped (never-called) and client-caused outcomes are non-degrading. The
// graph still receives every attempt's explicit outcome below.
  const degrading = new Set();
  for (const [key, outcome] of Object.entries(payload || {})) {
    if (outcome && outcome.degrading === false) continue;
    state.usage.target_last_outcome[key] = outcome;
    degrading.add(key);
  }
  if (liveViewActive('virtual') && !liveDialogOpen()) {
    state.virtualModels.forEach(model => (model.targets || []).forEach(target => {
      const key = target.provider_model_id || `${target.provider_name}/${target.upstream_model_id}`;
      if (!degrading.has(key)) return;
      const row = $(`tr[data-virtual-id="${CSS.escape(model.id)}"]`);
      const line = row && $(`[data-target-key="${CSS.escape(key)}"]`, row);
      if (line) patchResolution(line, target);
    }));
  }
  // Activity living pane: the explicit outcome colours the model roundel
  // (served/failed/skipped); the `activity` deltas drive the flow itself.
  if (liveViewActive('activity') && activityGraphReady && activityGraphModule) {
    try { activityGraphModule.onOutcome(payload); } catch { /* pane update is best-effort */ }
  }
});

live.on('snapshot', payload => {
  liveRequests.onSnapshot(payload.modules?.request_rows, payload.generated_at);
  if (!state.usage) state.usage = {};
  ['target_last_outcome', 'target_cooldown', 'target_health', 'virtual_models', 'client_keys', 'real_models', 'virtual_cache', 'client_cache', 'real_cache', 'client_cost', 'virtual_cost', 'real_cost', 'client_tokens', 'virtual_tokens', 'real_tokens', 'client_token_sources', 'virtual_token_sources', 'real_token_sources'].forEach(key => {
    if (payload[key] !== undefined) state.usage[key] = payload[key];
  });
  // The SSE baseline snapshot already carries the usage envelope, so mark it
  // fresh: a view load in the next USAGE_REUSE_MS window reuses it instead of
  // firing a redundant /api/admin/usage request on first open. markUsageReady
  // also flips the token placeholders from the loading spinner to real
  // values/empty and flags the one-time model-table re-sort.
  state.usageAt = Date.now(); markUsageReady();
  if (payload.modules?.inflight_clients !== undefined) state.liveRequests = payload.modules.inflight_clients || {};
  if (payload.modules?.inflight_client_routes !== undefined) state.liveRoutes = payload.modules.inflight_client_routes || {};
  if (payload.modules?.inflight_targets !== undefined) state.liveLegs = payload.modules.inflight_targets || {};
  // Activity living pane: seed currently-hot legs on every snapshot so a
  // missed delta self-heals without a refresh.
  if (liveViewActive('activity') && activityGraphReady && activityGraphModule) {
    try { noteActivityCatalogueMiss(activityGraphModule.onSnapshotSeed(payload.modules)); } catch { /* pane update is best-effort */ }
    try { activityGraphModule.onCooldowns(state.usage?.target_cooldown || {}); } catch { /* pane update is best-effort */ }
  }
  reconcileLive();
});

live.on('activity', delta => {
  // An explicit terminal skip carries full client + route + target context
  // but is not an in-flight request, so it must not touch the live counters.
  // Forward it to the graph (which paints the amber roundel) and stop.
  if (delta.result === 'skipped') {
    if (liveViewActive('activity') && activityGraphReady && activityGraphModule) {
      try { noteActivityCatalogueMiss(activityGraphModule.onActivityDelta(delta)); } catch { /* pane update is best-effort */ }
    }
    return;
  }
  // Single-ticket liveness: client deltas (with route ID) accumulate in both
  // liveRoutes (per client+route, for spinners and the Activity graph) and
  // liveRequests (per-client aggregate, for the client roundel); target deltas
  // accumulate in liveLegs. No separate route-level lane exists, so there is
  // nothing to double-count.
  if (delta.client_id) {
    const routeID = delta.id || '';
    const ticket = routeTicketKey(delta.client_id, routeID);
    const current = state.liveRoutes[ticket] || { active: 0, streaming: 0 };
    current.active += delta.active || 0;
    current.streaming += delta.streaming || 0;
    if (delta.id) current.routeID = delta.id;
    if (delta.requested_model) current.requestedModel = delta.requested_model;
    if (delta.resolved_model) current.resolvedModel = delta.resolved_model;
    if (current.active <= 0 && current.streaming <= 0) delete state.liveRoutes[ticket];
    else state.liveRoutes[ticket] = current;
    // Per-client aggregate for the client status roundel.
    const agg = state.liveRequests[delta.client_id] || { active: 0, streaming: 0 };
    agg.active += delta.active || 0;
    agg.streaming += delta.streaming || 0;
    if (agg.active <= 0 && agg.streaming <= 0) delete state.liveRequests[delta.client_id];
    else state.liveRequests[delta.client_id] = agg;
    if (liveViewActive('virtual') && !liveDialogOpen() && delta.id) {
      const row = $(`tr[data-virtual-id="${CSS.escape(delta.id)}"]`);
      if (row) patchVirtualSpinner(row, routeActivity(delta.id));
    }
    if (liveViewActive('clients') && !liveDialogOpen()) {
      const row = $(`tr[data-client-id="${CSS.escape(delta.client_id)}"]`);
      if (row) patchClientRoundelRow(row);
      const card = $(`article.client-card[data-client-id="${CSS.escape(delta.client_id)}"]`);
      if (card) {
        const client = state.clients.find(item => item.id === delta.client_id);
        if (client) applyClientRoundel($('.status-roundel', card), client, state.liveRequests[delta.client_id]);
      }
    }
  }
  if (delta.target_id) {
    const key = targetActivityKey(delta.id || '', delta.target_id);
    const current = state.liveLegs[key] || { active: 0 };
    current.active += delta.active || 0;
    if (current.active <= 0) delete state.liveLegs[key];
    else state.liveLegs[key] = current;
    if (liveViewActive('virtual') && !liveDialogOpen()) {
      const row = $(`tr[data-virtual-id="${CSS.escape(delta.id || '')}"]`, $('#virtual-body'));
      const line = row && $(`[data-target-key="${CSS.escape(delta.target_id)}"]`, row);
      const model = row && state.virtualModels.find(item => item.id === row.dataset.virtualId);
      const target = model && (model.targets || []).find(item => (item.provider_model_id || `${item.provider_name}/${item.upstream_model_id}`) === delta.target_id);
      if (line && target) patchResolution(line, target);
    }
  }
  // Activity living pane: client + target deltas drive the flow.
  if (liveViewActive('activity') && activityGraphReady && activityGraphModule) {
    try { noteActivityCatalogueMiss(activityGraphModule.onActivityDelta(delta)); } catch { /* pane update is best-effort */ }
  }
});

// Reconcile once when the last dialog closes.
$$('dialog').forEach(dialog => dialog.addEventListener('close', () => {
  if (!liveDialogOpen() && livePendingReconcile) reconcileLive();
}));

// Reconcile on view navigation so a freshly-rendered view reflects current state.
const liveNavigate = navigate;
navigate = function (view, options) {
  liveNavigate(view, options);
    if (liveViewActive('providers', 'virtual', 'clients')) reconcileLive();
  if (liveViewActive('activity') && activityGraphReady && activityGraphModule) {
    try { noteActivityCatalogueMiss(activityGraphModule.onSnapshotSeed({ inflight_client_routes: state.liveRoutes, inflight_targets: state.liveLegs })); } catch { /* pane update is best-effort */ }
    try { activityGraphModule.onCooldowns(state.usage?.target_cooldown || {}); } catch { /* pane update is best-effort */ }
  }
};

function liveStart() { live.start(); }
function liveStop() { live.stop(); liveRequests.stop(); }

// Analytics consent is stored client-side only. The analytics script is never
// requested until the visitor explicitly accepts; declining is remembered so
// the banner is not shown again. The script origin is a server-side CSP
// concern (see securityHeaders), so this layer only decides whether to load it.
const ANALYTICS_CONSENT_KEY = 'tiller_analytics_consent';

function storedAnalyticsConsent() {
  try {
    const value = localStorage.getItem(ANALYTICS_CONSENT_KEY);
    return value === 'accepted' || value === 'declined' ? value : null;
  } catch { return null; }
}

function setStoredAnalyticsConsent(choice) {
  try { localStorage.setItem(ANALYTICS_CONSENT_KEY, choice); } catch { /* storage unavailable */ }
}

// Third-party analytics runs in an isolated document, never in this one.
//
// The vendor script is mounted inside /analytics-frame.html as a sandboxed
// iframe. The sandbox carries no `allow-same-origin`, so the frame gets an
// opaque origin: it cannot read this document, cannot read cookies, and its
// requests to /api/... are cross-origin and uncredentialed. The analytics
// origin is also absent from this document's Content-Security-Policy, so even
// a compromised vendor script has no reachable credential or API surface here.
// See analyticsFrameCSP in internal/server/analytics.go.
const ANALYTICS_FRAME_PATH = '/analytics-frame.html';

function mountAnalyticsFrame(options) {
  if (!options || !options.script_url) return;
  if (document.querySelector('iframe[data-tiller-analytics]')) return;
  const params = new URLSearchParams();
  params.set('src', options.script_url);
  if (options.provider) params.set('provider', options.provider);
  if (options.site_id) params.set('site', options.site_id);
  if (options.provider === 'umami') params.set('page', location.pathname);
  const frame = document.createElement('iframe');
  // allow-scripts only: no allow-same-origin, no allow-popups, no
  // allow-top-navigation, no allow-forms, no allow-modals.
  frame.setAttribute('sandbox', 'allow-scripts');
  frame.setAttribute('referrerpolicy', 'no-referrer');
  frame.setAttribute('aria-hidden', 'true');
  frame.setAttribute('tabindex', '-1');
  frame.dataset.tillerAnalytics = '1';
  frame.hidden = true;
  frame.src = `${ANALYTICS_FRAME_PATH}?${params.toString()}`;
  document.body.appendChild(frame);
}

async function setupAnalyticsConsent() {
  // The operator console has no consent banner and, when served on its own
  // origin/port, no customer analytics endpoint — probing it only produced a
  // 404 in the browser console.
  if (isPlatformRoute()) return;
  let options;
  try { options = await api('/api/analytics/options'); } catch { return; }
  if (!options || !options.enabled) return;
  const decision = storedAnalyticsConsent();
  if (decision === 'accepted') { mountAnalyticsFrame(options); return; }
  if (decision === 'declined') return;
  const banner = $('#analytics-consent');
  if (!banner) return;
  banner.hidden = false;
  $('#analytics-accept').onclick = () => { setStoredAnalyticsConsent('accepted'); banner.hidden = true; mountAnalyticsFrame(options); };
  $('#analytics-decline').onclick = () => { setStoredAnalyticsConsent('declined'); banner.hidden = true; };
}

(async function initialise() {
  try {
    if (sessionHint()) showBootSkeleton();
    const runtime = await fetch('/api/runtime', { credentials: 'same-origin' }).then(res => res.json());
    runtimeMode = runtime.mode === 'hosted' ? 'hosted' : 'local';
    $('#logging-privacy').hidden = runtimeMode !== 'hosted';
    if (runtimeMode === 'hosted') {
      $('#login-identity-label').firstChild.textContent = 'Email ';
      $('#login-submit').textContent = 'Sign in';
      // The platform console has its own sign-in form and its own session
      // endpoint; /api/auth/options is a customer-app route and 404s here.
      // runtimeProbeDone is set below, after the probe resolves: showLogin()
      // must not re-probe on top of boot.
      if (!isPlatformRoute()) {
        try { hostedAuthOptions = await api('/api/auth/options'); } catch { hostedAuthOptions = {}; }
      } else {
        // The console's challenge settings come from its own probe; the session
        // probe below only reports them on the 401 path.
        await probePlatformLogin();
      }
      await setupAnalyticsConsent();
    } else {
      runtimeSetupRequired = Boolean(runtime.setup_required);
      runtimeWizardEnabled = Boolean(runtime.wizard_enabled);
      runtimePasskeysEnabled = Boolean(runtime.passkeys_enabled);
    }
    runtimeProbeDone = true;
    applyAccountTabVisibility();
    // A first-run local instance shows the credential page instead of login;
    // skip the session probe entirely so a stale cookie cannot bounce to login.
    if (runtimeSetupRequired) { showLogin(); return; }
    const path = location.pathname;
    const query = new URLSearchParams(location.search);
    const token = query.get('token');
    if (runtimeMode === 'hosted' && isPlatformRoute(path)) {
      try {
        const session = await api('/api/platform/session');
        state.csrf = session.csrf_token;
        setSessionHint(true);
        hideBoot();
        $('#login-shell').hidden = true;
        $('#platform-shell').hidden = false;
        showPlatformExposure(session);
        await selectPlatformTab(platformTabFromHash(), { push: false });
      } catch (error) {
        showLogin();
        // The console cannot read /api/auth/options, so the 401 probe is where
        // it learns whether this deployment challenges console logins.
        if (error.data?.turnstile_enabled) mountOptionalAuthCaptcha('platform-login-form', error.data);
      }
      return;
    }
    if (runtimeMode === 'hosted' && path === '/verify-email' && token) {
      authView('verify-panel');
      $('#verify-message').textContent = 'Choose a password to finish verifying your email.';
      const verifyForm = $('#verify-form'); verifyForm.hidden = false;
      verifyForm.onsubmit = async event => {
        event.preventDefault(); $('#verify-error').textContent = '';
        try {
          const result = await api('/api/auth/verify-email', { method: 'POST', body: JSON.stringify({ token, password: new FormData(verifyForm).get('password') }) });
          history.replaceState(null, '', '/login'); verifyForm.reset(); verifyForm.hidden = true;
          if (result && result.authenticated) { $('#verify-message').textContent = 'Your email is verified.'; showApp(result); return; }
          $('#verify-message').textContent = 'Your email is verified.'; $('#verify-login').hidden = false;
        } catch (error) {
          $('#verify-error').textContent = errorMessage(error, 'Verification failed.');
          if (error.code !== 'invalid_password') { verifyForm.hidden = true; $('#verify-email-wrap').hidden = false; exposeResend('#resend-verification', '#verify-email', '#verify-error'); }
        }
      };
      return;
    }
    if (runtimeMode === 'hosted' && path === '/reset-password' && token) authView('reset-form');
    else if (runtimeMode === 'hosted' && query.get('google_signup') === '1') {
      history.replaceState(null, '', '/login');
      authView('google-consent-form');
      return;
    }
    else if (runtimeMode === 'hosted' && path === '/confirm-email-change' && token) {
      authView('verify-panel');
      try {
        const result = await api('/api/auth/email-change/confirm', { method: 'POST', body: JSON.stringify({ token }) });
        $('#verify-message').textContent = `Your email address is now ${result.email}.`;
        $('#verify-login').hidden = false;
        history.replaceState(null, '', '/login');
      } catch (error) {
        $('#verify-message').textContent = '';
        showAuthError('verify-error', error, 'This email-change link is invalid or expired.');
      }
      return;
    }
    else if (runtimeMode === 'hosted' && path.startsWith('/legal/')) {
      await showLegalDocument(path.slice('/legal/'.length));
      return;
    }
    else {
      state.view = viewFromHash();
      const sessionPath = runtimeMode === 'hosted' ? '/api/auth/session' : '/api/admin/session';
      const authError = runtimeMode === 'hosted' ? query.get('auth_error') : '';
      const googleLinked = runtimeMode === 'hosted' && query.get('google_linked') === '1';
      const googleReauth = runtimeMode === 'hosted' && query.get('google_reauth') === '1';
      const googleAction = sessionStorage.getItem('googleReauthAction') || '';
      if (googleReauth) googleReauthConfirmedAt = Date.now();
      if (authError || googleLinked || googleReauth) history.replaceState(null, '', location.pathname + location.hash);
      try {
        const session = await api(sessionPath);
        if (googleReauth && googleAction === 'delete') {
          state.csrf = session.csrf_token;
          setSessionHint(true);
          const profile = await api('/api/auth/account');
          accountEmailForDelete = profile.email;
          showAccountDeleteConfirmation({ email: profile.email, google: true });
          history.replaceState(null, '', '/#settings/account');
          return;
        }
        showApp(session);
        if (googleLinked) flash('Google is linked to your account.');
        else if (googleReauth) {
          flash('Google confirmed your identity.');
          if (googleAction === 'unlink') {
            try {
              await api('/api/auth/account/google', { method: 'DELETE' });
              flash('Google was unlinked. Password sign-in is restored.');
            } catch (error) { $('#account-google-error').textContent = `${errorMessage(error, 'Google could not be unlinked.')} Start Unlink Google again to confirm with Google.`; }
          }
          if (googleAction === 'email') {
            const newEmail = sessionStorage.getItem('googleReauthEmail') || '';
            try {
              const result = await api('/api/auth/account/email', { method: 'POST', body: JSON.stringify({ new_email: newEmail, password: '' }) });
              $('#account-email-form').reset();
              $('#account-email-error').style.color = 'var(--green)';
              $('#account-email-error').textContent = result.message || 'Check the new address for a confirmation link.';
            } catch (error) { $('#account-email-error').textContent = `${errorMessage(error, 'Could not start the email change.')} Confirm with Google again and retry.`; }
            sessionStorage.removeItem('googleReauthEmail');
          }
          if (googleAction === 'passkeys') {
            await loadAccount();
            flash('Google confirmed your identity. Choose Add a passkey or Remove to continue.');
          }
          if (googleAction === 'unlink') await loadAccount();
          sessionStorage.removeItem('googleReauthAction');
        }
        else if (authError) flash(googleAuthErrorMessage(authError), 'error');
      } catch {
        showLogin();
        if (authError) $('#login-error').textContent = googleAuthErrorMessage(authError);
      }
    }
  } catch { showLogin(); }
})();

function googleAuthErrorMessage(code) {
  const messages = {
    google_failed: 'Google sign-in could not be completed. Try again.',
    google_expired: 'That Google sign-in link expired. Start again.',
    google_unavailable: 'Google sign-in is temporarily unavailable.',
    google_link_required: 'This Google email already has a Tiller account. Sign in to that account first, then try Google sign-in again.',
    google_link_challenge_required: 'This Google email already has a Tiller account. Sign in with your password to continue, and we will offer to link Google.',
    google_already_linked: 'That Google account is already linked to a Tiller account.',
    google_session_expired: 'Your Tiller session expired. Sign in and try again.',
    signup_unavailable: 'Signup is currently unavailable.',
  };
  return messages[code] || 'Google sign-in could not be completed. Try again.';
}

// platformErrorElementID maps a platform tab to the element that renders its
// load error. The ids are not uniform (overview/audit/mail differ from the tab
// name), and a wrong guess silently swallows the failure, so keep them here.
function platformErrorElementID(tab) {
  const map = {
    overview: '#platform-overview-error',
    users: '#platform-users-error',
    plans: '#platform-plans-error',
    mail: '#platform-mail-settings-error',
    logs: '#platform-audit-error',
    legal: '#platform-legal-error',
    settings: '#platform-settings-error',
    telemetry: '#platform-telemetry-error',
  };
  return map[tab] || '';
}

async function loadPlatformDashboard(tab = state.platformTab) {
  if (tab === 'overview') {
    $('#platform-overview-error').textContent = '';
    $('#hosted-analytics-status').textContent = 'Loading hosted traffic…';
    $('#hosted-analytics-details').hidden = true;
    $('#platform-overview-metrics').innerHTML = [
      metric('…', 'Accounts'), metric('…', 'Active accounts'), metric('…', 'Pending accounts'),
      metric('…', 'Suspended accounts'), metric('…', 'Users'), metric('…', 'Requests · 24h'),
      metric('…', 'Tokens · 24h'), metric('…', 'Requests · 7d'), metric('…', 'Tokens · 7d'),
    ].join('');
    const stats = await api('/api/platform/stats');
    const accounts = stats.accounts || {};
    const usage = stats.usage || {};
    const usageValue = value => stats.usage_available === false ? 'Unavailable' : formatCount(value);
    const accountValue = value => value == null ? '—' : formatCount(value);
    $('#platform-overview-metrics').innerHTML = [
      metric(accountValue(accounts.accounts), 'Accounts'),
      metric(accountValue(accounts.active_accounts), 'Active accounts'),
      metric(accountValue(accounts.pending_accounts), 'Pending accounts'),
      metric(accountValue(accounts.suspended_accounts), 'Suspended accounts'),
      metric(accountValue(accounts.users), 'Users'),
      metric(usageValue(usage.requests_24h), 'Requests · 24h'),
      metric(stats.usage_available === false ? 'Unavailable' : formatMetricTotal(usage.tokens_24h), 'Tokens · 24h'),
      metric(usageValue(usage.requests_7d), 'Requests · 7d'),
      metric(stats.usage_available === false ? 'Unavailable' : formatMetricTotal(usage.tokens_7d), 'Tokens · 7d'),
    ].join('');
    $('#platform-overview-error').textContent = stats.usage_available === false ? 'Request and token totals are unavailable because the Activity store could not be read.' : '';
    renderHostedAnalytics(stats.hosted_analytics);
    return;
  }
  if (tab === 'users') {
    const token = ++state.platformUsersLoadToken;
    if (!state.platformPlanData.length) await loadPlatformPlans();
    if (token !== state.platformUsersLoadToken) return;
    const params = new URLSearchParams({ limit: '100', offset: String(state.platformUsersOffset) });
    if (state.platformUsersSearch) params.set('search', state.platformUsersSearch);
    const users = await api(`/api/platform/users?${params}`);
    if (token !== state.platformUsersLoadToken) return;
    const userRows = users.data || [];
    const userStats = users.stats || [];
    $('#platform-users-list').innerHTML = userRows.map((user, index) => {
      const stats = userStats[index] || {};
      const usage = stats.usage || {};
      const usageValues = stats.usage_available === false
        ? '<span class="platform-user-usage-unavailable">Usage unavailable</span>'
        : [
            `1h ${formatCount(usage.requests_1h)} req · ${formatCount(usage.tokens_1h)} tok`,
            `24h ${formatCount(usage.requests_24h)} req · ${formatCount(usage.tokens_24h)} tok`,
            `7d ${formatCount(usage.requests_7d)} req · ${formatCount(usage.tokens_7d)} tok`,
          ].join(' · ');
      const resourceValues = [
        `${formatCount(stats.providers)} providers`,
        `${formatCount(stats.client_keys)} client keys`,
        `${formatCount(stats.virtual_models)} virtual models`,
        `${formatCount(stats.models)} models`,
      ].join(' · ');
      const statsLine = `<div class="platform-user-stats"><small>${resourceValues}</small><small>${usageValues}</small></div>`;
      return `<div class="platform-list-item"><strong>${h(user.email)}</strong><small>${h(user.account_id)} · ${h(user.plan)} · <span class="platform-status ${user.account_status === 'active' ? 'good' : 'bad'}">${h(user.account_status)}</span></small>${statsLine}<div class="platform-list-actions">${user.account_status === 'deleting' ? `<button class="btn btn-small btn-danger" data-account-retry="${h(user.account_id)}">Retry deletion</button>` : `<span class="plan-assign"><select class="plan-select" data-account-plan="${h(user.account_id)}" aria-label="Plan for ${h(user.email)}">${planOptionList(user.plan)}</select><button class="btn btn-small btn-secondary" data-account-plan-save="${h(user.account_id)}">Save plan</button></span><button class="btn btn-small btn-secondary" data-account-status="${h(user.account_id)}" data-status="${user.account_status === 'suspended' ? 'active' : 'suspended'}">${user.account_status === 'suspended' ? 'Unsuspend' : 'Suspend'}</button><button class="btn btn-small btn-danger" data-account-delete="${h(user.account_id)}">Delete</button>`}</div></div>`;
    }).join('') || '<p class="meta-line">No hosted users.</p>';
    $('#platform-users-count').textContent = userRows.length ? `${state.platformUsersOffset + 1}–${state.platformUsersOffset + userRows.length}` : '0 results';
    $('#platform-users-prev').disabled = state.platformUsersOffset === 0;
    $('#platform-users-next').disabled = state.platformUsersOffset >= 10000 || !users.has_more;
    $('#platform-users-error').textContent = '';
    return;
  }
  if (tab === 'plans') { await loadPlatformPlans(); return; }
  if (tab === 'mail') { await loadPlatformMail(); return; }
  if (tab === 'logs') { await loadPlatformAudit(); return; }
  if (tab === 'legal') { await loadPlatformLegal(); return; }
  if (tab === 'settings') { await Promise.all([loadPlatformSettings(), loadPlatformAnalytics()]); return; }
  if (tab === 'telemetry') { await loadTelemetry('platform'); return; }
}

function renderHostedAnalytics(analytics) {
  const days = analytics?.days ?? [];
  let message = 'Hosted traffic totals are unavailable.';
  if (analytics?.available) {
    if (analytics.enabled) message = days.length ? 'Page loads can include bots and repeat loads.' : 'Counting is enabled. No totals yet.';
    else message = days.length ? 'Counting is off. Showing retained totals.' : 'Counting is off. Enable it in Settings.';
  }
  $('#hosted-analytics-status').textContent = message;
  $('#hosted-analytics-details').hidden = !days.length;
  $('#hosted-analytics-days').innerHTML = days.map(day => `<tr><th scope="row">${h(day.day)}</th><td>${formatCount(day.app_loads)}</td><td>${formatCount(day.privacy_loads)}</td><td>${formatCount(day.terms_loads)}</td><td>${formatCount(day.signups)}</td></tr>`).join('');
}

function setPlatformStatsUnavailable(message) {
  renderHostedAnalytics();
  $('#platform-overview-metrics').innerHTML = [
    metric('—', 'Accounts'), metric('—', 'Active accounts'), metric('—', 'Pending accounts'),
    metric('—', 'Suspended accounts'), metric('—', 'Users'), metric('Unavailable', 'Requests · 24h'),
    metric('Unavailable', 'Tokens · 24h'), metric('Unavailable', 'Requests · 7d'), metric('Unavailable', 'Tokens · 7d'),
  ].join('');
  $('#platform-overview-error').textContent = message;
}

function formatMetricTotal(value) {
  const formatted = formatCount(value);
  return formatted === '—' ? formatted : `${formatted} tokens`;
}

function formatCount(value) {
  return value == null ? '—' : new Intl.NumberFormat().format(value);
}

async function loadPlatformSettings() {
  const settings = await api('/api/platform/settings');
  const form = $('#platform-settings-form');
  form.elements.hosted_signup_enabled.checked = !!settings.hosted_signup_enabled;
  form.elements.prevent_search_indexing.checked = !!settings.prevent_search_indexing;
  form.elements.audit_retention_days.value = settings.audit_retention_days;
  form.elements.google_signin_enabled.checked = !!settings.google?.enabled;
  form.elements.google_client_id.value = settings.google?.client_id || '';
  form.elements.google_client_secret.value = '';
  form.elements.clear_google_client_secret.checked = false;
  form.elements.turnstile_enabled.checked = !!settings.turnstile?.enabled;
  form.elements.turnstile_site_key.value = settings.turnstile?.site_key || '';
  form.elements.turnstile_secret.value = '';
  form.elements.clear_turnstile_secret.checked = false;
  $('#google-settings-status').textContent = `Client secret ${settings.google?.secret_configured ? 'stored' : 'missing'}. Redirect URI: ${settings.google?.redirect_uri || ''}`;
  $('#turnstile-settings-status').textContent = `Secret key ${settings.turnstile?.secret_configured ? 'stored' : 'missing'}. Challenge hostname: ${settings.turnstile?.hostname || ''}`;
  $('#platform-settings-error').textContent = '';
}

async function loadPlatformAnalytics() {
  const settings = await api('/api/platform/settings');
  const form = $('#platform-analytics-form');
  form.elements.analytics_totals_enabled.checked = !!settings.analytics?.totals_enabled;
  form.elements.analytics_umami_events_enabled.checked = !!settings.analytics?.umami_events_enabled;
  form.elements.analytics_enabled.checked = !!settings.analytics?.enabled;
  form.elements.analytics_provider.value = settings.analytics?.provider || 'umami';
  form.elements.analytics_script_url.value = settings.analytics?.script_url || '';
  form.elements.analytics_site_id.value = settings.analytics?.site_id || '';
  applyAnalyticsProviderVisibility(form.elements.analytics_provider.value);
  $('#platform-analytics-error').textContent = '';
}

function applyAnalyticsProviderVisibility(provider) {
  const form = $('#platform-analytics-form');
  if (!form) return;
  const label = form.elements.analytics_site_id.closest('label');
  if (label) label.hidden = provider === 'custom';
  $('#analytics-umami-events-settings').hidden = provider !== 'umami';
}

async function loadPlatformMail() {
  const errorEl = $('#platform-mail-settings-error');
  const form = $('#platform-mail-settings-form');
  // Load the settings first and populate the form before touching anything
  // cosmetic. If this throws, the caller reports it and the form keeps its
  // existing values; never hide the From fields on a failed read.
  const settings = await api('/api/platform/settings');
  if (errorEl) { errorEl.textContent = ''; errorEl.style.color = ''; }
  const locked = $('#platform-mail-secrets-locked');
  if (locked) {
    locked.hidden = !settings.mail?.secrets_locked;
    locked.textContent = settings.mail?.secrets_locked
      ? 'Mail secrets could not be decrypted. Check TILLER_MASTER_KEY or TILLER_MASTER_KEY_FILE. Sender fields below are unaffected.'
      : '';
  }
  form.elements.mail_provider.value = settings.mail?.provider || '';
  applyMailProviderVisibility(settings.mail?.provider || '');
  form.elements.mail_from.value = settings.mail?.from || '';
  form.elements.mail_from_name.value = settings.mail?.from_name || '';
  form.elements.mail_smtp_host.value = settings.mail?.smtp_host || '';
  form.elements.mail_smtp_username.value = settings.mail?.smtp_username || '';
  form.elements.mail_smtp_port.value = settings.mail?.smtp_port || '';
  form.elements.mail_smtp_mode.value = settings.mail?.smtp_mode || 'starttls';
  form.elements.mail_resend_api_key.value = '';
  form.elements.mail_brevo_api_key.value = '';
  form.elements.mail_smtp_password.value = '';
  $('#platform-mail-status').textContent = settings.mail?.configured ? `Mail configured (${settings.mail.provider}); secret ${settings.mail.secret_configured ? 'stored' : 'missing'}.` : 'Mail is not configured.';
  // The queue card is independent of the settings form: a queue failure must
  // not abort the field population above or hide it behind an error.
  let queue;
  try {
    queue = await api('/api/platform/mail/queue');
  } catch (queueError) {
    $('#platform-mail-queued').textContent = '—';
    $('#platform-mail-sent').textContent = '—';
    $('#platform-mail-dead').textContent = '—';
    $('#platform-mail-log').innerHTML = '';
    const queueEl = $('#platform-mail-error');
    if (queueEl) queueEl.textContent = errorMessage(queueError, 'Could not load the mail queue.');
    return;
  }
  const queueEl = $('#platform-mail-error');
  if (queueEl) queueEl.textContent = '';
  $('#platform-mail-queued').textContent = queue.queued;
  $('#platform-mail-sent').textContent = queue.sent_recent;
  $('#platform-mail-dead').textContent = queue.dead_recent;
  $('#platform-mail-log').innerHTML = (queue.log || []).map(row => {
    const attempts = Number(row.attempts) === 1 ? '1 attempt' : `${h(row.attempts)} attempts`;
    const timestampLabel = row.sent_at ? 'sent' : row.dead_at ? 'failed' : 'queued';
    const timestamp = row.sent_at || row.dead_at || row.created_at;
    const providerID = row.provider_message_id ? `<small>Provider message ID: ${h(row.provider_message_id)}</small>` : '';
    return `<div class="platform-list-item"><strong>${h(mailTypeLabel(row.type))}</strong><small>${h(row.recipient)} · ${h(row.status)} · ${attempts} · ${timestampLabel} ${h(date(timestamp))}</small>${providerID}</div>`;
  }).join('') || '<p class="meta-line">No recent mail.</p>';
  $('#platform-mail-error').textContent = '';
  $('#platform-mail-settings-error').textContent = '';
}

async function loadPlatformAudit() {
  const audit = await api(`/api/platform/audit?limit=100&offset=${state.platformAuditOffset}`);
  const rows = audit.data || [];
  $('#platform-audit-list').innerHTML = rows.map(row => `<div class="platform-list-item"><strong>${h(row.event)}</strong><small>${h(row.created_at)} · ${h(row.actor_type)}${row.target_type ? ` · ${h(row.target_type)}: ${h(row.target_id || '')}` : ''} · ${h(row.outcome)}</small><small>${h(formatAuditMetadata(row.metadata))}</small></div>`).join('') || '<p class="meta-line">No platform events.</p>';
  $('#platform-audit-count').textContent = rows.length ? `${state.platformAuditOffset + 1}–${state.platformAuditOffset + rows.length}` : '0 events';
  $('#platform-audit-prev').disabled = state.platformAuditOffset === 0;
  $('#platform-audit-next').disabled = state.platformAuditOffset >= 10000 || !audit.has_more;
  $('#platform-audit-error').textContent = '';
}

function formatAuditMetadata(raw) {
  try {
    const metadata = typeof raw === 'string' ? JSON.parse(raw) : raw;
    if (!metadata || typeof metadata !== 'object') return '';
    return Object.entries(metadata).map(([key, value]) => `${key}: ${value}`).join(' · ');
  } catch { return ''; }
}

// mailTypeLabel turns a mail_outbox type into a short human label for the
// operator log; unknown types fall through to the raw value.
function mailTypeLabel(type) {
  const labels = { verify_email: 'Verification', password_reset: 'Password reset', email_change_confirm: 'Email change', email_change_warning: 'Email change warning' };
  return labels[type] || type;
}

// planOptionList builds the <option> set for an account's plan dropdown from
// the loaded plan catalogue, keeping the account's current plan selected even if
// it is no longer in the catalogue.
function planOptionList(current) {
  const names = state.platformPlans.slice();
  if (current && !names.includes(current)) names.push(current);
  return names.map(name => `<option value="${h(name)}"${name === current ? ' selected' : ''}>${h(name)}</option>`).join('');
}

// PLAN_FIELDS drives both the caps dialog and the row summary.
const PLAN_FIELDS = [['max_providers', 'Providers'], ['max_client_keys', 'Client keys'], ['max_virtual_models', 'Virtual models'], ['max_concurrent_streams', 'Streams'], ['activity_retention_days', 'Retention days'], ['monthly_requests', 'Monthly requests']];

// planSummary is the compact one-line cap readout shown on each plan row.
function planSummary(plan) {
  return PLAN_FIELDS.map(([key, label]) => `${plan[key] === -1 ? '∞' : h(plan[key])} ${h(label.toLowerCase())}`).join(' · ');
}

// openPlanEditor opens the shared entity dialog to add or edit a plan. The name
// is renameable on edit (the backend repoints account assignments); add
// requires a lowercase slug. Cancel comes from the dialog itself.
function openPlanEditor(plan) {
  const editing = Boolean(plan);
  const nameRules = editing ? '' : ' pattern="[a-z0-9][a-z0-9_-]{0,63}" title="Lowercase letters, digits, dashes or underscores" required';
  const nameField = `<label>Name<input name="name" type="text" value="${editing ? h(plan.name) : ''}" placeholder="e.g. pro"${nameRules} autocomplete="off" spellcheck="false" data-1p-ignore data-lpignore="true" data-bwignore data-form-type="other"></label>`;
  const caps = PLAN_FIELDS.map(([key, label]) => `<label>${h(label)}<input autocomplete="off" type="number" min="-1" name="${key}" value="${editing ? h(plan[key]) : '-1'}" data-1p-ignore data-lpignore="true" data-bwignore data-form-type="other"></label>`).join('');
  openEntity({
    eyebrow: editing ? 'EDIT PLAN' : 'NEW PLAN',
    title: editing ? `Edit ${plan.name}` : 'Add plan',
    fields: nameField + `<div class="platform-plan-fields">${caps}</div>`,
    submit: editing ? 'Save plan' : 'Add plan',
    onSubmit: async form => {
      const values = new FormData(form);
      const name = String(values.get('name') || '').trim();
      if (!name) throw new Error('Enter a plan name.');
      const payload = { name };
      for (const [key] of PLAN_FIELDS) payload[key] = Number(values.get(key));
      if (editing) await api(`/api/platform/plans/${encodeURIComponent(plan.name)}`, { method: 'PUT', body: JSON.stringify(payload) });
      else await api('/api/platform/plans', { method: 'POST', body: JSON.stringify(payload) });
      flash(editing ? 'Plan saved.' : 'Plan added.');
      await loadPlatformDashboard('plans');
    },
  });
}

// loadPlatformPlans renders the entitlements catalogue as compact rows. A row
// (or its Edit button) opens the caps dialog; Delete is guarded server-side.
async function loadPlatformPlans() {
  const list = $('#platform-plans-list'); if (!list) return;
  try {
    const result = await api('/api/platform/plans');
    const plans = result.data || [];
    state.platformPlans = plans.map(plan => plan.name);
    state.platformPlanData = plans;
    const select = $('#platform-signup-plan');
    select.innerHTML = plans.map(plan => `<option value="${h(plan.name)}">${h(plan.name)}</option>`).join('');
    select.value = result.signup_default_plan;
    list.innerHTML = plans.map(plan => `<div class="platform-list-item platform-plan-row" data-plan="${h(plan.name)}" role="button" tabindex="0"><div><strong>${h(plan.name)}</strong><small>${planSummary(plan)}</small></div><div class="platform-list-actions"><button class="btn btn-small btn-secondary" type="button" data-plan-edit="${h(plan.name)}">Edit</button><button class="btn btn-small btn-danger" type="button" data-plan-delete="${h(plan.name)}">Delete</button></div></div>`).join('') || '<p class="meta-line">No plans.</p>';
    $('#platform-plans-error').textContent = '';
  } catch (error) {
    $('#platform-plans-error').textContent = errorMessage(error, 'Could not load plans.');
  }
}

// loadPlatformLegal renders the editable legal documents.
async function loadPlatformLegal() {
  const list = $('#platform-legal-list'); if (!list) return;
  try {
    const result = await api('/api/platform/legal');
    list.innerHTML = (result.data || []).map(doc => `<form class="platform-legal-form" data-slug="${h(doc.slug)}"><strong>${h(doc.title)}</strong><label>Title<input autocomplete="off" type="text" name="title" value="${h(doc.title)}" data-1p-ignore data-lpignore="true" data-bwignore data-form-type="other"></label><label>Body<textarea autocomplete="off" name="body" rows="8" data-1p-ignore data-lpignore="true" data-bwignore data-form-type="other">${h(doc.body)}</textarea></label><button class="btn btn-small btn-secondary" type="submit">Publish</button></form>`).join('') || '<p class="meta-line">No documents.</p>';
    $('#platform-legal-error').textContent = '';
  } catch (error) {
    $('#platform-legal-error').textContent = errorMessage(error, 'Could not load legal documents.');
  }
}

function planForRow(el) { return state.platformPlanData.find(plan => plan.name === el.dataset.plan) || null; }
$('#platform-plan-add').addEventListener('click', () => openPlanEditor(null));
$('#platform-signup-plan-form').addEventListener('submit', async event => {
  event.preventDefault();
  try {
    await api('/api/platform/signup-plan', { method: 'PUT', body: JSON.stringify({ plan: $('#platform-signup-plan').value }) });
    flash('Default signup plan saved.');
    await loadPlatformPlans();
  } catch (error) { $('#platform-plans-error').textContent = errorMessage(error, 'Could not save the default plan.'); }
});
$('#platform-plans-list').addEventListener('click', async event => {
  const edit = event.target.closest('[data-plan-edit]');
  const del = event.target.closest('[data-plan-delete]');
  const row = event.target.closest('.platform-plan-row');
  try {
    if (edit) { const plan = state.platformPlanData.find(item => item.name === edit.dataset.planEdit); if (plan) openPlanEditor(plan); return; }
    if (del) { const name = del.dataset.planDelete; if (!await confirmAction({ title: `Delete ${name}?`, copy: 'Accounts still on this plan must be moved first. This cannot be undone.', action: 'Delete plan', typeMatch: name, typeLabel: 'plan name' })) return; await api(`/api/platform/plans/${encodeURIComponent(name)}`, { method: 'DELETE' }); flash('Plan deleted.'); await loadPlatformDashboard('plans'); return; }
    if (row) { const plan = planForRow(row); if (plan) openPlanEditor(plan); }
  } catch (error) { $('#platform-plans-error').style.color = ''; $('#platform-plans-error').textContent = errorMessage(error, 'Plan operation failed.'); }
});
$('#platform-plans-list').addEventListener('keydown', event => {
  if (event.key !== 'Enter' && event.key !== ' ') return;
  if (event.target.closest('[data-plan-edit],[data-plan-delete]')) return;
  const row = event.target.closest('.platform-plan-row'); if (!row) return;
  event.preventDefault(); const plan = planForRow(row); if (plan) openPlanEditor(plan);
});
$('#platform-legal-list').addEventListener('submit', async event => {
  const form = event.target.closest('.platform-legal-form'); if (!form) return;
  event.preventDefault(); const data = new FormData(form);
  try { await api(`/api/platform/legal/${encodeURIComponent(form.dataset.slug)}`, { method: 'PUT', body: JSON.stringify({ title: data.get('title'), body: data.get('body') }) }); flash('Legal document published.'); }
  catch (error) { $('#platform-legal-error').style.color = ''; $('#platform-legal-error').textContent = errorMessage(error, 'Could not publish the document.'); }
});
// applyMailProviderVisibility shows the fields that belong to the chosen mail
// provider and disables the rest.
//
// Hidden is not enough. A merely hidden control still takes part in HTML5
// constraint validation, so the SMTP port (type=number, min=1) kept the whole
// form invalid while its branch was inactive: the browser refused to submit,
// logged "An invalid form control with name='mail_smtp_port' is not
// focusable", and the submit handler never ran — so nothing saved and no
// message appeared. Disabling an inactive control removes it from both
// validation and FormData, which is also the correct payload: an inactive
// branch must not submit stale values.
function applyMailProviderVisibility(provider) {
  document.querySelectorAll('#platform-mail-settings-form [data-mail-when]').forEach(el => {
    const active = provider !== '' && (el.dataset.mailWhen === 'any' || el.dataset.mailWhen === provider);
    el.hidden = !active;
    el.querySelectorAll('input, select, textarea').forEach(control => {
      control.disabled = !active;
    });
  });
}
document.querySelector('#platform-mail-settings-form [name="mail_provider"]').addEventListener('change', event => applyMailProviderVisibility(event.target.value));
document.querySelector('#platform-settings-form').addEventListener('submit', async event => {
  event.preventDefault();
  const form = new FormData(event.currentTarget);
  const payload = {
    hosted_signup_enabled: form.get('hosted_signup_enabled') === 'on',
    prevent_search_indexing: form.get('prevent_search_indexing') === 'on',
    audit_retention_days: Number(form.get('audit_retention_days')),
    google_signin_enabled: form.get('google_signin_enabled') === 'on',
    google_client_id: form.get('google_client_id'),
    clear_google_client_secret: form.get('clear_google_client_secret') === 'on',
    turnstile_enabled: form.get('turnstile_enabled') === 'on',
    turnstile_site_key: form.get('turnstile_site_key'),
    clear_turnstile_secret: form.get('clear_turnstile_secret') === 'on',
  };
  const googleSecret = String(form.get('google_client_secret') || '');
  const turnstileSecret = String(form.get('turnstile_secret') || '');
  if (googleSecret) payload.google_client_secret = googleSecret;
  if (turnstileSecret) payload.turnstile_secret = turnstileSecret;
  try {
    await api('/api/platform/settings', { method: 'PUT', body: JSON.stringify(payload) });
    flash('Platform settings saved.');
    await loadPlatformSettings();
  } catch (error) {
    const message = errorMessage(error, 'Could not save platform settings.');
    $('#platform-settings-error').style.color = '';
    $('#platform-settings-error').textContent = message;
    flash(message, 'error');
  }
});
$('#platform-mail-settings-form').addEventListener('submit', async event => {
  event.preventDefault();
  const form = new FormData(event.currentTarget);
  const payload = {
    mail_provider: form.get('mail_provider'),
    mail_from: form.get('mail_from'),
    mail_from_name: form.get('mail_from_name'),
    mail_smtp_host: form.get('mail_smtp_host'),
    mail_smtp_port: Number(form.get('mail_smtp_port')) || 0,
    mail_smtp_mode: form.get('mail_smtp_mode'),
    mail_smtp_username: form.get('mail_smtp_username'),
  };
  for (const field of ['mail_resend_api_key', 'mail_brevo_api_key', 'mail_smtp_password']) {
    const value = String(form.get(field) || '');
    if (value) payload[field] = value;
  }
  try {
    await api('/api/platform/settings', { method: 'PUT', body: JSON.stringify(payload) });
    flash('Mail settings saved.');
    await loadPlatformMail();
  } catch (error) {
    const message = errorMessage(error, 'Could not save mail settings.');
    $('#platform-mail-settings-error').style.color = '';
    $('#platform-mail-settings-error').textContent = message;
    flash(message, 'error');
  }
});
$('#platform-analytics-form').addEventListener('change', event => {
  if (event.target.name === 'analytics_provider') applyAnalyticsProviderVisibility(event.target.value);
});
$('#platform-analytics-form').addEventListener('submit', async event => {
  event.preventDefault();
  const form = new FormData(event.currentTarget);
  const payload = {
    analytics_totals_enabled: form.get('analytics_totals_enabled') === 'on',
    analytics_umami_events_enabled: form.get('analytics_provider') === 'umami' && form.get('analytics_umami_events_enabled') === 'on',
    analytics_enabled: form.get('analytics_enabled') === 'on',
    analytics_provider: form.get('analytics_provider'),
    analytics_script_url: form.get('analytics_script_url'),
    analytics_site_id: form.get('analytics_site_id'),
  };
  try {
    await api('/api/platform/settings', { method: 'PUT', body: JSON.stringify(payload) });
    flash('Analytics settings saved.');
    await loadPlatformAnalytics();
  } catch (error) {
    const message = errorMessage(error, 'Could not save analytics settings.');
    $('#platform-analytics-error').style.color = '';
    $('#platform-analytics-error').textContent = message;
    flash(message, 'error');
  }
});
$('#platform-account-search').addEventListener('input', event => {
  state.platformUsersSearch = event.target.value.trim();
  state.platformUsersOffset = 0;
  loadPlatformDashboard('users').catch(error => { $('#platform-users-error').textContent = errorMessage(error, 'Could not load hosted users.'); });
});
$('#platform-users-prev').onclick = () => {
  state.platformUsersOffset = Math.max(0, state.platformUsersOffset - 100);
  loadPlatformDashboard('users').catch(error => { $('#platform-users-error').textContent = errorMessage(error, 'Could not load hosted users.'); });
};
$('#platform-users-next').onclick = () => {
  state.platformUsersOffset += 100;
  loadPlatformDashboard('users').catch(error => { $('#platform-users-error').textContent = errorMessage(error, 'Could not load hosted users.'); });
};
$('#platform-users-list').addEventListener('click', async event => {
  const status = event.target.closest('[data-account-status]');
  const deletion = event.target.closest('[data-account-delete], [data-account-retry]');
  const planSave = event.target.closest('[data-account-plan-save]');
  try {
    if (status) await api(`/api/platform/accounts/${encodeURIComponent(status.dataset.accountStatus)}/${status.dataset.status === 'active' ? 'unsuspend' : 'suspend'}`, { method: 'POST', body: '{}' });
    if (deletion) {
      const accountID = deletion.dataset.accountDelete || deletion.dataset.accountRetry;
      if (!deletion.dataset.accountRetry && !window.confirm(`Delete account ${accountID}? This is immediate and irreversible.`)) return;
      await api(`/api/platform/accounts/${encodeURIComponent(accountID)}`, { method: 'DELETE', body: JSON.stringify({ confirm: accountID }) });
    }
    if (planSave) {
      const accountID = planSave.dataset.accountPlanSave;
      const plan = planSave.closest('.plan-assign')?.querySelector('select')?.value;
      if (plan) await api(`/api/platform/accounts/${encodeURIComponent(accountID)}/plan`, { method: 'POST', body: JSON.stringify({ plan }) });
    }
    if (status || deletion || planSave) await loadPlatformDashboard('users');
  } catch (error) { $('#platform-users-error').textContent = errorMessage(error, 'Platform operation failed.'); }
});

/* ---- Passkeys (WebAuthn) ----
   Two flows share this module: passkey sign-in on the login card and passkey
   management (add/list/rename/delete, plus making a passkey the only method) on
   the hosted account settings card. All policy lives on the server; this is only
   the browser ceremony glue. */
(function () {
  // Set up front so the login view can tell a browser without WebAuthn to keep
  // the passkey button hidden rather than rendering a dead control. The IIFE
  // still runs on unsupported browsers so the account card can list existing
  // passkeys and remove them (management is plain HTTP); only the ceremonies
  // are gated.
  window.__passkeySupported = !!(window.PublicKeyCredential && navigator.credentials);

  const b64urlToBuf = value => {
    const pad = value.length % 4 === 0 ? '' : '='.repeat(4 - (value.length % 4));
    const raw = atob((value + pad).replace(/-/g, '+').replace(/_/g, '/'));
    const buf = new Uint8Array(raw.length);
    for (let i = 0; i < raw.length; i++) buf[i] = raw.charCodeAt(i);
    return buf.buffer;
  };
  const bufToB64url = buf => {
    const bytes = new Uint8Array(buf);
    let str = '';
    for (let i = 0; i < bytes.length; i++) str += String.fromCharCode(bytes[i]);
    return btoa(str).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '');
  };
  const prepCreate = options => {
    options.challenge = b64urlToBuf(options.challenge);
    options.user.id = b64urlToBuf(options.user.id);
    (options.excludeCredentials || []).forEach(c => { c.id = b64urlToBuf(c.id); });
    return options;
  };
  const prepGet = options => {
    options.challenge = b64urlToBuf(options.challenge);
    (options.allowCredentials || []).forEach(c => { c.id = b64urlToBuf(c.id); });
    return options;
  };
  const credentialToJSON = cred => {
    const r = cred.response;
    const out = { id: cred.id, rawId: bufToB64url(cred.rawId), type: cred.type, response: {}, clientExtensionResults: cred.getClientExtensionResults ? cred.getClientExtensionResults() : {} };
    out.response.clientDataJSON = bufToB64url(r.clientDataJSON);
    if (r.attestationObject !== undefined) out.response.attestationObject = bufToB64url(r.attestationObject);
    if (r.authenticatorData !== undefined) out.response.authenticatorData = bufToB64url(r.authenticatorData);
    if (r.signature !== undefined) out.response.signature = bufToB64url(r.signature);
    if (r.userHandle !== undefined && r.userHandle !== null) out.response.userHandle = bufToB64url(r.userHandle);
    return out;
  };
  const postJSON = (url, body, token) => fetch(url, {
    method: 'POST', credentials: 'same-origin',
    headers: { 'Content-Type': 'application/json', 'X-WebAuthn-Challenge': token || '', ...(state.csrf ? { 'X-CSRF-Token': state.csrf } : {}) },
    body: JSON.stringify(body),
  }).then(async res => {
    const data = await res.json().catch(() => ({}));
    if (!res.ok) { const err = new Error(data?.error?.message || data?.message || 'Request failed.'); err.code = data?.error?.code; err.status = res.status; throw err; }
    return data;
  });
  if (window.__passkeySupported) {
    // A passkey assertion used as re-authentication before a sensitive account
    // operation. It returns a one-use grant the subsequent operation spends.
    window.__confirmWithPasskey = async function (statusEl) {
      const begin = await api('/api/auth/account/passkeys/reauth/begin', { method: 'POST', body: '{}' });
      const publicKey = prepGet(begin.options.publicKey || begin.options);
      const cred = await navigator.credentials.get({ publicKey });
      if (!cred) throw new Error('No credential returned.');
      if (statusEl) statusEl.textContent = 'Confirming…';
      await postJSON('/api/auth/account/passkeys/reauth/finish', credentialToJSON(cred), begin.challenge_token);
      return true;
    };

    // Sign-in.
    const signin = $('#passkey-signin');
    if (signin) {
      signin.addEventListener('click', async () => {
        const status = $('#passkey-signin-status'); status.textContent = 'Waiting for your device…'; status.className = 'setting-tip';
        signin.disabled = true;
        try {
          const begin = await api('/api/auth/passkey/begin', { method: 'POST', body: '{}' });
          const publicKey = prepGet(begin.options.publicKey || begin.options);
          const cred = await navigator.credentials.get({ publicKey }).catch(error => {
            if (error.name === 'NotAllowedError') throw new Error('Passkey sign-in was cancelled or timed out. Please try again.');
            throw error;
          });
          if (!cred) throw new Error('No credential returned.');
          const session = await postJSON('/api/auth/passkey/finish', credentialToJSON(cred), begin.challenge_token);
          if (session.pending_google_link) { showGoogleLinkPrompt(session); return; }
          showApp(session);
        } catch (error) {
          status.textContent = errorMessage(error, 'Passkey sign-in failed.');
          status.className = 'form-error';
          signin.disabled = false;
        }
      });
    }
    // Account management for a supported browser.
    const add = $('#account-passkey-add');
    if (add) {
      add.addEventListener('click', async () => {
        const status = $('#account-passkeys-status');
        if (await startPasskeyGoogleReauth()) return;
        // Prompt first; a cancel should not leave a "Waiting for your device…"
        // message behind.
        const name = prompt('Name this passkey', 'Passkey');
        if (name == null) return;
        status.textContent = 'Waiting for your device…'; status.className = 'setting-tip';
        add.disabled = true;
        let makeOnly = false;
        // Offer to make it the only sign-in method only when password sign-in
        // is actually enabled (and not Google-linked, which hides the card).
        // Local installs always keep password sign-in as the recovery path, so
        // the option is hosted-only.
        const passwordEnabled = runtimeMode === 'hosted' && !!lastAccountProfile?.password_enabled && !lastAccountProfile?.google_linked;
        if (passwordEnabled) makeOnly = confirm('Use this passkey as your only sign-in method? Your password will be disabled.');
        try {
          const begin = await api('/api/auth/account/passkeys/register/begin', { method: 'POST', body: JSON.stringify(await passkeyReauth()) });
          const publicKey = prepCreate(begin.options.publicKey || begin.options);
          const cred = await navigator.credentials.create({ publicKey });
          if (!cred) throw new Error('No credential returned.');
          const url = '/api/auth/account/passkeys/register/finish?name=' + encodeURIComponent(name) + (makeOnly ? '&only=1' : '');
          const result = await postJSON(url, credentialToJSON(cred), begin.challenge_token);
          flash(result.password_only ? 'Passkey added; password sign-in disabled.' : 'Passkey added.', 'success');
          status.textContent = '';
          await loadAccount();
        } catch (error) {
          status.textContent = errorMessage(error, 'Passkey setup failed.');
          status.className = 'form-error';
        } finally {
          add.disabled = false;
        }
      });
    }
  }

  // Account management.
  const fmtPasskeyDate = value => value ? new Date(value).toLocaleString() : '—';
  let lastAccountProfile = null;
  // Proof for passkey changes: password, passkey assertion, or Google re-auth.
  // The server rejects a bare session and enforces one-use grants.
  const startPasskeyGoogleReauth = async () => {
    if (!lastAccountProfile?.google_linked || lastAccountProfile?.password_enabled || googleReauthValid()) return false;
    try {
      sessionStorage.setItem('googleReauthAction', 'passkeys');
      const result = await api('/api/auth/google/reauth/start', { method: 'POST', body: '{}' });
      location.assign(result.redirect_url);
    } catch (error) {
      sessionStorage.removeItem('googleReauthAction');
      flash(errorMessage(error, 'Could not start Google confirmation.'), 'error');
    }
    return true;
  };
  // Reauth with the current password reads the field and clears it straight
  // away: browsers and password managers otherwise autofill this box as a
  // sign-in form and leave the password sitting in the page.
  const takePasskeyReauthPassword = () => {
    const input = $('#account-passkeys-password');
    const value = input ? input.value : '';
    if (input) input.value = '';
    return value;
  };
  const passkeyReauth = async () => {
    if (lastAccountProfile?.password_enabled) return { current_password: takePasskeyReauthPassword() };
    if (lastAccountProfile?.google_linked && googleReauthValid()) {
      // Presentation only: the backend enforces the one-use, session-bound grant.
      googleReauthConfirmedAt = 0;
      return { current_password: '' };
    }
    if (window.__confirmWithPasskey) await window.__confirmWithPasskey();
    return { current_password: '' };
  };
  function renderPasskeysCard(profile) {
    const card = $('#account-passkeys-card'); if (!card) return;
    const enabled = !!profile.passkeys_enabled;
    card.hidden = !enabled;
    if (!enabled) { lastAccountProfile = null; return; }
    lastAccountProfile = profile;
    $('#account-passkeys-password-row').hidden = !profile.password_enabled;
    // Never carry a typed password across a re-render.
    const pwInput = $('#account-passkeys-password');
    if (pwInput) pwInput.value = '';
    // A browser without WebAuthn cannot run any ceremony: hide Add and the
    // re-enable toggle rather than leaving controls that would fail, and say
    // why. Existing passkeys can still be listed and removed (plain HTTP).
    const addButton = $('#account-passkey-add');
    if (addButton) addButton.hidden = !window.__passkeySupported;
    if (!window.__passkeySupported) {
      const status = $('#account-passkeys-status');
      status.textContent = 'This browser does not support passkey setup. You can still manage passkeys created elsewhere.';
      status.className = 'setting-tip';
    }
    const passkeys = profile.passkeys || [];
    const list = $('#account-passkeys-list');
    list.innerHTML = passkeys.length
      ? passkeys.map(p => `<div class="passkey-row" data-passkey="${h(p.id)}"><div class="passkey-row-main"><span class="passkey-row-name">${h(p.name)}</span><span class="passkey-row-meta">Added ${h(fmtPasskeyDate(p.created_at))} · Last used ${h(fmtPasskeyDate(p.last_used_at))}</span></div><div class="passkey-row-actions"><button class="btn btn-small btn-secondary" type="button" data-passkey-rename="${h(p.id)}" data-passkey-name="${h(p.name)}">Rename</button><button class="btn btn-small btn-secondary" type="button" data-passkey-remove="${h(p.id)}">Remove</button></div></div>`).join('')
      : '<p class="passkey-empty">No passkeys yet.</p>';
    list.querySelectorAll('[data-passkey-rename]').forEach(btn => btn.addEventListener('click', async () => {
      const name = prompt('Name this passkey', btn.dataset.passkeyName || 'Passkey');
      if (name == null) return;
      try { await api('/api/auth/account/passkeys/rename', { method: 'POST', body: JSON.stringify({ id: btn.dataset.passkeyRename, name }) }); flash('Passkey renamed.', 'success'); await loadAccount(); }
      catch (error) { flash(errorMessage(error, 'Could not rename the passkey.'), 'error'); }
    }));
    list.querySelectorAll('[data-passkey-remove]').forEach(btn => btn.addEventListener('click', async () => {
      if (await startPasskeyGoogleReauth()) return;
      if (!confirm('Remove this passkey?')) return;
      try { await api('/api/auth/account/passkeys/delete', { method: 'POST', body: JSON.stringify({ id: btn.dataset.passkeyRemove, ...await passkeyReauth() }) }); flash('Passkey removed.', 'success'); await loadAccount(); }
      catch (error) { flash(errorMessage(error, 'Could not remove the passkey.'), 'error'); }
    }));
    // Password sign-in toggle: offer to turn it back on when disabled. Hidden
    // for Google-linked accounts: linking Google disables password sign-in by
    // design and the server refuses to re-enable it, so the control would only
    // produce an error. Local installs never disable password sign-in, so the
    // toggle is hosted-only.
    const toggle = $('#account-password-signin-toggle');
    const passwordEnabled = !!profile.password_enabled;
    const googleLinked = !!profile.google_linked;
    toggle.hidden = runtimeMode !== 'hosted' || passwordEnabled || googleLinked;
    toggle.textContent = 'Re-enable password sign-in';
    toggle.onclick = async () => {
      try { await api('/api/auth/account/passkeys/password-signin', { method: 'POST', body: JSON.stringify({ enabled: true, ...await passkeyReauth() }) }); flash('Password sign-in enabled.', 'success'); await loadAccount(); }
      catch (error) { flash(errorMessage(error, 'Could not update password sign-in.'), 'error'); }
    };
  }

  // Expose for loadAccount.
  window.__renderPasskeysCard = renderPasskeysCard;
})();
