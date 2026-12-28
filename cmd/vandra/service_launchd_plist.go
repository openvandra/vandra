package main

import (
	"bytes"
	"cmp"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// maxControlSocketPath matches internal/node's macOS AF_UNIX path bound.
const maxControlSocketPath = 103

type launchdPlist struct {
	Label            string
	Args             []string
	Env              [][2]string
	Dir              string
	Listen           string
	Log              string
	HasServiceMarker bool
}

func parseLaunchdPlist(data []byte) (launchdPlist, error) {
	dec := xml.NewDecoder(bytes.NewReader(data))
	var out launchdPlist
	inRootDict := false
	inEnvDict := false
	depth := 0
	var currentKey string
	var envKey string
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return launchdPlist{}, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			if t.Name.Local == "dict" {
				if depth == 0 {
					inRootDict = true
				} else if depth == 1 && currentKey == "EnvironmentVariables" {
					inEnvDict = true
					currentKey = ""
				}
				depth++
				continue
			}
			if inEnvDict && depth == 2 {
				switch t.Name.Local {
				case "key":
					var k string
					if err := dec.DecodeElement(&k, &t); err != nil {
						return launchdPlist{}, err
					}
					envKey = k
				case "string":
					var v string
					if err := dec.DecodeElement(&v, &t); err != nil {
						return launchdPlist{}, err
					}
					if envKey != "" {
						out.Env = append(out.Env, [2]string{envKey, v})
						if envKey == serviceMarker && v == "launchd" {
							out.HasServiceMarker = true
						}
					}
					envKey = ""
				}
				continue
			}
			if !inRootDict || depth != 1 {
				continue
			}
			switch t.Name.Local {
			case "key":
				var k string
				if err := dec.DecodeElement(&k, &t); err != nil {
					return launchdPlist{}, err
				}
				currentKey = k
			case "string":
				var v string
				if err := dec.DecodeElement(&v, &t); err != nil {
					return launchdPlist{}, err
				}
				if currentKey == "Label" {
					out.Label = v
				}
				currentKey = ""
			case "array":
				if currentKey == "ProgramArguments" {
					var arr struct {
						Items []string `xml:"string"`
					}
					if err := dec.DecodeElement(&arr, &t); err != nil {
						return launchdPlist{}, err
					}
					out.Args = arr.Items
				}
				currentKey = ""
			}
		case xml.EndElement:
			if t.Name.Local == "dict" && depth > 0 {
				if depth == 2 && inEnvDict {
					inEnvDict = false
					envKey = ""
				}
				depth--
				if depth == 0 {
					inRootDict = false
				}
			}
		}
	}
	if out.Label == "" || len(out.Args) == 0 {
		return launchdPlist{}, errors.New("missing Label or ProgramArguments")
	}
	args := out.Args[1:]
	if len(args) > 0 && args[0] == "node" {
		args = args[1:]
	}
	flags := scanNodeFlags(args)
	out.Dir, out.Listen, out.Log = flags.dir, flags.listen, flags.log
	return out, nil
}

func checkServiceExe(path string) error {
	if path == "" || strings.ContainsFunc(path, unicode.IsControl) {
		return errors.New("service executable path is invalid")
	}
	info, err := os.Stat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("service executable %s does not exist", path)
		}
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("service executable %s is not a regular file", path)
	}
	if runtime.GOOS != "windows" && info.Mode()&0o111 == 0 {
		return fmt.Errorf("service executable %s is not executable", path)
	}
	return nil
}

func onlyPathAndHomeEnv(env [][2]string) [][2]string {
	var out [][2]string
	for _, kv := range env {
		if kv[0] == "PATH" || kv[0] == "HOME" {
			out = append(out, kv)
		}
	}
	return out
}

func hasInviteFalseFlag(args []string) bool {
	for i := 0; i < len(args); i++ {
		if args[i] == "--" {
			break
		}
		if args[i] == "--invite=false" || args[i] == "-invite=false" {
			return true
		}
	}
	return false
}

type launchdPrintInfo struct {
	state       string
	pid         int
	runs        int
	lastExit    int
	lastExitRaw string
	hasExit     bool
}

