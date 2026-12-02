// Package telemetry wires Tiller Router to the QuollCall SDK: opt-in
// pseudonymous installation telemetry and explicit user feedback. The SDK owns
// identity, proof of work, signing, scheduling, transport and retries; this
// package owns the installation's consent decision, the application metrics
// and the feedback form's validation. Nothing here is on the request path:
// every failure is logged and leaves routing running.
//
// See docs/TELEMETRY.md for the documented payload. Any change to the fields
// sent must update Catalog and that document and, when the scope expands
// materially, PolicyVersion.
package telemetry

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/dellarb/quollcall/protocol"
	quollcall "github.com/dellarb/quollcall/sdk"
)

const (
	// Product is the QuollCall product slug for Tiller Router.
	Product = "tiller-router"
	// CollectorURL is configured explicitly rather than relying on an SDK default.
	CollectorURL = "https://telemetry.hgolabs.com"
	// Operator runs the collector.
	Operator = "HGO Labs"
	// PolicyVersion is the consent policy the documented payload belongs to.
	// Raise it whenever the automatic payload materially expands: stored
	// consent for an older policy then stops reporting and asks again.
	PolicyVersion = 1
	// ConsentLevel is the full "usage metadata" level (the original level).
	ConsentLevel = LevelMetadata
	// LevelMetadata reports the install identity plus the documented
	// application metrics and error counters.
	LevelMetadata = 2
	// LevelCount reports only that an installation exists: no metrics and no
	// error counters. It is narrower than LevelMetadata, so it needs no policy bump.
	LevelCount = 1
	// DefaultInterval is the automatic reporting interval.
	DefaultInterval = 24 * time.Hour
	// DefaultRetryInterval is how often an unsaved withdrawal is saved again.
	DefaultRetryInterval = time.Minute
	// PrivacyURL documents exactly what is sent.
	PrivacyURL = "https://github.com/dellarb/tiller-router/blob/main/docs/TELEMETRY.md"
	// CollectorPrivacyURL is the collector operator's privacy and retention policy.
	CollectorPrivacyURL = "https://github.com/dellarb/quollcall/blob/main/docs/privacy.md"

	// EnvironmentSelfHosted and EnvironmentHosted are the deployment-mode
	// labels sent as the payload's environment.
	EnvironmentSelfHosted = "self-hosted"
	EnvironmentHosted     = "hosted"

	consentFile = "telemetry-consent.json"
)

// State is the installation's application-level consent state.
type State string

const (
	Undecided State = "undecided"
	Enabled   State = "enabled"
	Disabled  State = "disabled"
)

// Options configures a Manager. Zero values select production defaults.
type Options struct {
	DataDir     string
	Version     string
	Environment string // EnvironmentSelfHosted or EnvironmentHosted
	Deployment  string // optional label, e.g. "docker"
	// Counters receives request outcomes. Nil creates a fresh set.
	Counters *Counters
	// Gauges returns current point-in-time configuration counts. It must be
	// cheap; a failure omits the gauges from that report.
	Gauges func(ctx context.Context) (map[string]any, error)
	Log    *slog.Logger

	// Test hooks: a loopback collector, a lower proof difficulty, a shorter
	// interval and a different current policy version.
	ServerURL      string
	AllowLocalHTTP bool
	Difficulty     *int
	Interval       time.Duration
	PolicyVersion  int
	RetryInterval  time.Duration
	// PersistFault, when set, runs before each consent-file operation ("save"
	// or "remove"); a non-nil result fails that operation.
	PersistFault func(op string) error
	// OnConsent, when set, observes every consent level pushed to the SDK.
	OnConsent func(level int)
}

// Manager is the one per-process telemetry integration.
type Manager struct {
	opts   Options
	client *quollcall.Client // nil when the SDK could not be configured
	log    *slog.Logger

	// opMu serializes consent transitions so the consent file, the in-memory
	// decision and the SDK's consent always end in the same state.
	opMu sync.Mutex

	mu      sync.Mutex
	stored  storedConsent
	started bool
	stopped bool
	// unsaved: a withdrawal is in effect in memory and the SDK but is not yet
	// in the consent file; it is retried until saved.
	unsaved  bool
	retrying bool
	// held: stored consent is enabled but the consent file could not be
	// rewritten at startup, so reporting stays off (fail closed) until an
	// administrator enables it again successfully.
	held     bool
	initErr  error
	envLabel string
	depLabel string

	done chan struct{}
	wg   sync.WaitGroup
}

