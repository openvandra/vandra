package node

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// ErrHealthUnsupported reports that a Node answered on the control socket,
// but is an older build that does not implement the health request.
var ErrHealthUnsupported = errors.New("node: running Node does not support health checks")

// Runner values identify what started the Node.
const (
	RunnerManual  = "manual"
	RunnerApp     = "app"
	RunnerService = "service"
)

// HealthInfo describes a running Node without changing any on-disk state.
type HealthInfo struct {
	Status  string `json:"status"`
	Runner  string `json:"runner"`
	Service string `json:"service,omitempty"`
	PID     int    `json:"pid"`
	Version string `json:"version,omitempty"`
	Built   int64  `json:"built,omitempty"`
	Dir     string `json:"dir"`
	Listen  string `json:"listen,omitempty"`
	Node    string `json:"node,omitempty"`
	Network string `json:"network,omitempty"`
}

// Health queries the running Node in dir over the control socket without
// mutating state or creating files.
func Health(dir string) (HealthInfo, error) {
	answer, err := Ask(dir, "health")
	if err != nil {
		if strings.TrimSpace(err.Error()) == "unknown request" {
			return HealthInfo{Status: "ok", Runner: "unknown", Dir: resolved(dir)}, ErrHealthUnsupported
		}
		return HealthInfo{}, err
	}
	var info HealthInfo
	if err := json.Unmarshal([]byte(answer), &info); err != nil {
		return HealthInfo{}, fmt.Errorf("node: malformed health response: %w", err)
	}
	return info, nil
}
