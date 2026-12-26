package app

import (
	"context"
	"errors"
	"net"
	"path/filepath"
	"strconv"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const httpsQuery = "node.setHttps"

// httpsSetter answers the "https.set" query.
type httpsSetter struct{ a *App }

func (h httpsSetter) Query(ctx context.Context, _ keywire.Peer, args []byte) ([]byte, error) {
	var q apppb.SetHttps
	if err := proto.Unmarshal(args, &q); err != nil {
		return nil, invalid("malformed https.set query")
	}
	if h.a.HTTPS == nil {
		return nil, &state.Rejection{Code: "unavailable", Message: "this Node manages no HTTPS settings"}
	}
	for _, field := range []struct{ name, value string }{
		{"listen", q.GetListen()}, {"cert file", q.GetCertFile()}, {"key file", q.GetKeyFile()},
	} {
		if len(field.value) > maxHTTPSText {
			return nil, invalid("HTTPS " + field.name + " must be at most 4096 bytes")
		}
	}
	if q.GetListen() != "" {
		_, port, err := net.SplitHostPort(q.GetListen())
		if err != nil {
			return nil, invalid("HTTPS listen must be a host and port")
		}
		n, err := strconv.ParseUint(port, 10, 16)
		if err != nil || n == 0 {
			return nil, invalid("HTTPS port must be numeric and between 1 and 65535")
		}
		for _, field := range []struct{ name, value string }{
			{"cert file", q.GetCertFile()}, {"key file", q.GetKeyFile()},
		} {
			if !filepath.IsAbs(field.value) || filepath.Clean(field.value) != field.value {
				return nil, invalid("HTTPS " + field.name + " must be an absolute, clean path")
			}
		}
	}
	info, err := h.a.HTTPS.SetHTTPS(q.GetListen(), q.GetCertFile(), q.GetKeyFile())
	if errors.Is(err, ErrHTTPSFixed) {
		return nil, &state.Rejection{Code: "unavailable", Message: err.Error()}
	}
	if err != nil {
		return nil, invalid(truncate(err.Error(), maxHTTPSText))
	}
	if h.a.srv != nil {
		if err := h.a.SetHTTPSInfo(ctx, info); err != nil {
			return nil, err
		}
	}
	return proto.Marshal(httpsRow(info))
}
