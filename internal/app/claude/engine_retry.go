package claude

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"hash"

	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// retryPoint records only native additions and the hash of reasoning a retry
// discarded. The requester's history remains the source of the conversation.
type retryPoint struct {
	Anchor         string            `json:"anchor"`
	Bytes          int               `json:"bytes"`
	Thinking       string            `json:"thinking"`
	SignatureBytes int               `json:"signature_bytes"`
	Signature      string            `json:"signature"`
	Messages       []json.RawMessage `json:"messages"`
}

func retryItem(h hash.Hash, item *apppb.BridgeItem) {
	b, _ := proto.MarshalOptions{Deterministic: true}.Marshal(item)
	var size [8]byte
	binary.BigEndian.PutUint64(size[:], uint64(len(b)))
	h.Write(size[:])
	h.Write(b)
}

func retryDigest(items []*apppb.BridgeItem) string {
	h := sha256.New()
	for _, item := range items {
		retryItem(h, item)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// retrySaid verifies the discarded prefix before applying native replay info.
// A caller can omit or edit reasoning; that must not apply a different retry.
func retrySaid(said []any, point retryPoint) ([]any, bool) {
	left := point.Bytes
	h := sha256.New()
	for _, block := range said {
		thinking, ok := block.(thinkingBlock)
		if !ok || left == 0 {
			break
		}
		n := min(left, len(thinking.Thinking))
		h.Write([]byte(thinking.Thinking[:n]))
		left -= n
	}
	if left != 0 || hex.EncodeToString(h.Sum(nil)) != point.Thinking {
		return said, false
	}
	left = point.Bytes
	for left > 0 {
		thinking := said[0].(thinkingBlock)
		if left >= len(thinking.Thinking) {
			left -= len(thinking.Thinking)
			said = said[1:]
			continue
		}
		thinking.Thinking = thinking.Thinking[left:]
		// Streaming callers concatenate signature deltas; non-streaming
		// callers may retain only the final signature. Accept either shape.
		if point.SignatureBytes > 0 && len(thinking.Signature) > point.SignatureBytes {
			sum := sha256.Sum256([]byte(thinking.Signature[:point.SignatureBytes]))
			if hex.EncodeToString(sum[:]) == point.Signature {
				thinking.Signature = thinking.Signature[point.SignatureBytes:]
			}
		}
		said[0] = thinking
		left = 0
	}
	return said, true
}

// retryMessage admits only the text-only user messages native retries emit.
func retryMessage(raw json.RawMessage) bool {
	if len(raw) == 0 || len(raw) > maxRetryMessage {
		return false
	}
	var message struct {
		Role    string          `json:"role"`
		Content json.RawMessage `json:"content"`
	}
	if json.Unmarshal(raw, &message) != nil || message.Role != "user" {
		return false
	}
	var text string
	if json.Unmarshal(message.Content, &text) == nil {
		return text != ""
	}
	var blocks []struct{ Type, Text string }
	if json.Unmarshal(message.Content, &blocks) != nil || len(blocks) == 0 {
		return false
	}
	for _, block := range blocks {
		if block.Type != "text" || block.Text == "" {
			return false
		}
	}
	return true
}
