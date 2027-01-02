package node

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app"
)

func TestCallOpConnDistinguishesPreSendRefusalAndUncertain(t *testing.T) {
	// Missing socket fails before sending: must NOT be ErrUncertain.
	missingDir := shortDir(t)
	if _, err := CallOpContext(t.Context(), missingDir, "session.send", "op-1", []byte(`{}`)); err == nil || errors.Is(err, ErrUncertain) {
		t.Fatalf("missing socket err = %v (want certain failure)", err)
	}

	// Refusal returned by server is certain (NOT ErrUncertain).
	c1, s1 := net.Pipe()
	go func() {
		defer func() { _ = s1.Close() }()
		line, _ := bufio.NewReader(s1).ReadString('\n')
		serveLocalCall(t.Context(), s1, strings.TrimPrefix(strings.TrimSpace(line), "call "), func(context.Context, string, []byte) ([]byte, error) {
			return nil, errors.New("forbidden: nope")
		})
	}()
	if _, err := callOpConn(t.Context(), c1, "call refuse.me op-2 {}"); err == nil || errors.Is(err, ErrUncertain) || !strings.Contains(err.Error(), "forbidden: nope") {
		t.Fatalf("refusal err = %v", err)
	}
	_ = c1.Close()

	// Timeout after request is written: MUST wrap ErrUncertain.
	c2, s2 := net.Pipe()
	unblock := make(chan struct{})
	defer close(unblock)
	go func() {
		defer func() { _ = s2.Close() }()
		_, _ = bufio.NewReader(s2).ReadString('\n')
		<-unblock
	}()
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if _, err := callOpConn(ctx, c2, "call stall.me op-3 {}"); !errors.Is(err, ErrUncertain) {
		t.Fatalf("timeout err = %v (want ErrUncertain)", err)
	}
	_ = c2.Close()

	// Normal success.
	c3, s3 := net.Pipe()
	go func() {
		defer func() { _ = s3.Close() }()
		line, _ := bufio.NewReader(s3).ReadString('\n')
		serveLocalCall(t.Context(), s3, strings.TrimPrefix(strings.TrimSpace(line), "call "), func(context.Context, string, []byte) ([]byte, error) {
			return []byte(`{"ok":true}`), nil
		})
	}()
	out, err := callOpConn(t.Context(), c3, "call ok.me op-4 {}")
	_ = c3.Close()
	if err != nil || string(out) != `{"ok":true}` {
		t.Fatalf("ok = %q, %v", out, err)
	}

	// Server timeout response MUST wrap ErrUncertain.
	c4, s4 := net.Pipe()
	go func() {
		defer func() { _ = s4.Close() }()
		_, _ = bufio.NewReader(s4).ReadString('\n')
		_, _ = io.WriteString(s4, "error: timeout: the call took too long\n")
	}()
	if _, err := callOpConn(t.Context(), c4, "call slow.me op-5 {}"); !errors.Is(err, ErrUncertain) || !strings.Contains(err.Error(), "timeout:") {
		t.Fatalf("server timeout err = %v (want ErrUncertain)", err)
	}
	_ = c4.Close()
}