func parseLaunchdPrint(out []byte) launchdPrintInfo {
	var info launchdPrintInfo
	for _, l := range strings.Split(string(out), "\n") {
		l = strings.TrimSpace(l)
		if v, ok := strings.CutPrefix(l, "state = "); ok && info.state == "" {
			info.state = v
		}
		if v, ok := strings.CutPrefix(l, "pid = "); ok && info.pid == 0 {
			if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil && n > 0 {
				info.pid = n
			}
		}
		if v, ok := strings.CutPrefix(l, "runs = "); ok && info.runs == 0 {
			if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil && n >= 0 {
				info.runs = n
			}
		}
		if v, ok := strings.CutPrefix(l, "last exit code = "); ok && !info.hasExit {
			raw := strings.TrimSpace(v)
			// launchd prints signal exits as "<num>: <Signal description>".
			num, _, _ := strings.Cut(raw, ":")
			if n, err := strconv.Atoi(strings.TrimSpace(num)); err == nil {
				info.lastExit = n
				info.lastExitRaw = raw
				info.hasExit = true
			}
		}
	}
	return info
}

func isLaunchdIdleState(state string) bool {
	return state == "not running" || state == "waiting"
}

func isLaunchdCrashLoop(hasRunState bool, runState launchdRunState, loaded bool, info launchdPrintInfo) (bool, string) {
	if hasRunState && (runState.StoppedForFailures || runState.ConsecutiveFailures >= 2) {
		detail := fmt.Sprintf("failed %d times in a row", runState.ConsecutiveFailures)
		if runState.StoppedForFailures {
			detail = fmt.Sprintf("automatic restarts stopped after %d consecutive failures", runState.ConsecutiveFailures)
		}
		if runState.LastFailureError != "" {
			detail += ": " + runState.LastFailureError
		}
		return true, detail
	}
	if !hasRunState && loaded && info.hasExit && info.lastExit != 0 && info.runs >= 2 {
		return true, fmt.Sprintf("no failure state recorded; launchd observed %d total runs, last exit code %s",
			info.runs, cmp.Or(info.lastExitRaw, strconv.Itoa(info.lastExit)))
	}
	return false, ""
}

func isLaunchdDisabled(out []byte, label string) bool {
	quoted := `"` + label + `"`
	for _, line := range strings.Split(string(out), "\n") {
		line = strings.TrimSpace(line)
		left, right, ok := strings.Cut(line, "=>")
		if !ok || strings.TrimSpace(left) != quoted {
			continue
		}
		val := strings.TrimSpace(right)
		return val == "disabled" || val == "true"
	}
	return false
}

func isLaunchdNotLoaded(out []byte) bool {
	s := string(out)
	return strings.Contains(s, "No such process") || strings.Contains(s, "Could not find")
}

func checkServiceDir(dir string) error {
	dir = filepath.Clean(dir)
	if len(filepath.Join(dir, "control.sock")) > maxControlSocketPath {
		return errors.New("directory path is too long for control socket")
	}
	info, err := os.Lstat(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("%s does not exist", dir)
		}
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("%s is a symlink", dir)
	}
	if !info.IsDir() {
		return fmt.Errorf("%s is not a directory", dir)
	}
	return checkServiceDirOwner(info)
}

func sameResolvedPath(a, b string) bool {
	return resolveServicePath(a) == resolveServicePath(b)
}

func resolveServicePath(path string) string {
	clean := filepath.Clean(path)
	if abs, err := filepath.Abs(clean); err == nil {
		clean = abs
	}
	rest := ""
	for dir := clean; ; dir = filepath.Dir(dir) {
		if real, err := filepath.EvalSymlinks(dir); err == nil {
			if rest == "" {
				return real
			}
			return filepath.Join(real, rest)
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return clean
		}
		rest = filepath.Join(filepath.Base(dir), rest)
	}
}

func tcpPortInUse(addr string) bool {
	host, port, err := net.SplitHostPort(addr)
	if err != nil || port == "" {
		return false
	}
	switch host {
	case "", "0.0.0.0":
		host = "127.0.0.1"
	case "::":
		host = "::1"
	}
	c, err := net.DialTimeout("tcp", net.JoinHostPort(host, port), 200*time.Millisecond)
	if err != nil {
		return false
	}
	_ = c.Close()
	return true
}

func writeFileAtomic(path string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".plist-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}
