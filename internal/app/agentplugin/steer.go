package agentplugin

import (
	"bytes"
	"encoding/json"
	"unicode/utf8"

	"github.com/openvandra/vandra/internal/app"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

// The routing decoder accepts case aliases and merges repeated fields.
// Only the original frame can prove that exactly one outcome was sent.
func (m *message) steeringReceipt(out proto.Message) error {
	if !utf8.Valid(m.frame) {
		return app.ErrSteerUnconfirmed
	}
	envelope := receiptFields(m.frame)
	if len(envelope) != 3 || envelope["jsonrpc"] == nil || envelope["id"] == nil {
		return app.ErrSteerUnconfirmed
	}
	if result := envelope["result"]; result != nil {
		if out == nil || result[0] != '{' || protojson.Unmarshal(result, out) != nil {
			return app.ErrSteerUnconfirmed
		}
		return nil
	}
	failure := receiptFields(envelope["error"])
	text := failure["message"]
	if len(failure) != 3 || failure["code"] == nil || len(text) == 0 || text[0] != '"' {
		return app.ErrSteerUnconfirmed
	}
	data := receiptFields(failure["data"])
	if len(data) != 1 || data["kind"] == nil || m.Error == nil {
		return app.ErrSteerUnconfirmed
	}
	return steeringFromWire(m.Error)
}

// The frame has already passed JSON syntax validation. None of the
// objects in a steering acknowledgement has more than three members.
func receiptFields(raw []byte) map[string]json.RawMessage {
	d := json.NewDecoder(bytes.NewReader(raw))
	if tok, err := d.Token(); err != nil || tok != json.Delim('{') {
		return nil
	}
	fields := make(map[string]json.RawMessage, 3)
	for d.More() {
		tok, err := d.Token()
		key, ok := tok.(string)
		if err != nil || !ok || len(fields) == 3 || fields[key] != nil {
			return nil
		}
		var value json.RawMessage
		if d.Decode(&value) != nil {
			return nil
		}
		fields[key] = value
	}
	return fields
}
