package server

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/tiller-router/tiller-router/internal/config"
)

func (s *Server) hostedAnalyticsEnabled() bool {
	if s.config.Mode != config.ModeHosted {
		return false
	}
	s.platformAnalyticsMu.RLock()
	defer s.platformAnalyticsMu.RUnlock()
	return s.platformAnalytics.TotalsEnabled
}

func (s *Server) countHostedSignup(ctx context.Context) {
	if s.hostedAnalyticsEnabled() {
		s.incrementHostedAnalytics(ctx, "signups")
	}
}

func (s *Server) incrementHostedAnalytics(ctx context.Context, metric string) error {
	// Counting is best effort and has a short deadline so a slow database
	// cannot stall a page load or change the outcome of a signup.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 100*time.Millisecond)
	defer cancel()
	return s.storeHandle().IncrementHostedAnalytics(ctx, time.Now(), metric)
}

func (s *Server) countHostedPage(w http.ResponseWriter, r *http.Request) {
	var metric, category string
	switch r.URL.Path {
	case "/":
		metric, category = "app_loads", "home"
	case "/login":
		metric, category = "app_loads", "sign-in"
	case "/legal/privacy":
		metric, category = "privacy_loads", "privacy"
	case "/legal/terms":
		metric, category = "terms_loads", "terms"
	}
	if metric == "" || r.Method != http.MethodGet || !s.hostedAnalyticsEnabled() {
		s.assets.ServeHTTP(w, r)
		return
	}
	response := &hostedPageResponse{ResponseWriter: w, status: http.StatusOK}
	s.assets.ServeHTTP(response, r)
	if response.status == http.StatusOK && strings.HasPrefix(w.Header().Get("Content-Type"), "text/html") {
		if s.incrementHostedAnalytics(r.Context(), metric) == nil {
			s.queueUmamiPageLoad(r.URL.Path, category)
		}
	}
}

type umamiDestination struct {
	endpoint string
	siteID   string
}

type umamiPageLoad struct {
	destination umamiDestination
	path        string
	category    string
}

func (s *Server) currentUmamiDestination() umamiDestination {
	s.platformAnalyticsMu.RLock()
	defer s.platformAnalyticsMu.RUnlock()
	return s.umamiDestination
}

func (s *Server) queueUmamiPageLoad(path, category string) {
	destination := s.currentUmamiDestination()
	if s.umamiEvents == nil || destination.endpoint == "" {
		return
	}
	// shortcut: delivery is best effort and drops on overload or shutdown; use
	// persisted totals for exact counts and add durable delivery only if required.
	select {
	case s.umamiEvents <- umamiPageLoad{destination: destination, path: path, category: category}:
	default:
	}
}

func (s *Server) sendUmamiPageLoads(ctx context.Context, client *http.Client) {
	defer client.CloseIdleConnections()
	for ctx.Err() == nil {
		select {
		case <-ctx.Done():
			return
		case page := <-s.umamiEvents:
			if page.destination == s.currentUmamiDestination() {
				s.sendUmamiPageLoad(ctx, client, page)
			}
		}
	}
}

func (s *Server) sendUmamiPageLoad(ctx context.Context, client *http.Client, page umamiPageLoad) {
	body, err := json.Marshal(map[string]any{
		"type": "event",
		"payload": map[string]any{
			"website": page.destination.siteID,
			"name":    "tiller_page_load",
			"url":     s.config.PublicURL + page.path,
			"data":    map[string]string{"page": page.category},
		},
	})
	if err != nil {
		return
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, page.destination.endpoint, bytes.NewReader(body))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "") // Suppress Go's default user agent. No incoming headers are copied.
	if resp, err := client.Do(req); err == nil {
		defer resp.Body.Close()
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	}
}

type hostedPageResponse struct {
	http.ResponseWriter
	status int
}

func (w *hostedPageResponse) WriteHeader(status int) {
	w.status = status
	w.ResponseWriter.WriteHeader(status)
}
