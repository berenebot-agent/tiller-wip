package server

import (
	"context"
	"database/sql"
	"encoding/csv"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/tiller-router/tiller-router/internal/store"
)

// activityUnavailable reports whether an Activity operation failed because the
// Activity database could not be opened. Activity is best-effort telemetry, so
// this is a distinct, intentional 503 rather than a generic database 500.
func activityUnavailable(err error) bool {
	return errors.Is(err, store.ErrActivityUnavailable)
}

// activityReadError maps an Activity read/clear failure to a response: an
// explicit 503 when the Activity store is unavailable, otherwise the existing
// generic database 500.
func activityReadError(w http.ResponseWriter, err error, message string) {
	if activityUnavailable(err) {
		adminError(w, http.StatusServiceUnavailable, "activity_unavailable", "Activity history is unavailable because the Activity store could not be opened.")
		return
	}
	adminError(w, 500, "database_error", message)
}

type requestAttemptView struct {
	AttemptNumber      int     `json:"attempt_number"`
	Provider           string  `json:"provider"`
	Model              string  `json:"model"`
	Result             string  `json:"result"`
	HTTPStatus         *int    `json:"http_status"`
	FailureClass       *string `json:"failure_class"`
	ErrorMessage       *string `json:"error_message"`
	ErrorBody          *string `json:"error_body"`
	ErrorBodyTruncated bool    `json:"error_body_truncated"`
	LatencyMs          int64   `json:"latency_ms"`
	CreatedAt          string  `json:"created_at"`
}

// getActivityBodies returns one request's captured message bodies. The list
// endpoints omit them; the console fetches them when a request is opened.
func (s *Server) getActivityBodies(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	v, err := s.scope(r).ActivityBodies(r.Context(), r.PathValue("id"))
	if errors.Is(err, sql.ErrNoRows) {
		adminError(w, 404, "not_found", "Request not found.")
		return
	}
	if err != nil {
		activityReadError(w, err, "Could not load request bodies.")
		return
	}
	writeJSON(w, 200, map[string]any{
		"request_body": v.RequestBody, "request_body_truncated": v.RequestBodyTruncated,
		"response_body": v.ResponseBody, "response_body_truncated": v.ResponseBodyTruncated,
		"error_body": v.ErrorBody, "error_body_truncated": v.ErrorBodyTruncated,
	})
}

func (s *Server) listRequestAttempts(w http.ResponseWriter, r *http.Request) {
	rows, err := s.scope(r).ListRequestAttempts(r.Context(), r.PathValue("id"))
	if err != nil {
		activityReadError(w, err, "Could not load request attempts.")
		return
	}
	data := make([]requestAttemptView, 0, len(rows))
	for i := range rows {
		row := &rows[i]
		data = append(data, requestAttemptView{AttemptNumber: row.AttemptNumber, Provider: row.Provider, Model: row.Model, Result: row.Result, HTTPStatus: row.HTTPStatus, FailureClass: row.FailureClass, ErrorMessage: row.ErrorMessage, ErrorBody: row.ErrorBody, ErrorBodyTruncated: row.ErrorBodyTruncated, LatencyMs: row.LatencyMs, CreatedAt: row.CreatedAt})
	}
	writeJSON(w, 200, map[string]any{"data": data})
}

