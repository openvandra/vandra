package cloudflare

import (
	"context"
	"net"
	"strings"
	"testing"
)

func TestAResolverAnsweringForAHostThatCannotExistMisdirects(t *testing.T) {
	var asked []string
	lookup := func(answer []string, err error) func(context.Context, string) ([]string, error) {
		return func(_ context.Context, host string) ([]string, error) {
			asked = append(asked, host)
			return answer, err
		}
	}
	if !misdirected(context.Background(), lookup([]string{"199.59.148.6"}, nil)) {
		t.Fatal("a poisoned answer passed")
	}
	if misdirected(context.Background(), lookup(nil, &net.DNSError{IsNotFound: true})) {
		t.Fatal("no such host misdirects")
	}
	if asked[0] == asked[1] || !strings.HasSuffix(asked[0], ".workers.dev") {
		t.Fatalf("asked %v", asked)
	}
}
