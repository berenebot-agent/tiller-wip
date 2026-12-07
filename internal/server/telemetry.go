package server

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/tiller-router/tiller-router/internal/config"
	"github.com/tiller-router/tiller-router/internal/database"
	"github.com/tiller-router/tiller-router/internal/identity"
	"github.com/tiller-router/tiller-router/internal/store"
	"github.com/tiller-router/tiller-router/internal/telemetry"
)

// Opt-in installation telemetry and in-app feedback (docs/TELEMETRY.md).
//
// Consent is installation-wide and belongs to the installation administrator:
// the local admin session in self-hosted mode (GET/POST /api/admin/telemetry,
// cookie session + CSRF only, never a management token), and the platform
// console in hosted mode (/api/platform/telemetry). Hosted tenants have no
// telemetry route at all. Feedback is any signed-in console user's explicit
// action and never touches consent.

const (
	feedbackPerHour  = 5
	feedbackMaxBytes = 64 << 10
)

// WithTelemetry injects the process's telemetry manager. Without it the
// telemetry and feedback endpoints report that telemetry is unavailable and
// request counters are still kept in memory, unsent.
func WithTelemetry(m *telemetry.Manager) serverOption {
	return func(o *serverOptions) { o.telemetry = m }
}

// recordRequestTelemetry counts one finished logical request. It runs once
// per proxied request, from the same deferred finalisation that writes the
// Activity row, and costs only atomic adds: it reads the in-memory row and
// never a database, a body or an error message.
func (s *Server) recordRequestTelemetry(row *logRow, route resolvedRoute) {
	c := s.telemetryCounters
	if c == nil || row == nil {
		return
	}
	succeeded := row.httpStatus >= 200 && row.httpStatus < 300 && row.errorText == nil
	ended := !succeeded && row.errorText != nil && (*row.errorText == "client_cancelled" || *row.errorText == "client_timeout" || *row.errorText == codeShutdown)
	attempts := 0
	anySuccess := false
	for _, a := range row.attempts {
		switch a.result {
		case "skipped":
			if strings.HasPrefix(a.failureClass, "provider_oauth_") {
				c.RecordError(telemetry.ErrorProviderAuthenticationFailed)
			}
			continue
		case "success":
			anySuccess = true
		case "failed":
			// A failure the client caused says nothing about the provider,
			// and one the router repaired on the same target is not counted
			// either (it matches Tiller's own health accounting).
			if !clientCausedFailure(a) && !a.recovered {
				c.RecordError(providerErrorCategory(a))
			}
		}
		attempts++
	}
	c.RecordRequest(telemetry.Request{Succeeded: succeeded, ClientEnded: ended, Fallback: row.fallbackUsed, ProviderAttempts: attempts})
	if succeeded || ended {
		return
	}
	if route.Virtual && len(route.Targets) > 1 && len(row.attempts) > 0 && !anySuccess {
		c.RecordError(telemetry.ErrorAllProvidersFailed)
	}
	if row.errorText != nil && (*row.errorText == "database_error" || *row.errorText == "provider_credentials_locked") {
		c.RecordError(telemetry.ErrorInternal)
	}
}

// providerErrorCategory maps a failed attempt's fixed failure class onto a
// telemetry category. Classes with no category (stream read errors, empty
// responses, request rejections) are not reported.
func providerErrorCategory(a requestAttempt) telemetry.ErrorCategory {
	switch a.failureClass {
	case "upstream_timeout":
		return telemetry.ErrorProviderTimeout
	case "upstream_unreachable":
		return telemetry.ErrorProviderUnavailable
	}
	status := a.httpStatus
	if status == 0 && strings.HasPrefix(a.failureClass, "http_") {
		status, _ = strconv.Atoi(strings.TrimPrefix(a.failureClass, "http_"))
	}
	switch {
	case status == http.StatusRequestTimeout || status == http.StatusGatewayTimeout:
		return telemetry.ErrorProviderTimeout
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return telemetry.ErrorProviderAuthenticationFailed
	case status == http.StatusTooManyRequests:
		return telemetry.ErrorProviderRateLimited
	case status >= 500 && status <= 599:
		return telemetry.ErrorProviderUnavailable
	}
	return telemetry.ErrorNone
}