type activityView struct {
	ID                       string  `json:"id"`
	RequestedModel           string  `json:"requested_model"`
	ExposedModel             *string `json:"exposed_model"`
	RouteKind                *string `json:"route_kind"`
	RouteModelID             *string `json:"route_model_id"`
	RouteModel               *string `json:"route_model"`
	ResolvedProvider         *string `json:"resolved_provider"`
	ResolvedModel            *string `json:"resolved_model"`
	Protocol                 string  `json:"protocol"`
	Streaming                bool    `json:"streaming"`
	HTTPStatus               int     `json:"http_status"`
	LatencyMs                int64   `json:"latency_ms"`
	InputTokens              *int64  `json:"input_tokens"`
	OutputTokens             *int64  `json:"output_tokens"`
	CacheReadInputTokens     *int64  `json:"cache_read_input_tokens"`
	CacheCreationInputTokens *int64  `json:"cache_creation_input_tokens"`
	EstimatedCostMicros      *int64  `json:"estimated_cost_micros"`
	ProviderCostMicros       *int64  `json:"provider_cost_micros"`
	InputTokensSource        *string `json:"input_tokens_source"`
	OutputTokensSource       *string `json:"output_tokens_source"`
	ProviderRequestID        *string `json:"provider_request_id"`
	ClientRequestID          string  `json:"client_request_id"`
	ErrorText                *string `json:"error_text"`
	ErrorMessage             *string `json:"error_message"`
	// Bodies are not listed; the flags say a body exists and
	// GET /api/admin/activity/{id}/bodies returns it on demand.
	HasRequestBody        bool    `json:"has_request_body"`
	RequestBodyTruncated  bool    `json:"request_body_truncated"`
	HasResponseBody       bool    `json:"has_response_body"`
	ResponseBodyTruncated bool    `json:"response_body_truncated"`
	HasErrorBody          bool    `json:"has_error_body"`
	ErrorBodyTruncated    bool    `json:"error_body_truncated"`
	AttemptCount          int     `json:"attempt_count"`
	AttemptRows           int     `json:"attempt_rows"`
	ReasoningStripped     bool    `json:"reasoning_stripped"`
	FallbackUsed          bool    `json:"fallback_used"`
	FallbackReason        *string `json:"fallback_reason"`
	CreatedAt             string  `json:"created_at"`
}

func activityViewFromStore(row store.ActivityRow) activityView {
	return activityView{
		ID:                       row.ID,
		RequestedModel:           row.RequestedModel,
		ExposedModel:             row.ExposedModel,
		RouteKind:                row.RouteKind,
		RouteModelID:             row.RouteModelID,
		RouteModel:               row.RouteModel,
		ResolvedProvider:         row.ResolvedProvider,
		ResolvedModel:            row.ResolvedModel,
		Protocol:                 row.Protocol,
		Streaming:                row.Streaming,
		HTTPStatus:               row.HTTPStatus,
		LatencyMs:                row.LatencyMs,
		InputTokens:              row.InputTokens,
		OutputTokens:             row.OutputTokens,
		CacheReadInputTokens:     row.CacheReadInputTokens,
		CacheCreationInputTokens: row.CacheCreationInputTokens,
		EstimatedCostMicros:      row.EstimatedCostMicros,
		ProviderCostMicros:       row.ProviderCostMicros,
		InputTokensSource:        row.InputTokensSource,
		OutputTokensSource:       row.OutputTokensSource,
		ProviderRequestID:        row.ProviderRequestID,
		ClientRequestID:          row.ClientRequestID,
		ErrorText:                row.ErrorText,
		ErrorMessage:             row.ErrorMessage,
		HasRequestBody:           row.HasRequestBody,
		RequestBodyTruncated:     row.RequestBodyTruncated,
		HasResponseBody:          row.HasResponseBody,
		ResponseBodyTruncated:    row.ResponseBodyTruncated,
		HasErrorBody:             row.HasErrorBody,
		ErrorBodyTruncated:       row.ErrorBodyTruncated,
		AttemptCount:             row.AttemptCount,
		AttemptRows:              row.AttemptRows,
		ReasoningStripped:        row.ReasoningStripped,
		FallbackUsed:             row.FallbackUsed,
		FallbackReason:           row.FallbackReason,
		CreatedAt:                row.CreatedAt,
	}
}

func (s *Server) listActivity(w http.ResponseWriter, r *http.Request) {
	_ = s.flushActivity(r.Context())
	clientID := r.PathValue("id")
	limit, offset, search := pagination(r)
	sc := s.scope(r)
	exists, err := sc.ClientKeyExists(r.Context(), clientID)
	if err != nil {
		adminError(w, 500, "database_error", "Could not load activity.")
		return
	}
	if !exists {
		adminError(w, 404, "not_found", "Client key not found.")
		return
	}
	rows, err := sc.ListClientActivity(r.Context(), clientID, search, limit, offset)
	if err != nil {
		activityReadError(w, err, "Could not load activity.")
		return
	}
	data := make([]activityView, 0, len(rows))
	for i := range rows {
		data = append(data, activityViewFromStore(rows[i]))
	}
	writeJSON(w, 200, map[string]any{"data": data, "limit": limit, "offset": offset})
}