type storedConsent struct {
	State         State     `json:"state"`
	Level         int       `json:"level,omitempty"` // 0 on files written before levels: LevelMetadata
	PolicyVersion int       `json:"policy_version"`
	DecidedAt     time.Time `json:"decided_at"`
}

var versionChar = regexp.MustCompile(`[^A-Za-z0-9.+_-]`)

var releaseTag = regexp.MustCompile(`^v?([0-9]+\.[0-9]+\.[0-9]+(?:-[0-9A-Za-z.-]+)?(?:\+[0-9A-Za-z.-]+)?)$`)

// ReportedVersion picks the application version telemetry reports: the
// semantic release version (e.g. "v0.2.0" or "0.2.0-beta.1") when the binary
// carries one, otherwise the build commit, otherwise the version label as is
// (e.g. "dev").
func ReportedVersion(version, commit string) string {
	if m := releaseTag.FindStringSubmatch(strings.TrimSpace(version)); m != nil {
		return m[1]
	}
	if c := strings.TrimSpace(commit); c != "" && c != "unknown" {
		return c
	}
	return version
}

// SanitizeVersion maps the build identity onto the protocol's version syntax.
func SanitizeVersion(v string) string {
	v = versionChar.ReplaceAllString(strings.TrimSpace(v), "-")
	v = strings.TrimLeft(v, ".+_-")
	if len(v) > 64 {
		v = v[:64]
	}
	if !protocol.Version.MatchString(v) {
		return "unknown"
	}
	return v
}

// New builds the Manager. It never fails: a configuration problem disables
// telemetry and feedback and is reported on the settings page and in the log.
func New(opts Options) *Manager {
	if opts.Log == nil {
		opts.Log = slog.Default()
	}
	if opts.ServerURL == "" {
		opts.ServerURL = CollectorURL
	}
	if opts.Interval == 0 {
		opts.Interval = DefaultInterval
	}
	if opts.PolicyVersion == 0 {
		opts.PolicyVersion = PolicyVersion
	}
	if opts.RetryInterval == 0 {
		opts.RetryInterval = DefaultRetryInterval
	}
	if opts.Counters == nil {
		opts.Counters = new(Counters)
	}
	m := &Manager{opts: opts, log: opts.Log, done: make(chan struct{}), envLabel: EnvironmentSelfHosted}
	if opts.Environment == EnvironmentHosted {
		m.envLabel = EnvironmentHosted
	}
	if opts.Deployment != "" {
		if protocol.Label.MatchString(opts.Deployment) {
			m.depLabel = opts.Deployment
		} else {
			m.log.Warn("telemetry: invalid TILLER_TELEMETRY_DEPLOYMENT; omitting it")
		}
	}
	if opts.DataDir == "" {
		m.initErr = errors.New("no data directory")
		return m
	}
	m.stored = m.load()
	if m.effectiveLocked() == Enabled {
		// Report only while a withdrawal could be saved: if the consent file
		// cannot be rewritten now, a withdrawal could not be either.
		if err := m.save(m.stored); err != nil {
			m.held = true
			m.log.Error("telemetry consent file not writable; automatic reporting held off", "error", err)
		}
	}
	client, err := quollcall.New(quollcall.Config{
		ServerURL:      opts.ServerURL,
		Product:        Product,
		Version:        SanitizeVersion(opts.Version),
		DataDir:        opts.DataDir,
		Environment:    m.envLabel,
		Deployment:     m.depLabel,
		Interval:       opts.Interval,
		AllowLocalHTTP: opts.AllowLocalHTTP,
		Difficulty:     opts.Difficulty,
	})
	if err != nil {
		m.initErr = err
		m.log.Warn("telemetry unavailable", "error", err)
		return m
	}
	client.SetMetricsProvider(m.metrics)
	client.SetErrorsProvider(m.errorCounts)
	m.client = client
	m.apply()
	return m
}

// Counters returns the request counters the router records into.
func (m *Manager) Counters() *Counters {
	if m == nil {
		return nil
	}
	return m.opts.Counters
}

