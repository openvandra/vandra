package claude

import "testing"

func TestDescribedSplitsNameAboutAndPrice(t *testing.T) {
	for _, c := range []struct{ display, description, name, about, price string }{
		{"Swift", "Swift 2.1 · For quick answers · $1/$5 per Mtok", "Swift 2.1", "For quick answers", "$1/$5 per Mtok"},
		{"Default (recommended)", "Use the default model (currently Swift 2.1) · $1/$5 per Mtok", "Default (recommended)", "Use the default model (currently Swift 2.1)", "$1/$5 per Mtok"},
		// Worded otherwise, kept whole.
		{"Swift", "A synthetic model", "Swift", "A synthetic model", ""},
		{"Swift", "$1 a day", "Swift", "$1 a day", ""},
		{"Swift", "Swift 2.1", "Swift", "Swift 2.1", ""},
		{"", "Swift 2.1 · For quick answers", "", "Swift 2.1 · For quick answers", ""},
	} {
		name, about, price := described(c.display, c.description)
		if name != c.name || about != c.about || price != c.price {
			t.Errorf("described(%q, %q) = %q, %q, %q", c.display, c.description, name, about, price)
		}
	}
}
