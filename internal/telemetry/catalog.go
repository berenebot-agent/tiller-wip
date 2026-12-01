package telemetry

// Metric documents one application field in the automatic payload. The
// catalogue is the single source for the Privacy & Telemetry page,
// docs/TELEMETRY.md and the test that the payload carries nothing else.
type Metric struct {
	Name string
	// Kind: "gauge" (point-in-time count read at report time), "process
	// counter" (cumulative since the process started; resets on restart) or
	// "error counter" (a process counter in the errors object). Process
	// counters count from process start whatever the consent state, so the
	// first report after opting in can include activity from before consent;
	// nothing is sent before it.
	Kind string
	// Aggregation recommended to the QuollCall administrator, naming one of
	// QuollCall's metric aggregations (latest, sum, average, counter_delta,
	// percentage). Error categories have no aggregation setting.
	Aggregation string
	Description string
}

const (
	gaugeAgg   = "sum or average (each installation's latest in-window value)"
	counterAgg = "counter_delta, persistent counter off (resets on restart)"
	errorAgg   = "none to set: error series always use counter-delta rules"
)

// Catalog lists every metric and error category Tiller Router may send. All
// values are installation-wide totals: in hosted mode they cover every
// account together and are never broken down per account, client, provider
// or model.
var Catalog = []Metric{
	{"providers_configured", "gauge", gaugeAgg, "Upstream providers configured on the installation."},
	{"providers_enabled", "gauge", gaugeAgg, "Configured providers that are enabled."},
	{"clients_configured", "gauge", gaugeAgg, "API clients (client keys) configured, enabled or not."},
	{"routing_profiles_configured", "gauge", gaugeAgg, "Virtual models (routing profiles) configured."},
	{"fallback_routes_configured", "gauge", gaugeAgg, "Virtual models that use ordered fallback routing."},
	{"requests_total", "process counter", counterAgg, "Logical client inference requests finished since the process started: one per request to a /v1 inference endpoint that named a model, however many provider attempts it took and whether or not it streamed. Requests rejected by a hosted plan limit are not counted."},
	{"requests_successful", "process counter", counterAgg, "Logical requests that ended with a successful response."},
	{"requests_failed", "process counter", counterAgg, "Logical requests that ended with an error. Requests the client cancelled or abandoned are neither successful nor failed."},
	{"fallback_requests_total", "process counter", counterAgg, "Logical requests that moved past their first routing target at least once."},
	{"fallback_successful_total", "process counter", counterAgg, "Logical requests that needed fallback and still succeeded."},
	{"provider_attempts_total", "process counter", counterAgg, "Upstream provider calls made for logical requests, including retries and fallback attempts. Skipped targets are not attempts."},
	{"provider_timeout", "error counter", errorAgg, "Provider attempts that timed out (no response or a stalled response)."},
	{"provider_unavailable", "error counter", errorAgg, "Provider attempts that could not connect or got a 5xx response."},
	{"provider_authentication_failed", "error counter", errorAgg, "Provider attempts rejected with 401/403, or skipped because the provider's sign-in needs reconnecting."},
	{"provider_rate_limited", "error counter", errorAgg, "Provider attempts rejected with 429."},
	{"all_providers_failed", "error counter", errorAgg, "Logical requests to a multi-target virtual model where every target failed or was skipped (client cancellations excluded)."},
	{"internal_error", "error counter", errorAgg, "Logical requests Tiller Router could not route because of its own failure (database error or locked provider credentials)."},
}
