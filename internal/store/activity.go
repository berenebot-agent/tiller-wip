package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
)

// This file owns all Activity attribution SQL (list, export, attempts). The
// attribution predicates are shared with usage aggregation so no view can
// drift.

// virtualAttribution returns the predicate + args that match request_logs rows
// attributable to a virtual model. Rows are matched by the canonical
// route_model_id captured at resolution time. Pre-migration-010 rows that
// carried no route_kind were reclassified to route_status='unresolved' by the
// one-time Activity data upgrade (003_legacy_route_unresolved), so no legacy
// disjunct remains here. The canonical-name argument is retained in the
// signature because callers still pass it; it is no longer part of the match.
func virtualAttribution(virtualID, _ string) (string, []any) {
	return `(rl.route_kind='virtual' AND rl.route_model_id=?)`,
		[]any{virtualID}
}

// realAttribution returns the predicate + args that match rows resolved to a
// real model. Callers must alias request_logs as "rl". Attribution is by the
// stored route_model_id, the virtual target's resolved provider/model, or a
// failed attempt against the target; the legacy route_kind-NULL branch is gone
// (see virtualAttribution).
func realAttribution(modelID, provider, upstream string) (string, []any) {
	return `((rl.route_kind='real' AND rl.route_model_id=?) OR (rl.route_kind='virtual' AND rl.resolved_provider=? AND rl.resolved_model=?) OR (rl.route_kind='virtual' AND EXISTS (SELECT 1 FROM request_attempts ra WHERE ra.request_log_id=rl.id AND ra.provider=? AND ra.model=? AND ra.result='failed')))`, []any{modelID, provider, upstream, provider, upstream}
}

func activitySearchClause(alias, pattern string) (string, []any) {
	return `(` + alias + `requested_model LIKE ? OR coalesce(` + alias + `exposed_model,'') LIKE ? OR coalesce(` + alias + `route_model,'') LIKE ? OR coalesce(` + alias + `resolved_provider,'') LIKE ? OR coalesce(` + alias + `resolved_model,'') LIKE ? OR coalesce(` + alias + `resolved_provider,'') || '/' || coalesce(` + alias + `resolved_model,'') LIKE ? OR CAST(` + alias + `http_status AS TEXT) LIKE ? OR coalesce(` + alias + `client_request_id,'') LIKE ? OR coalesce(` + alias + `provider_request_id,'') LIKE ? OR coalesce(` + alias + `error_text,'') LIKE ? OR coalesce(` + alias + `error_message,'') LIKE ?)`, []any{pattern, pattern, pattern, pattern, pattern, pattern, pattern, pattern, pattern, pattern, pattern}
}

// ActivityRow is one request_logs row for the Activity views.
type ActivityRow struct {
	ID                       string
	RequestedModel           string
	ExposedModel             *string
	RouteKind                *string
	RouteModelID             *string
	RouteModel               *string
	ResolvedProvider         *string
	ResolvedModel            *string
	Protocol                 string
	Streaming                bool
	HTTPStatus               int
	LatencyMs                int64
	InputTokens              *int64
	OutputTokens             *int64
	CacheReadInputTokens     *int64
	CacheCreationInputTokens *int64
	EstimatedCostMicros      *int64
	ProviderCostMicros       *int64
	InputTokensSource        *string
	OutputTokensSource       *string
	ProviderRequestID        *string
	ClientRequestID          string
	ErrorText                *string
	ErrorMessage             *string
	HasRequestBody           bool
	HasResponseBody          bool
	HasErrorBody             bool
	RequestBody              *string
	RequestBodyTruncated     bool
	ResponseBody             *string
	ResponseBodyTruncated    bool
	ErrorBody                *string
	ErrorBodyTruncated       bool
	AttemptCount             int
	AttemptRows              int
	ReasoningStripped        bool
	FallbackUsed             bool
	FallbackReason           *string
	CreatedAt                string
	ClientKeyID              string
	ClientName               string
}

// RequestAttemptRow is one request_attempts row.
type RequestAttemptRow struct {
	AttemptNumber      int
	Provider           string
	Model              string
	Result             string
	HTTPStatus         *int
	FailureClass       *string
	ErrorMessage       *string
	ErrorBody          *string
	ErrorBodyTruncated bool
	LatencyMs          int64
	CreatedAt          string
}

