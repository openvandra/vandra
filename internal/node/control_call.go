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

	"github.com/openvandra/vandra/internal/app"
)

const (
	maxCallBody   = 1 << 20
	maxCallName   = 256
	maxCallOp     = 64
	maxCallLine   = len("call   \n") + maxCallName + maxCallOp + maxCallBody
	maxCallAnswer = 8 << 20
	callTimeout   = 2 * time.Minute
)

func validCallName(name string) bool {
	return len(name) > 0 && len(name) <= maxCallName && !strings.ContainsAny(name, " \t\r\n")
}

// Call uses only the local control socket. The Node supplies the device
// identity and never takes one from the request.
func Call(dir, name string, request []byte) ([]byte, error) {
	return CallOp(dir, name, "", request)
}

// CallOp is Call under op, when set: a command sent again with the same
// op runs once, and its first answer is given again.
func CallOp(dir, name, op string, request []byte) ([]byte, error) {
	if !validCallName(name) || len(request) > maxCallBody {
		return nil, errors.New("invalid method name or request too large")
	}
	if op != "" && !app.ValidOp(op) {
		return nil, errors.New("an op is 1 to 64 letters, digits, '.', '-' or '_'")
	}
	if request == nil {
		request = []byte("{}")
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, request); err != nil || compact.Bytes()[0] != '{' {
		return nil, errors.New("expected a JSON object")
	}
	if op != "" {
		name += " " + op
	}
	answer, err := ask(dir, "call "+name+" "+compact.String(), maxCallLine, maxCallAnswer)
	return []byte(answer), err
}

func serveLocalCall(ctx context.Context, out io.Writer, line string, call func(context.Context, string, []byte) ([]byte, error)) {
	name, body, ok := strings.Cut(line, " ")
	// An op the caller names comes between the name and the body.
	if op, rest, named := strings.Cut(body, " "); ok && named && !strings.HasPrefix(body, "{") {
		if !app.ValidOp(op) {
			_, _ = fmt.Fprintln(out, "error: invalid local call")
			return
		}
		ctx, body = app.WithOp(ctx, op), rest
	}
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
