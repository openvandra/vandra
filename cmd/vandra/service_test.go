package main

import (
	"errors"
	"flag"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func testService(t *testing.T, fail map[string]string) (*launchdService, *[]string) {
	dir := t.TempDir()
	var calls []string
	s := &service{
		exe:  "/opt/vandra & co/vandra",
		args: []string{"node", "--dir", "/d", "--invite=false"},
		env:  serviceEnv(env{"PATH": "/usr/bin:/Users/x/.local/bin", "HOME": "/Users/x"}.get),
		logs: filepath.Join(dir, "Logs"),
		command: func(name string, args ...string) ([]byte, error) {
			call := name + " " + strings.Join(args, " ")
			calls = append(calls, call)
			if out, ok := fail[args[0]]; ok {
				return []byte(out), errors.New("exit status 1")
			}
			return nil, nil
		},
	}
	l := &launchdService{
		service: s,
		plist:   filepath.Join(dir, "LaunchAgents", serviceLabel+".plist"),
		domain:  "gui/501",
	}
	s.backend = l
	return l, &calls
}

type env map[string]string

func (e env) get(k string) string { return e[k] }

func TestServiceDefinitionIsAPropertyList(t *testing.T) {
	s, _ := testService(t, nil)
	b := s.definition()
	for _, want := range []string{"<string>/opt/vandra &amp; co/vandra</string>", "<string>--invite=false</string>",
		"<key>PATH</key>", "<string>/usr/bin:/Users/x/.local/bin</string>", "<key>RunAtLoad</key>"} {
		if !strings.Contains(string(b), want) {
			t.Fatalf("definition lacks %s:\n%s", want, b)
		}
	}
	if strings.Contains(string(b), "CODEX_HOME") {
		t.Fatal("an unset variable was kept")
	}
	if _, err := exec.LookPath("plutil"); err != nil {
		t.Skip("no plutil to check the property list")
	}
	path := filepath.Join(t.TempDir(), "job.plist")
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("plutil", "-lint", path).CombinedOutput(); err != nil {
		t.Fatalf("plutil: %v: %s", err, out)
	}
}

func TestServiceInstallReplacesAndUninstallRemoves(t *testing.T) {
	s, calls := testService(t, map[string]string{"bootout": "Boot-out failed: 3: No such process"})
	if err := s.install(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(s.plist); err != nil {
		t.Fatal(err)
	}
	if err := s.uninstall(); err != nil {
		t.Fatalf("uninstall of a job not loaded: %v", err)
	}
	if _, err := os.Stat(s.plist); !os.IsNotExist(err) {
		t.Fatalf("definition left: %v", err)
	}
	want := []string{
		"launchctl bootout gui/501/" + serviceLabel,
		"launchctl bootstrap gui/501 " + s.plist,
		"launchctl bootout gui/501/" + serviceLabel,
	}
	if strings.Join(*calls, "\n") != strings.Join(want, "\n") {
		t.Fatalf("calls %q", *calls)
	}
}

func TestServiceInstallSaysWhyLaunchdRefused(t *testing.T) {
	s, _ := testService(t, map[string]string{"bootstrap": "Bootstrap failed: 5: Input/output error"})
	if err := s.install(); err == nil || !strings.Contains(err.Error(), "Input/output error") {
		t.Fatalf("install: %v", err)
	}
}

func TestServiceHTTPSArguments(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		t.Run(map[bool]string{false: "plain", true: "HTTPS"}[enabled], func(t *testing.T) {
			s, _ := testService(t, nil)
			fl := flag.NewFlagSet("service install", flag.ContinueOnError)
			opts := nodeFlags(fl)
			args := []string{"--dir", "state", "--scratch", "loose", "--agents", "fake", "--network-name", "Taylor Example"}
			if enabled {
				args = append(args, "--https-listen", ":7443", "--tls-cert", "cert.pem", "--tls-key", "key.pem")
			}
			if err := fl.Parse(args); err != nil {
				t.Fatal(err)
			}
			if err := s.configureNode(opts); err != nil {
				t.Fatal(err)
			}
			dir, _ := filepath.Abs("state")
			scratch, _ := filepath.Abs("loose")
			want := []string{"node", "--dir", dir, "--listen", "127.0.0.1:7878", "--agents", "fake",
				"--invite=false", "--log", filepath.Join(s.logs, "node.log"), "--scratch", scratch,
				"--network-name", "Taylor Example"}
			if enabled {
				cert, _ := filepath.Abs("cert.pem")
				key, _ := filepath.Abs("key.pem")
				want = append(want, "--https-listen", ":7443", "--tls-cert", cert, "--tls-key", key)
			}
			if !slices.Equal(s.args, want) {
				t.Fatalf("service arguments = %q, want %q", s.args, want)
			}
			if err := s.install(); err != nil {
				t.Fatal(err)
			}
			plist, err := os.ReadFile(s.plist)
			if err != nil {
				t.Fatal(err)
			}
			for _, arg := range want {
				if !strings.Contains(string(plist), "<string>"+arg+"</string>") {
					t.Fatalf("plist lacks argument %q:\n%s", arg, plist)
				}
			}
			if !enabled && strings.Contains(string(plist), "--tls-") {
				t.Fatal("plain service has TLS arguments")
			}
		})
	}
}

func TestServiceRejectsPartialHTTPSArguments(t *testing.T) {
	s, calls := testService(t, nil)
	fl := flag.NewFlagSet("service install", flag.ContinueOnError)
	opts := nodeFlags(fl)
	if err := fl.Parse([]string{"--tls-cert", "cert.pem", "--tls-key", "key.pem"}); err != nil {
		t.Fatal(err)
	}
	if err := s.configureNode(opts); err == nil || !strings.Contains(err.Error(), "must be set together") {
		t.Fatalf("partial HTTPS service flags: %v", err)
	}
	if len(*calls) != 0 {
		t.Fatal("called launchctl with invalid options")
	}
}

func TestLaunchdInstallMessage(t *testing.T) {
	for _, https := range []string{"", ":7443"} {
		t.Run(https, func(t *testing.T) {
			s, calls := testService(t, nil)
			opts := nodeFlags(flag.NewFlagSet("service install", flag.ContinueOnError))
			*opts.httpsListen = https
			addresses := "http://127.0.0.1:7878"
			if https != "" {
				addresses += " and https://:7443"
			}
			want := "The Node runs at login, serving on " + addresses + ".\nPair a browser with: vandra pair\n"
			if got := s.installMessage(opts); got != want {
				t.Fatalf("message = %q, want %q", got, want)
			}
			if len(*calls) != 0 {
				t.Fatalf("message ran commands: %q", *calls)
			}
		})
	}
}

func TestChildEnvService(t *testing.T) {
	got := serviceEnv(env{"PATH": "/bin", "HOME": "/home", "CLAUDE_CONFIG_DIR": "/other", "CODEX_HOME": "/other"}.get)
	if !slices.Equal(got, [][2]string{{"PATH", "/bin"}, {"HOME", "/home"}}) {
		t.Fatal("installer pinned agent homes")
	}
}
