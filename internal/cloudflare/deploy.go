package cloudflare

import (
	"context"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"
)

// Options say where the Worker goes and which Networks it serves.
type Options struct {
	// Domain is the signature namespace of the Networks served.
	Domain string
	// Account is the account id; empty if the token reaches only one.
	Account string
	// Network is the hex id of the Network the Worker serves, and Others
	// those of the other Networks it serves too, at most MaxOthers.
	Network string
	Others  []string
	// Page is the http or https URL of the pairing page; empty for none.
	Page string
	// Origins are the scheme://host[:port] of other pages that may look up
	// Nodes at the Worker, besides the page's.
	Origins []string
	// Script is the Worker's name; empty for DefaultScript.
	Script string
	// Built is the build stamp of the Node uploading, recorded on the
	// script so that Nodes can tell an older upload from a newer one.
	Built int64
	// Host, if set, is a host in the account's zone whose id is Zone, where
	// the Worker answers besides workers.dev, and which Nodes dial.
	Zone, Host string
	// Progress, if set, is told each stage the deploy reaches.
	Progress func(Stage)
}

// Stage is how far a deploy has got.
type Stage int

const (
	// StageChecking checks the token, the account and its workers.dev
	// subdomain.
	StageChecking Stage = iota + 1
	StageUploading
	// StageRouting serves the Worker on workers.dev and at its host.
	StageRouting
	// StageAnswering waits for the Worker to answer.
	StageAnswering
)

func (o Options) reached(s Stage) {
	if o.Progress != nil {
		o.Progress(s)
	}
}

// Deployment is a Worker that answers its health check.
type Deployment struct {
	// URL is the relay URL a Node dials: wss://<host>/ with a Host, else
	// wss://<script>.<subdomain>.workers.dev/.
	URL     string
	Account string
	Script  string
	// Version is the Version of the Worker uploaded.
	Version string
	// Unreached is a Worker that runs but that this machine did not reach
	// at its Host in time: Cloudflare may still be issuing the host's
	// certificate, or something here, as a proxy, keeps it from the host.
	Unreached bool
}

var networkID = regexp.MustCompile(`^[0-9a-f]+$`)

// Deploy uploads the embedded Worker into the token's account, or over the
// one already there, serves it on workers.dev and waits until it answers.
func Deploy(ctx context.Context, token string, opts Options) (Deployment, error) {
	return newClient(token).deploy(ctx, opts)
}

func (c *client) deploy(ctx context.Context, opts Options) (Deployment, error) {
	if len(c.module) == 0 {
		return Deployment{}, ErrNoBundle
	}
	if opts.Script == "" {
		opts.Script = DefaultScript
	}
	if err := validate(opts); err != nil {
		return Deployment{}, err
	}
	opts.reached(StageChecking)
	if err := c.verify(ctx); err != nil {
		return Deployment{}, err
	}
	account, err := c.account(ctx, opts.Account)
	if err != nil {
		return Deployment{}, err
	}
	subdomain, err := c.subdomain(ctx, account, opts.Network)
	if err != nil {
		return Deployment{}, err
	}
	existing, _, err := c.script(ctx, account, opts.Script)
	if err != nil {
		return Deployment{}, err
	}
	// Deployed again as it is, as when a deploy is tried again, it is left
	// running.
	opts.reached(StageUploading)
	origins := opts.origins()
	networks := opts.networks()
	want := deployment(version(c.module), opts.Script, serving(opts.Page, origins, networks))
	if !existing.same(c.module, opts.Page, origins, networks) {
		if err := c.upload(ctx, account, opts.Script, existing.MigrationTag, opts.Page, origins, networks, opts.Built, opts.Domain); err != nil {
			return Deployment{}, err
		}
	}
	opts.reached(StageRouting)
	if err := c.enableWorkersDev(ctx, account, opts.Script); err != nil {
		return Deployment{}, err
	}
	relay := workersDevURL("wss", "/")(opts.Script, subdomain)
	if opts.Host != "" {
		if err := c.bindHost(ctx, account, opts.Script, opts.Zone, opts.Host); err != nil {
			return Deployment{}, err
		}
		relay = "wss://" + opts.Host + "/"
	}
	// The Worker runs if it answers, as this deployment, at workers.dev or
	// at its own host: some networks block workers.dev, a host just bound
	// may wait for its certificate, and a host's routing may still reach
	// the Worker as it was. Answering only at workers.dev, it is then given
	// a while to answer at its host, where devices dial it.
	opts.reached(StageAnswering)
	urls := []string{c.healthURL(opts.Script, subdomain)}
	if opts.Host != "" {
		urls = append(urls, c.hostURL(opts.Host))
	}
	answered, err := c.awaitHealthy(ctx, c.healthWait, want, urls...)
	if err != nil {
		return Deployment{}, err
	}
	unreached := false
	if opts.Host != "" && answered == urls[0] {
		_, err := c.awaitHealthy(ctx, c.hostWait, want, urls[1])
		if ctx.Err() != nil {
			return Deployment{}, ctx.Err()
		}
		unreached = err != nil
	}
	return Deployment{
		Unreached: unreached,
		URL:       relay,
		Account:   account,
		Script:    opts.Script,
		Version:   version(c.module),
	}, nil
}

