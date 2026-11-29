//go:build !windows

package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func testSystemdService(t *testing.T, fail map[string]string) (*systemdService, *[]string) {
	t.Helper()
	var calls []string
	s := &service{
		exe:  "/opt/vandra & co/vandra",
		args: []string{"node", "--dir", "/state", "--invite=false"},
		env:  serviceEnv(env{"PATH": "/usr/bin:/home/test/.local/bin", "HOME": "/home/test"}.get),
		command: func(name string, args ...string) ([]byte, error) {
			call := name + " " + strings.Join(args, " ")
			calls = append(calls, call)
			if out, ok := fail[call]; ok {
				return []byte(out), errors.New("exit status 1")
			}
			return nil, nil
		},
	}
	d := newSystemdService(s, t.TempDir(), env{}.get)
	d.username = "test-user"
	s.backend = d
	return d, &calls
}

func TestSystemdDefinition(t *testing.T) {
	s, _ := testSystemdService(t, nil)
	s.exe = `/opt/vandra space/%$"\vandra`
	s.args = []string{"node", `space % $HOME ${HOME} " \`, ""}
	s.env = serviceEnv(env{
		"PATH":              "/usr/bin:/home/test/.local/bin",
		"HOME":              "/home/test",
		"CLAUDE_CONFIG_DIR": `/config/space % $HOME ${HOME} " \`,
	}.get)
	b, err := s.definition()
	if err != nil {
		t.Fatal(err)
	}
	want := `[Unit]
Description=Vandra Node
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
ExecStart="/opt/vandra space/%%$$\"\\vandra" "node" "space %% $$HOME $${HOME} \" \\" ""
Environment="PATH=/usr/bin:/home/test/.local/bin"
Environment="HOME=/home/test"
Environment="CLAUDE_CONFIG_DIR=/config/space %% $HOME ${HOME} \" \\"
Environment="VANDRA_SERVICE=systemd"
# An update ends the Node with a failing status for this to start the
# new build.
Restart=on-failure
RestartSec=10
# Like launchd, stop only the Node so agents it started survive for handoff.
# The default control-group mode would kill those agents too.
KillMode=process

[Install]
WantedBy=default.target
`
	if string(b) != want {
		t.Fatalf("unit =\n%s\nwant:\n%s", b, want)
	}
}

func TestSystemdNodeArguments(t *testing.T) {
	s, _ := testSystemdService(t, nil)
	fl := flag.NewFlagSet("service install", flag.ContinueOnError)
	opts := nodeFlags(fl)
	if err := fl.Parse([]string{"--dir", "state", "--scratch", "loose", "--agents", "fake", "--https-listen", ":7443", "--tls-cert", "cert.pem", "--tls-key", "key.pem", "--lan"}); err != nil {
		t.Fatal(err)
	}
	if err := s.configureNode(opts); err != nil {
		t.Fatal(err)
	}
	if err := s.install(); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(s.unit)
	if err != nil {
		t.Fatal(err)
	}
	dir, _ := filepath.Abs("state")
	scratch, _ := filepath.Abs("loose")
	cert, _ := filepath.Abs("cert.pem")
	key, _ := filepath.Abs("key.pem")
	want := `ExecStart="/opt/vandra & co/vandra" "node" "--dir" "` + dir + `" "--listen" "127.0.0.1:7878" "--agents" "fake" "--invite=false" "--log" "` + filepath.Join(s.logs, "node.log") + `" "--scratch" "` + scratch + `" "--https-listen" ":7443" "--tls-cert" "` + cert + `" "--tls-key" "` + key + `" "--lan"` + "\n"
	if !strings.Contains(string(b), want) {
		t.Fatalf("unit lacks node arguments %s:\n%s", want, b)
	}
}

