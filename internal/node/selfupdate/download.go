package selfupdate

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
)

// download writes f to path, failing unless it is exactly the size and
// sha256 the signed manifest gives.
func (u *Updater) download(ctx context.Context, f File, path string) error {
	resp, err := u.get(ctx, f.URL, nil)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.ContentLength > f.Size {
		return errors.New("release file is larger than the manifest says")
	}
	out, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	defer func() { _ = out.Close() }()
	sum := sha256.New()
	n, err := io.Copy(io.MultiWriter(out, sum), io.LimitReader(resp.Body, f.Size+1))
	if err != nil {
		return fmt.Errorf("download release: %w", err)
	}
	if n > f.Size {
		return errors.New("release file is larger than the manifest says")
	}
	if n < f.Size {
		return errors.New("release file is smaller than the manifest says")
	}
	want, _ := hex.DecodeString(f.SHA256)
	if subtle.ConstantTimeCompare(sum.Sum(nil), want) != 1 {
		return errors.New("release file does not match its sha256")
	}
	return out.Close()
}
