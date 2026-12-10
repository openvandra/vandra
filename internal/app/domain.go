package app

import keywire "github.com/Bowl42/keywire/go"

// Domain is Vandra's permanent signature namespace.
var Domain = func() keywire.Domain {
	d, err := keywire.NewDomain("vandra")
	if err != nil {
		panic(err)
	}
	return d
}()
