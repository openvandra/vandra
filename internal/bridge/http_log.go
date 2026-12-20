package bridge

import (
	"io"
	"log"
)

// PrivateHTTPLog is every HTTP server's error log: net/http writes request
// data and recovered panic values there.
var PrivateHTTPLog = log.New(io.Discard, "", 0)
