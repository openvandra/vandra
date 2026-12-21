package provider

import (
	"crypto/sha256"
	"encoding/json"
	"net"
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"

	"github.com/Bowl42/modelwire/dialect"
	_ "github.com/Bowl42/modelwire/dialect/all"
	"golang.org/x/net/idna"
)

var generating = sync.OnceValue(func() []*regexp.Regexp {
	paths := map[string]bool{"/v1/messages": true, "/v1/responses": true, "/v1/chat/completions": true}
	for _, name := range dialect.Names() {
		api, err := dialect.Lookup[dialect.Dialect](name)
		if err != nil {
			panic(err)
		}
		for _, route := range api.Routes() {
			parts := strings.SplitN(route, " ", 3)
			if parts[0] != "request" || parts[1] == "GET" {
				continue
			}
			path, _, _ := strings.Cut(parts[2], "?")
			if path != "" && path != "/" {
				paths[path] = true
			}
		}
	}
	var patterns []*regexp.Regexp
	for path := range paths {
		pattern := strings.NewReplacer(`\{model\}`, `[^/]+`, `\{id\}`, `[^/]+`).Replace(regexp.QuoteMeta(path))
		if pattern == `/[^/]+` {
			pattern = "^" + pattern
		}
		patterns = append(patterns, regexp.MustCompile(`(?i)`+pattern+`$`))
	}
	return patterns
})

func generates(path string) bool {
	for _, pattern := range generating() {
		if pattern.MatchString(path) {
			return true
		}
	}
	return false
}

type field struct {
	At     *string  `json:"at"`
	Type   string   `json:"type"`
	Values []string `json:"values,omitempty"`
}

type projection struct {
	models string
	Fields map[string]field `json:"json"`
}

func parseProjection(raw []byte) (projection, error) {
	if len(raw) > 64<<10 {
		return projection{}, ErrManifest
	}
	var name string
	if json.Unmarshal(raw, &name) == nil {
		vendor, ok := strings.CutPrefix(name, "models.")
		if !ok {
			return projection{}, ErrManifest
		}
		name = vendor + ".models"
		if _, err := dialect.Lookup[*dialect.Models](name); err != nil {
			return projection{}, ErrManifest
		}
		return projection{models: name}, nil
	}
	var project projection
	if !strict(raw, &project) || len(project.Fields) == 0 || len(project.Fields) > 16 {
		return projection{}, ErrManifest
	}
	for key, spec := range project.Fields {
		if !atom.MatchString(key) || spec.At == nil || len(*spec.At) > 512 || (*spec.At != "" && !strings.HasPrefix(*spec.At, "/")) {
			return projection{}, ErrManifest
		}
		if strings.Contains(strings.NewReplacer("~0", "", "~1", "").Replace(*spec.At), "~") {
			return projection{}, ErrManifest
		}
		switch spec.Type {
		case "number", "bool", "time", "string":
			if spec.Values != nil {
				return projection{}, ErrManifest
			}
		case "enum":
			if len(spec.Values) == 0 || len(spec.Values) > 64 {
				return projection{}, ErrManifest
			}
			for _, value := range spec.Values {
				if len(value) > 64 {
					return projection{}, ErrManifest
				}
			}
		default:
			return projection{}, ErrManifest
		}
	}
	return project, nil
}

func (template Template) Validate() error {
	_, err := template.canonical("")
	return err
}
func (template Template) canonical(base string) (Template, error) {
	if !atom.MatchString(template.ID) || (template.Purpose != "models" && template.Purpose != "status") || (template.Method != "" && template.Method != "GET") || len(template.Query) > 4 || len(template.Path) > 512 || !strings.HasPrefix(template.Path, "/") || generates(base+template.Path) {
		return Template{}, ErrManifest
	}
	count := 0
	for _, segment := range strings.Split(template.Path[1:], "/") {
		if strings.HasPrefix(segment, "{") && strings.HasSuffix(segment, "}") {
			count++
			segment = segment[1 : len(segment)-1]
		}
		if count > 4 || !atom.MatchString(segment) || segment == "." || segment == ".." {
			return Template{}, ErrManifest
		}
	}
	keys := map[string]bool{}
	for _, key := range template.Query {
		if !atom.MatchString(key) || keys[key] {
			return Template{}, ErrManifest
		}
		keys[key] = true
	}
	project, err := parseProjection(template.Project)
	if err != nil {
		return Template{}, ErrManifest
	}
	if project.Fields != nil {
		template.Project, err = json.Marshal(project)
	} else {
		template.Project, err = json.Marshal("models." + strings.TrimSuffix(project.models, ".models"))
	}
	if err != nil {
		return Template{}, ErrManifest
	}

	return template, nil
}

func (template Template) Digest(destination string, local bool) ([32]byte, error) {
	base, err := url.Parse(destination)
	if err != nil || len(destination) > 512 || base.Host == "" || base.User != nil || base.Fragment != "" || base.RawQuery != "" || (base.Scheme != "https" && base.Scheme != "http") {
		return [32]byte{}, ErrManifest
	}
	host := base.Hostname()
	if host == "" || strings.HasSuffix(base.Host, ":") {
		return [32]byte{}, ErrManifest
	}
	if _, err := netip.ParseAddr(host); err != nil {
		host, err = idna.Lookup.ToASCII(host)
		if err != nil {
			return [32]byte{}, ErrManifest
		}
		host = strings.ToLower(host)
	}
	port := base.Port()
	if port == "" {
		port = "443"
		if base.Scheme == "http" {
			port = "80"
		}
	}
	number, err := strconv.ParseUint(port, 10, 16)
	if err != nil || number == 0 || strconv.FormatUint(number, 10) != port {
		return [32]byte{}, ErrManifest
	}
	base.Host = net.JoinHostPort(host, port)
	if len(base.String()) > 512 {
		return [32]byte{}, ErrManifest
	}
	canonical, err := template.canonical(base.Path)
	if err != nil {
		return [32]byte{}, err
	}
	encoded, err := json.Marshal(struct {
		Template Template
		Base     string
		Local    bool
	}{canonical, base.String(), local})
	if err != nil {
		return [32]byte{}, ErrManifest
	}
	return sha256.Sum256(encoded), nil
}
