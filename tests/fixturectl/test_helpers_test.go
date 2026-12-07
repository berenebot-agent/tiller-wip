package main

import "testing"

func assertEqual[T comparable](t *testing.T, got, expected T) {
	t.Helper()
	if got != expected {
		t.Errorf("ASSERT expected %v, got %v", expected, got)
	}
}

func note(t *testing.T, message string) {
	t.Helper()
	t.Logf("NOTE %s", message)
}

func TestReportHelpers(t *testing.T) {
	note(t, "report helpers are available")
	assertEqual(t, 3, 3)
}
