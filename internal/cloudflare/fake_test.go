package cloudflare

import (
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	fakeToken   = "fake-token-0123456789abcdef"
	fakeAccount = "0123456789abcdef0123456789abcdef"
	fakeNetwork = "a1b2c3d4e5f60718"
	fakeZone    = "fedcba9876543210fedcba9876543210"
)

type upload struct {
	meta        metadata
	module      string
	contentType string
	filename    string
}

// fakeCloudflare serves the parts of the Cloudflare API that a deploy uses,
// rejecting requests of the wrong shape, and the deployed Worker's health
// check.
type fakeCloudflare struct {
	t *testing.T

	mu        sync.Mutex
	accounts  []Account
	subdomain string
	taken     map[string]bool
	scripts   map[string]script
	enabled   map[string]bool
	uploads   []upload
	healthy   bool
	zones     []Zone
	// deployments are the scripts, to the deployment each was uploaded as.
	deployments map[string]string
	// hosts are the Worker's own hosts, to the script answering there;
	// hostsCut, hosts this machine cannot reach; hostAnswers, if set, the
	// deployment answering at them instead, as a Worker as it was.
	hosts       map[string]string
	hostsCut    bool
	hostAnswers string
	// workersDevCut drops requests to workers.dev, which never answers.
	workersDevCut bool
	// fail answers the matching "METHOD path" with an error.
	fail map[string]fakeError
}

type fakeError struct {
	status  int
	code    int
	message string
}

func newFake(t *testing.T) (*fakeCloudflare, *client) {
	f := &fakeCloudflare{
		t:           t,
		accounts:    []Account{{ID: fakeAccount, Name: "Example"}},
		taken:       map[string]bool{},
		scripts:     map[string]script{},
		enabled:     map[string]bool{},
		zones:       []Zone{{ID: fakeZone, Name: "example.test"}},
		hosts:       map[string]string{},
		deployments: map[string]string{},
		healthy:     true,
		fail:        map[string]fakeError{},
	}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	c := newClient(fakeToken)
	c.api = srv.URL + "/client/v4"
	c.http = srv.Client()
	c.health = srv.Client()
	c.module = []byte("export default { fetch() { return new Response('ok') } }\n")
	c.healthURL = func(script, subdomain string) string {
		return srv.URL + "/health/" + script + "." + subdomain
	}
	c.hostURL = func(host string) string { return srv.URL + "/host/" + host }
	c.healthPeriod = 5 * time.Millisecond
	c.healthWait = 5 * time.Second
	c.hostWait = 5 * time.Second
	c.inspectWait = 5 * time.Second
	return f, c
}

// setHealthy says whether the Worker runs, under the lock its requests
// take: a deploy may still be probing.
func (f *fakeCloudflare) setHealthy(healthy bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.healthy = healthy
}

// dropped tells whether r goes to a workers.dev this machine cannot reach.
func (f *fakeCloudflare) dropped(r *http.Request) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.workersDevCut && strings.HasPrefix(r.URL.Path, "/health/")
}

