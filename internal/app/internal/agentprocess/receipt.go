package agentprocess

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
)

// maxReceiptFile bounds reading a receipt kept beside a holder.
const maxReceiptFile = 256

// NewReceipt draws an execution receipt: 128 random bits, in hex.
func NewReceipt() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// receiptPath is where the receipt of the execution held on socket is
// kept: beside the holder's socket, which names the session's process.
func receiptPath(socket string) string { return socket + ".receipt" }

// WriteReceipt persists r as the receipt of the execution held on socket,
// durably and atomically: a crash leaves the receipt before or r, never a
// part of either.
func WriteReceipt(socket, r string) error {
	dir := filepath.Dir(socket)
	f, err := os.CreateTemp(dir, filepath.Base(socket)+".receipt-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(f.Name()) }()
	if _, err = io.WriteString(f, r); err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	if err := os.Rename(f.Name(), receiptPath(socket)); err != nil {
		return err
	}
	return syncDir(dir)
}

// ReadReceipt is the receipt kept for the execution held on socket, ""
// if none is.
func ReadReceipt(socket string) (string, error) {
	f, err := openReceipt(receiptPath(socket))
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	if info, err := f.Stat(); err != nil || !info.Mode().IsRegular() {
		return "", errors.Join(errors.New("agentprocess: receipt is not a regular file"), err)
	}
	b, err := io.ReadAll(io.LimitReader(f, maxReceiptFile+1))
	if err != nil {
		return "", err
	}
	if len(b) > maxReceiptFile {
		return "", errors.New("agentprocess: receipt file too long")
	}
	return string(b), nil
}

// ClearReceipt forgets the receipt of the execution held on socket, as
// once it has ended: a process at rest answers for none.
func ClearReceipt(socket string) error {
	err := os.Remove(receiptPath(socket))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	return syncDir(filepath.Dir(socket))
}

// Acknowledge draws a new execution receipt, persists it as that of the
// execution held on socket, in place of any before, and only then gives it
// to ack.
func Acknowledge(socket string, ack func(string) error) error {
	r := NewReceipt()
	if err := WriteReceipt(socket, r); err != nil {
		return err
	}
	return ack(r)
}

// Holds says whether the execution held on socket is the one receipt
// want names; none is named by no receipt.
func Holds(socket, want string) (bool, error) {
	if want == "" {
		return false, nil
	}
	held, err := ReadReceipt(socket)
	return err == nil && held == want, err
}

// syncDir makes dir's entries durable; Windows cannot sync a directory,
// and needs no more than its rename.
func syncDir(dir string) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	return errors.Join(d.Sync(), d.Close())
}
