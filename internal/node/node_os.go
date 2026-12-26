package node

import (
	"bytes"
	"encoding/json"
	"runtime"

	"github.com/openvandra/keywire/go"
)

type deviceMetadata struct {
	AdmissionPlugin  string `json:"admission_plugin,omitempty"`
	AdmissionSubject string `json:"admission_subject,omitempty"`
	OS               string `json:"os,omitempty"`
	App              string `json:"app,omitempty"`
}

func osMeta(os string) []byte {
	if os == "" {
		return nil
	}
	return encodeDeviceMeta(deviceMetadata{OS: os})
}

func nodeMeta(app keywire.Key) []byte {
	meta := deviceMetadata{OS: nodeOS()}
	if app != (keywire.Key{}) {
		meta.App = app.String()
	}
	return encodeDeviceMeta(meta)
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
