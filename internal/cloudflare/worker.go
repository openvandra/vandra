package cloudflare

// The Worker in apps/relay-worker, as its wrangler.jsonc configures it.
const (
	DefaultScript     = "vandra-relay"
	mainModule        = "index.js"
	compatibilityDate = "2026-11-01"
	migrationTag      = "v3"
	// releasedTag and releasedDirectory are the released Worker's last
	// migration and its directory class, which migrationTag replaces.
	releasedTag       = "v1"
	releasedDirectory = "RelayDirectoryObject"
	domainVar         = "DOMAIN"
	discoveryVar      = "DISCOVERY"
	originsVar        = "DISCOVERY_ORIGINS"
	pageVar           = "DISCOVERY_PAGE"
	sameNetworkVar    = "DISCOVERY_SAME_NETWORK"
	networksVar       = "NETWORKS"
	// deploymentVar names the upload, as the Worker's health check reports.
	deploymentVar = "DEPLOYMENT"
)

var durableObjects = []struct{ binding, class string }{
	{"RELAY_NETWORK", "RelayNetwork"},
	{"DISCOVERY_DIRECTORY", "DiscoveryDirectoryObject"},
}
