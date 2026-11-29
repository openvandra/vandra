// Package browser runs a Chromium-based browser the machine already has,
// headless and of its own profile, and drives it over the DevTools
// protocol through a pipe: no port is opened.
package browser

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
)

// Found is a browser program on this machine.
type Found struct {
	Name string
	Path string
}

// candidates are the browsers looked for, in order of preference.
func candidates(goos, home string) []Found {
	switch goos {
	case "darwin":
		var out []Found
		for _, c := range []struct{ name, app, bin string }{
			{"Google Chrome", "Google Chrome.app", "Google Chrome"},
			{"Chromium", "Chromium.app", "Chromium"},
			{"Microsoft Edge", "Microsoft Edge.app", "Microsoft Edge"},
			{"Brave", "Brave Browser.app", "Brave Browser"},
			{"Google Chrome for Testing", "Google Chrome for Testing.app", "Google Chrome for Testing"},
		} {
			for _, dir := range []string{"/Applications", filepath.Join(home, "Applications")} {
				out = append(out, Found{c.name, filepath.Join(dir, c.app, "Contents", "MacOS", c.bin)})
			}
		}
		return out
	case "windows":
		var out []Found
		for _, base := range []string{os.Getenv("ProgramFiles"), os.Getenv("ProgramFiles(x86)"), os.Getenv("LocalAppData")} {
			if base == "" {
				continue
			}
			out = append(out,
				Found{"Google Chrome", filepath.Join(base, "Google", "Chrome", "Application", "chrome.exe")},
				Found{"Microsoft Edge", filepath.Join(base, "Microsoft", "Edge", "Application", "msedge.exe")},
				Found{"Brave", filepath.Join(base, "BraveSoftware", "Brave-Browser", "Application", "brave.exe")},
			)
		}
		return out
	default:
		var out []Found
		for _, c := range []struct{ name, bin string }{
			{"Google Chrome", "google-chrome"},
			{"Google Chrome", "google-chrome-stable"},
			{"Chromium", "chromium"},
			{"Chromium", "chromium-browser"},
			{"Microsoft Edge", "microsoft-edge"},
			{"Brave", "brave-browser"},
		} {
			if p, err := exec.LookPath(c.bin); err == nil {
				out = append(out, Found{c.name, p})
			}
		}
		return out
	}
}

// Find returns the first browser this machine has, if any; one
// downloaded into dir is preferred, as only Vandra uses it.
func Find(dir string) (Found, bool) {
	home, _ := os.UserHomeDir()
	list := append(downloaded(runtime.GOOS, dir), candidates(runtime.GOOS, home)...)
	for _, c := range list {
		if st, err := os.Stat(c.Path); err == nil && !st.IsDir() {
			return c, true
		}
	}
	return Found{}, false
}

// downloaded is where a browser fetched for Vandra is kept under dir.
func downloaded(goos, dir string) []Found {
	if dir == "" {
		return nil
	}
	name := "Google Chrome for Testing"
	switch goos {
	case "darwin":
		return []Found{{name, filepath.Join(dir, "chrome", "Google Chrome for Testing.app", "Contents", "MacOS", "Google Chrome for Testing")}}
	case "windows":
		return []Found{{name, filepath.Join(dir, "chrome", "chrome.exe")}}
	default:
		return []Found{{name, filepath.Join(dir, "chrome", "chrome")}}
	}
}
