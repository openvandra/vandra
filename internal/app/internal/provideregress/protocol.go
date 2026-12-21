package provideregress

import (
	"bytes"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/currency"
)

var ErrPrepare = errors.New("prepare_invalid")
var decimal = regexp.MustCompile(`^-?[0-9]+(\.[0-9]+)?$`)
var entryID = regexp.MustCompile(`^[a-z2-7]{26}$`)

func strict(raw []byte, target any, limit int) bool {
	if len(raw) > limit || validateJSON(raw, nil, true) != nil {
		return false
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	return decoder.Decode(target) == nil
}

func valid(text string, limit int) bool {
	return len(text) > 0 && len(text) <= limit && utf8.ValidString(text) && strings.IndexFunc(text, unicode.IsControl) < 0
}

func validList(list []string, count, size int) bool {
	if len(list) > count {
		return false
	}
	for _, text := range list {
		if !valid(text, size) {
			return false
		}
	}
	return true
}

func within(value *int, limit int) bool { return value == nil || (*value > 0 && *value <= limit) }

type Model struct {
	ID        string   `json:"id"`
	Aliases   []string `json:"aliases,omitempty"`
	Efforts   []string `json:"efforts,omitempty"`
	Window    *int     `json:"window_tokens,omitempty"`
	MaxOutput *int     `json:"max_output,omitempty"`
}

type Models struct {
	Models []Model `json:"models"`
	Fresh  int64   `json:"fresh_ms"`
}

func DecodeModels(raw []byte) (Models, error) {
	var list Models
	if !strict(raw, &list, 256<<10) || list.Models == nil || len(list.Models) > 256 || list.Fresh < 60000 || list.Fresh > 86400000 {
		return Models{}, ErrResponse
	}
	for _, model := range list.Models {
		if !valid(model.ID, 128) || !validList(model.Aliases, 4, 64) || !validList(model.Efforts, 8, 32) || !within(model.Window, 100000000) || !within(model.MaxOutput, 10000000) {
			return Models{}, ErrResponse
		}
	}
	return list, nil
}

type Coverage []string

func (models *Coverage) UnmarshalJSON(raw []byte) error {
	var all string
	if json.Unmarshal(raw, &all) == nil && all == "all" {
		*models = nil
		return nil
	}
	var ids []string
	if json.Unmarshal(raw, &ids) != nil || ids == nil || !validList(ids, len(ids), 128) {
		return ErrResponse
	}
	if len(ids) > 16 {
		ids = nil
	}
	*models = ids
	return nil
}

func (models Coverage) MarshalJSON() ([]byte, error) {
	if models == nil || len(models) > 16 {
		return json.Marshal("all")
	}
	return json.Marshal([]string(models))
}

func (models Coverage) Covers(id string) bool {
	return models == nil || len(models) > 16 || slices.Contains(models, id)
}

type Window struct {
	ID     string    `json:"id"`
	Models *Coverage `json:"models"`
	Used   *float64  `json:"used_fraction,omitempty"`
	Status string    `json:"status"`
	Resets *int64    `json:"resets_at_ms,omitempty"`
}

type Balance struct {
	Amount string `json:"amount"`
	Unit   string `json:"unit"`
}

type Status struct {
	Health   string   `json:"health"`
	Balance  *Balance `json:"balance,omitempty"`
	Windows  []Window `json:"windows"`
	Retry    *int64   `json:"retry_at_ms,omitempty"`
	Observed *int64   `json:"observed_at_ms"`
	Code     string   `json:"code,omitempty"`
}

func DecodeStatus(raw []byte, now time.Time) (Status, error) {
	var status Status
	if !strict(raw, &status, 8<<10) || status.Windows == nil || len(status.Windows) > 8 || status.Observed == nil || *status.Observed < 0 || *status.Observed > now.UnixMilli() {
		return Status{}, ErrResponse
	}
	if !slices.Contains([]string{"ok", "degraded", "down", "unknown"}, status.Health) || !slices.Contains([]string{"", "ok", "auth_failed", "unreachable", "bad_response", "rate_limited", "unsupported"}, status.Code) {
		return Status{}, ErrResponse
	}
	if status.Retry != nil && (*status.Retry < 0 || *status.Retry > now.Add(24*time.Hour).UnixMilli()) {
		return Status{}, ErrResponse
	}
	if balance := status.Balance; balance != nil {
		unit, err := currency.ParseISO(balance.Unit)
		if len(balance.Amount) > 32 || !decimal.MatchString(balance.Amount) || balance.Unit != "credits" && (err != nil || unit.String() != balance.Unit) {
			return Status{}, ErrResponse
		}
	}
	for _, window := range status.Windows {
		if window.Models == nil || !valid(window.ID, 64) || !slices.Contains([]string{"ok", "reached", "unknown"}, window.Status) || window.Used != nil && (*window.Used < 0 || *window.Used > 1) {
			return Status{}, ErrResponse
		}
		if window.Resets != nil && (*window.Resets < now.UnixMilli() || *window.Resets > now.Add(400*24*time.Hour).UnixMilli()) {
			return Status{}, ErrResponse
		}
	}
	return status, nil
}

type Attempt struct {
	ID      string `json:"attempt"`
	Agent   string `json:"agent"`
	Dialect string `json:"dialect"`
	Model   string `json:"model"`
	Effort  string `json:"effort,omitempty"`
}

type Prepared struct {
	Destination string `json:"destination"`
	Credential  bool   `json:"credential"`
	Window      *int   `json:"window_tokens,omitempty"`
}

func decodePrepare(raw []byte, eligible []Destination, pin *Destination) (Prepared, Destination, error) {
	var reply struct {
		Destination string `json:"destination"`
		Credential  *bool  `json:"credential"`
		Window      *int   `json:"window_tokens"`
	}
	if !strict(raw, &reply, 8<<10) || reply.Credential == nil || !within(reply.Window, 100000000) {
		return Prepared{}, Destination{}, ErrPrepare
	}
	for _, dest := range eligible {
		candidate, err := Parse(reply.Destination, dest.local, dest.base.Scheme == "http")
		if err == nil && dest.Allows(candidate) && (pin == nil || pin.Allows(candidate) && candidate.Allows(*pin)) {
			return Prepared{reply.Destination, *reply.Credential, reply.Window}, candidate, nil
		}
	}
	return Prepared{}, Destination{}, ErrPrepare
}
