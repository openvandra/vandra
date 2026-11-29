package node

import (
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"log/slog"
	"net"
	"os"
	"slices"
	"sync"
	"time"
)

type certificateFileState struct {
	mtime time.Time
	size  int64
	err   string
}

func certificateState(path string) certificateFileState {
	info, err := os.Stat(path)
	if err != nil {
		return certificateFileState{err: err.Error()}
	}
	return certificateFileState{mtime: info.ModTime(), size: info.Size()}
}

// certificateReloader serves the certificate files' current contents,
// rereading them when they change, as renewal tools rewrite them in place.
type certificateReloader struct {
	mu                sync.Mutex
	certFile, keyFile string
	state             [2]certificateFileState
	certificate       *tls.Certificate
	checked           time.Time
	interval          time.Duration
	log               *slog.Logger
	reloadError       string
	onChange          func()
}

func newCertificateReloader(cfg *HTTPSConfig, log *slog.Logger) (*certificateReloader, error) {
	r := &certificateReloader{
		certFile: cfg.CertFile, keyFile: cfg.KeyFile, log: log,
		checked: time.Now(), interval: certificateCheckInterval,
	}
	r.state = r.fileState()
	cert, err := r.load()
	if err != nil {
		return nil, fmt.Errorf("load HTTPS certificate: %w", err)
	}
	r.certificate = cert
	return r, nil
}

func (r *certificateReloader) fileState() [2]certificateFileState {
	return [2]certificateFileState{certificateState(r.certFile), certificateState(r.keyFile)}
}

func (r *certificateReloader) load() (*tls.Certificate, error) {
	cert, err := tls.LoadX509KeyPair(r.certFile, r.keyFile)
	if err != nil {
		return nil, err
	}
	cert.Leaf, err = x509.ParseCertificate(cert.Certificate[0])
	return &cert, err
}

func (r *certificateReloader) getCertificate(_ *tls.ClientHelloInfo) (*tls.Certificate, error) {
	r.mu.Lock()
	changed := false
	defer func() {
		r.mu.Unlock()
		if changed && r.onChange != nil {
			r.onChange()
		}
	}()
	if now := time.Now(); now.Sub(r.checked) >= r.interval {
		r.checked = now
		state := r.fileState()
		if state != r.state {
			// Remember failures too, so a broken renewal logs only once.
			r.state = state
			before := r.reloadError
			if cert, err := r.load(); err != nil {
				r.reloadError = fmt.Sprintf("reload HTTPS certificate: %v", err)
				r.log.Error("reload HTTPS certificate failed", "err", err)
			} else {
				changed = !slices.Equal(r.certificate.Leaf.DNSNames, cert.Leaf.DNSNames)
				r.certificate = cert
				r.reloadError = ""
			}
			changed = changed || before != r.reloadError
		}
	}
	return r.certificate, nil
}

func (r *certificateReloader) info(address net.Addr) (string, string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return httpsInviteBase(address, r.certificate.Leaf.DNSNames), r.reloadError
}
