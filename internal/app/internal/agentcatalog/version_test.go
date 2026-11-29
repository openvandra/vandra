package agentcatalog

import "testing"

func TestParseVersionFromProgramOutput(t *testing.T) {
	r := Recipe{}
	for out, want := range map[string]string{
		"2.1.211 (Claude Code)\n":         "2.1.211",
		"codex-cli 0.172.0":               "0.172.0",
		"codex-cli 0.174.0-alpha.9":       "0.174.0-alpha.9",
		"warning: something\npi v1.7.0\n": "1.7.0",
		"agy 1.5.19+build.7":              "1.5.19",
		"no version here":                 "",
		"ip 10.0.0.1.5 is not a version":  "",
		"":                                "",
		"1.2.3.4.5":                       "",
	} {
		if got := r.ParseVersion(out); got != want {
			t.Errorf("ParseVersion(%q) = %q, want %q", out, got, want)
		}
	}
}

func TestNewer(t *testing.T) {
	yes, no := true, false
	for _, c := range []struct {
		installed, latest string
		want              *bool
	}{
		{"2.1.9", "2.1.10", &yes},
		{"2.1.10", "2.1.9", &no},
		{"1.0.0", "1.0.0", &no},
		{"1.0", "1.0.0", &no},
		{"0.174.0-alpha.9", "0.174.0", &yes},
		{"0.174.0", "0.174.0-alpha.9", &no},
		{"1.0.0-alpha.2", "1.0.0-alpha.10", &yes},
		{"1.0.0-alpha", "1.0.0-alpha.1", &yes},
		{"1.0.0-alpha.1", "1.0.0-beta", &yes},
		{"2.1.326", "2.1.326,abc123", &no},
		{"", "1.0.0", nil},
		{"1.0.0", "", nil},
		{"1.0.0", "latest", nil},
		{"01.2.3", "1.2.4", nil},
		{"1.2.3-", "1.2.4", nil},
		{"99999999999999999999.0", "1.0", nil},
	} {
		got := Newer(c.installed, c.latest)
		if (got == nil) != (c.want == nil) || (got != nil && *got != *c.want) {
			t.Errorf("Newer(%q, %q) = %v, want %v", c.installed, c.latest, show(got), show(c.want))
		}
	}
}

func show(b *bool) any {
	if b == nil {
		return nil
	}
	return *b
}
