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
	"strconv"
	"strings"
	"time"
)

// maxControlSocketPath matches internal/node's macOS AF_UNIX path bound.
const maxControlSocketPath = 103

type launchdPlist struct {
	Label            string
	Args             []string
	Dir              string
	Listen           string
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
					if envKey == serviceMarker && v == "launchd" {
						out.HasServiceMarker = true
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
	for i := 0; i < len(out.Args); i++ {
		arg := out.Args[i]
		switch {
		case arg == "--dir" && i+1 < len(out.Args):
			out.Dir = out.Args[i+1]
			i++
		case strings.HasPrefix(arg, "--dir="):
			out.Dir = strings.TrimPrefix(arg, "--dir=")
		case arg == "--listen" && i+1 < len(out.Args):
			out.Listen = out.Args[i+1]
			i++
		case strings.HasPrefix(arg, "--listen="):
			out.Listen = strings.TrimPrefix(arg, "--listen=")
		}
	}
	return out, nil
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