const activityColumns = `rl.id,rl.requested_model,rl.exposed_model,rl.route_kind,rl.route_model_id,rl.route_model,rl.resolved_provider,rl.resolved_model,rl.protocol,rl.streaming,rl.http_status,rl.latency_ms,rl.input_tokens,rl.output_tokens,rl.cache_read_input_tokens,rl.cache_creation_input_tokens,rl.provider_request_id,rl.client_request_id,rl.error_text,rl.error_message,rl.request_body,rl.request_body_truncated,rl.response_body,rl.response_body_truncated,rl.error_body,rl.error_body_truncated,rl.attempt_count,(SELECT COUNT(*) FROM request_attempts ra WHERE ra.request_log_id=rl.id AND ra.account_id=rl.account_id),rl.fallback_used,rl.fallback_reason,rl.created_at,rl.estimated_cost_micros,rl.provider_cost_micros,rl.input_tokens_source,rl.output_tokens_source,rl.reasoning_stripped`

var activityMetadataColumns = strings.NewReplacer(
	"rl.request_body,", "NULL,",
	"rl.response_body,", "NULL,",
	"rl.error_body,", "NULL,",
).Replace(activityColumns)

var activityListColumns = activityMetadataColumns + `,rl.request_body IS NOT NULL,rl.response_body IS NOT NULL,rl.error_body IS NOT NULL`

// ActivityBodies is the captured message bodies of one request.
type ActivityBodies struct {
	RequestBody           *string
	RequestBodyTruncated  bool
	ResponseBody          *string
	ResponseBodyTruncated bool
	ErrorBody             *string
	ErrorBodyTruncated    bool
}

// ActivityBodies returns one request's captured bodies, scoped to the account.
func (s *Scope) ActivityBodies(ctx context.Context, id string) (ActivityBodies, error) {
	var v ActivityBodies
	err := s.withActivity(ctx, func(q querier) error {
		var rt, st, et int
		err := q.QueryRowContext(ctx, `SELECT request_body,request_body_truncated,response_body,response_body_truncated,error_body,error_body_truncated FROM request_logs WHERE id=? AND account_id=?`, id, s.accountID).Scan(&v.RequestBody, &rt, &v.ResponseBody, &st, &v.ErrorBody, &et)
		if err != nil {
			return err
		}
		v.RequestBodyTruncated, v.ResponseBodyTruncated, v.ErrorBodyTruncated = rt != 0, st != 0, et != 0
		return nil
	})
	return v, err
}

func (s *Scope) scanActivityRows(rows *sql.Rows, withBodyFlags, withClientKey, withClientName bool) ([]ActivityRow, error) {
	defer rows.Close()
	out := []ActivityRow{}
	for rows.Next() {
		var v ActivityRow
		var streaming, fallback, bodyTruncated, responseTruncated, errorTruncated int
		dest := []any{&v.ID, &v.RequestedModel, &v.ExposedModel, &v.RouteKind, &v.RouteModelID, &v.RouteModel, &v.ResolvedProvider, &v.ResolvedModel, &v.Protocol, &streaming, &v.HTTPStatus, &v.LatencyMs, &v.InputTokens, &v.OutputTokens, &v.CacheReadInputTokens, &v.CacheCreationInputTokens, &v.ProviderRequestID, &v.ClientRequestID, &v.ErrorText, &v.ErrorMessage, &v.RequestBody, &bodyTruncated, &v.ResponseBody, &responseTruncated, &v.ErrorBody, &errorTruncated, &v.AttemptCount, &v.AttemptRows, &fallback, &v.FallbackReason, &v.CreatedAt}
		dest = append(dest, &v.EstimatedCostMicros, &v.ProviderCostMicros, &v.InputTokensSource, &v.OutputTokensSource, &v.ReasoningStripped)
		if withBodyFlags {
			dest = append(dest, &v.HasRequestBody, &v.HasResponseBody, &v.HasErrorBody)
		}
		if withClientKey {
			dest = append(dest, &v.ClientKeyID)
		}
		if withClientName {
			dest = append(dest, &v.ClientName)
		}
		if err := rows.Scan(dest...); err != nil {
			return nil, err
		}
		v.Streaming = streaming != 0
		v.FallbackUsed = fallback != 0
		v.RequestBodyTruncated = bodyTruncated != 0
		v.ResponseBodyTruncated = responseTruncated != 0
		v.ErrorBodyTruncated = errorTruncated != 0
		out = append(out, v)
	}
	return out, rows.Err()
}

