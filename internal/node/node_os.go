package node

import (
	"bytes"
	"encoding/json"
	"runtime"

	"github.com/Bowl42/keywire/go"
)

type deviceMetadata struct {
	OS   string `json:"os,omitempty"`
	Node string `json:"node,omitempty"`
}

func osMeta(os string) []byte {
	if os == "" {
		return nil
	}
	return encodeDeviceMeta(deviceMetadata{OS: os})
}

func appMeta(node keywire.Key) []byte {
	return encodeDeviceMeta(deviceMetadata{OS: nodeOS(), Node: node.String()})
}

func encodeDeviceMeta(meta deviceMetadata) []byte {
	b, _ := json.Marshal(meta)
	return b
}

func decodeDeviceMeta(meta []byte) deviceMetadata {
	var value deviceMetadata
	if trimmed := bytes.TrimSpace(meta); len(trimmed) == 0 || trimmed[0] != '{' || json.Unmarshal(trimmed, &value) != nil {
		return deviceMetadata{OS: string(meta)}
	}
	return value
}

func metaOS(meta []byte) string { return decodeDeviceMeta(meta).OS }

func nodeOS() string {
	switch runtime.GOOS {
	case "darwin":
		return "macos"
	case "windows", "linux":
		return runtime.GOOS
	default:
		return ""
	}
}