func TestSystemdXDGPaths(t *testing.T) {
	for _, tc := range []struct {
		name, config, state, wantConfig, wantState string
	}{
		{"set", "/config", "/state", "/config", "/state"},
		{"unset", "", "", "/home/test/.config", "/home/test/.local/state"},
		{"relative", "config", "../state", "/home/test/.config", "/home/test/.local/state"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := &service{}
			d := newSystemdService(s, "/home/test", env{"XDG_CONFIG_HOME": tc.config, "XDG_STATE_HOME": tc.state}.get)
			if want := filepath.Join(tc.wantConfig, "systemd", "user", systemdUnit); d.unit != want {
				t.Fatalf("unit = %q, want %q", d.unit, want)
			}
			if want := filepath.Join(tc.wantState, "vandra"); s.logs != want {
				t.Fatalf("logs = %q, want %q", s.logs, want)
			}
		})
	}
}

func TestSystemdRejectsControlCharacters(t *testing.T) {
	for _, control := range []string{"\n", "\r", "\t", "\x00", "\x1f", "\x7f", "\u0085"} {
		for _, field := range []string{"exe", "arg", "env"} {
			t.Run(fmt.Sprintf("%s/%q", field, control), func(t *testing.T) {
				s, calls := testSystemdService(t, nil)
				switch field {
				case "exe":
					s.exe += control
				case "arg":
					s.args = append(s.args, "bad"+control+"argument")
				case "env":
					s.env = append(s.env, [2]string{"CODEX_HOME", "bad" + control + "value"})
				}
				if err := s.install(); err == nil || !strings.Contains(err.Error(), "control character") {
					t.Fatalf("install: %v", err)
				}
				if len(*calls) != 0 {
					t.Fatalf("commands with invalid values: %q", *calls)
				}
				if _, err := os.Stat(s.unit); !os.IsNotExist(err) {
					t.Fatalf("unit written with invalid values: %v", err)
				}
			})
		}
	}
}