func TestUploadConnStreamsAndValidates(t *testing.T) {
	// Directory is rejected before dialing.
	if _, _, err := UploadFile(t.Context(), shortDir(t), t.TempDir()); err == nil {
		t.Fatal("accepted directory as upload")
	}

	// Oversized file is rejected before hashing.
	if err := checkUploadSize(app.MaxUploadSize() + 1); err == nil || !strings.Contains(err.Error(), "too_large:") {
		t.Fatalf("oversized err = %v", err)
	}

	// Valid file streams cleanly across uploadToConn -> serveLocalUpload.
	payload := []byte("hello attachment payload")
	digest, _, err := state.HashBlob(t.Context(), bytes.NewReader(payload), uint64(len(payload)), app.UploadChunkSize())
	if err != nil {
		t.Fatal(err)
	}
	var gotBytes []byte
	var gotSize uint64
	client, server := net.Pipe()
	go func() {
		defer func() { _ = server.Close() }()
		r := bufio.NewReader(server)
		line, err := r.ReadString('\n')
		if err != nil {
			return
		}
		serveLocalUpload(t.Context(), server, r, strings.TrimPrefix(strings.TrimSpace(line), "upload "), func(_ context.Context, size uint64, _ [32]byte, body io.Reader) (string, error) {
			b, err := io.ReadAll(body)
			if err != nil {
				return "", err
			}
			gotSize, gotBytes = size, b
			sum := sha256.Sum256(b)
			return "upload/" + hex.EncodeToString(sum[:]), nil
		})
	}()
	blob, err := uploadToConn(t.Context(), client, bytes.NewReader(payload), uint64(len(payload)), digest, "report.txt")
	_ = client.Close()
	if err != nil {
		t.Fatalf("uploadToConn: %v", err)
	}
	wantSum := sha256.Sum256(payload)
	if blob != "upload/"+hex.EncodeToString(wantSum[:]) || gotSize != uint64(len(payload)) || !bytes.Equal(gotBytes, payload) {
		t.Fatalf("got blob=%q size=%d bytes=%q", blob, gotSize, gotBytes)
	}

	// Server rejection before reading full body surfaces the server's error, not broken pipe.
	big := bytes.Repeat([]byte("z"), 256<<10)
	bigDigest, _, err := state.HashBlob(t.Context(), bytes.NewReader(big), uint64(len(big)), app.UploadChunkSize())
	if err != nil {
		t.Fatal(err)
	}
	rc, rs := net.Pipe()
	go func() {
		defer func() { _ = rs.Close() }()
		r := bufio.NewReader(rs)
		line, err := r.ReadString('\n')
		if err != nil {
			return
		}
		serveLocalUpload(t.Context(), rs, r, strings.TrimPrefix(strings.TrimSpace(line), "upload "), func(context.Context, uint64, [32]byte, io.Reader) (string, error) {
			return "", errors.New("full: disk has no room")
		})
	}()
	ctxReject, cancelReject := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancelReject()
	_, err = uploadToConn(ctxReject, rc, bytes.NewReader(big), uint64(len(big)), bigDigest, "big.bin")
	_ = rc.Close()
	if err == nil || !strings.Contains(err.Error(), "full: disk has no room") {
		t.Fatalf("mid-stream reject err = %v, want server error", err)
	}

	// Malformed upload header is refused cleanly without invoking handler.
	for _, bad := range []string{"", "10 short", "-1 " + strings.Repeat("a", 64), "10 " + strings.Repeat("z", 64)} {
		c, s := net.Pipe()
		go func() {
			defer func() { _ = s.Close() }()
			serveLocalUpload(t.Context(), s, s, bad, func(context.Context, uint64, [32]byte, io.Reader) (string, error) {
				t.Errorf("handler invoked for bad header %q", bad)
				return "", nil
			})
		}()
		resp, _ := io.ReadAll(c)
		_ = c.Close()
		if !strings.HasPrefix(string(resp), "error: ") {
			t.Fatalf("bad header %q -> %q", bad, resp)
		}
	}
}

func TestUploadConnPeerCloseBeforeFinalDeadline(t *testing.T) {
	for _, tc := range []struct {
		name, reply, wantBlob, wantErr string
	}{
		{"success", "upload/ok\n", "upload/ok", ""},
		{"rejection", "error: digest mismatch\n", "", "digest mismatch"},
		{"no reply", "", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client, server := net.Pipe()
			defer func() { _ = client.Close() }()
			closed := make(chan struct{})
			go func() {
				defer close(closed)
				defer func() { _ = server.Close() }()
				r := bufio.NewReader(server)
				if _, err := r.ReadString('\n'); err != nil {
					return
				}
				if _, err := r.ReadByte(); err == nil && tc.reply != "" {
					_, _ = io.WriteString(server, tc.reply)
				}
			}()

			conn := &waitAfterBodyConn{Conn: client, closed: closed}
			blob, err := uploadToConn(t.Context(), conn, strings.NewReader("x"), 1, [32]byte{}, "report.txt")
			if tc.reply == "" {
				if !errors.Is(err, io.EOF) {
					t.Fatalf("silent close: got %v, want EOF", err)
				}
			} else if tc.wantErr != "" {
				if err == nil || err.Error() != tc.wantErr {
					t.Fatalf("got %v, want %q", err, tc.wantErr)
				}
			} else if err != nil || blob != tc.wantBlob {
				t.Fatalf("got %q, %v, want %q, nil", blob, err, tc.wantBlob)
			}
		})
	}
}

