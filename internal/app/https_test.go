package app

import (
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

type fakeHTTPS struct {
	set func(string, string, string) (HTTPSInfo, error)
}

func (h fakeHTTPS) SetHTTPS(listen, cert, key string) (HTTPSInfo, error) {
	return h.set(listen, cert, key)
}

func httpsInfo() HTTPSInfo {
	return HTTPSInfo{Listen: ":8443", CertFile: "/cert.pem", KeyFile: "/key.pem", Fixed: true, URL: "https://node.example.invalid:8443", Error: "certificate unavailable"}
}

func assertHTTPSRow(t *testing.T, f *fixture, want *apppb.Https) {
	t.Helper()
	rows := f.rows(httpsName)
	var got apppb.Https
	if err := proto.Unmarshal(rows["https"], &got); err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || !proto.Equal(&got, want) {
		t.Fatalf("HTTPS rows = %v, row = %v, want %v", rows, &got, want)
	}
}

func TestSetHTTPSInfoReplacesRow(t *testing.T) {
	f := newFixture(t)
	info := httpsInfo()
	if err := f.app.SetHTTPSInfo(f.ctx, info); err != nil {
		t.Fatal(err)
	}
	assertHTTPSRow(t, f, &apppb.Https{Listen: info.Listen, CertFile: info.CertFile, KeyFile: info.KeyFile, Fixed: true, Url: info.URL, Error: info.Error})
	if err := f.app.SetHTTPSInfo(f.ctx, HTTPSInfo{}); err != nil {
		t.Fatal(err)
	}
	assertHTTPSRow(t, f, &apppb.Https{})
}

func TestSetHTTPSInfoBounds(t *testing.T) {
	f := newFixture(t)
	info := HTTPSInfo{Listen: strings.Repeat("l", 4096), CertFile: strings.Repeat("c", 4096), KeyFile: strings.Repeat("k", 4096), URL: strings.Repeat("u", 4096)}
	if err := f.app.SetHTTPSInfo(f.ctx, info); err != nil {
		t.Fatal(err)
	}
	before := f.rows(httpsName)
	for _, name := range []string{"listen", "cert", "key", "URL"} {
		t.Run(name, func(t *testing.T) {
			bad := info
			switch name {
			case "listen":
				bad.Listen += "x"
			case "cert":
				bad.CertFile += "x"
			case "key":
				bad.KeyFile += "x"
			case "URL":
				bad.URL += "x"
			}
			if err := f.app.SetHTTPSInfo(f.ctx, bad); err == nil || !reflect.DeepEqual(before, f.rows(httpsName)) {
				t.Fatalf("overlong %s: %v", name, err)
			}
		})
	}
	for _, text := range []string{strings.Repeat("x", 4097), strings.Repeat("x", 4095) + "界"} {
		if err := f.app.SetHTTPSInfo(f.ctx, HTTPSInfo{Error: text}); err != nil {
			t.Fatal(err)
		}
		var got apppb.Https
		if err := proto.Unmarshal(f.rows(httpsName)["https"], &got); err != nil {
			t.Fatal(err)
		}
		want := strings.Repeat("x", 4096)
		if strings.HasSuffix(text, "界") {
			want = want[:4095]
		}
		if got.Error != want || !utf8.ValidString(got.Error) {
			t.Fatalf("truncated error has %d bytes, valid = %v", len(got.Error), utf8.ValidString(got.Error))
		}
	}
}

func queryHTTPS(t *testing.T, a *App, q *apppb.SetHttps) ([]byte, error) {
	t.Helper()
	args, err := proto.Marshal(q)
	if err != nil {
		t.Fatal(err)
	}
	return (httpsSetter{a}).Query(t.Context(), keywire.Peer{}, args)
}

func TestHTTPSQueryValidation(t *testing.T) {
	f := newFixture(t)
	f.app.HTTPS = fakeHTTPS{set: func(string, string, string) (HTTPSInfo, error) {
		t.Error("invalid query reached HTTPS implementation")
		return HTTPSInfo{}, nil
	}}
	for _, tc := range []struct{ name, listen, cert, key string }{
		{"nonnumeric port", ":x", "/cert", "/key"},
		{"zero port", ":0", "/cert", "/key"},
		{"large port", ":70000", "/cert", "/key"},
		{"missing port", "localhost", "/cert", "/key"},
		{"empty port", "localhost:", "/cert", "/key"},
		{"signed port", ":+443", "/cert", "/key"},
		{"relative cert", ":443", "cert", "/key"},
		{"relative key", ":443", "/cert", "key"},
		{"unclean cert", ":443", "/a/../b", "/key"},
		{"unclean key", ":443", "/cert", "/a/../b"},
		{"empty cert", ":443", "", "/key"},
		{"empty key", ":443", "/cert", ""},
		{"long listen", strings.Repeat("x", 4097), "/cert", "/key"},
		{"long cert while off", "", "/" + strings.Repeat("c", 4096), ""},
		{"long key while off", "", "", "/" + strings.Repeat("k", 4096)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := queryHTTPS(t, f.app, &apppb.SetHttps{Listen: tc.listen, CertFile: tc.cert, KeyFile: tc.key})
			var rej *state.Rejection
			if !errors.As(err, &rej) || rej.Code != "invalid" || rej.Message == "" {
				t.Fatalf("query error = %v", err)
			}
		})
	}
}