// globalActivityView extends activityView with the client identity so the
// workspace-free Global Activity endpoint can report which client key each
// request belongs to.
type globalActivityView struct {
	activityView
	ClientKeyID string `json:"client_key_id"`
	ClientName  string `json:"client_name"`
}

// listGlobalActivity returns recent request metadata across all client keys,
// newest first, with a deterministic id secondary sort.
func (s *Server) listGlobalActivity(w http.ResponseWriter, r *http.Request) {
	_ = s.flushActivity(r.Context())
	limit, offset, search := pagination(r)
	rows, err := s.scope(r).ListGlobalActivity(r.Context(), search, limit, offset)
	if err != nil {
		activityReadError(w, err, "Could not load activity.")
		return
	}
	data := make([]globalActivityView, 0, len(rows))
	for i := range rows {
		data = append(data, globalActivityView{activityView: activityViewFromStore(rows[i]), ClientKeyID: rows[i].ClientKeyID, ClientName: rows[i].ClientName})
	}
	writeJSON(w, 200, map[string]any{"data": data, "limit": limit, "offset": offset})
}

func (s *Server) clearActivity(w http.ResponseWriter, r *http.Request) {
	clientID := r.PathValue("id")
	sc := s.scope(r)
	exists, err := sc.ClientKeyExists(r.Context(), clientID)
	if err != nil {
		adminError(w, 500, "database_error", "Could not clear activity.")
		return
	}
	if !exists {
		adminError(w, 404, "not_found", "Client key not found.")
		return
	}
	// Flush the async Activity writer first: a request that completed moments
	// ago may still be queued, and its insert would land after the delete and
	// resurrect a cleared row.
	_ = s.flushActivity(r.Context())
	if err := sc.ClearClientActivity(r.Context(), clientID); err != nil {
		activityReadError(w, err, "Could not clear activity.")
		return
	}
	s.invalidateUsageAggregates(sc.AccountID())
	w.WriteHeader(204)
}