type waitAfterBodyConn struct {
	net.Conn
	closed <-chan struct{}
}

func (c *waitAfterBodyConn) Write(p []byte) (int, error) {
	n, err := c.Conn.Write(p)
	// Hold the one-byte body write until the peer has replied and closed.
	if err == nil && n == 1 && p[0] == 'x' {
		<-c.closed
	}
	return n, err
}

func TestUploadConnShortReadPreservesLocalErrorUnlessServerRejected(t *testing.T) {
	payload := []byte("0123456789abcdef")
	digest, _, err := state.HashBlob(t.Context(), bytes.NewReader(payload), uint64(len(payload)), app.UploadChunkSize())
	if err != nil {
		t.Fatal(err)
	}

	// Local short read when server has not rejected must return the local read
	// error rather than a connection-closed transport error from closing conn.
	c1, s1 := net.Pipe()
	go func() {
		defer func() { _ = s1.Close() }()
		r := bufio.NewReader(s1)
		if _, err := r.ReadString('\n'); err != nil {
			return
		}
		_, _ = io.Copy(io.Discard, r)
	}()
	_, err = uploadToConn(t.Context(), c1, bytes.NewReader(payload[:4]), uint64(len(payload)), digest, "short.bin")
	_ = c1.Close()
	if !errors.Is(err, io.ErrUnexpectedEOF) || !strings.Contains(err.Error(), "short.bin") {
		t.Fatalf("local short read err = %v, want io.ErrUnexpectedEOF for short.bin", err)
	}

	// An explicit server rejection already received may still override a local
	// short read.
	c2, s2 := net.Pipe()
	rejected := make(chan struct{})
	go func() {
		defer func() { _ = s2.Close() }()
		r := bufio.NewReader(s2)
		if _, err := r.ReadString('\n'); err != nil {
			return
		}
		_, _ = io.WriteString(s2, "error: forbidden: revoked\n")
		close(rejected)
	}()
	slowShort := &gatedShortReader{gate: rejected}
	_, err = uploadToConn(t.Context(), c2, slowShort, uint64(len(payload)), digest, "short.bin")
	_ = c2.Close()
	if err == nil || !strings.Contains(err.Error(), "forbidden: revoked") {
		t.Fatalf("server reject before short read err = %v, want forbidden: revoked", err)
	}
}

type gatedShortReader struct {
	gate <-chan struct{}
}

func (g *gatedShortReader) Read([]byte) (int, error) {
	<-g.gate
	return 0, io.ErrUnexpectedEOF
}

func TestControlSocketUploadAndCallOp(t *testing.T) {
	dir := shortDir(t)
	ln, err := listenControl(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	api := &localAPI{
		call: func(_ context.Context, name string, _ []byte) ([]byte, error) {
			return []byte(`{"called":"` + name + `"}`), nil
		},
		upload: func(_ context.Context, _ uint64, _ [32]byte, r io.Reader) (string, error) {
			b, err := io.ReadAll(r)
			if err != nil {
				return "", err
			}
			sum := sha256.Sum256(b)
			return "upload/" + hex.EncodeToString(sum[:]), nil
		},
	}
	go serveControl(t.Context(), ln, nil, nil, nil, nil, nil, nil, nil, nil, api)

	filePath := filepath.Join(t.TempDir(), "note.txt")
	if err := os.WriteFile(filePath, []byte("via socket"), 0o600); err != nil {
		t.Fatal(err)
	}
	blob, name, err := UploadFile(t.Context(), dir, filePath)
	if err != nil {
		t.Fatalf("UploadFile: %v", err)
	}
	if name != "note.txt" || !strings.HasPrefix(blob, "upload/") {
		t.Fatalf("blob=%q name=%q", blob, name)
	}
	out, err := CallOpContext(t.Context(), dir, "ping", "op-1", nil)
	if err != nil || string(out) != `{"called":"ping"}` {
		t.Fatalf("CallOpContext: %q %v", out, err)
	}
}