func (s *Scope) ClientKeyExists(ctx context.Context, id string) (bool, error) {
	var exists int
	if err := s.q.QueryRowContext(ctx, `SELECT count(*) FROM client_keys WHERE id=? AND account_id=?`, id, s.accountID).Scan(&exists); err != nil {
		return false, err
	}
	return exists > 0, nil
}

func (s *Scope) VirtualModelCanonical(ctx context.Context, id string) (string, error) {
	var canonical string
	err := s.q.QueryRowContext(ctx, `SELECT g.name||'/'||v.name FROM virtual_models v JOIN virtual_provider_groups g ON g.id=v.virtual_group_id WHERE v.id=? AND v.account_id=? AND g.account_id=?`, id, s.accountID, s.accountID).Scan(&canonical)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrVirtualModelNotFound
	}
	return canonical, err
}

func (s *Scope) RealModelCanonical(ctx context.Context, id string) (provider, upstream string, err error) {
	err = s.q.QueryRowContext(ctx, `SELECT p.name,m.upstream_model_id FROM provider_models m JOIN providers p ON p.id=m.provider_id WHERE m.id=? AND m.account_id=? AND p.account_id=?`, id, s.accountID, s.accountID).Scan(&provider, &upstream)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", ErrModelNotFound
	}
	return provider, upstream, err
}

func (s *Scope) ListClientActivity(ctx context.Context, clientID, search string, limit, offset int) ([]ActivityRow, error) {
	searchClause, searchArgs := activitySearchClause("rl.", "%"+search+"%")
	args := append([]any{s.accountID, clientID}, searchArgs...)
	args = append(args, limit, offset)
	var out []ActivityRow
	err := s.withActivity(ctx, func(q querier) error {
		rows, err := q.QueryContext(ctx, `SELECT `+activityListColumns+` FROM request_logs rl WHERE rl.account_id=? AND rl.client_key_id=? AND `+searchClause+` ORDER BY rl.created_at DESC, rl.id DESC LIMIT ? OFFSET ?`, args...)
		if err != nil {
			return err
		}
		out, err = s.scanActivityRows(rows, true, false, false)
		return err
	})
	return out, err
}

func (s *Scope) ListGlobalActivity(ctx context.Context, search string, limit, offset int) ([]ActivityRow, error) {
	pattern := "%" + search + "%"
	searchClause, searchArgs := activitySearchClause("rl.", pattern)
	searchClause = "(rl.client_name LIKE ? OR " + searchClause + ")"
	searchArgs = append([]any{pattern}, searchArgs...)
	args := append([]any{s.accountID}, searchArgs...)
	args = append(args, limit, offset)
	var out []ActivityRow
	err := s.withActivity(ctx, func(q querier) error {
		rows, err := q.QueryContext(ctx, `SELECT `+activityListColumns+`,rl.client_key_id,rl.client_name FROM request_logs rl WHERE rl.account_id=? AND `+searchClause+` ORDER BY rl.created_at DESC, rl.id DESC LIMIT ? OFFSET ?`, args...)
		if err != nil {
			return err
		}
		out, err = s.scanActivityRows(rows, true, true, true)
		return err
	})
	return out, err
}

