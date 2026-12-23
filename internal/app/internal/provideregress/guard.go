package provideregress

import (
	"bytes"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"sync"
)

var ErrReflected = errors.New("credential_reflected")

type guard []string

var basicToken = regexp.MustCompile(`(?i)basic +([a-z0-9+/_-]+)`)

func encodings(secret string) guard {
	if secret == "" {
		return nil
	}
	values := guard{secret, hex.EncodeToString([]byte(secret))}
	for _, value := range []string{secret, ":" + secret, secret + ":"} {
		for _, codec := range []*base64.Encoding{base64.RawStdEncoding, base64.RawURLEncoding} {
			values = append(values, codec.EncodeToString([]byte(value)))
		}
	}
	return values
}

func (values guard) contains(text string) bool {
	if len(values) == 0 {
		return false
	}
	if strings.Contains(text, "%") {
		var decoded strings.Builder
		var octet [1]byte
		for index := 0; index < len(text); index++ {
			if text[index] == '%' && index+2 < len(text) {
				if _, err := hex.Decode(octet[:], []byte(text[index+1:index+3])); err == nil {
					decoded.WriteByte(octet[0])
					index += 2
					continue
				}
			}
			decoded.WriteByte(text[index])
		}
		if values.matches(decoded.String()) {
			return true
		}
	}
	return values.matches(text)
}

func (values guard) matches(text string) bool {
	for _, value := range values {
		if strings.Contains(text, value) {
			return true
		}
	}
	if len(text) < len(values[0]) {
		return false
	}
	lower := strings.ToLower(text)
	if strings.Contains(lower, values[1]) {
		return true
	}
	if !strings.Contains(lower, "basic ") {
		return false
	}
	for {
		indexes := basicToken.FindStringSubmatchIndex(text)
		if indexes == nil {
			return false
		}
		token := text[indexes[2]:indexes[3]]
		for _, codec := range []*base64.Encoding{base64.RawStdEncoding, base64.RawURLEncoding} {
			raw, err := codec.DecodeString(token)
			if err == nil && bytes.Contains(raw, []byte(values[0])) {
				return true
			}
		}
		text = text[indexes[1]:]
	}
}

func (values guard) headers(headers http.Header) bool {
	for name, entries := range headers {
		if values.contains(name) {
			return true
		}
		for _, value := range entries {
			if values.contains(value) {
				return true
			}
		}
	}
	return false
}

const logLimit = 1 << 20

type Stderr struct {
	mu                   sync.Mutex
	data                 []byte
	start, used, pending int
	overflow, disabled   bool
	secrets              []guard
}

func (log *Stderr) SetSecrets(secrets []string) {
	log.mu.Lock()
	defer log.mu.Unlock()
	log.secrets = nil
	log.disabled = false
	for _, secret := range secrets {
		log.add(secret)
	}
	log.overflow = log.pending > 0 || log.overflow
	log.start, log.used, log.pending = 0, 0, 0
}

func (log *Stderr) add(key string) {
	if key == "" {
		return
	}
	for _, secret := range log.secrets {
		if secret[0] == key {
			return
		}
	}
	if len(log.secrets) >= 128 || len(key) > 8192 {
		log.disabled = true
		return
	}
	log.secrets = append(log.secrets, encodings(key))
}

func (log *Stderr) append(data []byte) {
	if len(log.data) == 0 {
		log.data = make([]byte, logLimit)
	}
	if excess := log.used + log.pending + len(data) - logLimit; excess > 0 {
		log.start = (log.start + excess) % logLimit
		log.used -= excess
	}
	offset := (log.start + log.used + log.pending) % logLimit
	copied := copy(log.data[offset:], data)
	copy(log.data, data[copied:])
	log.pending += len(data)
}

func (log *Stderr) read(offset, size int) string {
	offset %= logLimit
	if offset+size <= logLimit {
		return string(log.data[offset : offset+size])
	}
	return string(log.data[offset:]) + string(log.data[:offset+size-logLimit])
}

func (log *Stderr) Write(data []byte) (int, error) {
	log.mu.Lock()
	defer log.mu.Unlock()
	size := len(data)
	if log.disabled {
		return size, nil
	}
	for len(data) > 0 {
		fragment, rest, complete := bytes.Cut(data, []byte{'\n'})
		data = rest
		if len(fragment)+log.pending >= logLimit {
			log.overflow = true
		}
		if !log.overflow {
			log.append(fragment)
		}
		if !complete {
			break
		}
		line := log.read(log.start+log.used, log.pending)
		for _, secret := range log.secrets {
			if secret.contains(line) {
				log.overflow = true
				break
			}
		}
		if log.overflow {
			log.pending = 0
			log.append([]byte("[masked]"))
		}
		log.append([]byte{'\n'})
		log.used += log.pending
		log.pending = 0
		log.overflow = false
	}
	return size, nil
}

func (log *Stderr) String() string {
	log.mu.Lock()
	defer log.mu.Unlock()
	if log.disabled {
		return ""
	}
	return log.read(log.start, log.used)
}
