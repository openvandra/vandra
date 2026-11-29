package app

import (
	"context"
	"errors"
	"fmt"

	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const maxHTTPSText = 4 << 10

// ErrHTTPSFixed is returned by an HTTPS implementation, possibly wrapped,
// when the settings cannot be changed.
var ErrHTTPSFixed = errors.New("app: HTTPS settings were given when the Node started")

// HTTPS is how the Node serves other devices over HTTPS, which clients see
// in the "https" collection and change with the "https.set" query.
type HTTPS interface {
	// SetHTTPS changes it; an empty listen turns it off. A setting that
	// cannot take effect is refused with an error saying why, and nothing
	// changes.
	SetHTTPS(listen, certFile, keyFile string) (HTTPSInfo, error)
}

// HTTPSInfo is how the Node serves over HTTPS, as SetHTTPSInfo publishes it.
type HTTPSInfo struct {
	Listen, CertFile, KeyFile string
	Fixed                     bool
	URL, Error                string
}

// SetHTTPSInfo replaces the "https" collection's row with info.
func (a *App) SetHTTPSInfo(ctx context.Context, info HTTPSInfo) error {
	for _, field := range []struct{ name, value string }{
		{"listen", info.Listen}, {"cert file", info.CertFile}, {"key file", info.KeyFile}, {"URL", info.URL},
	} {
		if len(field.value) > maxHTTPSText {
			return fmt.Errorf("HTTPS %s must be at most 4096 bytes", field.name)
		}
	}
	return a.srv.Update(ctx, func(tx state.Tx) error {
		b, err := proto.Marshal(httpsRow(info))
		if err != nil {
			return err
		}
		return tx.Put(httpsName, "https", b)
	})
}

func httpsRow(info HTTPSInfo) *apppb.Https {
	return &apppb.Https{
		Listen: info.Listen, CertFile: info.CertFile, KeyFile: info.KeyFile,
		Fixed: info.Fixed, Url: info.URL, Error: truncate(info.Error, maxHTTPSText),
	}
}
