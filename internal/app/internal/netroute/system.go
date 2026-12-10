package netroute

import (
	"bufio"
	"net"
	"strings"
)

// fromScutil is the proxy macOS's network settings set, as "scutil
// --proxy" prints them. A proxy auto-configuration file is not read.
func fromScutil(out string) (Route, bool) {
	vals := map[string]string{}
	var exceptions []string
	inList := false
	sc := bufio.NewScanner(strings.NewReader(out))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if inList {
			if line == "}" {
				inList = false
				continue
			}
			if _, v, ok := strings.Cut(line, " : "); ok {
				exceptions = append(exceptions, strings.TrimSpace(v))
			}
			continue
		}
		k, v, ok := strings.Cut(line, " : ")
		if !ok {
			continue
		}
		k, v = strings.TrimSpace(k), strings.TrimSpace(v)
		if k == "ExceptionsList" {
			inList = true
			continue
		}
		vals[k] = v
	}
	proxy := func(kind, scheme string) string {
		if vals[kind+"Enable"] != "1" || vals[kind+"Proxy"] == "" {
			return ""
		}
		host := vals[kind+"Proxy"]
		if port := vals[kind+"Port"]; port != "" {
			host = net.JoinHostPort(host, port)
		}
		return scheme + "://" + host
	}
	r := Route{HTTP: proxy("HTTP", "http"), HTTPS: proxy("HTTPS", "http"), All: proxy("SOCKS", "socks5"), From: "macOS's network settings"}
	var noProxy []string
	for _, e := range exceptions {
		if e != "<local>" && e != "" {
			noProxy = append(noProxy, e)
		}
	}
	r.NoProxy = strings.Join(noProxy, ",")
	return r, !r.Direct()
}

// fromWindows is the proxy Windows' Internet settings set: ProxyServer,
// "host:port" for every scheme or "http=h:p;https=h:p;socks=h:p", and
// ProxyOverride, its exceptions separated by ";".
func fromWindows(enabled bool, server, override string) (Route, bool) {
	if !enabled || strings.TrimSpace(server) == "" {
		return Route{}, false
	}
	r := Route{From: "Windows' Internet settings"}
	if !strings.Contains(server, "=") {
		p := "http://" + strings.TrimPrefix(strings.TrimSpace(server), "http://")
		r.HTTP, r.HTTPS = p, p
	} else {
		for _, part := range strings.Split(server, ";") {
			k, v, ok := strings.Cut(strings.TrimSpace(part), "=")
			if !ok || v == "" {
				continue
			}
			switch strings.ToLower(k) {
			case "http":
				r.HTTP = "http://" + v
			case "https":
				r.HTTPS = "http://" + v
			case "socks":
				r.All = "socks5://" + v
			}
		}
	}
	var noProxy []string
	for _, e := range strings.Split(override, ";") {
		if e = strings.TrimSpace(e); e != "" && e != "<local>" {
			noProxy = append(noProxy, e)
		}
	}
	r.NoProxy = strings.Join(noProxy, ",")
	return r, !r.Direct()
}
