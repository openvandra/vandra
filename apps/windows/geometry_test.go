package main

import "testing"

func TestTheWindowOpensClearOfTheTaskbar(t *testing.T) {
	for _, c := range []struct {
		name       string
		work, want rect
		dpi        uint32
	}{
		{"room enough", rect{0, 0, 1920, 1032}, rect{320, 106, 1600, 926}, 96},
		{"a low screen", rect{0, 0, 1280, 752}, rect{0, 0, 1280, 752}, 96},
		{"a low screen at 150%", rect{0, 0, 1280, 728}, rect{0, 0, 1280, 728}, 144},
		{"a large screen at 150%", rect{0, 0, 3840, 2088}, rect{960, 429, 2880, 1659}, 144},
		{"a monitor to the left, taskbar on top", rect{-1920, 48, 0, 1080}, rect{-1600, 154, -320, 974}, 96},
		{"no scale known", rect{0, 0, 1920, 1032}, rect{320, 106, 1600, 926}, 0},
	} {
		if got := firstRect(c.work, c.dpi); got != c.want {
			t.Errorf("%s: %v, not %v", c.name, got, c.want)
		}
	}
}

func TestAKeptPlaceIsBroughtOntoTheScreen(t *testing.T) {
	work := rect{0, 0, 1280, 752}
	for _, c := range []struct {
		name    string
		r, want rect
	}{
		{"already inside", rect{100, 50, 900, 650}, rect{100, 50, 900, 650}},
		{"under the taskbar, as 0.2.104 kept it", rect{0, 0, 1280, 820}, rect{0, 0, 1280, 752}},
		{"past the right and bottom", rect{1000, 500, 1800, 1100}, rect{480, 152, 1280, 752}},
		{"on a monitor since gone", rect{-1900, -900, -1100, -300}, rect{0, 0, 800, 600}},
	} {
		if got := within(c.r, work); got != c.want {
			t.Errorf("%s: %v, not %v", c.name, got, c.want)
		}
	}
}
