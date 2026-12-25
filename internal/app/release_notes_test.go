//go:build !windows

package app

import (
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

func TestReleaseNotes(t *testing.T) {
	var body string
	transport := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.URL.String() != "https://api.github.com/repos/Bowl42/vandra-releases/releases/tags/v1.2.3" {
			t.Errorf("unexpected URL: %s", req.URL)
		}
		if req.Header.Get("User-Agent") != "vandra/1.0.0" || req.Header.Get("Accept") != "application/vnd.github+json" || req.Header.Get("X-GitHub-Api-Version") != "2022-11-28" {
			t.Error("missing GitHub headers")
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	read := func(tag string) (string, error) {
		args, err := proto.Marshal(&apppb.ReadReleaseNotes{Tag: tag})
		if err != nil {
			t.Fatal(err)
		}
		reader := newReleaseNotesReader("1.0.0")
		reader.transport = transport
		data, err := reader.Query(t.Context(), keywire.Peer{}, args)
		if err != nil {
			return "", err
		}
		var notes apppb.ReleaseNotes
		if err := proto.Unmarshal(data, &notes); err != nil {
			t.Fatal(err)
		}
		return notes.GetBody(), nil
	}
	if _, err := read("../latest"); err == nil {
		t.Fatal("accepted invalid tag")
	}
	for response, want := range map[string]string{
		`{"tag_name":"v1.2.3","body":" "}`:                                  "",
		`{"tag_name":"v1.2.3","body":"## Changes\n"}`:                       "## Changes",
		`{"tag_name":"v1.2.4","body":"Other"}`:                              "",
		`{"tag_name":"v1.2.3","body":"` + strings.Repeat("x", 65537) + `"}`: "",
	} {
		body = response
		if got, err := read("v1.2.3"); (err != nil) != (want == "") || got != want {
			t.Fatalf("got %q, %v; want %q", got, err, want)
		}
	}
}

func TestReleaseNotesCache(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newReleaseNotesReader("dev")
		var calls atomic.Int32
		r.transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
			n := calls.Add(1)
			time.Sleep(time.Second)
			if n == 1 {
				return &http.Response{StatusCode: 404, Body: http.NoBody}, nil
			}
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"tag_name":"v1.2.3","body":"Notes"}`))}, nil
		})
		args, _ := proto.Marshal(&apppb.ReadReleaseNotes{Tag: "v1.2.3"})
		read := func(want bool) {
			data, err := r.Query(t.Context(), keywire.Peer{}, args)
			if err != nil || (len(data) > 0) != want {
				t.Errorf("got %x, %v", data, err)
			}
		}
		go read(false)
		read(false)
		read(false)
		if calls.Load() != 1 {
			t.Fatal("duplicate requests for missing notes")
		}
		time.Sleep(11 * time.Minute)
		read(true)
		time.Sleep(6 * time.Hour)
		read(true)
		if calls.Load() != 2 {
			t.Fatal("missed cached notes")
		}
	})
}

func TestReleaseNotesBackoff(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newReleaseNotesReader("dev")
		calls := 0
		r.transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
			calls++
			resp := &http.Response{Body: http.NoBody, Header: make(http.Header)}
			switch calls {
			case 1:
				resp.StatusCode = 403
				resp.Header.Set("X-RateLimit-Remaining", "0")
				resp.Header.Set("X-RateLimit-Reset", strconv.FormatInt(time.Now().Add(time.Hour).Unix(), 10))
			case 2:
				resp.StatusCode = 429
				resp.Header.Set("Retry-After", "120")
			default:
				resp.StatusCode = 503
			}
			return resp, nil
		})
		read := func(tag string, want int) {
			args, _ := proto.Marshal(&apppb.ReadReleaseNotes{Tag: tag})
			if _, err := r.Query(t.Context(), keywire.Peer{}, args); err == nil || calls != want {
				t.Fatalf("calls=%d, want %d; error=%v", calls, want, err)
			}
		}
		read("v1.0.0", 1)
		time.Sleep(59 * time.Minute)
		read("v2.0.0", 1)
		time.Sleep(time.Minute)
		read("v1.0.0", 2)
		time.Sleep(90 * time.Second)
		read("v2.0.0", 2)
		time.Sleep(30 * time.Second)
		read("v1.0.0", 3)
		read("v1.0.0", 4)
		read("v2.0.0", 4)
	})
}
