package providerquota

import (
	"testing"
	"time"
)

func TestQuotaPace(t *testing.T) {
	now := time.Unix(1800000000, 0).UTC()
	reset := now.Add(3 * time.Hour)
	used := 60.0
	w := codexWindowView("primary", &codexWindow{UsedPercent: &used, ResetAt: reset.Unix(), LimitWindowSeconds: 18000})
	s := Snapshot{Available: true, FetchedAt: now, Windows: []Window{*w}}
	pace := s.withPace(now.Add(time.Minute)).Windows[0].Pace
	if pace == nil || pace.Elapsed != 40 || pace.Delta != 20 || pace.Ratio != 1.5 || pace.Status != "over_pace" || s.Windows[0].Pace != nil {
		t.Fatalf("unexpected pace or mutated cache: %+v", pace)
	}
	for _, at := range []time.Time{now.Add(-time.Minute), now.Add(31 * time.Minute), reset} {
		if s.withPace(at).Windows[0].Pace != nil {
			t.Fatal("unexpected pace", at)
		}
	}
	for _, tc := range []struct {
		used float64
		want string
	}{{35, "on_pace"}, {45, "on_pace"}, {20, "under_pace"}} {
		s.Windows[0] = *claudeWindowView("5h", &claudeWindow{Utilization: &tc.used, ResetsAt: reset.Format(time.RFC3339)})
		if p := s.withPace(now).Windows[0].Pace; p == nil || p.Status != tc.want {
			t.Fatalf("got %+v for %v", p, tc)
		}
	}
	s.Windows[0].duration = 0
	if s.withPace(now).Windows[0].Pace != nil {
		t.Fatal("unknown duration")
	}
}
