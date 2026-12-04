package oidc

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

type pendingLogin struct {
	NodeName  string `json:"node_name,omitempty"`
	State     string `json:"state"`
	Nonce     string `json:"nonce"`
	Verifier  string `json:"verifier"`
	Provider  string `json:"provider"`
	Client    string `json:"client"`
	Challenge string `json:"challenge"`
	Expires   int64  `json:"expires"`
}

func loadCookieKey(dir string) (cipher.AEAD, error) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	path := filepath.Join(dir, "cookie.key")
	key := make([]byte, 32)
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err == nil {
		if _, err = rand.Read(key); err == nil {
			_, err = f.Write(key)
		}
		closeErr := f.Close()
		if err != nil || closeErr != nil {
			_ = os.Remove(path)
			return nil, errors.New("cannot create OIDC cookie key")
		}
	} else if os.IsExist(err) {
		f, err = os.Open(path)
		if err != nil {
			return nil, err
		}
		key, err = io.ReadAll(io.LimitReader(f, 33))
		_ = f.Close()
		if err != nil || len(key) != 32 {
			return nil, errors.New("invalid OIDC cookie key")
		}
	} else {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

func (a *oidcPairing) cookieBinding(provider string) []byte {
	return []byte(a.cfg.origin.String() + oidcPrefix + "/" + provider + "/callback")
}

func (a *oidcPairing) seal(f pendingLogin) (string, error) {
	raw, err := json.Marshal(f)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, a.cookies.NonceSize())
	if _, err = rand.Read(nonce); err != nil {
		return "", err
	}
	sealed := a.cookies.Seal(nonce, nonce, raw, a.cookieBinding(f.Provider))
	value := base64.RawURLEncoding.EncodeToString(sealed)
	if len(value) > 2048 {
		return "", errors.New("OIDC cookie too large")
	}
	return value, nil
}

func (a *oidcPairing) pending(r *http.Request, provider string) (pendingLogin, bool) {
	var f pendingLogin
	c, err := r.Cookie(oidcCookie)
	if err != nil || len(c.Value) > 2048 {
		return f, false
	}
	sealed, err := base64.RawURLEncoding.Strict().DecodeString(c.Value)
	n := a.cookies.NonceSize()
	if err != nil || len(sealed) < n {
		return f, false
	}
	raw, err := a.cookies.Open(nil, sealed[:n], sealed[n:], a.cookieBinding(provider))
	if err != nil || json.Unmarshal(raw, &f) != nil {
		return pendingLogin{}, false
	}
	now := time.Now().Unix()
	if f.Provider != provider || f.Expires <= now || f.Expires > now+int64(oidcFlowTTL/time.Second) ||
		!a.cfg.clients[f.Client] || !validOIDCNonce(f.State) || !validOIDCNonce(f.Nonce) || !validOIDCNonce(f.Verifier) || !validOIDCNonce(f.Challenge) || !oidcEqual(f.State, r.URL.Query().Get("state")) {
		return pendingLogin{}, false
	}
	return f, true
}