func (s *Server) getActivityStorage(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	sc := s.scope(r)
	if r.URL.Query().Get("cached") == "1" {
		snapshot := s.cachedActivityStorage(sc.AccountID())
		if snapshot == nil {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		writeJSON(w, http.StatusOK, snapshot)
		return
	}
	snapshot, err := s.refreshActivityStorage(r.Context(), sc)
	if err != nil {
		activityReadError(w, err, "Could not load Activity storage.")
		return
	}
	writeJSON(w, http.StatusOK, snapshot)
}

func (s *Server) clearActivityStorage(w http.ResponseWriter, r *http.Request) {
	const failure = "Could not clear Activity storage."
	category := r.PathValue("category")
	sc := s.scope(r)
	var clear func(context.Context) error
	switch category {
	case "total":
		clear = sc.ClearActivity
	case "errors":
		clear = sc.ClearActivityErrorBodies
	case "messages":
		clear = sc.ClearActivityMessageBodies
	default:
		adminError(w, http.StatusNotFound, "not_found", "Activity storage category not found.")
		return
	}
	if err := s.flushActivity(r.Context()); err != nil {
		activityReadError(w, err, failure)
		return
	}
	if err := clear(r.Context()); err != nil {
		activityReadError(w, err, failure)
		return
	}
	s.invalidateActivityStorage(sc.AccountID())
	if category == "total" {
		s.invalidateUsageAggregates(sc.AccountID())
	}
	w.WriteHeader(http.StatusNoContent)
}

// exportClientActivityCSV streams a CSV of the client key's activity, honouring
// the active search filter. One inference request = one row.
func (s *Server) exportClientActivityCSV(w http.ResponseWriter, r *http.Request) {
	clientID := r.PathValue("id")
	sc := s.scope(r)
	name, err := sc.ClientKeyName(r.Context(), clientID)
	if err != nil {
		adminError(w, 404, "not_found", "Client key not found.")
		return
	}
	if !sc.ActivityAvailable() {
		activityReadError(w, store.ErrActivityUnavailable, "Could not export activity.")
		return
	}
	search := strings.TrimSpace(r.URL.Query().Get("search"))
	rng, err := activityExportRange(r)
	if err != nil {
		adminError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	if err := s.writeActivityCSV(w, r, "tiller-"+sanitizeFilename(name)+"-activity-"+time.Now().UTC().Format("2006-01-02")+".csv", func(fn func(store.ActivityRow) error) error {
		return sc.ExportClientActivity(r.Context(), clientID, search, rng, fn)
	}); err != nil && s.logger != nil {
		s.logger.Warn("activity export failed", "error_class", fmt.Sprintf("%T", err))
	}
}

// exportVirtualActivityCSV streams a CSV of activity attributable to a virtual
// model, honouring the active search filter.
func (s *Server) exportVirtualActivityCSV(w http.ResponseWriter, r *http.Request) {
	modelID := r.PathValue("id")
	sc := s.scope(r)
	canonical, err := sc.VirtualModelCanonical(r.Context(), modelID)
	if err != nil {
		adminError(w, 404, "not_found", "Virtual model not found.")
		return
	}
	if !sc.ActivityAvailable() {
		activityReadError(w, store.ErrActivityUnavailable, "Could not export activity.")
		return
	}
	search := strings.TrimSpace(r.URL.Query().Get("search"))
	rng, err := activityExportRange(r)
	if err != nil {
		adminError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	if err := s.writeActivityCSV(w, r, "tiller-"+sanitizeFilename(canonical)+"-activity-"+time.Now().UTC().Format("2006-01-02")+".csv", func(fn func(store.ActivityRow) error) error {
		return sc.ExportVirtualActivity(r.Context(), modelID, canonical, search, rng, fn)
	}); err != nil && s.logger != nil {
		s.logger.Warn("activity export failed", "error_class", fmt.Sprintf("%T", err))
	}
}

// exportRealModelActivityCSV streams a CSV of activity attributable to a real
// model, honouring the active search filter. One inference request = one row.
func (s *Server) exportRealModelActivityCSV(w http.ResponseWriter, r *http.Request) {
	modelID := r.PathValue("id")
	sc := s.scope(r)
	provider, upstream, err := sc.RealModelCanonical(r.Context(), modelID)
	if err != nil {
		adminError(w, 404, "not_found", "Model not found.")
		return
	}
	if !sc.ActivityAvailable() {
		activityReadError(w, store.ErrActivityUnavailable, "Could not export activity.")
		return
	}
	search := strings.TrimSpace(r.URL.Query().Get("search"))
	rng, err := activityExportRange(r)
	if err != nil {
		adminError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	if err := s.writeActivityCSV(w, r, "tiller-"+sanitizeFilename(provider+"/"+upstream)+"-activity-"+time.Now().UTC().Format("2006-01-02")+".csv", func(fn func(store.ActivityRow) error) error {
		return sc.ExportRealActivity(r.Context(), modelID, provider, upstream, search, rng, fn)
	}); err != nil && s.logger != nil {
		s.logger.Warn("activity export failed", "error_class", fmt.Sprintf("%T", err))
	}
}

// exportGlobalActivityCSV streams a CSV of activity across every client key in
// the account, honouring the active search filter and timestamp range.
func (s *Server) exportGlobalActivityCSV(w http.ResponseWriter, r *http.Request) {
	sc := s.scope(r)
	if !sc.ActivityAvailable() {
		activityReadError(w, store.ErrActivityUnavailable, "Could not export activity.")
		return
	}
	search := strings.TrimSpace(r.URL.Query().Get("search"))
	rng, err := activityExportRange(r)
	if err != nil {
		adminError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	if err := s.writeActivityCSV(w, r, "tiller-activity-"+time.Now().UTC().Format("2006-01-02")+".csv", func(fn func(store.ActivityRow) error) error {
		return sc.ExportGlobalActivity(r.Context(), search, rng, fn)
	}); err != nil && s.logger != nil {
		s.logger.Warn("activity export failed", "error_class", fmt.Sprintf("%T", err))
	}
}

// writeActivityCSV streams metadata and any captured bodies as a UTF-8 CSV
// attachment. Unknown values stay blank. A BOM helps Excel detect UTF-8.
func (s *Server) writeActivityCSV(w http.ResponseWriter, r *http.Request, filename string, run func(fn func(store.ActivityRow) error) error) error {
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", filename))
	w.Header().Set("Cache-Control", "no-store")
	if _, err := w.Write([]byte("\xEF\xBB\xBF")); err != nil {
		return err
	}
	cw := csv.NewWriter(w)
	write := func(record []string) error {
		if err := cw.Write(record); err != nil {
			return err
		}
		return cw.Error()
	}
	if err := write([]string{
		"timestamp", "client_key", "client_requested_model", "client_exposed_model",
		"virtual_model", "bound_target", "final_provider", "final_model", "protocol",
		"streaming", "http_status", "latency_ms", "input_tokens", "output_tokens",
		"cached_input_tokens", "cache_creation_input_tokens", "attempt_count", "fallback_used", "fallback_reason", "error_message", "request_body", "request_body_truncated", "response_body", "response_body_truncated", "error_body", "error_body_truncated",
		"provider_request_id", "client_request_id", "route_kind",
		"estimated_cost_micros", "provider_cost_micros", "input_tokens_source", "output_tokens_source", "reasoning_stripped",
	}); err != nil {
		return err
	}
	written := 0
	if err := run(func(row store.ActivityRow) error {
		virtualModel := ""
		if row.RouteKind != nil && *row.RouteKind == "virtual" && row.RouteModel != nil {
			virtualModel = *row.RouteModel
		}
		if err := write([]string{
			row.CreatedAt, neutralizeCSVField(row.ClientName), neutralizeCSVField(row.RequestedModel),
			neutralizeCSVField(strPtrOrEmpty(row.ExposedModel)), neutralizeCSVField(virtualModel),
			neutralizeCSVField(strPtrOrEmpty(row.RouteModel)), neutralizeCSVField(strPtrOrEmpty(row.ResolvedProvider)),
			neutralizeCSVField(strPtrOrEmpty(row.ResolvedModel)), row.Protocol,
			strconv.FormatBool(row.Streaming), strconv.Itoa(row.HTTPStatus), strconv.FormatInt(row.LatencyMs, 10),
			int64PtrOrEmpty(row.InputTokens), int64PtrOrEmpty(row.OutputTokens), int64PtrOrEmpty(row.CacheReadInputTokens),
			int64PtrOrEmpty(row.CacheCreationInputTokens), strconv.Itoa(row.AttemptCount), strconv.FormatBool(row.FallbackUsed),
			strPtrOrEmpty(row.FallbackReason), neutralizeCSVField(strPtrOrEmpty(row.ErrorMessage)),
			neutralizeCSVField(strPtrOrEmpty(row.RequestBody)), strconv.FormatBool(row.RequestBodyTruncated),
			neutralizeCSVField(strPtrOrEmpty(row.ResponseBody)), strconv.FormatBool(row.ResponseBodyTruncated),
			neutralizeCSVField(strPtrOrEmpty(row.ErrorBody)), strconv.FormatBool(row.ErrorBodyTruncated),
			neutralizeCSVField(strPtrOrEmpty(row.ProviderRequestID)), row.ClientRequestID, strPtrOrEmpty(row.RouteKind),
			int64PtrOrEmpty(row.EstimatedCostMicros), int64PtrOrEmpty(row.ProviderCostMicros), strPtrOrEmpty(row.InputTokensSource), strPtrOrEmpty(row.OutputTokensSource), strconv.FormatBool(row.ReasoningStripped),
		}); err != nil {
			return err
		}
		written++
		if written%64 == 0 {
			cw.Flush()
			return cw.Error()
		}
		return nil
	}); err != nil {
		return err
	}
	cw.Flush()
	return cw.Error()
}

func (s *Server) listVirtualActivity(w http.ResponseWriter, r *http.Request) {
	_ = s.flushActivity(r.Context())
	modelID := r.PathValue("id")
	sc := s.scope(r)
	canonical, err := sc.VirtualModelCanonical(r.Context(), modelID)
	if err != nil {
		adminError(w, 404, "not_found", "Virtual model not found.")
		return
	}
	limit, offset, search := pagination(r)
	rows, err := sc.ListVirtualActivity(r.Context(), modelID, canonical, search, limit, offset)
	if err != nil {
		activityReadError(w, err, "Could not load activity.")
		return
	}
	data := make([]globalActivityView, 0, len(rows))
	for i := range rows {
		data = append(data, globalActivityView{activityView: activityViewFromStore(rows[i]), ClientKeyID: rows[i].ClientKeyID, ClientName: rows[i].ClientName})
	}
	writeJSON(w, 200, map[string]any{"data": data, "limit": limit, "offset": offset})
}

func (s *Server) listRealModelActivity(w http.ResponseWriter, r *http.Request) {
	_ = s.flushActivity(r.Context())
	modelID := r.PathValue("id")
	sc := s.scope(r)
	provider, upstream, err := sc.RealModelCanonical(r.Context(), modelID)
	if err != nil {
		adminError(w, 404, "not_found", "Model not found.")
		return
	}
	limit, offset, search := pagination(r)
	rows, err := sc.ListRealModelActivity(r.Context(), modelID, provider, upstream, search, limit, offset)
	if err != nil {
		activityReadError(w, err, "Could not load activity.")
		return
	}
	data := make([]globalActivityView, 0, len(rows))
	for i := range rows {
		data = append(data, globalActivityView{activityView: activityViewFromStore(rows[i]), ClientKeyID: rows[i].ClientKeyID, ClientName: rows[i].ClientName})
	}
	writeJSON(w, 200, map[string]any{"data": data, "limit": limit, "offset": offset})
}

func strPtrOrEmpty(v *string) string {
	if v == nil {
		return ""
	}
	return *v
}

func int64PtrOrEmpty(v *int64) string {
	if v == nil {
		return ""
	}
	return strconv.FormatInt(*v, 10)
}

// sanitizeFilename strips characters that are unsafe in a Content-Disposition
// filename, replacing slashes (as in virtual canonical ids like "main/coding")
// with dashes.
func sanitizeFilename(s string) string {
	s = strings.ReplaceAll(s, "/", "-")
	s = strings.ReplaceAll(s, "\\", "-")
	return strings.Map(func(r rune) rune {
		if r < 32 || r == '"' || r == ':' || r == '*' || r == '?' || r == '<' || r == '>' || r == '|' {
			return '-'
		}
		return r
	}, s)
}

// neutralizeCSVField prevents spreadsheet formula injection by escaping a
// leading formula prefix (= + - @ tab or carriage return) with a single quote.
func neutralizeCSVField(s string) string {
	if s == "" {
		return s
	}
	switch s[0] {
	case '=', '+', '-', '@', '\t', '\r':
		return "'" + s
	}
	return s
}

// activityExportRange resolves the CSV export time bounds from the query. A
// named period (24h/7d/30d, else unbounded) sets only the lower bound. A custom
// range uses the "from" and "to" query params, RFC3339 timestamps produced by
// the browser from the admin's local calendar days; "from" is inclusive and
// "to" is exclusive. Malformed or inverted custom bounds return an error so the
// handler can respond 400 rather than silently exporting everything.
func activityExportRange(r *http.Request) (store.ActivityExportRange, error) {
	period := strings.TrimSpace(r.URL.Query().Get("period"))
	from := strings.TrimSpace(r.URL.Query().Get("from"))
	to := strings.TrimSpace(r.URL.Query().Get("to"))
	if from == "" && to == "" {
		var rng store.ActivityExportRange
		switch period {
		case "24h":
			rng.From = time.Now().UTC().Add(-24 * time.Hour).Format(time.RFC3339Nano)
		case "7d":
			rng.From = time.Now().UTC().Add(-7 * 24 * time.Hour).Format(time.RFC3339Nano)
		case "30d":
			rng.From = time.Now().UTC().Add(-30 * 24 * time.Hour).Format(time.RFC3339Nano)
		}
		return rng, nil
	}
	var fromTime, toTime time.Time
	if from != "" {
		parsed, err := time.Parse(time.RFC3339Nano, from)
		if err != nil {
			return store.ActivityExportRange{}, errors.New("Invalid start date.")
		}
		fromTime = parsed.UTC()
	}
	if to != "" {
		parsed, err := time.Parse(time.RFC3339Nano, to)
		if err != nil {
			return store.ActivityExportRange{}, errors.New("Invalid end date.")
		}
		toTime = parsed.UTC()
	}
	if !fromTime.IsZero() && !toTime.IsZero() && !fromTime.Before(toTime) {
		return store.ActivityExportRange{}, errors.New("Start date must be before end date.")
	}
	rng := store.ActivityExportRange{}
	if !fromTime.IsZero() {
		rng.From = fromTime.Format(time.RFC3339Nano)
	}
	if !toTime.IsZero() {
		rng.To = toTime.Format(time.RFC3339Nano)
	}
	return rng, nil
}
