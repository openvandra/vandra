package main

import (
	"bytes"
	"cmp"
	"encoding/xml"
	"errors"
	"flag"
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
	StdErrPath       string
	HasServiceMarker bool
	RunAtLoad        bool
	KeepAliveOnFail  bool
	ThrottleInterval int
	TopLevelKeys     []string
}

type plistOwnership int

const (
	plistUnrecognized plistOwnership = iota
	plistOwnedValid
	plistOwnedBroken
)

func parseLaunchdPlist(data []byte) (launchdPlist, error) {
	out, err := parseLaunchdPlistPartial(data)
	if err != nil {
		return launchdPlist{}, err
	}
	return out, nil
}

// parseLaunchdPlistPartial parses a launchd XML plist and keeps any fields
// decoded before a syntax error so repair can still inspect a truncated file.
func parseLaunchdPlistPartial(data []byte) (launchdPlist, error) {
	dec := xml.NewDecoder(bytes.NewReader(data))
	var out launchdPlist
	inRootDict := false
	inEnvDict := false
	inKeepAliveDict := false
	inProgArgs := false
	depth := 0
	var currentKey string
	var envKey string
	var kaKey string
	var parseErr error

	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			parseErr = err
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			if t.Name.Local == "dict" {
				if depth == 0 {
					inRootDict = true
				} else if depth == 1 && currentKey == "EnvironmentVariables" {
					inEnvDict = true
					currentKey = ""
				} else if depth == 1 && currentKey == "KeepAlive" {
					inKeepAliveDict = true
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
						parseErr = err
						break
					}
					envKey = k
				case "string":
					var v string
					if err := dec.DecodeElement(&v, &t); err != nil {
						parseErr = err
						break
					}
					if envKey != "" {
						out.Env = append(out.Env, [2]string{envKey, v})
						if envKey == serviceMarker && v == "launchd" {
							out.HasServiceMarker = true
						}
					}
					envKey = ""
				}
				if parseErr != nil {
					break
				}
				continue
			}
			if inKeepAliveDict && depth == 2 {
				switch t.Name.Local {
				case "key":
					var k string
					if err := dec.DecodeElement(&k, &t); err != nil {
						parseErr = err
						break
					}
					kaKey = k
				case "false":
					if kaKey == "SuccessfulExit" {
						out.KeepAliveOnFail = true
					}
					kaKey = ""
				case "true":
					if kaKey == "SuccessfulExit" {
						out.KeepAliveOnFail = false
					}
					kaKey = ""
				}
				if parseErr != nil {
					break
				}
				continue
			}
			if inProgArgs {
				if t.Name.Local == "string" {
					var v string
					if err := dec.DecodeElement(&v, &t); err != nil {
						parseErr = err
						break
					}
					out.Args = append(out.Args, v)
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
					parseErr = err
					break
				}
				out.TopLevelKeys = append(out.TopLevelKeys, k)
				currentKey = k
			case "string":
				var v string
				if err := dec.DecodeElement(&v, &t); err != nil {
					parseErr = err
					break
				}
				switch currentKey {
				case "Label":
					out.Label = v
				case "StandardErrorPath":
					out.StdErrPath = v
				}
				currentKey = ""
			case "integer":
				var v string
				if err := dec.DecodeElement(&v, &t); err != nil {
					parseErr = err
					break
				}
				if currentKey == "ThrottleInterval" {
					if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil {
						out.ThrottleInterval = n
					}
				}
				currentKey = ""
			case "true":
				if currentKey == "RunAtLoad" {
					out.RunAtLoad = true
				}
				currentKey = ""
			case "false":
				if currentKey == "RunAtLoad" {
					out.RunAtLoad = false
				}
				currentKey = ""
			case "array":
				if currentKey == "ProgramArguments" {
					inProgArgs = true
				}
				currentKey = ""
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "array":
				if inProgArgs {
					inProgArgs = false
				}
			case "dict":
				if depth > 0 {
					if depth == 2 && inEnvDict {
						inEnvDict = false
						envKey = ""
					}
					if depth == 2 && inKeepAliveDict {
						inKeepAliveDict = false
						kaKey = ""
					}
					depth--
					if depth == 0 {
						inRootDict = false
					}
				}
			}
		}
		if parseErr != nil {
			break
		}
	}

	if len(out.Args) > 1 {
		args := out.Args[1:]
		if len(args) > 0 && args[0] == "node" {
			args = args[1:]
		}
		flags := scanNodeFlags(args)
		out.Dir, out.Listen, out.Log = flags.dir, flags.listen, flags.log
	}
	if parseErr != nil {
		return out, parseErr
	}
	if out.Label == "" || len(out.Args) == 0 {
		return out, errors.New("missing Label or ProgramArguments")
	}
	return out, nil
}

