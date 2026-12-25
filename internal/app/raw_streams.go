package app

import (
	"context"

	keywire "github.com/openvandra/keywire/go"
)

// RefuseRawStreams rejects service zero: Vandra's application protocol uses
// only registered extensions. Drain rather than leave these streams queued,
// including those opened by Exit guests, until a transport limit is reached.
func RefuseRawStreams(ctx context.Context, network *keywire.Network) {
	for {
		stream, err := network.AcceptStream(ctx)
		if err != nil {
			return
		}
		stream.Reset(keywire.CodeCancel)
	}
}
