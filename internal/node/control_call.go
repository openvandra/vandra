package node

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
)

const (
	maxCallBody   = 1 << 20
	maxCallName   = 256
	maxCallLine   = len("call  \n") + maxCallName + maxCallBody
	maxCallAnswer = 8 << 20
	callTimeout   = 2 * time.Minute
)

func validCallName(name string) bool {
	return len(name) > 0 && len(name) <= maxCallName && !strings.ContainsAny(name, " \t\r\n")
}

// Call uses only the local control socket. The Node supplies the device
// identity and never takes one from the request.
func Call(dir, name string, request []byte) ([]byte, error) {
	if !validCallName(name) || len(request) > maxCallBody {
		return nil, errors.New("invalid method name or request too large")
	}
	if request == nil {
		request = []byte("{}")
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, request); err != nil || compact.Bytes()[0] != '{' {
		return nil, errors.New("expected a JSON object")
	}
	answer, err := ask(dir, "call "+name+" "+compact.String(), maxCallLine, maxCallAnswer)
	return []byte(answer), err
}

func serveLocalCall(ctx context.Context, out io.Writer, line string, call func(context.Context, string, []byte) ([]byte, error)) {
	name, body, ok := strings.Cut(line, " ")
	if !ok || !validCallName(name) || len(body) > maxCallBody || !strings.HasPrefix(body, "{") || !json.Valid([]byte(body)) {
		_, _ = fmt.Fprintln(out, "error: invalid local call")
		return
	}
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	answer, err := call(ctx, name, []byte(body))
	switch {
	case err != nil:
		_, _ = fmt.Fprintln(out, "error: "+strings.NewReplacer("\n", " ", "\r", " ").Replace(err.Error()))
	case len(answer) >= maxCallAnswer:
		_, _ = fmt.Fprintln(out, "error: local answer too large")
	default:
		_, _ = out.Write(append(answer, '\n'))
	}
}
