package main

import (
	"flag"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
)

func TestHTTPSFlagsRequireAllThree(t *testing.T) {
	for mask := range 8 {
		t.Run(fmt.Sprint(mask), func(t *testing.T) {
			fl := flag.NewFlagSet("node", flag.ContinueOnError)
			opts := nodeFlags(fl)
			var args []string
			for i, pair := range [][2]string{{"--https-listen", ":7443"}, {"--tls-cert", "cert.pem"}, {"--tls-key", "key.pem"}} {
				if mask&(1<<i) != 0 {
					args = append(args, pair[:]...)
				}
			}
			if err := fl.Parse(args); err != nil {
				t.Fatal(err)
			}
			cfg, err := opts.httpsConfig()
			switch mask {
			case 0:
				if cfg != nil || err != nil {
					t.Fatalf("HTTPS without flags: %v, %v", cfg, err)
				}
			case 7:
				if err != nil {
					t.Fatal(err)
				}
				cert, _ := filepath.Abs("cert.pem")
				key, _ := filepath.Abs("key.pem")
				if cfg.Listen != ":7443" || cfg.CertFile != cert || cfg.KeyFile != key {
					t.Fatalf("HTTPS config = %+v", cfg)
				}
			default:
				if err == nil || !strings.Contains(err.Error(), "--https-listen, --tls-cert and --tls-key must be set together") {
					t.Fatalf("partial HTTPS flags: %v", err)
				}
			}
		})
	}
}

func TestNodeValidatesHTTPSBeforeOpeningAgents(t *testing.T) {
	if err := runNode([]string{"--https-listen", ":7443", "--agents", "unknown"}); err == nil || !strings.Contains(err.Error(), "must be set together") {
		t.Fatalf("node flags: %v", err)
	}
}
