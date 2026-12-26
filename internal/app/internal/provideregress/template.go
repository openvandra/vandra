package provideregress

import (
	"crypto/sha256"
	"encoding/json"
	"net/url"
	"regexp"
	"strings"
	"sync"

	"github.com/Bowl42/modelwire/dialect"
	_ "github.com/Bowl42/modelwire/dialect/all"
	"github.com/openvandra/vandra/internal/provider"
)

var atom = regexp.MustCompile(`^[A-Za-z0-9._~-]{1,128}$`)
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

type approved struct {
	template provider.Template
	project  projection
	digest   [32]byte
}

func (dest Destination) Digest(template provider.Template) ([32]byte, error) {
	item, err := dest.approve(template)
	return item.digest, err
}

func (dest Destination) approve(template provider.Template) (approved, error) {
	if dest.base.Host == "" || !atom.MatchString(template.ID) || (template.Purpose != "models" && template.Purpose != "status") || (template.Method != "" && template.Method != "GET") || len(template.Query) > 4 || len(template.Path) > 512 || !strings.HasPrefix(template.Path, "/") || generates(dest.base.Path+template.Path) {
		return approved{}, ErrDenied
	}
	count := 0
	for _, segment := range strings.Split(template.Path[1:], "/") {
		if strings.HasPrefix(segment, "{") && strings.HasSuffix(segment, "}") {
			count++
			segment = segment[1 : len(segment)-1]
		}
		if count > 4 || !atom.MatchString(segment) || segment == "." || segment == ".." {
			return approved{}, ErrDenied
		}
	}
	keys := map[string]bool{}
	for _, key := range template.Query {
		if !atom.MatchString(key) || keys[key] {
			return approved{}, ErrDenied
		}
		keys[key] = true
	}
	project, err := parseProjection(template.Project)
	if err != nil {
		return approved{}, ErrDenied
	}
	if project.Fields != nil {
		template.Project, err = json.Marshal(project)
	} else {
		template.Project, err = json.Marshal("models." + strings.TrimSuffix(project.models, ".models"))
	}
	if err != nil {
		return approved{}, ErrDenied
	}
	encoded, err := json.Marshal(struct {
		Template provider.Template
		Base     string
		Local    bool
	}{template, dest.base.String(), dest.local})
	if err != nil {
		return approved{}, ErrDenied
	}
	template.Query = append([]string(nil), template.Query...)
	return approved{template, project, sha256.Sum256(encoded)}, nil
}

func (dest Destination) expand(template provider.Template, vars map[string]string) (string, error) {
	if len(vars) > 4 {
		return "", ErrDenied
	}
	path := template.Path
	query := url.Values{}
	for key, value := range vars {
		if !atom.MatchString(key) || !atom.MatchString(value) || value == "." || value == ".." {
			return "", ErrDenied
		}
		placeholder := "{" + key + "}"
		used := strings.Contains(path, placeholder)
		path = strings.ReplaceAll(path, placeholder, value)
		for _, listed := range template.Query {
			if listed == key {
				query.Set(key, value)
				used = true
			}
		}
		if !used {
			return "", ErrDenied
		}
	}
	if strings.Contains(path, "{") || generates(dest.base.Path+path) {
		return "", ErrDenied
	}
	target := dest.base
	target.Path += path
	target.RawQuery = query.Encode()
	return target.String(), nil
}