func TestSystemdInstallReplacesAndUninstallRemoves(t *testing.T) {
	s, calls := testSystemdService(t, nil)
	for range 2 {
		if err := s.install(); err != nil {
			t.Fatal(err)
		}
	}
	for path, want := range map[string]os.FileMode{s.unit: 0o644, s.logs: 0o700} {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != want {
			t.Fatalf("mode = %o, want %o", info.Mode().Perm(), want)
		}
	}
	if err := s.uninstall(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(s.unit); !os.IsNotExist(err) {
		t.Fatalf("unit left: %v", err)
	}
	want := []string{
		"systemctl --user daemon-reload",
		"systemctl --user enable vandra.service",
		"systemctl --user restart vandra.service",
		"systemctl --user daemon-reload",
		"systemctl --user enable vandra.service",
		"systemctl --user restart vandra.service",
		"systemctl --user disable --now vandra.service",
		"systemctl --user daemon-reload",
	}
	if !slices.Equal(*calls, want) {
		t.Fatalf("calls = %q, want %q", *calls, want)
	}
}

func TestSystemdUninstallMissingUnit(t *testing.T) {
	for _, out := range []string{"Unit vandra.service not loaded.", "Unit vandra.service does not exist.", "No such file or directory"} {
		t.Run(out, func(t *testing.T) {
			s, calls := testSystemdService(t, map[string]string{"systemctl --user disable --now vandra.service": out})
			if err := s.install(); err != nil {
				t.Fatal(err)
			}
			*calls = nil
			for range 2 {
				if err := s.uninstall(); err != nil {
					t.Fatalf("uninstall of a unit not loaded: %v", err)
				}
				if _, err := os.Stat(s.unit); !os.IsNotExist(err) {
					t.Fatalf("unit left: %v", err)
				}
			}
			want := []string{
				"systemctl --user disable --now vandra.service", "systemctl --user daemon-reload",
				"systemctl --user disable --now vandra.service", "systemctl --user daemon-reload",
			}
			if !slices.Equal(*calls, want) {
				t.Fatalf("calls = %q, want %q", *calls, want)
			}
		})
	}
}

func TestSystemdInstallSaysWhySystemdRefused(t *testing.T) {
	commands := []string{"systemctl --user daemon-reload", "systemctl --user enable vandra.service", "systemctl --user restart vandra.service"}
	for i, command := range commands {
		t.Run(command, func(t *testing.T) {
			s, calls := testSystemdService(t, map[string]string{command: "  Failed to connect to bus: permission denied\n"})
			if err := s.install(); err == nil || !strings.HasSuffix(err.Error(), ": Failed to connect to bus: permission denied") {
				t.Fatalf("install: %v", err)
			}
			if !slices.Equal(*calls, commands[:i+1]) {
				t.Fatalf("calls after failed install: %q", *calls)
			}
		})
	}
}

func TestSystemdUninstallSaysWhySystemdRefused(t *testing.T) {
	for _, command := range []string{"systemctl --user disable --now vandra.service", "systemctl --user daemon-reload"} {
		t.Run(command, func(t *testing.T) {
			s, calls := testSystemdService(t, nil)
			if err := s.install(); err != nil {
				t.Fatal(err)
			}
			*calls = nil
			run := s.command
			s.command = func(name string, args ...string) ([]byte, error) {
				out, err := run(name, args...)
				if name+" "+strings.Join(args, " ") == command {
					return []byte("  Failed to connect to bus: permission denied\n"), errors.New("exit status 1")
				}
				return out, err
			}
			if err := s.uninstall(); err == nil || !strings.HasSuffix(err.Error(), ": Failed to connect to bus: permission denied") {
				t.Fatalf("uninstall: %v", err)
			}
			want := []string{"systemctl --user disable --now vandra.service"}
			if command == "systemctl --user daemon-reload" {
				want = append(want, command)
			}
			if !slices.Equal(*calls, want) {
				t.Fatalf("calls = %q, want %q", *calls, want)
			}
		})
	}
}

func TestSystemdStatus(t *testing.T) {
	for _, tc := range []struct {
		name, out, want string
		fail            bool
	}{
		{"running", "MainPID=1234\nSubState=running\nLoadState=loaded\nActiveState=active\n", "active (running), pid 1234", false},
		{"inactive", "LoadState=loaded\nActiveState=inactive\nSubState=dead\nMainPID=0\n", "inactive (dead)", false},
		{"not-found", "LoadState=not-found\nActiveState=inactive\nSubState=dead\nMainPID=0\n", "not installed", false},
		{"failed", "Failed to connect to bus", "not installed", true},
		{"fallback", "LoadState=loaded\n", "installed", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, _ := testSystemdService(t, nil)
			var calls []string
			s.command = func(name string, args ...string) ([]byte, error) {
				calls = append(calls, name+" "+strings.Join(args, " "))
				if tc.fail {
					return []byte(tc.out), errors.New("exit status 1")
				}
				return []byte(tc.out), nil
			}
			got, err := s.status()
			if err != nil || got != tc.want {
				t.Fatalf("status = %q, %v; want %q", got, err, tc.want)
			}
			want := []string{"systemctl --user show vandra.service --property=LoadState,ActiveState,SubState,MainPID"}
			if !slices.Equal(calls, want) {
				t.Fatalf("calls = %q, want %q", calls, want)
			}
		})
	}
}

func TestSystemdInstallMessage(t *testing.T) {
	for _, tc := range []struct {
		name, linger string
		fail, hint   bool
	}{
		{"enabled", "yes\n", false, false},
		{"disabled", "no\n", false, true},
		{"unknown", "", false, true},
		{"failed", "yes\n", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, _ := testSystemdService(t, nil)
			var calls []string
			s.command = func(name string, args ...string) ([]byte, error) {
				calls = append(calls, name+" "+strings.Join(args, " "))
				if tc.fail {
					return []byte(tc.linger), errors.New("exit status 1")
				}
				return []byte(tc.linger), nil
			}
			opts := nodeFlags(flag.NewFlagSet("service install", flag.ContinueOnError))
			*opts.httpsListen = ":7443"
			want := "The Node runs at login, serving on http://127.0.0.1:7878 and https://:7443.\nPair a browser with: vandra pair\n"
			if tc.hint {
				want += "To keep it running without a login session, run: loginctl enable-linger test-user\n"
			}
			if got := s.installMessage(opts); got != want {
				t.Fatalf("message = %q, want %q", got, want)
			}
			if want := []string{"loginctl show-user test-user --property=Linger --value"}; !slices.Equal(calls, want) {
				t.Fatalf("calls = %q, want %q", calls, want)
			}
		})
	}
}