// load reads the persisted decision. A missing or unreadable file is undecided.
func (m *Manager) load() storedConsent {
	raw, err := os.ReadFile(filepath.Join(m.opts.DataDir, consentFile))
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			m.log.Warn("telemetry consent unreadable; treating as undecided", "error", err)
		}
		return storedConsent{State: Undecided}
	}
	var c storedConsent
	if json.Unmarshal(raw, &c) != nil || (c.State != Enabled && c.State != Disabled) {
		m.log.Warn("telemetry consent malformed; treating as undecided")
		return storedConsent{State: Undecided}
	}
	// Level 0 is the legacy encoding (files written before levels existed)
	// and means usage metadata, as it did when consent was given. Any other
	// unknown level cannot be matched to what the administrator agreed to, so
	// it fails closed: nothing is sent until the choice is made again.
	if c.State == Enabled && c.Level != 0 && c.Level != LevelCount && c.Level != LevelMetadata {
		m.log.Warn("telemetry consent has an unsupported level; treating as undecided", "level", c.Level)
		return storedConsent{State: Undecided}
	}
	return c
}

func (m *Manager) fault(op string) error {
	if m.opts.PersistFault != nil {
		return m.opts.PersistFault(op)
	}
	return nil
}

func (m *Manager) save(c storedConsent) error {
	if err := m.fault("save"); err != nil {
		return err
	}
	raw, err := json.Marshal(c)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(m.opts.DataDir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(m.opts.DataDir, ".telemetry-consent-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if _, err = f.Write(raw); err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(m.opts.DataDir, consentFile))
}

// effectiveLocked maps the stored decision onto the current consent state.
// Consent given under an older policy no longer covers the current payload,
// so it reads as undecided (and asks again) until it is renewed. An explicit
// decline stays a decline across policy changes.
func (m *Manager) effectiveLocked() State {
	if m.stored.State == Enabled && m.stored.PolicyVersion != m.opts.PolicyVersion {
		return Undecided
	}
	if m.stored.State == "" {
		return Undecided
	}
	return m.stored.State
}

// removeConsent deletes the consent file. A missing file reads as undecided,
// which sends nothing, so this is the fallback when a withdrawal cannot be
// written: unlinking needs no free space.
func (m *Manager) removeConsent() error {
	if err := m.fault("remove"); err != nil {
		return err
	}
	err := os.Remove(filepath.Join(m.opts.DataDir, consentFile))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

// apply pushes the effective state to the SDK: undecided, disabled and held
// are level 0, enabled is the chosen level under the current policy. Callers
// other than New hold opMu.
func (m *Manager) apply() {
	m.mu.Lock()
	on := m.effectiveLocked() == Enabled && !m.held
	level := m.levelLocked()
	m.mu.Unlock()
	if on {
		m.setConsent(level)
	} else {
		m.setConsent(0)
	}
}

// levelLocked is the enabled reporting level of the stored decision.
func (m *Manager) levelLocked() int {
	if m.stored.Level == LevelCount {
		return LevelCount
	}
	return LevelMetadata
}

func (m *Manager) setConsent(level int) {
	if m.client == nil {
		return
	}
	if level > 0 {
		m.client.SetConsent(level, m.opts.PolicyVersion)
	} else {
		m.client.SetConsent(0, 0)
	}
	if m.opts.OnConsent != nil {
		m.opts.OnConsent(level)
	}
}

// Start launches the SDK's scheduler. With consent off it does no network,
// identity, proof or provider work.
func (m *Manager) Start() {
	if m == nil || m.client == nil {
		return
	}
	m.mu.Lock()
	if m.started || m.stopped {
		m.mu.Unlock()
		return
	}
	m.started = true
	m.mu.Unlock()
	m.client.Start()
}

// Stop cancels and joins automatic work, including the withdrawal retry, and
// makes one last attempt to save an unsaved withdrawal. Safe to call more
// than once.
func (m *Manager) Stop() {
	if m == nil {
		return
	}
	m.mu.Lock()
	first := !m.stopped
	m.stopped = true
	m.mu.Unlock()
	if first {
		close(m.done)
	}
	m.wg.Wait()
	if first && m.client != nil {
		m.retryWithdrawal()
	}
	if m.client != nil {
		m.client.Stop()
	}
}

// ErrWithdrawalUnsaved means telemetry was turned off but the decision could
// not be saved. Reporting has stopped; saving is retried in the background.
var ErrWithdrawalUnsaved = errors.New("telemetry withdrawal not saved")

// ErrUnavailable means the SDK could not be configured.
var ErrUnavailable = errors.New("telemetry is unavailable on this installation")

// SetEnabled records an administrator's explicit decision and applies it
// immediately. Disabling cancels outstanding automatic work where possible.
// Transitions are serialized, so concurrent calls leave the consent file, the
// reported status and the SDK agreeing on the last decision.
//
// A withdrawal always takes effect, even if it cannot be saved: the SDK stops
// first, the status shows the unsaved withdrawal, the old consent file is
// removed if possible (a missing file reads as undecided) and the write is
// retried until it succeeds. The error then wraps ErrWithdrawalUnsaved.
func (m *Manager) SetEnabled(enabled bool) error {
	if enabled {
		return m.SetLevel(LevelMetadata)
	}
	return m.SetLevel(0)
}

// SetLevel records the administrator's decision: 0 disables, LevelCount sends
// only the install identity, LevelMetadata adds the documented metrics. See
// SetEnabled for the withdrawal guarantees, which apply to every move to 0.
func (m *Manager) SetLevel(level int) error {
	if m == nil || m.client == nil {
		return ErrUnavailable
	}
	if level != 0 && level != LevelMetadata && level != LevelCount {
		return fmt.Errorf("unknown telemetry level %d", level)
	}
	enabled := level != 0
	m.opMu.Lock()
	defer m.opMu.Unlock()
	c := storedConsent{State: Disabled, DecidedAt: time.Now().UTC()}
	if enabled {
		c = storedConsent{State: Enabled, Level: level, PolicyVersion: m.opts.PolicyVersion, DecidedAt: c.DecidedAt}
	}
	if !enabled {
		// Withdraw before the write so a failed write still stops reporting.
		m.setConsent(0)
	}
	err := m.save(c)
	if err != nil && enabled {
		// Nothing changed: the previous decision (and any unsaved
		// withdrawal still being retried) stays in effect.
		return fmt.Errorf("save telemetry consent: %w", err)
	}
	m.mu.Lock()
	m.stored = c
	m.held = false
	m.unsaved = err != nil
	m.mu.Unlock()
	if err != nil {
		if rmErr := m.removeConsent(); rmErr != nil {
			m.log.Error("telemetry withdrawal not saved and old consent not removed; retrying", "error", err, "remove_error", rmErr)
		} else {
			m.log.Error("telemetry withdrawal not saved; old consent removed, retrying", "error", err)
		}
		m.startRetry()
		return fmt.Errorf("%w: %w", ErrWithdrawalUnsaved, err)
	}
	m.apply()
	return nil
}

// startRetry launches the background save of an unsaved withdrawal, unless
// one is running or the manager has stopped. The caller holds opMu.
func (m *Manager) startRetry() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.retrying || m.stopped {
		return
	}
	m.retrying = true
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		t := time.NewTicker(m.opts.RetryInterval)
		defer t.Stop()
		for {
			select {
			case <-m.done:
				return
			case <-t.C:
				if m.retryWithdrawal() {
					return
				}
			}
		}
	}()
}

// retryWithdrawal saves an unsaved withdrawal. It reports true when nothing
// remains to retry, and then also ends the retry loop's claim.
func (m *Manager) retryWithdrawal() bool {
	m.opMu.Lock()
	defer m.opMu.Unlock()
	m.mu.Lock()
	pending, c := m.unsaved, m.stored
	m.mu.Unlock()
	if pending {
		if err := m.save(c); err != nil {
			m.log.Warn("telemetry withdrawal still not saved; retrying", "error", err)
			return false
		}
		m.log.Info("telemetry withdrawal saved")
	}
	m.mu.Lock()
	m.unsaved = false
	m.retrying = false
	m.mu.Unlock()
	return true
}

// DoNotTrack reports the DO_NOT_TRACK override, matching the SDK's rule.
func DoNotTrack() bool {
	v := strings.TrimSpace(os.Getenv("DO_NOT_TRACK"))
	return v == "1" || strings.EqualFold(v, "true")
}

// Status is what the settings page and banner show.
type Status struct {
	State         State         `json:"state"`
	Renewal       bool          `json:"renewal"` // consent was given under an older policy
	Level         int           `json:"level"`   // LevelMetadata or LevelCount while State is Enabled, else 0
	Unsaved       bool          `json:"unsaved"` // telemetry is off, but the withdrawal is not saved yet
	Held          bool          `json:"held"`    // enabled, but held off: the consent file is not writable
	DoNotTrack    bool          `json:"do_not_track"`
	Available     bool          `json:"available"`
	Unavailable   string        `json:"unavailable,omitempty"`
	Reporting     bool          `json:"reporting"`
	ShowBanner    bool          `json:"show_banner"`
	Collector     string        `json:"collector"`
	Operator      string        `json:"operator"`
	Interval      time.Duration `json:"-"`
	IntervalHours float64       `json:"interval_hours"`
	Environment   string        `json:"environment"`
	Deployment    string        `json:"deployment,omitempty"`
	Platform      string        `json:"platform"`
	Version       string        `json:"version"`
	PolicyVersion int           `json:"policy_version"`
	PrivacyURL    string        `json:"privacy_url"`
	RetentionURL  string        `json:"retention_url"`
}

// Status reports the current consent and configuration. Safe on nil.
func (m *Manager) Status() Status {
	st := Status{State: Disabled, Collector: CollectorURL, Operator: Operator, Interval: DefaultInterval, Environment: EnvironmentSelfHosted,
		Platform: runtime.GOOS + "/" + runtime.GOARCH, PolicyVersion: PolicyVersion, PrivacyURL: PrivacyURL, RetentionURL: CollectorPrivacyURL,
		DoNotTrack: DoNotTrack(), Unavailable: "telemetry is not configured"}
	if m == nil {
		st.IntervalHours = st.Interval.Hours()
		return st
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	st.State = m.effectiveLocked()
	st.Renewal = m.stored.State == Enabled && m.stored.PolicyVersion != m.opts.PolicyVersion
	if st.State == Enabled {
		st.Level = m.levelLocked()
	}
	st.Unsaved = m.unsaved
	st.Held = m.held
	st.Available = m.client != nil
	st.Unavailable = ""
	if m.initErr != nil {
		st.Unavailable = "the telemetry client could not be configured"
	}
	st.Collector = m.opts.ServerURL
	st.Interval = m.opts.Interval
	st.IntervalHours = m.opts.Interval.Hours()
	st.Environment = m.envLabel
	st.Deployment = m.depLabel
	st.Version = SanitizeVersion(m.opts.Version)
	st.PolicyVersion = m.opts.PolicyVersion
	st.Reporting = st.State == Enabled && !st.Held && !st.DoNotTrack && st.Available
	// DO_NOT_TRACK already answers the question for automatic reporting, so
	// the banner is not shown; the settings page still offers the choice.
	st.ShowBanner = st.Available && st.State == Undecided && !st.DoNotTrack
	return st
}

// ShowBanner reports whether the consent banner is due: no decision yet, or
// consent that must be renewed after a material scope change, and
// DO_NOT_TRACK is not set.
func (m *Manager) ShowBanner() bool {
	return m.Status().ShowBanner
}

// metrics is the SDK metrics provider: point-in-time gauges (bounded query,
// omitted on failure) and this process's cumulative counters.
func (m *Manager) metrics() map[string]any {
	m.mu.Lock()
	count := m.levelLocked() == LevelCount
	m.mu.Unlock()
	if count {
		return nil
	}
	return m.metricsAtLevel()
}

// metricsAtLevel builds the usage-metadata metrics whatever the stored level.
func (m *Manager) metricsAtLevel() map[string]any {
	out := m.opts.Counters.metrics()
	if m.opts.Gauges != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if g, err := m.opts.Gauges(ctx); err == nil {
			for k, v := range g {
				out[k] = v
			}
		}
	}
	return out
}

// Preview returns the prospective automatic payload for the current choice
// (usage metadata until the administrator picks the install count), built from
// current values without contacting the collector, creating an identity or
// doing proof work.
func (m *Manager) Preview() (protocol.Telemetry, bool) {
	if m == nil || m.client == nil {
		return protocol.Telemetry{}, false
	}
	m.mu.Lock()
	level := m.levelLocked()
	m.mu.Unlock()
	return m.PreviewLevel(level)
}

// PreviewLevel previews what one consent level would send, independently of
// the stored choice, so each option can be reviewed before it is granted.
func (m *Manager) PreviewLevel(level int) (protocol.Telemetry, bool) {
	if m == nil || m.client == nil {
		return protocol.Telemetry{}, false
	}
	switch level {
	case LevelCount:
		return m.client.PreviewTelemetry(LevelCount, m.opts.PolicyVersion, nil, nil), true
	case LevelMetadata:
		return m.client.PreviewTelemetry(LevelMetadata, m.opts.PolicyVersion, m.metricsAtLevel(), m.opts.Counters.errorCounts()), true
	}
	return protocol.Telemetry{}, false
}

// errorCounts is the SDK errors provider: none at LevelCount.
func (m *Manager) errorCounts() map[string]uint64 {
	m.mu.Lock()
	count := m.levelLocked() == LevelCount
	m.mu.Unlock()
	if count {
		return nil
	}
	return m.opts.Counters.errorCounts()
}

// Feedback is the SDK's feedback payload.
type Feedback = quollcall.Feedback

// FeedbackType is one feedback category accepted by QuollCall.
type FeedbackType struct {
	Value string `json:"value"`
	Label string `json:"label"`
}

// FeedbackTypes lists the feedback categories.
var FeedbackTypes = []FeedbackType{
	{"general", "General feedback"},
	{"feature_request", "Feature request"},
	{"bug", "Bug report"},
}

// FeedbackInput is the user's form submission.
type FeedbackInput struct {
	Type, Subject, Message, ReplyEmail string
	IncludeContext                     bool
}

// ErrInvalidFeedback carries a user-facing validation message.
type ErrInvalidFeedback struct{ Reason string }

func (e ErrInvalidFeedback) Error() string { return e.Reason }

// BuildFeedback validates the form and returns exactly what will be sent.
func (m *Manager) BuildFeedback(in FeedbackInput) (Feedback, error) {
	f := Feedback{Type: in.Type, Subject: strings.TrimSpace(in.Subject), Message: strings.TrimSpace(in.Message), ReplyEmail: strings.TrimSpace(in.ReplyEmail)}
	known := false
	for _, t := range FeedbackTypes {
		known = known || t.Value == f.Type
	}
	switch {
	case !known:
		return f, ErrInvalidFeedback{"Choose a feedback category."}
	case f.Message == "":
		return f, ErrInvalidFeedback{"Enter a message."}
	case !protocol.CleanText(f.Message, 5000, true):
		return f, ErrInvalidFeedback{"The message must be at most 5,000 characters of plain text."}
	case !protocol.CleanText(f.Subject, 200, false):
		return f, ErrInvalidFeedback{"The subject must be at most 200 characters on one line."}
	case f.ReplyEmail != "" && !protocol.Address(f.ReplyEmail):
		return f, ErrInvalidFeedback{"Enter a valid reply email address, or leave it blank."}
	}
	if in.IncludeContext {
		f.Metadata = m.FeedbackContext()
	}
	return f, nil
}

// FeedbackContext is the optional technical context: the protocol-approved
// environment, platform and deployment fields only.
func (m *Manager) FeedbackContext() map[string]string {
	md := map[string]string{"platform": runtime.GOOS + "/" + runtime.GOARCH}
	if m == nil {
		return md
	}
	md["environment"] = m.envLabel
	if m.depLabel != "" {
		md["deployment"] = m.depLabel
	}
	return md
}

// FeedbackContextField is one technical-context field and what it holds.
type FeedbackContextField struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// FeedbackContextFields lists, in a fixed order, exactly the fields
// FeedbackContext attaches, so the form can name them.
func (m *Manager) FeedbackContextFields() []FeedbackContextField {
	ctx := m.FeedbackContext()
	out := make([]FeedbackContextField, 0, len(ctx))
	for _, k := range []string{"environment", "platform", "deployment"} {
		if v, ok := ctx[k]; ok {
			out = append(out, FeedbackContextField{Name: k, Value: v})
		}
	}
	return out
}

// FeedbackTimeout bounds one submission, leaving room for first-time proof
// work (45s by default) and the SDK's bounded retries.
const FeedbackTimeout = 2 * time.Minute

// SendFeedback submits explicit feedback. It neither reads nor changes
// automatic consent and does not call the metric providers.
func (m *Manager) SendFeedback(ctx context.Context, f Feedback) error {
	if m == nil || m.client == nil {
		return ErrUnavailable
	}
	ctx, cancel := context.WithTimeout(ctx, FeedbackTimeout)
	defer cancel()
	return m.client.SendFeedback(ctx, f)
}

// Uncertain reports whether a feedback error leaves delivery unknown: the
// collector may have received it before the failure.
func Uncertain(err error) bool {
	return errors.Is(err, quollcall.ErrNetwork) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled)
}

// Busy reports the SDK's concurrent-feedback limit.
func Busy(err error) bool { return errors.Is(err, quollcall.ErrBusy) }
