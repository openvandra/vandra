package cloudflare

import (
	"context"
	"net"
)

// WorkersDevMisdirected tells whether this machine's resolver gives wrong
// answers for workers.dev, as some networks' do to block it: a host there
// that cannot exist resolves to an address.
func WorkersDevMisdirected(ctx context.Context) bool {
	return misdirected(ctx, net.DefaultResolver.LookupHost)
}

func misdirected(ctx context.Context, lookup func(context.Context, string) ([]string, error)) bool {
	addrs, err := lookup(ctx, "vandra-check-"+randomHex(8)+"."+edgeName)
	return err == nil && len(addrs) > 0
}