// LiveActivityByIDs recovers only requests already tracked by a live screen.
// Bodies are not selected: detailed error logging does not belong in live SSE.
func (s *Scope) LiveActivityByIDs(ctx context.Context, ids []string) ([]ActivityRow, error) {
	out := []ActivityRow{}
	if len(ids) == 0 {
		return out, nil
	}
	if len(ids) > 1000 {
		return nil, errors.New("too many tracked requests")
	}
	args := []any{s.accountID}
	marks := make([]string, len(ids))
	for i, id := range ids {
		marks[i] = "?"
		args = append(args, id)
	}
	columns := strings.ReplaceAll(activityMetadataColumns, "rl.error_message,", "NULL,")
	err := s.withActivity(ctx, func(q querier) error {
		rows, err := q.QueryContext(ctx, `SELECT `+columns+`,rl.client_key_id,rl.client_name FROM request_logs rl WHERE rl.account_id=? AND rl.id IN (`+strings.Join(marks, ",")+`)`, args...)
		if err != nil {
			return err
		}
		out, err = s.scanActivityRows(rows, false, true, true)
		return err
	})
	return out, err
}

func (s *Scope) ListVirtualActivity(ctx context.Context, virtualID, canonical, search string, limit, offset int) ([]ActivityRow, error) {
	where, whereArgs := virtualAttribution(virtualID, canonical)
	searchClause, searchArgs := activitySearchClause("rl.", "%"+search+"%")
	args := append([]any{s.accountID}, whereArgs...)
	args = append(args, searchArgs...)
	args = append(args, limit, offset)
	var out []ActivityRow
	err := s.withActivity(ctx, func(q querier) error {
		rows, err := q.QueryContext(ctx, `SELECT `+activityListColumns+`,rl.client_key_id,rl.client_name FROM request_logs rl WHERE rl.account_id=? AND `+where+` AND `+searchClause+` ORDER BY rl.created_at DESC, rl.id DESC LIMIT ? OFFSET ?`, args...)
		if err != nil {
			return err
		}
		out, err = s.scanActivityRows(rows, true, true, true)
		return err
	})
	return out, err
}

func (s *Scope) ListRealModelActivity(ctx context.Context, modelID, provider, upstream, search string, limit, offset int) ([]ActivityRow, error) {
	where, whereArgs := realAttribution(modelID, provider, upstream)
	searchClause, searchArgs := activitySearchClause("rl.", "%"+search+"%")
	args := append([]any{s.accountID}, whereArgs...)
	args = append(args, searchArgs...)
	args = append(args, limit, offset)
	var out []ActivityRow
	err := s.withActivity(ctx, func(q querier) error {
		rows, err := q.QueryContext(ctx, `SELECT `+activityListColumns+`,rl.client_key_id,rl.client_name FROM request_logs rl WHERE rl.account_id=? AND `+where+` AND `+searchClause+` ORDER BY rl.created_at DESC, rl.id DESC LIMIT ? OFFSET ?`, args...)
		if err != nil {
			return err
		}
		out, err = s.scanActivityRows(rows, true, true, true)
		return err
	})
	return out, err
}

const activityExportBatchSize = 256

// ActivityExportRange bounds a CSV export by request timestamps. Both bounds are
// optional RFC3339Nano strings; From is inclusive and To is exclusive. An empty
// value means unbounded on that side.
type ActivityExportRange struct {
	From string
	To   string
}

func (s *Scope) exportActivity(ctx context.Context, where string, args []any, rng ActivityExportRange, fn func(ActivityRow) error) error {
	if rng.From != "" {
		where += ` AND rl.created_at >= ?`
		args = append(args, rng.From)
	}
	if rng.To != "" {
		where += ` AND rl.created_at < ?`
		args = append(args, rng.To)
	}
	beforeCreated, beforeID := "", ""
	for {
		batchArgs := append([]any(nil), args...)
		batchWhere := where
		if beforeCreated != "" {
			batchWhere += ` AND (rl.created_at < ? OR (rl.created_at = ? AND rl.id < ?))`
			batchArgs = append(batchArgs, beforeCreated, beforeCreated, beforeID)
		}
		batchArgs = append(batchArgs, activityExportBatchSize)
		var page []ActivityRow
		err := s.withActivity(ctx, func(q querier) error {
			rows, err := q.QueryContext(ctx, `SELECT `+activityListColumns+`,rl.client_name FROM request_logs rl WHERE rl.account_id=? AND `+batchWhere+` ORDER BY rl.created_at DESC, rl.id DESC LIMIT ?`, append([]any{s.accountID}, batchArgs...)...)
			if err != nil {
				return err
			}
			page, err = s.scanActivityRows(rows, true, false, true)
			return err
		})
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		for _, row := range page {
			if err := ctx.Err(); err != nil {
				return err
			}
			// Keep bodies out of the page and release the connection before writing CSV.
			if row.HasRequestBody || row.HasResponseBody || row.HasErrorBody {
				bodies, err := s.ActivityBodies(ctx, row.ID)
				if errors.Is(err, sql.ErrNoRows) {
					continue // Activity was cleared or pruned after the page read.
				}
				if err != nil {
					return err
				}
				row.RequestBody = bodies.RequestBody
				row.ResponseBody = bodies.ResponseBody
				row.ErrorBody = bodies.ErrorBody
			}
			if err := fn(row); err != nil {
				return err
			}
		}
		if len(page) < activityExportBatchSize {
			return nil
		}
		beforeCreated, beforeID = page[len(page)-1].CreatedAt, page[len(page)-1].ID
	}
}

