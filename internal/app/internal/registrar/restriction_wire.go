package registrar

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"maps"
	"slices"
	"strings"
)

// Keys are derived from the records. Encoding them twice would charge the
// origin and permission against the reserved fallback space twice.
func (s Restrictions) Encode() []byte {
	out := []byte("R1")
	put := func(v any) {
		raw, err := json.Marshal(v)
		if err != nil {
			panic(err)
		}
		out = binary.BigEndian.AppendUint16(out, uint16(len(raw)))
		out = append(out, raw...)
	}
	out = binary.BigEndian.AppendUint16(out, uint16(len(s.Rows)))
	for _, k := range slices.Sorted(maps.Keys(s.Rows)) {
		put(s.Rows[k])
	}
	out = binary.BigEndian.AppendUint16(out, uint16(len(s.Cells)))
	for _, k := range slices.Sorted(maps.Keys(s.Cells)) {
		c := s.Cells[k]
		put(k)
		put(c.Evidence)
		out = binary.BigEndian.AppendUint16(out, uint16(len(c.Origins)))
		for _, id := range slices.Sorted(maps.Keys(c.Origins)) {
			put(c.Origins[id])
		}
	}
	out = binary.BigEndian.AppendUint16(out, uint16(len(s.Retired)))
	for _, k := range slices.Sorted(maps.Keys(s.Retired)) {
		put(k)
	}
	return out
}

func DecodeRestrictions(b []byte) (Restrictions, error) {
	var s Restrictions
	if len(b) > 9<<20 || !bytes.HasPrefix(b, []byte("R1")) {
		return s, ErrInvalid
	}
	data := b[2:]
	count := func() int {
		if len(data) < 2 {
			return -1
		}
		n := int(binary.BigEndian.Uint16(data))
		data = data[2:]
		return n
	}
	get := func(v any, limit int) bool {
		n := count()
		if n <= 0 || n > limit || n > len(data) {
			return false
		}
		chunk := data[:n]
		data = data[n:]
		return json.Unmarshal(chunk, v) == nil
	}
	rows := count()
	if rows < 0 || rows > MaxRestrictions {
		return s, ErrInvalid
	}
	for range rows {
		var r Restriction
		if !get(&r, 510) || r.Effect == "isolate" || s.Hold(r) != CodeOK {
			return Restrictions{}, ErrInvalid
		}
	}
	cells := count()
	if cells < 0 || cells > MaxCells {
		return Restrictions{}, ErrInvalid
	}
	for range cells {
		var key string
		var e Evidence
		if !get(&key, 2048) || !get(&e, 6140) {
			return Restrictions{}, ErrInvalid
		}
		i, g, _ := strings.Cut(key, "/")
		origins := count()
		if origins < 0 || origins > MaxOrigins {
			return Restrictions{}, ErrInvalid
		}
		if origins == 0 && s.MergeIsolation(i, g, e, nil) != CodeOK {
			return Restrictions{}, ErrInvalid
		}
		for range origins {
			var r Restriction
			if !get(&r, 478) || s.MergeIsolation(i, g, e, &r) != CodeOK {
				return Restrictions{}, ErrInvalid
			}
		}
	}
	retired := count()
	if retired < 0 || retired > MaxRetired {
		return Restrictions{}, ErrInvalid
	}
	for range retired {
		var k string
		if !get(&k, 2048) {
			return Restrictions{}, ErrInvalid
		}
		if s.Retired == nil {
			s.Retired = map[string]bool{}
		}
		s.Retired[k] = true
	}
	if len(data) != 0 || !s.valid() || !bytes.Equal(s.Encode(), b) {
		return Restrictions{}, ErrInvalid
	}
	return s, nil
}
