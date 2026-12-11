package claude

import (
	"encoding/hex"
	"encoding/json"
	"slices"
	"time"
)

const (
	maxRetryEntries = 64
	maxRetryPoints  = 32
	maxRetryMessage = 4 << 10
	maxRetryBytes   = 4 << 20
)

type retryEntry struct {
	data []byte
	used time.Time
}

func (a *Agent) retryPoints(key string) []retryPoint {
	if key == "" {
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.readRetry(key, time.Now())
}

func (a *Agent) readRetry(key string, now time.Time) []retryPoint {
	e := a.retries[key]
	if e == nil {
		return nil
	}
	if now.Sub(e.used) >= keptTTL {
		delete(a.retries, key)
		return nil
	}
	e.used = now
	return decodeRetry(e.data)
}

func decodeRetry(b []byte) []retryPoint {
	var points []retryPoint
	if json.Unmarshal(b, &points) != nil || len(points) > maxRetryPoints {
		return nil
	}
	for _, point := range points {
		anchor, err := hex.DecodeString(point.Anchor)
		thinking, thinkingErr := hex.DecodeString(point.Thinking)
		if err != nil || thinkingErr != nil || len(anchor) != 32 || len(thinking) != 32 || point.Bytes <= 0 || point.Bytes > 16<<20 || len(point.Messages) == 0 || len(point.Messages) > 2 {
			return nil
		}
		if point.SignatureBytes < 0 || point.SignatureBytes > 16<<20 {
			return nil
		}
		if point.SignatureBytes > 0 {
			signature, err := hex.DecodeString(point.Signature)
			if err != nil || len(signature) != 32 {
				return nil
			}
		}
		for _, message := range point.Messages {
			if !retryMessage(message) {
				return nil
			}
		}
	}
	return points
}

// A zero byte count forgets the earlier answer to this input. Repeating an
// input can produce a different answer without a retry, even on another run.
func (a *Agent) saveRetryPoint(key string, point retryPoint) error {
	if a.Engine == "" || key == "" {
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	now := time.Now()
	points := a.readRetry(key, now)
	before := len(points)
	points = slices.DeleteFunc(points, func(p retryPoint) bool { return p.Anchor == point.Anchor })
	if point.Bytes > 0 {
		points = append(points, point)
	} else if len(points) == before {
		return nil
	}
	if len(points) == 0 {
		delete(a.retries, key)
		return nil
	}
	b, err := json.Marshal(points[max(0, len(points)-maxRetryPoints):])
	if err != nil {
		return err
	}
	if a.retries == nil {
		a.retries = map[string]*retryEntry{}
	}
	a.retries[key] = &retryEntry{data: b, used: now}
	a.trimRetries(now)
	return nil
}

func (a *Agent) trimRetries(now time.Time) {
	for {
		total := 0
		var oldest *retryEntry
		var victim string
		for key, e := range a.retries {
			if now.Sub(e.used) >= keptTTL {
				delete(a.retries, key)
				continue
			}
			total += len(e.data)
			if oldest == nil || e.used.Before(oldest.used) {
				oldest, victim = e, key
			}
		}
		if total <= maxRetryBytes && len(a.retries) <= maxRetryEntries {
			return
		}
		delete(a.retries, victim)
	}
}
