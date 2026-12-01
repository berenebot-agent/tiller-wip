package store

import "context"

// TelemetryGauges are installation-wide configuration counts for opt-in
// telemetry. They are totals across every account and carry no identifiers,
// names, URLs or per-account breakdown.
type TelemetryGauges struct {
	ProvidersConfigured       int64
	ProvidersEnabled          int64
	ClientsConfigured         int64
	RoutingProfilesConfigured int64
	FallbackRoutesConfigured  int64
}

// TelemetryGauges counts configuration rows in one read-only statement over
// small configuration tables. It never reads Activity or request bodies.
func (s *Store) TelemetryGauges(ctx context.Context) (TelemetryGauges, error) {
	var g TelemetryGauges
	err := s.db.QueryRowContext(ctx, `SELECT
	(SELECT count(*) FROM providers),
	(SELECT count(*) FROM providers WHERE enabled = 1),
	(SELECT count(*) FROM client_keys),
	(SELECT count(*) FROM virtual_models),
	(SELECT count(*) FROM virtual_models WHERE routing_mode = 'ordered_fallback')`).
		Scan(&g.ProvidersConfigured, &g.ProvidersEnabled, &g.ClientsConfigured, &g.RoutingProfilesConfigured, &g.FallbackRoutesConfigured)
	return g, err
}

// Map returns the gauges under their telemetry metric names.
func (g TelemetryGauges) Map() map[string]any {
	return map[string]any{
		"providers_configured":        g.ProvidersConfigured,
		"providers_enabled":           g.ProvidersEnabled,
		"clients_configured":          g.ClientsConfigured,
		"routing_profiles_configured": g.RoutingProfilesConfigured,
		"fallback_routes_configured":  g.FallbackRoutesConfigured,
	}
}
