package app

import (
	"strings"
	"unicode/utf8"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const answerSecretCommand = "request.answerSecret"

// answerSecret handles command "request.answerSecret": it writes the values
// a SecretRequest asks for to files of their own and marks it saved. No
// row, outcome, log or error carries a value.
func (a *App) answerSecret(tx state.Tx, peer keywire.Peer, m *apppb.AnswerSecret) error {
	r, ok, err := loadRequest(tx, m.GetRequestId())
	switch {
	case err != nil:
		return err
	case !ok:
		return &state.Rejection{Code: "not_found", Message: "no pending request " + m.GetRequestId()}
	case r.GetAnswer() != nil:
		return &state.Rejection{Code: "answered", Message: "the request was already answered"}
	case r.GetSecret() == nil:
		return invalid("the request does not ask for a secret")
	}
	fields, values, err := secretValues(r.GetSecret(), m.GetValues())
	if err != nil {
		return err
	}
	written, err := a.writeSecrets(r.GetSessionId(), r.GetId(), fields, values)
	if err != nil {
		return err
	}
	if r.GetSecret().GetReference() {
		if err := putSecretRefs(tx, r.GetSessionId(), r.GetId(), fields); err != nil {
			removeAll(written)
			return err
		}
	}
	r.Answer = &apppb.Answer{OptionId: secretSaved}
	b, err := proto.Marshal(r)
	if err != nil {
		removeAll(written)
		return err
	}
	if err := tx.Put(requests, r.GetId(), b); err != nil {
		removeAll(written)
		return err
	}
	s, err := loadSession(tx, r.GetSessionId())
	if err != nil && !isNotFound(err) {
		removeAll(written)
		return err
	}
	if err := requestClosed(tx, s, r, apppb.RequestOutcome_REQUEST_OUTCOME_ANSWERED, false); err != nil {
		removeAll(written)
		return err
	}
	return nil
}

// secretValues checks values against what r asks for, one for each of
// its fields, and gives them by field.
func secretValues(r *apppb.SecretRequest, values []*apppb.SecretValue) ([]string, map[string]string, error) {
	if len(values) != len(r.GetFields()) {
		return nil, nil, invalid("give one value for each field")
	}
	got := make(map[string]string, len(values))
	for _, v := range values {
		if _, twice := got[v.GetName()]; twice {
			return nil, nil, invalid("a field is given twice: " + truncate(v.GetName(), 40))
		}
		got[v.GetName()] = v.GetValue()
	}
	fields := make([]string, 0, len(values))
	for _, f := range r.GetFields() {
		v, ok := got[f.GetName()]
		switch {
		case !ok:
			return nil, nil, invalid("no value for " + f.GetName())
		case v == "" || !utf8.ValidString(v):
			return nil, nil, invalid("the value for " + f.GetName() + " is empty or not text")
		case f.GetMultiline() && len(v) > maxSecretText:
			return nil, nil, invalid("the value for " + f.GetName() + " must be at most 65536 bytes")
		case !f.GetMultiline() && (len(v) > maxSecretLine || strings.ContainsAny(v, "\r\n")):
			return nil, nil, invalid("the value for " + f.GetName() + " must be one line of at most 8192 bytes")
		}
		fields = append(fields, f.GetName())
	}
	return fields, got, nil
}