// ExportClientActivity streams one client key's activity, newest first.
func (s *Scope) ExportClientActivity(ctx context.Context, clientID, search string, rng ActivityExportRange, fn func(ActivityRow) error) error {
	where := `rl.client_key_id=?`
	args := []any{clientID}
	if search != "" {
		searchClause, searchArgs := activitySearchClause("rl.", "%"+search+"%")
		where += ` AND ` + searchClause
		args = append(args, searchArgs...)
	}
	return s.exportActivity(ctx, where, args, rng, fn)
}

// ExportVirtualActivity streams activity attributable to a virtual model.
func (s *Scope) ExportVirtualActivity(ctx context.Context, virtualID, canonical, search string, rng ActivityExportRange, fn func(ActivityRow) error) error {
	where, args := virtualAttribution(virtualID, canonical)
	if search != "" {
		searchClause, searchArgs := activitySearchClause("rl.", "%"+search+"%")
		where += ` AND ` + searchClause
		args = append(args, searchArgs...)
	}
	return s.exportActivity(ctx, where, args, rng, fn)
}

// ExportRealActivity streams activity attributable to a real model.
func (s *Scope) ExportRealActivity(ctx context.Context, modelID, provider, upstream, search string, rng ActivityExportRange, fn func(ActivityRow) error) error {
	where, args := realAttribution(modelID, provider, upstream)
	if search != "" {
		searchClause, searchArgs := activitySearchClause("rl.", "%"+search+"%")
		where += ` AND ` + searchClause
		args = append(args, searchArgs...)
	}
	return s.exportActivity(ctx, where, args, rng, fn)
}

// ExportGlobalActivity streams activity across every client key in the account,
// newest first, honouring an optional search filter and timestamp range.
func (s *Scope) ExportGlobalActivity(ctx context.Context, search string, rng ActivityExportRange, fn func(ActivityRow) error) error {
	where := `1=1`
	var args []any
	if search != "" {
		pattern := "%" + search + "%"
		searchClause, searchArgs := activitySearchClause("rl.", pattern)
		searchClause = "(rl.client_name LIKE ? OR " + searchClause + ")"
		searchArgs = append([]any{pattern}, searchArgs...)
		where += ` AND ` + searchClause
		args = append(args, searchArgs...)
	}
	return s.exportActivity(ctx, where, args, rng, fn)
}

// ClearClientActivity deletes a client key's request logs.
func (s *Scope) ClearClientActivity(ctx context.Context, clientID string) error {
	return s.withActivity(ctx, func(q querier) error {
		_, err := q.ExecContext(ctx, `DELETE FROM request_logs WHERE client_key_id=? AND account_id=?`, clientID, s.accountID)
		return err
	})
}

// ActivityStorage is for the local console. TotalBytes measures allocated
// Activity pages in use, including SQLite overhead. The body sizes count
// stored payload bytes for the current account.
type ActivityStorage struct {
	TotalBytes       int64 `json:"total_bytes"`
	ErrorBodyBytes   int64 `json:"error_body_bytes"`
	MessageBodyBytes int64 `json:"message_body_bytes"`
	HasActivity      bool  `json:"has_activity"`
}

