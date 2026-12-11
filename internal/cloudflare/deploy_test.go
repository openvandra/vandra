package cloudflare

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestDeployRedeployAndRemove(t *testing.T) {
	f, c := newFake(t)
	f.taken["vandra-"+fakeNetwork[:8]] = true
	ctx := context.Background()

	got, err := c.deploy(ctx, Options{Domain: "example", Network: fakeNetwork, Page: "https://pair.example.test/", Origins: []string{"https://app.example.test", "https://pair.example.test"}, Built: 1_800_000_000})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(f.subdomain, "vandra-"+fakeNetwork[:8]+"-") {
		t.Fatalf("subdomain %q after the derived name was taken", f.subdomain)
	}
	want := Deployment{URL: "wss://vandra-relay." + f.subdomain + ".workers.dev/", Account: fakeAccount, Script: DefaultScript, Version: version(c.module)}
	if got != want {
		t.Fatalf("deployment %+v, want %+v", got, want)
	}
	if !f.enabled[DefaultScript] {
		t.Fatal("workers.dev route not enabled")
	}
	first := f.uploads[0]
	if first.module != string(c.module) || first.contentType != "application/javascript+module" || first.filename != first.meta.MainModule {
		t.Fatalf("module part %q %q", first.contentType, first.filename)
	}
	if first.meta.CompatibilityDate != compatibilityDate || !slices.Equal(first.meta.Tags, []string{versionTag + got.Version, builtTag + "1800000000", servesTag + serving("https://pair.example.test/", "https://pair.example.test,https://app.example.test", fakeNetwork)}) {
		t.Fatalf("metadata %+v", first.meta)
	}
	vars := map[string]string{}
	var classes []string
	for _, b := range first.meta.Bindings {
		switch b.Type {
		case "plain_text":
			vars[b.Name] = *b.Text
		case "durable_object_namespace":
			classes = append(classes, b.ClassName)
		}
	}
	if vars[domainVar] != "example" || vars[pageVar] != "https://pair.example.test/" || vars[originsVar] != "https://pair.example.test,https://app.example.test" || vars[discoveryVar] != "on" || vars[sameNetworkVar] != "address" || vars[networksVar] != fakeNetwork || len(classes) != 2 {
		t.Fatalf("bindings %+v", first.meta.Bindings)
	}
	migration, _ := json.Marshal(first.meta.Migrations)
	if string(migration) != `{"new_sqlite_classes":["RelayNetwork","DiscoveryDirectoryObject"],"new_tag":"v3"}` {
		t.Fatalf("migrations %s", migration)
	}

	if w, err := c.inspect(ctx, fakeAccount, ""); err != nil || w != (Worker{Exists: true, Built: 1_800_000_000, Current: true, Healthy: true, serves: first.meta.Tags[2][len(servesTag):]}) {
		t.Fatalf("inspected %+v, %v right after deploy", w, err)
	}
	c.module = append(c.module, "// next release\n"...)
	f.setHealthy(false)
	if w, err := c.inspect(ctx, fakeAccount, DefaultScript); err != nil || w.Current || w.Healthy {
		t.Fatalf("inspected %+v, %v after the bundle changed and the Worker went down", w, err)
	}
	f.setHealthy(true)
	// Applying migration v3 again would fail; a redeploy sends none.
	if _, err := c.deploy(ctx, Options{Account: fakeAccount, Network: fakeNetwork}); err != nil {
		t.Fatal(err)
	}
	if m := f.uploads[1].meta.Migrations; m != nil {
		t.Fatalf("redeploy sent migrations %v", m)
	}
	if w, err := c.inspect(ctx, fakeAccount, DefaultScript); err != nil || !w.Current || w.Built != 0 {
		t.Fatalf("inspected %+v, %v after a redeploy without a stamp", w, err)
	}

	for range 2 {
		if err := c.remove(ctx, fakeAccount, DefaultScript); err != nil {
			t.Fatal(err)
		}
	}
	if w, err := c.inspect(ctx, fakeAccount, DefaultScript); err != nil || w.Exists {
		t.Fatalf("inspected %+v, %v after remove", w, err)
	}
}

