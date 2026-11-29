//go:build relayworker

package cloudflare

import _ "embed"

//go:embed dist/index.js
var bundle []byte
