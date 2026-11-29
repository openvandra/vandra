package node

import "testing"

func TestOSReleaseNamesTheDistribution(t *testing.T) {
	for text, want := range map[string]string{
		"NAME=\"Ubuntu\"\nVERSION_ID=\"24.04\"\nPRETTY_NAME=\"Ubuntu 24.04.1 LTS\"\n": "Ubuntu 24.04.1 LTS",
		"# comment\nNAME=Fedora\nVERSION_ID=41\n":                                     "Fedora 41",
		"PRETTY_NAME='Debian GNU/Linux 12 (bookworm)'":                                "Debian GNU/Linux 12 (bookworm)",
		"PRETTY_NAME=\"evil\\u0007name\"":                                             "evilname",
		"":                                                                            "",
	} {
		if got := osReleaseName(text); got != want {
			t.Errorf("osReleaseName(%q) = %q, want %q", text, got, want)
		}
	}
}