func (f *fakeCloudflare) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if f.dropped(r) {
		<-r.Context().Done()
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if at, ok := strings.CutPrefix(r.URL.Path, "/health/"); ok {
		name, _, _ := strings.Cut(at, ".")
		if f.healthy {
			_, _ = fmt.Fprintf(w, `{"ok":true,"deployment":%q}`, f.deployments[name])
		} else {
			http.Error(w, "not yet", http.StatusServiceUnavailable)
		}
		return
	}
	if host, ok := strings.CutPrefix(r.URL.Path, "/host/"); ok {
		name, bound := f.hosts[host]
		answers := f.deployments[name]
		if f.hostAnswers != "" {
			answers = f.hostAnswers
		}
		if bound && f.healthy && !f.hostsCut {
			_, _ = fmt.Fprintf(w, `{"ok":true,"deployment":%q}`, answers)
		} else {
			http.NotFound(w, r)
		}
		return
	}
	if r.Header.Get("Authorization") != "Bearer "+fakeToken {
		f.reply(w, fakeError{http.StatusBadRequest, 1000, "Invalid API Token"}, nil)
		return
	}
	if strings.Contains(r.URL.String(), fakeToken) {
		f.t.Errorf("token in URL %s", r.URL)
	}
	path := strings.TrimPrefix(r.URL.Path, "/client/v4")
	if e, ok := f.fail[r.Method+" "+path]; ok {
		f.reply(w, e, nil)
		return
	}
	scripts := "/accounts/" + fakeAccount + "/workers/scripts"
	switch route := r.Method + " " + path; {
	case route == "GET /user/tokens/verify":
		f.reply(w, fakeError{}, map[string]string{"id": "t", "status": "active"})
	case route == "GET /accounts":
		f.reply(w, fakeError{}, f.accounts)
	case route == "GET /accounts/"+fakeAccount+"/workers/subdomain":
		if f.subdomain == "" {
			f.reply(w, fakeError{http.StatusNotFound, 10007, "workers.dev subdomain not found"}, nil)
			return
		}
		f.reply(w, fakeError{}, map[string]string{"subdomain": f.subdomain})
	case route == "PUT /accounts/"+fakeAccount+"/workers/subdomain":
		var body struct{ Subdomain string }
		f.decodeJSON(r, &body)
		if f.taken[body.Subdomain] {
			f.reply(w, fakeError{http.StatusConflict, 10031, "subdomain unavailable"}, nil)
			return
		}
		f.subdomain = body.Subdomain
		f.reply(w, fakeError{}, map[string]string{"subdomain": f.subdomain})
	case route == "GET /zones":
		q := r.URL.Query()
		if q.Get("account.id") != fakeAccount || q.Get("status") != "active" {
			f.t.Errorf("zones asked %s", r.URL.RawQuery)
		}
		f.reply(w, fakeError{}, f.zones)
	case route == "GET /accounts/"+fakeAccount+"/workers/domains":
		type domain struct {
			Hostname string `json:"hostname"`
			Service  string `json:"service"`
		}
		list := []domain{}
		for h, s := range f.hosts {
			if s == r.URL.Query().Get("service") {
				list = append(list, domain{h, s})
			}
		}
		f.reply(w, fakeError{}, list)
	case route == "PUT /accounts/"+fakeAccount+"/workers/domains":
		var body struct {
			Hostname    string `json:"hostname"`
			Service     string `json:"service"`
			ZoneID      string `json:"zone_id"`
			Environment string `json:"environment"`
		}
		f.decodeJSON(r, &body)
		zone := slices.IndexFunc(f.zones, func(z Zone) bool { return z.ID == body.ZoneID })
		if _, ok := f.scripts[body.Service]; !ok || zone < 0 || body.Environment != "production" || !strings.HasSuffix(body.Hostname, "."+f.zones[zone].Name) {
			f.reply(w, fakeError{http.StatusBadRequest, 100116, "bad domain request"}, nil)
			return
		}
		f.hosts[body.Hostname] = body.Service
		f.reply(w, fakeError{}, map[string]string{"hostname": body.Hostname, "service": body.Service})
	case route == "GET "+scripts:
		list := []script{}
		for _, s := range f.scripts {
			list = append(list, s)
		}
		f.reply(w, fakeError{}, list)
	case strings.HasPrefix(route, "PUT "+scripts+"/"):
		f.upload(w, r, strings.TrimPrefix(path, scripts+"/"))
	case strings.HasPrefix(route, "POST "+scripts+"/") && strings.HasSuffix(path, "/subdomain"):
		name := strings.TrimSuffix(strings.TrimPrefix(path, scripts+"/"), "/subdomain")
		var body struct {
			Enabled *bool `json:"enabled"`
		}
		f.decodeJSON(r, &body)
		if _, ok := f.scripts[name]; !ok || body.Enabled == nil || !*body.Enabled {
			f.reply(w, fakeError{http.StatusBadRequest, 10021, "bad subdomain request"}, nil)
			return
		}
		f.enabled[name] = true
		f.reply(w, fakeError{}, map[string]bool{"enabled": true, "previews_enabled": false})
	case strings.HasPrefix(route, "DELETE "+scripts+"/"):
		name := strings.TrimPrefix(path, scripts+"/")
		if r.URL.Query().Get("force") != "true" {
			f.t.Errorf("delete without force: %s", r.URL)
		}
		if _, ok := f.scripts[name]; !ok {
			f.reply(w, fakeError{http.StatusNotFound, 10007, "This Worker does not exist on your account."}, nil)
			return
		}
		delete(f.scripts, name)
		f.reply(w, fakeError{}, nil)
	default:
		f.t.Errorf("unexpected request %s", route)
		f.reply(w, fakeError{http.StatusNotFound, 7003, "No route for that URI"}, nil)
	}
}

func (f *fakeCloudflare) upload(w http.ResponseWriter, r *http.Request, name string) {
	mediaType, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "multipart/form-data" {
		f.t.Errorf("upload Content-Type %q", r.Header.Get("Content-Type"))
		return
	}
	var up upload
	form := multipart.NewReader(r.Body, params["boundary"])
	for {
		part, err := form.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			f.t.Errorf("upload: %v", err)
			return
		}
		raw, _ := io.ReadAll(part)
		switch part.FormName() {
		case "metadata":
			if err := json.Unmarshal(raw, &up.meta); err != nil {
				f.t.Errorf("metadata: %v", err)
			}
		case up.meta.MainModule:
			up.module, up.contentType, up.filename = string(raw), part.Header.Get("Content-Type"), part.FileName()
		default:
			f.t.Errorf("unexpected part %q", part.FormName())
		}
	}
	current := f.scripts[name].MigrationTag
	if m, ok := up.meta.Migrations.(map[string]any); ok {
		if old, _ := m["old_tag"].(string); old != current {
			f.reply(w, fakeError{http.StatusBadRequest, 10079, "migration tag precondition failed"}, nil)
			return
		}
		current, _ = m["new_tag"].(string)
	} else if current == "" {
		f.reply(w, fakeError{http.StatusBadRequest, 10061, "Cannot create binding for class that is not exported by the script or has no migration"}, nil)
		return
	}
	f.uploads = append(f.uploads, up)
	for _, b := range up.meta.Bindings {
		if b.Name == deploymentVar && b.Text != nil {
			f.deployments[name] = *b.Text
		}
	}
	f.scripts[name] = script{ID: name, MigrationTag: current, Tags: up.meta.Tags}
	f.reply(w, fakeError{}, map[string]string{"id": name})
}

func (f *fakeCloudflare) decodeJSON(r *http.Request, v any) {
	if r.Header.Get("Content-Type") != "application/json" {
		f.t.Errorf("%s %s Content-Type %q", r.Method, r.URL.Path, r.Header.Get("Content-Type"))
	}
	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		f.t.Errorf("%s %s: %v", r.Method, r.URL.Path, err)
	}
}

func (f *fakeCloudflare) reply(w http.ResponseWriter, e fakeError, result any) {
	w.Header().Set("Content-Type", "application/json")
	if e.status != 0 {
		w.WriteHeader(e.status)
		_, _ = fmt.Fprintf(w, `{"success":false,"errors":[{"code":%d,"message":%q}],"messages":[],"result":null}`, e.code, e.message)
		return
	}
	raw, _ := json.Marshal(result)
	_, _ = fmt.Fprintf(w, `{"success":true,"errors":[],"messages":[],"result":%s}`, raw)
}
