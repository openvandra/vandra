package agentplugin

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"

	"github.com/openvandra/vandra/internal/bridge"
)

// relayLog logs what plugin p writes to its standard error. An Exit's
// plugin may say only its registered events; a Node's own, anything. It
// says whether a Node's own reported a fault in its code: other panics
// carry any error, the machine's included.
func (p *Plugin) relayLog(r io.Reader) bool {
	if p.textOnly {
		_, _ = io.Copy(io.Discard, r)
		return false
	}
	if !p.init.Exit {
		panicked := false
		sc := bufio.NewScanner(r)
		sc.Buffer(make([]byte, 0, 4096), maxLogLine)
		for sc.Scan() {
			panicked = panicked || bytes.HasPrefix(sc.Bytes(), []byte("panic: runtime error:"))
			p.log.Info("agent plugin", "said", sc.Text())
		}
		// A line too long ends the scan; drain the rest so the plugin never
		// blocks writing it.
		_, _ = io.Copy(io.Discard, r)
		return panicked
	}
	sc := bufio.NewReaderSize(r, maxLogLine)
	var lines, size int64
	var long, panicked bool
	for {
		b, err := sc.ReadSlice('\n')
		if len(b) == 0 {
			break
		}
		if err == bufio.ErrBufferFull {
			long = true
			size += int64(len(b))
			continue
		}
		if !long && (bytes.HasPrefix(b, []byte("panic:")) || bytes.HasPrefix(b, []byte("fatal error:"))) {
			p.log.Warn("agent plugin panicked")
			panicked = true
		} else if !panicked && (long || !p.event(b)) {
			lines++
			size += int64(len(b))
		}
		long = false
	}
	if lines > 0 {
		p.log.Warn("agent plugin log dropped", "lines", lines, "bytes", size)
	}
	return false
}

func (p *Plugin) event(line []byte) bool {
	var raw map[string]json.RawMessage
	if json.Unmarshal(line, &raw) != nil {
		return false
	}
	fields := make(map[string]string, len(raw))
	for k, b := range raw {
		var v string
		if len(b) > 0 && b[0] == '"' {
			if json.Unmarshal(b, &v) != nil {
				return false
			}
		} else {
			v = string(b)
		}
		fields[k] = v
	}
	attrs, ok := bridge.Diagnostic(fields["msg"], fields)
	if ok {
		p.log.Info(fields["msg"], attrs...)
	}
	return ok
}
