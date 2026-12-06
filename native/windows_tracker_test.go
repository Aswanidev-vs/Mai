package main

import (
	"testing"
	"time"
)

// freshTracker returns a tracker whose cached window list is considered
// current, so surfaces() maps it without re-enumerating the real desktop.
func freshTracker(windows ...trackedWindow) *windowTracker {
	return &windowTracker{loaded: true, lastEnum: time.Now(), windows: windows}
}

func TestTrackerSurfacesFromWindows(t *testing.T) {
	tr := freshTracker(
		trackedWindow{HWND: 11, Rect: rect{Left: 100, Top: 200, Right: 500, Bottom: 600}, Title: "editor"},
		trackedWindow{HWND: 22, Rect: rect{Left: -50, Top: 50, Right: 120, Bottom: 400}, Title: "browser"},
	)
	got := tr.surfaces()
	if len(got) != 2 {
		t.Fatalf("got %d surfaces, want 2", len(got))
	}
	want := Surface{Left: 100, Right: 500, Top: 200, Owner: 11}
	if got[0] != want {
		t.Fatalf("surface 0 = %+v, want %+v", got[0], want)
	}
	if got[1].Owner != 22 || got[1].Top != 50 {
		t.Fatalf("surface 1 = %+v", got[1])
	}
}

func TestTrackerSurfacesEmpty(t *testing.T) {
	tr := freshTracker()
	if got := tr.surfaces(); len(got) != 0 {
		t.Fatalf("got %d surfaces, want none", len(got))
	}
}

// A dropped hook event must not hide a window forever: once the cached list is
// older than fallbackRefresh, surfaces() re-enumerates even when not dirty.
func TestTrackerFallbackRefreshAge(t *testing.T) {
	tr := &windowTracker{
		loaded:   true,
		lastEnum: time.Now().Add(-2 * fallbackRefresh),
		windows:  []trackedWindow{{HWND: 9, Rect: rect{Left: 0, Top: 10, Right: 100, Bottom: 20}}},
	}
	// The re-enumeration replaces the synthetic list with the real desktop, so
	// the only stable assertion is that the stale entry is gone (this test
	// process owns no top-level window).
	for _, s := range tr.surfaces() {
		if s.Owner == 9 {
			t.Fatal("stale window survived the fallback refresh")
		}
	}
}