func validate(opts Options) error {
	if !scriptName.MatchString(opts.Script) {
		return fmt.Errorf("cloudflare: script name %q is not a lowercase host label", opts.Script)
	}
	if opts.Built < 0 {
		return fmt.Errorf("cloudflare: build stamp %d is negative", opts.Built)
	}
	if !networkID.MatchString(opts.Network) {
		return fmt.Errorf("cloudflare: Network id %q is not lowercase hex", opts.Network)
	}
	if len(opts.Others) > MaxOthers {
		return fmt.Errorf("cloudflare: at most %d other Networks", MaxOthers)
	}
	for i, n := range opts.Others {
		if !networkID.MatchString(n) || n == opts.Network || slices.Contains(opts.Others[:i], n) {
			return fmt.Errorf("cloudflare: other Network id %q is not lowercase hex, or not distinct", n)
		}
	}
	if opts.Host != "" && (!zoneID.MatchString(opts.Zone) || !validHost(opts.Host)) {
		return fmt.Errorf("cloudflare: host %q or zone %q is malformed", opts.Host, opts.Zone)
	}
	if opts.Page != "" {
		u, err := url.Parse(opts.Page)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return fmt.Errorf("cloudflare: page %q is not an http or https URL", opts.Page)
		}
	}
	if len(opts.Origins) > maxOrigins-1 {
		return fmt.Errorf("cloudflare: at most %d origins", maxOrigins-1)
	}
	for _, o := range opts.Origins {
		if u, err := url.Parse(o); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.Scheme+"://"+u.Host != o {
			return fmt.Errorf("cloudflare: origin %q is not an http or https scheme://host[:port]", o)
		}
	}
	return nil
}

// MaxOthers bounds the Networks a Worker serves besides its own.
const MaxOthers = 32

// networks are the Networks the Worker serves, as its NETWORKS takes them:
// its own, then the others. validate has checked them.
func (opts Options) networks() string {
	return strings.Join(append([]string{opts.Network}, opts.Others...), ",")
}

// maxOrigins bounds the origins the Worker's discovery takes.
const maxOrigins = 16

// origins are the pages that may look up Nodes at the Worker, as its
// DISCOVERY_ORIGINS takes them: the page's origin, then the others, each
// once, joined by commas. validate has checked them.
func (opts Options) origins() string {
	var all []string
	if opts.Page != "" {
		u, _ := url.Parse(opts.Page)
		all = append(all, u.Scheme+"://"+u.Host)
	}
	for _, o := range opts.Origins {
		if !slices.Contains(all, o) {
			all = append(all, o)
		}
	}
	return strings.Join(all, ",")
}

// Remove deletes the script and with it its Durable Objects. A script
// already gone is not an error.
func Remove(ctx context.Context, token, account, script string) error {
	return newClient(token).remove(ctx, account, script)
}

func (c *client) remove(ctx context.Context, account, script string) error {
	if !accountID.MatchString(account) || !scriptName.MatchString(script) {
		return fmt.Errorf("cloudflare: account %q or script %q is malformed", account, script)
	}
	err := c.call(ctx, "DELETE", "/accounts/"+account+"/workers/scripts/"+script+"?force=true", "", nil, nil)
	if notFound(err) {
		return nil
	}
	return err
}
