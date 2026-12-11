package node

import "net/http"

// plainAPIRefused answers the API's routes on the local network's plain
// HTTP: a bearer token sent there would cross the network in the clear.
var plainAPIRefused = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusForbidden)
	_, _ = w.Write([]byte(`{"code":"insecure","message":"the API answers over HTTPS, or from this machine"}` + "\n"))
})