func (s *Scope) ActivityStorage(ctx context.Context) (ActivityStorage, error) {
	var sizes ActivityStorage
	err := s.withActivity(ctx, func(q querier) error {
		return q.QueryRowContext(ctx, `
			WITH bodies AS (
				SELECT COUNT(*) AS requests,
					coalesce(sum(CASE WHEN http_status >= 400 THEN octet_length(request_body) END), 0)
						+ coalesce(sum(octet_length(error_body)), 0) AS errors,
					coalesce(sum(CASE WHEN http_status < 400 THEN octet_length(request_body) END), 0)
						+ coalesce(sum(octet_length(response_body)), 0) AS messages
				FROM request_logs WHERE account_id=?
			)
			SELECT (page_count - freelist_count) * page_size,
				errors + (SELECT coalesce(sum(octet_length(error_body)), 0) FROM request_attempts WHERE account_id=?),
				messages, requests > 0
			FROM bodies, pragma_page_count, pragma_freelist_count, pragma_page_size
		`, s.accountID, s.accountID).Scan(&sizes.TotalBytes, &sizes.ErrorBodyBytes, &sizes.MessageBodyBytes, &sizes.HasActivity)
	})
	return sizes, err
}

func (s *Scope) ClearActivity(ctx context.Context) error {
	return s.withActivity(ctx, func(q querier) error {
		_, err := q.ExecContext(ctx, `DELETE FROM request_logs WHERE account_id=?`, s.accountID)
		return err
	})
}

// ClearActivityErrorBodies removes failed requests and upstream errors. A
// failed request has a single stored copy even when both settings captured it.
func (s *Scope) ClearActivityErrorBodies(ctx context.Context) error {
	return s.runActivityTx(ctx, func(q querier) error {
		if _, err := q.ExecContext(ctx, `UPDATE request_logs SET error_body=NULL, error_body_truncated=0,
			request_body=CASE WHEN http_status >= 400 THEN NULL ELSE request_body END,
			request_body_truncated=CASE WHEN http_status >= 400 THEN 0 ELSE request_body_truncated END
			WHERE account_id=? AND (error_body IS NOT NULL OR (http_status >= 400 AND request_body IS NOT NULL))`, s.accountID); err != nil {
			return err
		}
		_, err := q.ExecContext(ctx, `UPDATE request_attempts SET error_body=NULL, error_body_truncated=0
			WHERE account_id=? AND error_body IS NOT NULL`, s.accountID)
		return err
	})
}

func (s *Scope) ClearActivityMessageBodies(ctx context.Context) error {
	return s.withActivity(ctx, func(q querier) error {
		_, err := q.ExecContext(ctx, `UPDATE request_logs SET response_body=NULL, response_body_truncated=0,
			request_body=CASE WHEN http_status < 400 THEN NULL ELSE request_body END,
			request_body_truncated=CASE WHEN http_status < 400 THEN 0 ELSE request_body_truncated END
			WHERE account_id=? AND (response_body IS NOT NULL OR (http_status < 400 AND request_body IS NOT NULL))`, s.accountID)
		return err
	})
}

func (s *Scope) ListRequestAttempts(ctx context.Context, requestLogID string) ([]RequestAttemptRow, error) {
	var out []RequestAttemptRow
	err := s.withActivity(ctx, func(q querier) error {
		rows, err := q.QueryContext(ctx, `SELECT attempt_number,provider,model,result,http_status,failure_class,error_message,error_body,error_body_truncated,latency_ms,created_at FROM request_attempts WHERE request_log_id=? AND account_id=? ORDER BY attempt_number`, requestLogID, s.accountID)
		if err != nil {
			return err
		}
		defer rows.Close()
		out = []RequestAttemptRow{}
		for rows.Next() {
			var v RequestAttemptRow
			var truncated int
			if err := rows.Scan(&v.AttemptNumber, &v.Provider, &v.Model, &v.Result, &v.HTTPStatus, &v.FailureClass, &v.ErrorMessage, &v.ErrorBody, &truncated, &v.LatencyMs, &v.CreatedAt); err != nil {
				return err
			}
			v.ErrorBodyTruncated = truncated != 0
			out = append(out, v)
		}
		return rows.Err()
	})
	return out, err
}
