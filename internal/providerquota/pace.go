package providerquota

import "time"

// Pace compares consumption with uniform use at the sample timestamp.
type Pace struct {
	Estimated bool    `json:"pace_estimated,omitempty"`
	Elapsed   float64 `json:"elapsed_percent"`
	Delta     float64 `json:"pace_delta"`
	Ratio     float64 `json:"pace_ratio"`
	Status    string  `json:"pace_status"`
}

// Annotate only the admin response, leaving cached routing data untouched.
func (s Snapshot) withPace(now time.Time) Snapshot {
	if !s.Available || s.FetchedAt.IsZero() || now.Before(s.FetchedAt) || now.Sub(s.FetchedAt) > BackgroundInterval {
		return s
	}
	s.Windows = append([]Window(nil), s.Windows...)
	for i := range s.Windows {
		w := &s.Windows[i]
		if w.duration <= 0 || w.UsedPercent == nil || w.ResetsAt == nil || !w.ResetsAt.After(now) {
			continue
		}
		elapsed := w.duration - w.ResetsAt.Sub(s.FetchedAt)
		if elapsed <= 0 {
			continue
		}
		pct := 100 * float64(elapsed) / float64(w.duration)
		delta := *w.UsedPercent - pct
		status := "on_pace"
		if delta > 5 {
			status = "over_pace"
		} else if delta < -5 {
			status = "under_pace"
		}
		w.Pace = &Pace{Estimated: w.estimated, Elapsed: pct, Delta: delta, Ratio: *w.UsedPercent / pct, Status: status}
	}
	return s
}
