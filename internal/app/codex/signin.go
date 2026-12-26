package codex

import (
	"context"
	"errors"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/app/internal/agentops"
)

const (
	// maxLoginLine bounds a line of the login's output looked at; the rest
	// of a longer one is dropped.
	maxLoginLine = 4 << 10
	// codeLife is how long Codex says a device code works, when it does
	// not say.
	codeLife = 15 * time.Minute
)

// errCodeExpired ends a login whose code no longer works.
var errCodeExpired = errors.New("the device code expired")

var (
	loginURL     = regexp.MustCompile(`https://[^\s"'<>]+`)
	loginCode    = regexp.MustCompile(`^[A-Z0-9]{3,12}(-[A-Z0-9]{3,12})+$`)
	loginExpires = regexp.MustCompile(`expires in (\d{1,3}) minutes`)
)

// SignIn signs Codex in by ChatGPT's device code flow, as "codex login
// --device-auth" runs it: from what that prints it takes the page and the
// one-time code alone.
func (a *Agent) SignIn(ctx context.Context, challenge func(app.SignInChallenge) error) (bool, string, error) {
	parent := ctx
	ctx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	// The login ends when its code does, once that is known, and at the
	// latest after codeLife.
	expire := time.AfterFunc(codeLife, func() { stop(errCodeExpired) })
	defer expire.Stop()
	p := &loginParser{started: time.Now(), challenge: challenge, stop: func() { stop(nil) }, expire: expire}
	env := append(a.env(), "NO_COLOR=1")
	err := agentops.Run(ctx, agentops.Spec{Argv: []string{a.Command, "login", "--device-auth"}, Env: env, Dir: os.TempDir()}, p)
	if p.err != nil {
		return false, "", p.err
	}
	var f *agentops.Failure
	switch {
	case err == nil:
		return true, "", nil
	case parent.Err() == nil && errors.Is(context.Cause(ctx), errCodeExpired):
		return false, "the code expired before it was entered", nil
	case errors.As(err, &f) && f.Code == "canceled":
		return false, "the sign-in was stopped", nil
	case errors.As(err, &f) && f.Code == "timeout":
		return false, "the code expired before it was entered", nil
	case !p.sent:
		return false, "Codex gave no code to sign in with", nil
	}
	return false, "the sign-in did not finish", nil
}

// loginParser reads the output of Codex's device login a line at a time,
// keeping nothing of it, and sends the page and code once it has both.
type loginParser struct {
	started   time.Time
	challenge func(app.SignInChallenge) error
	// stop ends the login, as when the code cannot be passed on; expire
	// ends it when its code does.
	stop   func()
	expire *time.Timer

	mu       sync.Mutex
	line     []byte
	url      string
	expires  time.Time
	wantCode bool
	sent     bool
	err      error
}

func (p *loginParser) Write(b []byte) (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, c := range b {
		if c != '\n' {
			if len(p.line) < maxLoginLine {
				p.line = append(p.line, c)
			}
			continue
		}
		p.look(strings.TrimSpace(string(p.line)))
		p.line = p.line[:0]
	}
	return len(b), nil
}

// look takes what it needs of one line.
func (p *loginParser) look(line string) {
	if p.sent || line == "" {
		return
	}
	if m := loginExpires.FindStringSubmatch(line); m != nil {
		n, _ := strconv.Atoi(m[1])
		p.expires = p.started.Add(time.Duration(n) * time.Minute)
	}
	if strings.Contains(strings.ToLower(line), "one-time code") {
		p.wantCode = true
		if fields := strings.Fields(line); len(fields) > 0 && loginCode.MatchString(fields[len(fields)-1]) {
			p.send(fields[len(fields)-1])
		}
		return
	}
	if p.url == "" {
		if u := loginURL.FindString(line); u != "" && vendorPage(u) {
			p.url = u
		}
		return
	}
	if p.wantCode && loginCode.MatchString(line) {
		p.send(line)
	}
}

func (p *loginParser) send(code string) {
	if p.url == "" {
		return
	}
	expires := p.expires
	if expires.IsZero() || expires.After(p.started.Add(codeLife)) {
		expires = p.started.Add(codeLife)
	}
	if p.expire != nil {
		p.expire.Reset(time.Until(expires))
	}
	p.sent = true
	if p.err = p.challenge(app.SignInChallenge{URL: p.url, Code: code, Expires: expires}); p.err != nil {
		p.stop()
	}
}

// vendorPage says u is a page of OpenAI's own, over https.
func vendorPage(u string) bool {
	parsed, err := url.Parse(u)
	if err != nil || parsed.Scheme != "https" {
		return false
	}
	host := strings.ToLower(parsed.Hostname())
	for _, d := range []string{"openai.com", "chatgpt.com"} {
		if host == d || strings.HasSuffix(host, "."+d) {
			return true
		}
	}
	return false
}