func TestHTTPSQuerySuccess(t *testing.T) {
	f := newFixture(t)
	for _, q := range []*apppb.SetHttps{
		{}, {CertFile: "relative", KeyFile: "/a/../b"},
		{Listen: ":443", CertFile: osPath("/cert"), KeyFile: osPath("/key")},
		{Listen: "[::1]:65535", CertFile: osPath("/cert"), KeyFile: osPath("/key")},
		{Listen: "localhost:1", CertFile: osPath("/") + strings.Repeat("c", 4096-len(osPath("/"))), KeyFile: osPath("/") + strings.Repeat("k", 4096-len(osPath("/")))},
	} {
		calls := 0
		info := httpsInfo()
		f.app.HTTPS = fakeHTTPS{set: func(listen, cert, key string) (HTTPSInfo, error) {
			calls++
			if listen != q.Listen || cert != q.CertFile || key != q.KeyFile {
				t.Fatalf("settings = %q %q %q", listen, cert, key)
			}
			return info, nil
		}}
		b, err := queryHTTPS(t, f.app, q)
		if err != nil {
			t.Fatal(err)
		}
		var got apppb.Https
		if err := proto.Unmarshal(b, &got); err != nil {
			t.Fatal(err)
		}
		want := &apppb.Https{Listen: info.Listen, CertFile: info.CertFile, KeyFile: info.KeyFile, Fixed: true, Url: info.URL, Error: info.Error}
		if calls != 1 || !proto.Equal(&got, want) {
			t.Fatalf("calls = %d, answer = %v", calls, &got)
		}
	}
}

func TestHTTPSQueryRejections(t *testing.T) {
	f := newFixture(t)
	for _, tc := range []struct {
		name          string
		impl          HTTPS
		args          []byte
		code, message string
	}{
		{name: "unavailable", code: "unavailable"},
		{name: "malformed", args: []byte{0xff}, code: "invalid"},
		{name: "fixed", impl: fakeHTTPS{func(string, string, string) (HTTPSInfo, error) { return HTTPSInfo{}, ErrHTTPSFixed }}, code: "unavailable", message: ErrHTTPSFixed.Error()},
		{name: "wrapped fixed", impl: fakeHTTPS{func(string, string, string) (HTTPSInfo, error) {
			return HTTPSInfo{}, fmt.Errorf("settings: %w", ErrHTTPSFixed)
		}}, code: "unavailable", message: "settings: " + ErrHTTPSFixed.Error()},
		{name: "implementation error", impl: fakeHTTPS{func(string, string, string) (HTTPSInfo, error) { return HTTPSInfo{}, errors.New("certificate failed") }}, code: "invalid", message: "certificate failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f.app.HTTPS = tc.impl
			_, err := (httpsSetter{f.app}).Query(f.ctx, keywire.Peer{}, tc.args)
			var rej *state.Rejection
			if !errors.As(err, &rej) || rej.Code != tc.code || rej.Message == "" || (tc.message != "" && rej.Message != tc.message) {
				t.Fatalf("query error = %v", err)
			}
		})
	}
}

// The Node republishes from inside SetHTTPS, so the query must hold no lock
// or transaction that SetHTTPSInfo needs.
func TestHTTPSQueryCanRepublishSynchronously(t *testing.T) {
	f := newFixture(t)
	info := httpsInfo()
	f.app.HTTPS = fakeHTTPS{set: func(string, string, string) (HTTPSInfo, error) {
		return info, f.app.SetHTTPSInfo(f.ctx, info)
	}}
	done := make(chan error, 1)
	go func() {
		_, err := queryHTTPS(t, f.app, &apppb.SetHttps{Listen: ":8443", CertFile: osPath("/cert.pem"), KeyFile: osPath("/key.pem")})
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("https.set deadlocked republishing from inside SetHTTPS")
	}
	assertHTTPSRow(t, f, httpsRow(info))
}