type telemetryView struct {
	Status  telemetry.Status   `json:"status"`
	Catalog []telemetry.Metric `json:"catalog,omitempty"`
	Preview any                `json:"preview,omitempty"`
	// Previews are what each consent level would send, side by side, so
	// either option can be reviewed before it is granted or widened.
	Previews map[string]any `json:"previews,omitempty"`
}

func (s *Server) telemetryPreviews() map[string]any {
	out := map[string]any{}
	if p, ok := s.telemetry.PreviewLevel(telemetry.LevelCount); ok {
		out["count"] = p
	}
	if p, ok := s.telemetry.PreviewLevel(telemetry.LevelMetadata); ok {
		out["metadata"] = p
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// telemetryStatus serves the Privacy & Telemetry page. ?banner=1 skips the
// catalogue and the preview so the banner check stays cheap.
func (s *Server) telemetryStatus(w http.ResponseWriter, r *http.Request) {
	view := telemetryView{Status: s.telemetry.Status()}
	if r.URL.Query().Get("banner") != "1" {
		view.Catalog = telemetry.Catalog
		if p, ok := s.telemetry.Preview(); ok {
			view.Preview = p
		}
		view.Previews = s.telemetryPreviews()
	} else if view.Status.ShowBanner {
		// The banner offers the choice, so it must show what each option sends.
		view.Previews = s.telemetryPreviews()
	}
	writeJSON(w, http.StatusOK, view)
}

// telemetryConsent records the installation administrator's decision.
func (s *Server) telemetryConsent(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Consent string `json:"consent"`
	}
	if err := s.decodeAdminJSONLimit(w, r, &input, 1<<10); err != nil {
		respondDecodeError(w, err)
		return
	}
	var level int
	state := "disabled"
	switch input.Consent {
	case "enable", "metadata":
		level, state = telemetry.LevelMetadata, "enabled"
	case "count":
		level, state = telemetry.LevelCount, "enabled_count_only"
	case "disable":
	default:
		adminError(w, http.StatusBadRequest, "invalid_consent", "Choose count, metadata or disable.")
		return
	}
	err := s.telemetry.SetLevel(level)
	switch {
	case errors.Is(err, telemetry.ErrUnavailable):
		adminError(w, http.StatusServiceUnavailable, "telemetry_unavailable", "Telemetry is unavailable on this installation.")
		return
	case errors.Is(err, telemetry.ErrWithdrawalUnsaved):
		if s.logger != nil {
			s.logger.Error("telemetry withdrawal not saved", "error", err)
		}
		s.auditTelemetryConsent(r, "disabled_unsaved")
		writeJSON(w, http.StatusInternalServerError, map[string]any{
			"error":  map[string]any{"code": "withdrawal_unsaved", "message": "Telemetry is off and nothing more will be sent, but the choice could not be saved. Check that the data directory is writable."},
			"status": s.telemetry.Status(),
		})
		return
	case err != nil:
		if s.logger != nil {
			s.logger.Error("telemetry consent not saved", "error", err)
		}
		status := s.telemetry.Status()
		reporting := "Automatic reporting is off."
		if status.Reporting {
			reporting = "Usage metadata is still being shared."
			if status.Level == telemetry.LevelCount {
				reporting = "Install-count reporting is still active."
			}
		}
		writeJSON(w, http.StatusInternalServerError, map[string]any{
			"error":  map[string]string{"code": "consent_unsaved", "message": "The telemetry choice could not be saved. " + reporting + " Check that the data directory is writable."},
			"status": status,
		})
		return
	}
	s.auditTelemetryConsent(r, state)
	writeJSON(w, http.StatusOK, telemetryView{Status: s.telemetry.Status()})
}

func (s *Server) auditTelemetryConsent(r *http.Request, state string) {
	event := store.AuditEvent{Event: "telemetry.consent_changed", Metadata: map[string]string{"state": state}}
	if s.config.Mode == config.ModeHosted {
		event.Event = "platform.telemetry_consent_changed"
		event.ActorType = "platform"
		s.recordPlatformAudit(r.Context(), event)
		return
	}
	s.recordResourceAudit(r, database.LocalAccountID, event)
}

// feedbackInfo is the disclosure shown in the feedback form.
func (s *Server) feedbackInfo(w http.ResponseWriter, _ *http.Request) {
	st := s.telemetry.Status()
	ctx := s.telemetry.FeedbackContext()
	writeJSON(w, http.StatusOK, map[string]any{
		"available": st.Available,
		"version":   st.Version,
		"collector": st.Collector,
		"operator":  st.Operator,
		"context":   ctx,
		"fields":    s.telemetry.FeedbackContextFields(),
		"types":     telemetry.FeedbackTypes,
	})
}

// feedbackLimitKey identifies the person submitting: the hosted user (one
// identity whichever account it acts in) or the single local administrator.
func feedbackLimitKey(r *http.Request) string {
	if u, ok := r.Context().Value(userKey).(identity.User); ok && u.ID != "" {
		return "user:" + u.ID
	}
	return "local-admin"
}

// feedbackSubmit relays an explicit feedback submission through the SDK. It
// never changes telemetry consent, attaches no usage statistics and never
// logs the message or reply address.
func (s *Server) feedbackSubmit(w http.ResponseWriter, r *http.Request) {
	if !s.telemetry.Status().Available {
		adminError(w, http.StatusServiceUnavailable, "feedback_unavailable", "Feedback submission is unavailable on this installation. Please use email or GitHub instead.")
		return
	}
	var input struct {
		Type           string `json:"type"`
		Subject        string `json:"subject"`
		Message        string `json:"message"`
		ReplyEmail     string `json:"reply_email"`
		IncludeContext bool   `json:"include_context"`
	}
	if err := s.decodeAdminJSONLimit(w, r, &input, feedbackMaxBytes); err != nil {
		respondDecodeError(w, err)
		return
	}
	f, err := s.telemetry.BuildFeedback(telemetry.FeedbackInput{Type: input.Type, Subject: input.Subject, Message: input.Message, ReplyEmail: input.ReplyEmail, IncludeContext: input.IncludeContext})
	var invalid telemetry.ErrInvalidFeedback
	if errors.As(err, &invalid) {
		adminError(w, http.StatusBadRequest, "invalid_feedback", invalid.Reason)
		return
	}
	if q := s.feedbackLimiter.take(feedbackLimitKey(r)); !q.Allowed {
		w.Header().Set("Retry-After", strconv.Itoa(q.ResetSeconds))
		adminError(w, http.StatusTooManyRequests, "feedback_rate_limited", "You have sent several messages recently. Please wait a while before sending more.")
		return
	}
	// The SDK bounds the send (proof of work, retries) to FeedbackTimeout.
	ctx, cancel := context.WithTimeout(r.Context(), telemetry.FeedbackTimeout+5*time.Second)
	defer cancel()
	if err := s.telemetry.SendFeedback(ctx, f); err != nil {
		if s.logger != nil {
			// The SDK error is generic; it never contains the feedback.
			s.logger.Warn("feedback submission failed", "error", err.Error())
		}
		switch {
		case telemetry.Busy(err):
			adminError(w, http.StatusServiceUnavailable, "feedback_busy", "Several feedback messages are being sent right now. Please try again in a moment.")
		case telemetry.Uncertain(err):
			writeJSON(w, http.StatusBadGateway, map[string]any{"error": map[string]any{"code": "feedback_uncertain", "message": "Delivery could not be confirmed. Your message may already have been received; check before sending it again."}, "uncertain": true})
		default:
			adminError(w, http.StatusBadGateway, "feedback_failed", "Your feedback could not be sent. Your message is kept so you can try again.")
		}
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}
