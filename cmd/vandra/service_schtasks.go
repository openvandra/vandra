package main

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"strings"
	"unicode/utf16"
)

// serviceTask names the Node's scheduled task.
const serviceTask = `\Vandra\Node`

// conhost runs a console program with no window: a task's program would
// otherwise open one at each login.
const conhost = `C:\Windows\System32\conhost.exe`

type schtasksService struct {
	*service
	home     string
	username string
}

func newSchtasksService(s *service, home string, getenv func(string) string) *schtasksService {
	local := getenv("LOCALAPPDATA")
	if !filepath.IsAbs(local) {
		local = filepath.Join(home, "AppData", "Local")
	}
	s.logs = filepath.Join(local, "Vandra", "Logs")
	username := getenv("USERNAME")
	if u, err := user.Current(); err == nil {
		username = u.Username
	}
	return &schtasksService{service: s, home: home, username: username}
}

func (s *schtasksService) installHint() string { return "" }

func (s *schtasksService) start() (string, error) {
	return "", fmt.Errorf("vandra service start is not implemented on Windows (Task Scheduler); run \"schtasks /Run /TN %s\"", serviceTask)
}

func (s *schtasksService) stop() (string, error) {
	return "", fmt.Errorf("vandra service stop is not implemented on Windows (Task Scheduler); run \"schtasks /End /TN %s\"", serviceTask)
}

func (s *schtasksService) repair() (string, error) {
	return "", errors.New("vandra service repair is not implemented on Windows (Task Scheduler); re-run \"vandra service install\" to recreate the task")
}

func (s *schtasksService) install() error {
	if err := os.MkdirAll(s.logs, 0o700); err != nil {
		return err
	}
	// schtasks takes a task's definition from a file only.
	def := filepath.Join(s.logs, "task.xml")
	if err := os.WriteFile(def, s.definition(), 0o600); err != nil {
		return err
	}
	defer func() { _ = os.Remove(def) }()
	// One already running is replaced; there may be none.
	_, _ = s.command("schtasks", "/End", "/TN", serviceTask)
	if out, err := s.command("schtasks", "/Create", "/TN", serviceTask, "/XML", def, "/F"); err != nil {
		return fmt.Errorf("schtasks /Create: %w: %s", err, bytes.TrimSpace(out))
	}
	if out, err := s.command("schtasks", "/Run", "/TN", serviceTask); err != nil {
		return fmt.Errorf("schtasks /Run: %w: %s", err, bytes.TrimSpace(out))
	}
	return nil
}

func (s *schtasksService) uninstall() error {
	if _, err := s.command("schtasks", "/Query", "/TN", serviceTask); err != nil {
		return nil
	}
	_, _ = s.command("schtasks", "/End", "/TN", serviceTask)
	if out, err := s.command("schtasks", "/Delete", "/TN", serviceTask, "/F"); err != nil {
		return fmt.Errorf("schtasks /Delete: %w: %s", err, bytes.TrimSpace(out))
	}
	return nil
}

// status says whether the task is there and running, in the words of its
// state, which unlike schtasks's are the same in every language.
func (s *schtasksService) status() (string, error) {
	if _, err := s.command("schtasks", "/Query", "/TN", serviceTask); err != nil {
		return "not installed", nil
	}
	dir, name := filepath.Split(serviceTask)
	out, err := s.command("powershell", "-NoProfile", "-Command",
		fmt.Sprintf("(Get-ScheduledTask -TaskPath '%s' -TaskName '%s').State", dir, name))
	if state := strings.TrimSpace(string(out)); err == nil && state != "" {
		return strings.ToLower(state), nil
	}
	return "installed", nil
}

// definition is the task, in the UTF-16 schtasks reads: the Node run at
// the user's login, as the user, by `vandra service run`, which starts it
// again when it stops for an update or fails.
func (s *schtasksService) definition() []byte {
	esc := func(v string) string {
		var e bytes.Buffer
		_ = xml.EscapeText(&e, []byte(v))
		return e.String()
	}
	args := []string{"--headless", s.exe, "service", "run"}
	args = append(args, s.args...)
	quoted := make([]string, len(args))
	for i, a := range args {
		quoted[i] = windowsArg(a)
	}
	text := `<?xml version="1.0" encoding="UTF-16"?>
<Task version="1.2" xmlns="http://schemas.microsoft.com/windows/2004/02/mit/task">
  <RegistrationInfo>
    <Description>Vandra Node</Description>
  </RegistrationInfo>
  <Triggers>
    <LogonTrigger>
      <Enabled>true</Enabled>
      <UserId>` + esc(s.username) + `</UserId>
    </LogonTrigger>
  </Triggers>
  <Principals>
    <Principal id="Author">
      <UserId>` + esc(s.username) + `</UserId>
      <LogonType>InteractiveToken</LogonType>
      <RunLevel>LeastPrivilege</RunLevel>
    </Principal>
  </Principals>
  <Settings>
    <MultipleInstancesPolicy>IgnoreNew</MultipleInstancesPolicy>
    <DisallowStartIfOnBatteries>false</DisallowStartIfOnBatteries>
    <StopIfGoingOnBatteries>false</StopIfGoingOnBatteries>
    <StartWhenAvailable>true</StartWhenAvailable>
    <ExecutionTimeLimit>PT0S</ExecutionTimeLimit>
    <IdleSettings>
      <StopOnIdleEnd>false</StopOnIdleEnd>
      <RestartOnIdle>false</RestartOnIdle>
    </IdleSettings>
  </Settings>
  <Actions Context="Author">
    <Exec>
      <Command>` + conhost + `</Command>
      <Arguments>` + esc(strings.Join(quoted, " ")) + `</Arguments>
      <WorkingDirectory>` + esc(s.home) + `</WorkingDirectory>
    </Exec>
  </Actions>
</Task>
`
	units := utf16.Encode([]rune(text))
	b := make([]byte, 2, 2+2*len(units))
	b[0], b[1] = 0xff, 0xfe
	for _, u := range units {
		b = append(b, byte(u), byte(u>>8))
	}
	return b
}

// windowsArg quotes a for a Windows command line, as programs split it.
func windowsArg(a string) string {
	if a != "" && !strings.ContainsAny(a, " \t\"") {
		return a
	}
	var b strings.Builder
	b.WriteByte('"')
	slashes := 0
	for _, r := range a {
		switch r {
		case '\\':
			slashes++
			continue
		case '"':
			b.WriteString(strings.Repeat(`\`, 2*slashes+1))
		default:
			b.WriteString(strings.Repeat(`\`, slashes))
		}
		slashes = 0
		b.WriteRune(r)
	}
	b.WriteString(strings.Repeat(`\`, 2*slashes))
	b.WriteByte('"')
	return b.String()
}
