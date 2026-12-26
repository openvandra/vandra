package node

import (
	"context"
	"errors"
	"fmt"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/cloudflare"
)

// cloudflareDeployer deploys the Worker this build carries through the
// Cloudflare API.
type cloudflareDeployer struct{}

var _ app.Cloudflare = cloudflareDeployer{}

func (cloudflareDeployer) Available() bool { return cloudflare.Embedded() }

func (cloudflareDeployer) TokenURL() string { return cloudflare.TokenURL("Vandra relay") }

func (cloudflareDeployer) Accounts(ctx context.Context, token string) ([]app.CloudflareAccount, error) {
	accounts, err := cloudflare.Accounts(ctx, token)
	if err != nil {
		return nil, cloudflareError(err)
	}
	out := make([]app.CloudflareAccount, len(accounts))
	for i, a := range accounts {
		out[i] = app.CloudflareAccount{ID: a.ID, Name: a.Name}
	}
	return out, nil
}

func (cloudflareDeployer) Zones(ctx context.Context, token, account string) ([]app.CloudflareZone, error) {
	zones, err := cloudflare.Zones(ctx, token, account)
	if err != nil {
		return nil, cloudflareError(err)
	}
	out := make([]app.CloudflareZone, len(zones))
	for i, z := range zones {
		out[i] = app.CloudflareZone{ID: z.ID, Name: z.Name}
	}
	return out, nil
}

// workerOptions are what the Worker serves: networks, this Network's
// first, and the web app's lookups.
func workerOptions(networks []string) cloudflare.Options {
	return cloudflare.Options{Domain: app.Domain.String(), Network: networks[0], Others: networks[1:], Origins: []string{app.WebApp}}
}

func (cloudflareDeployer) Deploy(ctx context.Context, token string, at app.CloudflareTarget, networks []string, built int64, progress func(app.CloudflareStage)) (app.CloudflareDeployment, error) {
	stages := map[cloudflare.Stage]app.CloudflareStage{
		cloudflare.StageChecking:  app.CloudflareChecking,
		cloudflare.StageUploading: app.CloudflareUploading,
		cloudflare.StageRouting:   app.CloudflareRouting,
		cloudflare.StageAnswering: app.CloudflareAnswering,
	}
	opts := workerOptions(networks)
	opts.Account, opts.Script, opts.Built, opts.Zone, opts.Host = at.Account, at.Script, built, at.Zone, at.Host
	opts.Progress = func(s cloudflare.Stage) { progress(stages[s]) }
	d, err := cloudflare.Deploy(ctx, token, opts)
	if err != nil {
		return app.CloudflareDeployment{}, cloudflareError(err)
	}
	return app.CloudflareDeployment{URL: d.URL, Account: d.Account, Script: d.Script, Unreached: d.Unreached}, nil
}

func (cloudflareDeployer) Inspect(ctx context.Context, token, account, script string, networks []string) (app.CloudflareWorker, error) {
	w, err := cloudflare.Inspect(ctx, token, account, script)
	if err != nil {
		return app.CloudflareWorker{}, cloudflareError(err)
	}
	return app.CloudflareWorker{Exists: w.Exists, Current: w.Current, Serving: w.Serves(workerOptions(networks)), Healthy: w.Healthy, Built: w.Built}, nil
}

func (cloudflareDeployer) Remove(ctx context.Context, token, account, script string) error {
	return cloudflareError(cloudflare.Remove(ctx, token, account, script))
}

func (cloudflareDeployer) WorkersDevMisdirected(ctx context.Context) bool {
	return cloudflare.WorkersDevMisdirected(ctx)
}

// cloudflareError gives the app the kind of a failure it can show.
func cloudflareError(err error) error {
	for _, kind := range []struct{ from, to error }{
		{cloudflare.ErrBadToken, app.ErrCloudflareToken},
		{cloudflare.ErrPermission, app.ErrCloudflarePermission},
		{cloudflare.ErrNoAccount, app.ErrCloudflareNoAccount},
		{cloudflare.ErrHealthDeployment, app.ErrCloudflareHealthDeployment},
		{cloudflare.ErrHealthResponse, app.ErrCloudflareHealthResponse},
		{cloudflare.ErrUnhealthy, app.ErrCloudflareUnhealthy},
		{cloudflare.ErrHostname, app.ErrCloudflareHost},
	} {
		if errors.Is(err, kind.from) {
			// A health check's failure keeps what it says: where and why.
			if errors.Is(kind.to, app.ErrCloudflareUnhealthy) {
				return fmt.Errorf("%w: %w", kind.to, err)
			}
			return kind.to
		}
	}
	return err
}