func isKnownVandraTopLevelKey(k string) bool {
	switch k {
	case "Label", "ProgramArguments", "EnvironmentVariables", "RunAtLoad", "KeepAlive", "ThrottleInterval", "StandardErrorPath":
		return true
	default:
		return false
	}
}

func hasOnlyKnownVandraKeys(keys []string) bool {
	for _, k := range keys {
		if !isKnownVandraTopLevelKey(k) {
			return false
		}
	}
	return true
}

func hasOnlyKnownVandraEnvKeys(env [][2]string) bool {
	for _, kv := range env {
		switch kv[0] {
		case "PATH", "HOME", serviceMarker:
		default:
			return false
		}
	}
	return true
}

func hasForeignPlistKeyMarker(data []byte) bool {
	for _, k := range []string{
		"WorkingDirectory", "StartInterval", "StartCalendarInterval", "WatchPaths",
		"QueueDirectories", "Sockets", "Program", "UserName", "GroupName",
		"StandardOutPath", "StandardInPath", "MachServices", "RootDirectory",
	} {
		if bytes.Contains(data, []byte("<key>"+k+"</key>")) {
			return true
		}
	}
	return false
}

// classifyLaunchdPlist decides whether data is a valid Vandra-owned plist, a
// broken Vandra-owned plist, or an unrecognized file that repair must not touch.
func classifyLaunchdPlist(data []byte) (launchdPlist, plistOwnership) {
	plist, parseErr := parseLaunchdPlistPartial(data)
	if !hasOnlyKnownVandraKeys(plist.TopLevelKeys) || !hasOnlyKnownVandraEnvKeys(plist.Env) {
		return plist, plistUnrecognized
	}
	if parseErr == nil {
		if plist.Label != serviceLabel {
			return plist, plistUnrecognized
		}
		if len(plist.Args) >= 2 && plist.Args[1] == "node" {
			if plist.HasServiceMarker || filepath.Base(plist.Args[0]) == "vandra" {
				return plist, plistOwnedValid
			}
		}
		if plist.HasServiceMarker {
			return plist, plistOwnedBroken
		}
		return plist, plistUnrecognized
	}

	// For broken or truncated files, require explicit XML plist framing, our
	// label, no foreign plist keys, and at least one Vandra body marker.
	trimmed := bytes.TrimSpace(data)
	if !bytes.HasPrefix(trimmed, []byte("<?xml")) &&
		!bytes.HasPrefix(trimmed, []byte("<!DOCTYPE plist")) &&
		!bytes.HasPrefix(trimmed, []byte("<plist")) {
		return plist, plistUnrecognized
	}
	if hasForeignPlistKeyMarker(data) {
		return plist, plistUnrecognized
	}
	hasLabel := plist.Label == serviceLabel ||
		(bytes.Contains(data, []byte("<key>Label</key>")) && bytes.Contains(data, []byte("<string>"+serviceLabel+"</string>")))
	if !hasLabel {
		return plist, plistUnrecognized
	}
	hasMarker := plist.HasServiceMarker ||
		(bytes.Contains(data, []byte("<key>"+serviceMarker+"</key>")) && bytes.Contains(data, []byte("<string>launchd</string>")))
	hasVandraArgs := (len(plist.Args) >= 2 && plist.Args[1] == "node" &&
		(filepath.Base(plist.Args[0]) == "vandra" || bytes.Contains(data, []byte("--invite=false")) || bytes.Contains(data, []byte("launchd.log")))) ||
		(bytes.Contains(data, []byte("<string>node</string>")) && (bytes.Contains(data, []byte("<string>--invite=false</string>")) || bytes.Contains(data, []byte("launchd.log"))))
	if hasMarker || hasVandraArgs {
		return plist, plistOwnedBroken
	}
	return plist, plistUnrecognized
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

// recoverLaunchdNodeArgs builds valid `vandra node` arguments for repair,
// keeping the original flags when intact and recovering known flags from
// truncated argument lists.
func recoverLaunchdNodeArgs(origArgs []string, dir, fallbackListen, logPath string) ([]string, bool, error) {
	raw := []string(nil)
	if len(origArgs) >= 2 && origArgs[1] == "node" {
		raw = origArgs[2:]
	}

	// Fast path: existing node arguments parse cleanly and match target dir.
	if len(raw) > 0 {
		if o, err := parseNode(raw, flag.ContinueOnError); err == nil && validateAgentsFlag(*o.agents) == nil {
			scanned := scanNodeFlags(raw)
			if scanned.dir != "" && sameResolvedPath(scanned.dir, dir) {
				rebuilt := append([]string{"node"}, raw...)
				changed := false
				if !hasInviteFalseFlag(raw) {
					rebuilt = append(rebuilt, "--invite=false")
					changed = true
				}
				if scanned.log == "" {
					rebuilt = append(rebuilt, "--log", logPath)
					changed = true
				}
				if _, err := parseNode(rebuilt[1:], flag.ContinueOnError); err == nil {
					return rebuilt, changed, nil
				}
			}
		}
	}

	// Recovery path for truncated or incomplete argument lists.
	listen := fallbackListen
	agents := "claude"
	scratch := ""
	networkName := ""
	httpsListen, tlsCert, tlsKey := "", "", ""
	var relays []string
	exitVal := ""
	lan, lanAPI := false, false
	logVal := ""

	for i := 0; i < len(raw); i++ {
		arg := raw[i]
		if arg == "--" {
			break
		}
		if !strings.HasPrefix(arg, "-") || arg == "-" {
			continue
		}
		trimmed := strings.TrimPrefix(strings.TrimPrefix(arg, "-"), "-")
		name, val, hasEq := strings.Cut(trimmed, "=")
		switch name {
		case "lan":
			lan = !hasEq || isTrueFlag(val)
			continue
		case "lan-api":
			lanAPI = !hasEq || isTrueFlag(val)
			continue
		case "exit":
			if hasEq {
				if val == "true" || val == "false" {
					exitVal = val
				}
			} else {
				exitVal = "true"
			}
			continue
		case "invite", "witness", "stdin-tether":
			continue
		}
		if !hasEq {
			if i+1 >= len(raw) {
				break
			}
			i++
			val = raw[i]
		}
		if val == "" || strings.ContainsFunc(val, unicode.IsControl) {
			continue
		}
		switch name {
		case "listen":
			listen = val
		case "agents":
			if validateAgentsFlag(val) == nil {
				agents = val
			}
		case "scratch":
			scratch = val
		case "network-name":
			networkName = val
		case "https-listen":
			httpsListen = val
		case "tls-cert":
			tlsCert = val
		case "tls-key":
			tlsKey = val
		case "relay":
			relays = append(relays, val)
		case "log":
			logVal = val
		}
	}

	listen = cmp.Or(listen, "127.0.0.1:7878")
	logVal = cmp.Or(logVal, logPath)
	rebuilt := []string{"node", "--dir", dir, "--listen", listen, "--agents", agents, "--invite=false", "--log", logVal}
	if scratch != "" {
		rebuilt = append(rebuilt, "--scratch", scratch)
	}
	if networkName != "" {
		rebuilt = append(rebuilt, "--network-name", networkName)
	}
	if httpsListen != "" && tlsCert != "" && tlsKey != "" {
		rebuilt = append(rebuilt, "--https-listen", httpsListen, "--tls-cert", tlsCert, "--tls-key", tlsKey)
	}
	for _, r := range relays {
		rebuilt = append(rebuilt, "--relay", r)
	}
	if exitVal != "" {
		rebuilt = append(rebuilt, "--exit="+exitVal)
	}
	if lan {
		rebuilt = append(rebuilt, "--lan")
	}
	if lanAPI {
		rebuilt = append(rebuilt, "--lan-api")
	}
	o, err := parseNode(rebuilt[1:], flag.ContinueOnError)
	if err != nil {
		return nil, false, err
	}
	if err := validateAgentsFlag(*o.agents); err != nil {
		return nil, false, err
	}
	return rebuilt, true, nil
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

func isTrueFlag(v string) bool {
	return v == "true" || v == "1" || v == "t" || v == "T" || v == "TRUE" || v == "True"
}

func repairLaunchdEnv(orig [][2]string, fallback [][2]string) [][2]string {
	vals := map[string]string{}
	for _, kv := range fallback {
		if (kv[0] == "PATH" || kv[0] == "HOME") && kv[1] != "" && !strings.ContainsFunc(kv[1], unicode.IsControl) {
			vals[kv[0]] = kv[1]
		}
	}
	for _, kv := range orig {
		if (kv[0] == "PATH" || kv[0] == "HOME") && kv[1] != "" && !strings.ContainsFunc(kv[1], unicode.IsControl) {
			vals[kv[0]] = kv[1]
		}
	}
	var out [][2]string
	for _, k := range []string{"PATH", "HOME"} {
		if v := vals[k]; v != "" {
			out = append(out, [2]string{k, v})
		}
	}
	return out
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

func ensurePrivateFile(path string) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	chmodErr := f.Chmod(0o600)
	closeErr := f.Close()
	return cmp.Or(chmodErr, closeErr)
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
