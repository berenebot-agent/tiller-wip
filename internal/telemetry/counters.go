package telemetry

import "sync/atomic"

// ErrorCategory is a fixed error class reported in the telemetry errors
// object. Only these values are ever sent: never a message, body or status
// line.
type ErrorCategory int

const (
	ErrorNone ErrorCategory = iota
	ErrorProviderTimeout
	ErrorProviderUnavailable
	ErrorProviderAuthenticationFailed
	ErrorProviderRateLimited
	ErrorAllProvidersFailed
	ErrorInternal
	errorCategoryCount
)

var errorCategoryNames = [errorCategoryCount]string{
	ErrorProviderTimeout:              "provider_timeout",
	ErrorProviderUnavailable:          "provider_unavailable",
	ErrorProviderAuthenticationFailed: "provider_authentication_failed",
	ErrorProviderRateLimited:          "provider_rate_limited",
	ErrorAllProvidersFailed:           "all_providers_failed",
	ErrorInternal:                     "internal_error",
}

// Request is the outcome of one logical client request: one call to a /v1
// inference endpoint, however many provider attempts, retries or fallbacks it
// took and whether or not it streamed.
type Request struct {
	// Succeeded: the request ended with a 2xx response and no error.
	Succeeded bool
	// ClientEnded: the client cancelled or timed out before completion. Such
	// a request is neither successful nor failed.
	ClientEnded bool
	// Fallback: at least one fallback target was tried or skipped to.
	Fallback bool
	// ProviderAttempts is the number of upstream calls made (skipped targets
	// are not attempts).
	ProviderAttempts int
}

// Counters are concurrency-safe, process-local cumulative counters. They reset
// when the process restarts and are never written to the database. All
// methods are safe on a nil receiver, so a server built without telemetry
// (tests, tools) needs no wiring. Recording costs a handful of atomic adds.
type Counters struct {
	requests         atomic.Uint64
	succeeded        atomic.Uint64
	failed           atomic.Uint64
	fallback         atomic.Uint64
	fallbackSuccess  atomic.Uint64
	providerAttempts atomic.Uint64
	errors           [errorCategoryCount]atomic.Uint64
}

// RecordRequest counts one finished logical request. Call it exactly once per
// request.
func (c *Counters) RecordRequest(r Request) {
	if c == nil {
		return
	}
	c.requests.Add(1)
	switch {
	case r.Succeeded:
		c.succeeded.Add(1)
	case !r.ClientEnded:
		c.failed.Add(1)
	}
	if r.Fallback {
		c.fallback.Add(1)
		if r.Succeeded {
			c.fallbackSuccess.Add(1)
		}
	}
	if r.ProviderAttempts > 0 {
		c.providerAttempts.Add(uint64(r.ProviderAttempts))
	}
}

// RecordError counts one occurrence of a fixed error category.
func (c *Counters) RecordError(category ErrorCategory) {
	if c == nil || category <= ErrorNone || category >= errorCategoryCount {
		return
	}
	c.errors[category].Add(1)
}

// metrics returns the counter metrics. Keep in step with Catalog and
// docs/TELEMETRY.md.
func (c *Counters) metrics() map[string]any {
	if c == nil {
		return map[string]any{}
	}
	return map[string]any{
		"requests_total":            c.requests.Load(),
		"requests_successful":       c.succeeded.Load(),
		"requests_failed":           c.failed.Load(),
		"fallback_requests_total":   c.fallback.Load(),
		"fallback_successful_total": c.fallbackSuccess.Load(),
		"provider_attempts_total":   c.providerAttempts.Load(),
	}
}

// errorCounts is the SDK error provider: stable categories, never messages.
func (c *Counters) errorCounts() map[string]uint64 {
	if c == nil {
		return nil
	}
	out := make(map[string]uint64, errorCategoryCount-1)
	for i := ErrorNone + 1; i < errorCategoryCount; i++ {
		out[errorCategoryNames[i]] = c.errors[i].Load()
	}
	return out
}
