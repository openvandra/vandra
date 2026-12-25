package node

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/openvandra/vandra/internal/app"
)

func TestHTTPSSettingsRestart(t *testing.T) {
	dir := t.TempDir()
	cfg := testHTTPSConfig(t)
	cert := writeCertificate(t, cfg, 1, "node.test")
	m := testHTTPSManager(t, dir, nil)
	setHTTPS(t, m, cfg)
	path := filepath.Join(dir, "https.json")
	stat, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if !privateMode(stat.Mode()) {
		t.Fatalf("settings mode: %o", stat.Mode().Perm())
	}
	saved, err := loadHTTPS(dir)
	if err != nil || saved != *cfg {
		t.Fatalf("saved requested settings: %+v, %v", saved, err)
	}
	m.Close()
	restarted := testHTTPSManager(t, dir, nil)
	if err := restarted.start(nil); err != nil {
		t.Fatal(err)
	}
	if info := restarted.Info(); info.Listen != cfg.Listen || info.Fixed || info.Error != "" || info.URL == "" {
		t.Fatalf("restarted info: %+v", info)
	}
	requestHTTPS(t, restarted.Addr(), cert)
	if _, err := restarted.SetHTTPS("", "", ""); err != nil {
		t.Fatal(err)
	}
	restarted.Close()
	off := testHTTPSManager(t, dir, nil)
	if err := off.start(nil); err != nil || off.Info().Listen != "" || off.Addr() != nil {
		t.Fatalf("off did not survive restart: %+v, %v", off.Info(), err)
	}
}

func TestHTTPSSettingsRejectBrokenFiles(t *testing.T) {
	for _, tc := range []struct{ name, data, want string }{
		{"oversized", strings.Repeat(" ", maxHTTPSFile+1), "too large"},
		{"garbled", "{broken", "malformed"},
		{"trailing JSON", "{} {}", "malformed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "https.json"), []byte(tc.data), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := loadHTTPS(dir); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("load error: %v", err)
			}
			p := &httpsPublications{}
			m := testHTTPSManager(t, dir, p.publish)
			if err := m.start(nil); err != nil {
				t.Fatalf("saved setting stopped startup: %v", err)
			}
			if info, count := p.snapshot(); !strings.Contains(info.Error, tc.want) || info.URL != "" || count != 1 {
				t.Fatalf("broken file publication: %+v (%d)", info, count)
			}
		})
	}
}

func TestHTTPSSettingsPersistenceFailure(t *testing.T) {
	dir := t.TempDir()
	// A directory at the destination prevents the atomic rename.
	if err := os.Mkdir(filepath.Join(dir, "https.json"), 0o700); err != nil {
		t.Fatal(err)
	}
	m := testHTTPSManager(t, dir, nil)
	cfg := testHTTPSConfig(t)
	cert := writeCertificate(t, cfg, 1, "node.test")
	info, err := m.SetHTTPS(cfg.Listen, cfg.CertFile, cfg.KeyFile)
	if err == nil || !strings.Contains(info.Error, "persist HTTPS") || info.Listen != cfg.Listen || info.URL == "" {
		t.Fatalf("persistence failure lost live setting: %+v, %v", info, err)
	}
	requestHTTPS(t, m.Addr(), cert)
}

func TestHTTPSFixedDoesNotCreateSettings(t *testing.T) {
	dir := t.TempDir()
	m := testHTTPSManager(t, dir, nil)
	if err := m.start(&HTTPSConfig{}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.SetHTTPS("", "", ""); !errors.Is(err, app.ErrHTTPSFixed) {
		t.Fatalf("fixed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "https.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("fixed created settings: %v", err)
	}
}

func TestHTTPSFlagsRejectBadStartup(t *testing.T) {
	dir := t.TempDir()
	p := &httpsPublications{}
	m := testHTTPSManager(t, dir, p.publish)
	cfg := HTTPSConfig{Listen: "127.0.0.1:0", CertFile: filepath.Join(dir, "missing-cert.pem"), KeyFile: filepath.Join(dir, "missing-key.pem")}
	if err := m.start(&cfg); err == nil {
		t.Fatal("bad explicit HTTPS setting did not fail startup")
	}
	info, count := p.snapshot()
	if !info.Fixed || info.Listen != cfg.Listen || info.Error == "" || info.URL != "" || count != 1 {
		t.Fatalf("fixed startup failure: %+v (%d)", info, count)
	}
	if _, err := os.Stat(filepath.Join(dir, "https.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("flags persisted settings: %v", err)
	}
}