func TestDeployRefusals(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(*fakeCloudflare, *client)
		check func(error) bool
		text  string
	}{
		{"bad token", func(_ *fakeCloudflare, c *client) { c.token = "wrong-" + fakeToken },
			func(err error) bool { return errors.Is(err, ErrBadToken) }, "Invalid API Token"},
		{"insufficient token", func(f *fakeCloudflare, _ *client) {
			f.fail["GET /accounts/"+fakeAccount+"/workers/subdomain"] = fakeError{http.StatusForbidden, 10000, "Authentication error"}
		}, func(err error) bool { return errors.Is(err, ErrPermission) }, "Authentication error"},
		{"several accounts", func(f *fakeCloudflare, _ *client) {
			f.accounts = append(f.accounts, Account{ID: strings.Repeat("ab", 16), Name: "Other"})
		}, func(err error) bool {
			var choice *AccountChoiceError
			return errors.As(err, &choice) && len(choice.Accounts) == 2
		}, "Example, Other"},
		{"no free subdomain", func(f *fakeCloudflare, _ *client) {
			f.fail["PUT /accounts/"+fakeAccount+"/workers/subdomain"] = fakeError{http.StatusConflict, codeSubdomainTaken, "subdomain unavailable"}
		}, func(err error) bool { return !errors.Is(err, ErrPermission) }, "no free workers.dev subdomain"},
		{"error echoing the token", func(f *fakeCloudflare, _ *client) {
			f.fail["PUT /accounts/"+fakeAccount+"/workers/scripts/"+DefaultScript] = fakeError{http.StatusBadRequest, 10021, "Uncaught Error near Bearer " + fakeToken}
		}, func(err error) bool { return !errors.Is(err, ErrBadToken) }, "Uncaught Error near Bearer [token]"},
		{"migrated elsewhere", func(f *fakeCloudflare, _ *client) {
			f.scripts[DefaultScript] = script{ID: DefaultScript, MigrationTag: "v2"}
		}, func(err error) bool { return err != nil }, `migration "v2"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, c := newFake(t)
			tc.setup(f, c)
			_, err := c.deploy(context.Background(), Options{Network: fakeNetwork})
			if err == nil || !tc.check(err) || !strings.Contains(err.Error(), tc.text) {
				t.Fatalf("error %v", err)
			}
			if strings.Contains(err.Error(), fakeToken) {
				t.Fatalf("token in error %q", err)
			}
			if len(f.uploads) != 0 {
				t.Fatal("uploaded anyway")
			}
		})
	}
}

func TestAccountsBeforeChoosing(t *testing.T) {
	f, c := newFake(t)
	f.accounts = append(f.accounts, Account{ID: strings.Repeat("ab", 16), Name: "Other"})
	got, err := c.reachable(context.Background())
	if err != nil || len(got) != 2 || got[1].Name != "Other" {
		t.Fatalf("accounts %v, %v", got, err)
	}
	c.token = "wrong-" + fakeToken
	if _, err := c.reachable(context.Background()); !errors.Is(err, ErrBadToken) {
		t.Fatalf("bad token: %v", err)
	}
}

func TestDeployHealthNeverComesUp(t *testing.T) {
	f, c := newFake(t)
	f.setHealthy(false)
	c.healthWait = 50 * time.Millisecond
	if _, err := c.deploy(context.Background(), Options{Network: fakeNetwork}); !errors.Is(err, ErrUnhealthy) || !errors.Is(err, ErrHealthResponse) {
		t.Fatalf("error %v", err)
	}

	c.healthWait = time.Minute
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(50*time.Millisecond, cancel)
	start := time.Now()
	if _, err := c.deploy(ctx, Options{Network: fakeNetwork}); !errors.Is(err, context.Canceled) || time.Since(start) > 5*time.Second {
		t.Fatalf("error %v after %v", err, time.Since(start))
	}
}

func TestDeployingTheSameWorkerAgainLeavesItRunning(t *testing.T) {
	f, c := newFake(t)
	ctx := context.Background()
	opts := Options{Network: fakeNetwork, Page: "https://pair.example.test/", Zone: fakeZone, Host: "relay.example.test"}
	for range 2 {
		if _, err := c.deploy(ctx, opts); err != nil {
			t.Fatal(err)
		}
	}
	if len(f.uploads) != 1 || f.hosts["relay.example.test"] != DefaultScript {
		t.Fatalf("%d uploads, hosts %v", len(f.uploads), f.hosts)
	}
	opts.Page = "https://other.example.test/"
	if _, err := c.deploy(ctx, opts); err != nil {
		t.Fatal(err)
	}
	if len(f.uploads) != 2 {
		t.Fatalf("%d uploads after the page changed", len(f.uploads))
	}
}

// A Worker the released Node deployed is moved onto this one's classes in
// place: its owner need not remove it first.
func TestDeployUpgradesTheReleasedWorker(t *testing.T) {
	f, c := newFake(t)
	f.scripts[DefaultScript] = script{ID: DefaultScript, MigrationTag: releasedTag}
	if _, err := c.deploy(context.Background(), Options{Network: fakeNetwork}); err != nil {
		t.Fatal(err)
	}
	migration, _ := json.Marshal(f.uploads[0].meta.Migrations)
	if string(migration) != `{"deleted_classes":["RelayDirectoryObject"],"new_sqlite_classes":["DiscoveryDirectoryObject"],"new_tag":"v3","old_tag":"v1"}` {
		t.Fatalf("migrations %s", migration)
	}
	if f.scripts[DefaultScript].MigrationTag != migrationTag {
		t.Fatalf("left at migration %q", f.scripts[DefaultScript].MigrationTag)
	}
}

// Another Network let in, or let out again, reaches the Worker: a change
// uploads it again and an inspection tells it no longer serves what it did.
func TestDeployServesOtherNetworks(t *testing.T) {
	f, c := newFake(t)
	ctx := context.Background()
	other := strings.Repeat("ab", 32)
	opts := Options{Network: fakeNetwork, Others: []string{other}}
	if _, err := c.deploy(ctx, opts); err != nil {
		t.Fatal(err)
	}
	for _, b := range f.uploads[0].meta.Bindings {
		if b.Name == networksVar && *b.Text != fakeNetwork+","+other {
			t.Fatalf("NETWORKS %q", *b.Text)
		}
	}
	w, err := c.inspect(ctx, fakeAccount, "")
	if err != nil || !w.Serves(opts) || w.Serves(Options{Network: fakeNetwork}) {
		t.Fatalf("inspected %+v, %v", w, err)
	}
	opts.Others = nil
	if _, err := c.deploy(ctx, opts); err != nil || len(f.uploads) != 2 {
		t.Fatalf("%d uploads, %v after letting the other Network out", len(f.uploads), err)
	}

	var many []string
	for i := range MaxOthers + 1 {
		many = append(many, fmt.Sprintf("%064x", i+1))
	}
	for _, others := range [][]string{{fakeNetwork}, {other, other}, {"AB" + other[2:]}, many} {
		if _, err := c.deploy(ctx, Options{Network: fakeNetwork, Others: others}); err == nil {
			t.Fatalf("deployed serving %q too", others)
		}
	}
}
