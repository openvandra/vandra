package cloudflare

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"
)

// The upload repeats what wrangler.jsonc configures; a Worker deployed from
// here must not drift from one deployed with wrangler.
func TestWorkerMatchesWranglerConfig(t *testing.T) {
	raw, err := os.ReadFile("../../apps/relay-worker/wrangler.jsonc")
	if err != nil {
		t.Fatal(err)
	}
	var lines []string
	for _, line := range strings.Split(string(raw), "\n") {
		if !strings.HasPrefix(strings.TrimSpace(line), "//") {
			lines = append(lines, line)
		}
	}
	var config struct {
		Name              string            `json:"name"`
		CompatibilityDate string            `json:"compatibility_date"`
		WorkersDev        bool              `json:"workers_dev"`
		Vars              map[string]string `json:"vars"`
		DurableObjects    struct {
			Bindings []struct {
				Name      string `json:"name"`
				ClassName string `json:"class_name"`
			} `json:"bindings"`
		} `json:"durable_objects"`
		Migrations []struct {
			Tag              string   `json:"tag"`
			NewSqliteClasses []string `json:"new_sqlite_classes"`
		} `json:"migrations"`
	}
	if err := json.Unmarshal([]byte(strings.Join(lines, "\n")), &config); err != nil {
		t.Fatal(err)
	}
	if config.Name != DefaultScript || config.CompatibilityDate != compatibilityDate || !config.WorkersDev {
		t.Errorf("name %q, compatibility date %q, workers_dev %v", config.Name, config.CompatibilityDate, config.WorkersDev)
	}
	if config.Vars[discoveryVar] != "on" || config.Vars[sameNetworkVar] != "address" || config.Vars[domainVar] != "vandra" || len(config.Vars) != 6 {
		t.Errorf("vars %v", config.Vars)
	}
	if _, origins := config.Vars[originsVar]; !origins {
		t.Errorf("vars %v", config.Vars)
	}
	if _, networks := config.Vars[networksVar]; !networks {
		t.Errorf("vars %v", config.Vars)
	}
	var classes []string
	for i, b := range config.DurableObjects.Bindings {
		if i >= len(durableObjects) || durableObjects[i].binding != b.Name || durableObjects[i].class != b.ClassName {
			t.Errorf("Durable Object binding %d: %s %s", i, b.Name, b.ClassName)
		}
		classes = append(classes, b.ClassName)
	}
	if len(config.DurableObjects.Bindings) != len(durableObjects) {
		t.Errorf("%d Durable Object bindings", len(config.DurableObjects.Bindings))
	}
	if len(config.Migrations) != 1 || config.Migrations[0].Tag != migrationTag || !slices.Equal(config.Migrations[0].NewSqliteClasses, classes) {
		t.Errorf("migrations %+v", config.Migrations)
	}
}
