package node

import (
	"bufio"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app"
)

type uploadHandler func(ctx context.Context, size uint64, digest [32]byte, r io.Reader) (string, error)

// UploadFile streams a local regular file to the running Node's upload
// store over the control socket and returns its "upload/<sha256>" blob
// name and base filename.
func UploadFile(ctx context.Context, dir, path string) (blob, name string, err error) {
	if err := ctx.Err(); err != nil {
		return "", "", err
	}
	f, info, err := openRegularUpload(path)
	if err != nil {
		return "", "", err
	}
	defer func() { _ = f.Close() }()
	size := uint64(info.Size())
	if err := checkUploadSize(size); err != nil {
		return "", "", err
	}
	digest, _, err := state.HashBlob(ctx, f, size, app.UploadChunkSize())
	if err != nil {
		return "", "", err
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return "", "", err
	}
	if err := ctx.Err(); err != nil {
		return "", "", err
	}
	conn, err := dialControl(dir)
	if err != nil {
		return "", "", err
	}
	defer func() { _ = conn.Close() }()
	blob, err = uploadToConn(ctx, conn, f, size, digest, path)
	if err != nil {
		return "", "", err
	}
	return blob, filepath.Base(path), nil
}

func checkUploadSize(size uint64) error {
	if size > app.MaxUploadSize() {
		return errors.New("too_large: the file is larger than the protocol carries")
	}
	return nil
}

type uploadReply struct {
	blob   string
	err    error
	server bool
}

func uploadToConn(ctx context.Context, conn net.Conn, f io.Reader, size uint64, digest [32]byte, path string) (string, error) {
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	if err := setConnDeadline(ctx, conn, callTimeout); err != nil {
		return "", err
	}
	if _, err := fmt.Fprintf(conn, "upload %d %s\n", size, hex.EncodeToString(digest[:])); err != nil {
		return "", err
	}

	// Read the single response line concurrently so an early or mid-stream
	// server rejection is surfaced instead of a broken-pipe write error.
	replyCh := make(chan uploadReply, 1)
	go func() {
		answer, err := bufio.NewReader(io.LimitReader(conn, maxControlAnswer)).ReadString('\n')
		if err != nil {
			replyCh <- uploadReply{err: err}
			return
		}
		answer = strings.TrimSpace(answer)
		if msg, ok := strings.CutPrefix(answer, "error: "); ok {
			// Record the server error before closing the connection so the
			// writer sees the real rejection even if SetDeadline races Close.
			replyCh <- uploadReply{err: errors.New(msg), server: true}
			_ = conn.Close()
			return
		}
		replyCh <- uploadReply{blob: answer}
	}()

	buf := make([]byte, min(uint64(app.UploadChunkSize()), max(size, 1)))
	var sent uint64
	for sent < size {
		select {
		case rep := <-replyCh:
			if rep.err != nil {
				return "", rep.err
			}
			return rep.blob, nil
		default:
		}
		if err := setConnDeadline(ctx, conn, callTimeout); err != nil {
			return "", preferServerReplyError(replyCh, err)
		}
		want := int(min(uint64(len(buf)), size-sent))
		n, rerr := io.ReadFull(f, buf[:want])
		if rerr != nil {
			_ = conn.Close()
			return "", preferServerReplyError(replyCh, fmt.Errorf("read %s: %w", path, rerr))
		}
		if _, werr := conn.Write(buf[:n]); werr != nil {
			return "", preferServerReplyError(replyCh, werr)
		}
		sent += uint64(n)
	}
	// Refresh the deadline before waiting for the single response line.
	// Ignore errors here: once all bytes are sent, a peer that already replied
	// and closed the connection (such as net.Pipe) fails SetDeadline even
	// though the reader goroutine already has or is delivering the reply.
	_ = setConnDeadline(ctx, conn, callTimeout)
	rep := <-replyCh
	return rep.blob, rep.err
}

func preferServerReplyError(replyCh <-chan uploadReply, fallback error) error {
	select {
	case rep := <-replyCh:
		if rep.server && rep.err != nil {
			return rep.err
		}
	case <-time.After(200 * time.Millisecond):
	}
	return fallback
}

func setConnDeadline(ctx context.Context, conn net.Conn, fallback time.Duration) error {
	deadline := time.Now().Add(fallback)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	return conn.SetDeadline(deadline)
}

func serveLocalUpload(parent context.Context, conn net.Conn, reader io.Reader, header string, handle uploadHandler) {
	sizeStr, digestHex, ok := strings.Cut(header, " ")
	if !ok || strings.Contains(digestHex, " ") || len(digestHex) != 64 {
		_, _ = fmt.Fprintln(conn, "error: invalid local upload")
		return
	}
	size, err := strconv.ParseUint(sizeStr, 10, 64)
	if err != nil {
		_, _ = fmt.Fprintln(conn, "error: invalid local upload size")
		return
	}
	digestBytes, err := hex.DecodeString(digestHex)
	if err != nil || len(digestBytes) != 32 {
		_, _ = fmt.Fprintln(conn, "error: invalid local upload digest")
		return
	}
	var digest [32]byte
	copy(digest[:], digestBytes)
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	_ = conn.SetDeadline(time.Time{})
	r := &deadlineReader{conn: conn, r: io.LimitReader(reader, int64(size))}
	blob, err := handle(ctx, size, digest, r)
	_ = conn.SetWriteDeadline(time.Now().Add(controlTimeout))
	if err != nil {
		_, _ = fmt.Fprintln(conn, "error: "+strings.NewReplacer("\n", " ", "\r", " ").Replace(err.Error()))
		return
	}
	_, _ = fmt.Fprintln(conn, blob)
}

type deadlineReader struct {
	conn net.Conn
	r    io.Reader
}

func (d *deadlineReader) Read(p []byte) (int, error) {
	_ = d.conn.SetReadDeadline(time.Now().Add(callTimeout))
	return d.r.Read(p)
}
