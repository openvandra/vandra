package cloudflare

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// scriptName is a name Cloudflare accepts that also fits a workers.dev
// host label.
var scriptName = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

// versionTag marks a script with the version of the Worker uploaded,
// builtTag with the build stamp of the Node that uploaded it, and
// servesTag with what it serves: the Network and the pairing page.
const (
	versionTag = "vandra-bundle-"
	builtTag   = "vandra-built-"
	servesTag  = "vandra-serves-"
)

type script struct {
	ID           string   `json:"id"`
	MigrationTag string   `json:"migration_tag"`
	Tags         []string `json:"tags"`
}

func (s script) version() string { return s.tag(versionTag) }

func (s script) tag(prefix string) string {
	for _, t := range s.Tags {
		if v, ok := strings.CutPrefix(t, prefix); ok {
			return v
		}
	}
	return ""
}

// serving names what a Worker serves, page, the origins that may look up
// Nodes and networks, for servesTag.
func serving(page, origins, networks string) string {
	sum := sha256.Sum256([]byte(page + "\n" + origins + "\n" + networks))
	return hex.EncodeToString(sum[:8])
}

// deployment names script as uploaded with a version, serving what
// serving says, as it reports itself in its health check: an upload
// changes it, so an answer from the Worker as it was before, or from
// another relay of the Network serving the same, cannot pass for it.
func deployment(version, script, serving string) string {
	return version + "-" + script + "-" + serving
}

// same tells whether s is module serving page and networks already, all
// its migrations applied: uploading it again would change nothing but
// restart the relay connections.
func (s script) same(module []byte, page, origins, networks string) bool {
	return s.MigrationTag == migrationTag && s.version() == version(module) && s.tag(servesTag) == serving(page, origins, networks)
}

// built is the build stamp the script was uploaded with; 0 for none.
func (s script) built() int64 {
	for _, t := range s.Tags {
		if v, ok := strings.CutPrefix(t, builtTag); ok {
			if n, err := strconv.ParseInt(v, 10, 64); err == nil && n > 0 {
				return n
			}
		}
	}
	return 0
}

// script returns the named script as the account's script list shows it,
// the one listing that carries its migration tag and tags.
func (c *client) script(ctx context.Context, account, name string) (script, bool, error) {
	var scripts []script
	if err := c.call(ctx, "GET", "/accounts/"+account+"/workers/scripts", "", nil, &scripts); err != nil {
		return script{}, false, err
	}
	for _, s := range scripts {
		if s.ID == name {
			return s, true, nil
		}
	}
	return script{}, false, nil
}

// migrations returns the migrations an upload applies over a script whose
// last applied migration is tag.
func migrations(tag string) (any, error) {
	switch tag {
	case "":
		classes := make([]string, len(durableObjects))
		for i, do := range durableObjects {
			classes[i] = do.class
		}
		return map[string]any{"new_tag": migrationTag, "new_sqlite_classes": classes}, nil
	case releasedTag:
		// The released Worker's relay class stays, its own key in storage
		// unread; the directory is replaced by keywire's discovery.
		return map[string]any{"old_tag": releasedTag, "new_tag": migrationTag,
			"deleted_classes": []string{releasedDirectory}, "new_sqlite_classes": []string{durableObjects[1].class}}, nil
	case migrationTag:
		return nil, nil
	}
	return nil, fmt.Errorf("cloudflare: the script has Durable Object migration %q, not %q; remove it first", tag, migrationTag)
}

func (c *client) enableWorkersDev(ctx context.Context, account, name string) error {
	return c.callJSON(ctx, "POST", "/accounts/"+account+"/workers/scripts/"+name+"/subdomain",
		map[string]bool{"enabled": true, "previews_enabled": false}, nil)
}
