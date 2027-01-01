package app

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/uri"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const requestSecretCommand = "request.secret"

const (
	// secretSaved is the answer the Node records on a SecretRequest once
	// it has written its values; secretDecline the user's no.
	secretSaved   = "saved"
	secretDecline = "decline"
	// maxSecretFields bounds the values one card asks for.
	maxSecretFields = 8
	// maxSecretLine and maxSecretText bound a value of one line, and of
	// several, such as a private key.
	maxSecretLine = 8 << 10
	maxSecretText = 64 << 10
	// maxSecretLabel, maxSecretReason and maxSecretURL bound what a card
	// says.
	maxSecretLabel  = 200
	maxSecretReason = 2000
	maxSecretURL    = 2048
	// secretWait is how long a card waits for the user unless the agent
	// says, and maxSecretWait the longest it may.
	secretWait    = 10 * time.Minute
	maxSecretWait = time.Hour
	// secretValueField names the one value of a card that lists no fields.
	secretValueField = "value"
)

var secretFieldName = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]{0,31}$`)

type secretArgs struct {
	Label     string           `json:"label"`
	Reason    string           `json:"reason"`
	URL       string           `json:"url"`
	Fields    []secretFieldArg `json:"fields"`
	Value     *string          `json:"value"`
	TimeoutS  int              `json:"timeout_s"`
	Reference bool
}

type secretFieldArg struct {
	Name      string `json:"name"`
	Label     string `json:"label"`
	Secret    *bool  `json:"secret"`
	Multiline bool   `json:"multiline"`
}

// secretResult is what request_secret answers.
type secretResult struct {
	Status string            `json:"status"`
	File   string            `json:"file,omitempty"`
	Files  map[string]string `json:"files,omitempty"`
	Ref    string            `json:"ref,omitempty"`
	Refs   map[string]string `json:"refs,omitempty"`
	Note   string            `json:"note,omitempty"`
}

const (
	secretDeclinedNote = "The user declined. Do not ask for it in the conversation or any other way; go on without it, or stop and say what you needed it for."
	secretTimedOutNote = "No one answered in time. Ask again only if you still need it."
	secretSavedNote    = "Read it only inside the command that uses it, as \"$(cat <file>)\"; never print, echo or copy it. It is removed after 24 hours or when this session is archived."
	secretPastedNote   = "This value is already in the conversation, which you and every device of the user's Network can read. Never repeat the value itself; if it is a lasting credential, suggest the user replace it. "
)

// secretTool asks the user, in a private card, for values only they
// have, and answers with the files the Node wrote them to.
func (a *App) secretTool(ctx context.Context, session string, ask asker, args json.RawMessage) (string, error) {
	var q apppb.OpenSecretRequest
	if err := toolRequest("request_secret", args, &q); err != nil {
		return "", err
	}
	if named := q.GetSessionId(); named != "" && named != session && named != a.sessionURI(session) {
		return "", errors.New("an agent asks for secrets in its own session: omit session_id")
	}
	if q.GetDelivery() != "" && q.GetDelivery() != "file" && q.GetDelivery() != "ref" {
		return "", invalid("delivery must be file or ref")
	}
	in := secretArgs{Label: q.GetLabel(), Reason: q.GetReason(), URL: q.GetUrl(), Value: q.Value, TimeoutS: int(q.GetTimeoutS()), Reference: q.GetDelivery() == "ref"}
	for _, f := range q.GetFields() {
		secret := !f.GetShown()
		in.Fields = append(in.Fields, secretFieldArg{Name: f.GetName(), Label: f.GetLabel(), Secret: &secret, Multiline: f.GetMultiline()})
	}
	if a.Secrets == "" {
		return "", refused("unavailable", "this Node keeps no secrets")
	}
	if in.Value != nil {
		return a.pastedSecret(ctx, session, in)
	}
	r, wait, err := secretCard(in)
	if err != nil {
		return "", err
	}
	id := uri.NewID().String()
	waitCtx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	got, err := ask(waitCtx, &apppb.Request{Id: id, Kind: &apppb.Request_Secret{Secret: r}})
	switch {
	case err != nil && ctx.Err() == nil && errors.Is(waitCtx.Err(), context.DeadlineExceeded):
		return result(secretResult{Status: "timed_out", Note: secretTimedOutNote})
	case err != nil:
		return "", err
	case got.Option != secretSaved:
		return result(secretResult{Status: "declined", Note: secretDeclinedNote})
	}
	request := requestID(session, id)
	keys := []string{secretValueField}
	if len(in.Fields) > 0 {
		keys = keys[:0]
		for _, f := range r.GetFields() {
			keys = append(keys, f.GetName())
		}
	}
	return result(a.savedSecret(session, request, keys, len(in.Fields) > 0, in.Reference))
}

func (a *App) savedSecret(session, request string, fields []string, named, reference bool) secretResult {
	out := secretResult{Status: "saved", Note: secretSavedNote}
	if reference {
		out.Note = "Pass the reference to a Node tool that takes one, such as session_watch. It can be used once before it expires in 24 hours."
		if !named {
			out.Ref = secretRefToken(session, request, fields[0])
			return out
		}
		out.Refs = make(map[string]string, len(fields))
		for _, field := range fields {
			out.Refs[field] = secretRefToken(session, request, field)
		}
		return out
	}
	if !named {
		out.File = a.secretPath(session, request, fields[0])
		return out
	}
	out.Files = make(map[string]string, len(fields))
	for _, field := range fields {
		out.Files[field] = a.secretPath(session, request, field)
	}
	return out
}

// pastedSecret keeps a value the user gave in the conversation in a file,
// with no card, so that what follows uses the file and not the value.
func (a *App) pastedSecret(ctx context.Context, session string, in secretArgs) (string, error) {
	if len(in.Fields) > 0 || in.Label != "" || in.Reason != "" || in.URL != "" || in.TimeoutS != 0 {
		return "", errors.New("invalid: value goes alone")
	}
	v := *in.Value
	if v == "" || len(v) > maxSecretText || !utf8.ValidString(v) {
		return "", errors.New("invalid: value must be text of 1 to 65536 bytes")
	}
	request := newRequestID()
	fields := []string{secretValueField}
	err := a.srv.Update(ctx, func(tx state.Tx) error {
		written, err := a.writeSecrets(session, request, fields, map[string]string{secretValueField: v})
		if err == nil && in.Reference {
			err = putSecretRefs(tx, session, request, fields)
			if err != nil {
				removeAll(written)
			}
		}
		return err
	})
	if err != nil {
		return "", err
	}
	out := a.savedSecret(session, request, fields, false, in.Reference)
	out.Note = secretPastedNote + out.Note
	return result(out)
}

// secretCard is the card in asks for, and how long it waits.
func secretCard(in secretArgs) (*apppb.SecretRequest, time.Duration, error) {
	bad := func(why string) (*apppb.SecretRequest, time.Duration, error) {
		return nil, 0, errors.New("invalid: " + why)
	}
	label, reason := strings.TrimSpace(in.Label), strings.TrimSpace(in.Reason)
	switch {
	case label == "" || len(label) > maxSecretLabel || strings.ContainsAny(label, "\r\n"):
		return bad("label must be one line of 1 to 200 bytes")
	case reason == "" || len(reason) > maxSecretReason:
		return bad("reason must be 1 to 2000 bytes")
	case in.URL != "" && !webPage(in.URL):
		return bad("url must be an http or https address of at most 2048 bytes")
	case in.TimeoutS < 0 || time.Duration(in.TimeoutS)*time.Second > maxSecretWait:
		return bad("timeout_s must be at most 3600")
	case len(in.Fields) > maxSecretFields:
		return bad("at most 8 fields")
	}
	r := &apppb.SecretRequest{Label: label, Reason: reason, Url: in.URL, Reference: in.Reference}
	fields := in.Fields
	if len(fields) == 0 {
		fields = []secretFieldArg{{Name: secretValueField, Label: label}}
	}
	seen := map[string]bool{}
	for _, f := range fields {
		name, flabel := f.Name, strings.TrimSpace(f.Label)
		switch {
		case !secretFieldName.MatchString(name):
			return bad("a field name is a letter, then letters, digits or underscores, at most 32 in all: " + truncate(name, 40))
		case seen[name]:
			return bad("field named twice: " + name)
		case flabel == "" || len(flabel) > maxSecretLabel || strings.ContainsAny(flabel, "\r\n"):
			return bad("field " + name + " needs a label of one line, at most 200 bytes")
		}
		seen[name] = true
		r.Fields = append(r.Fields, &apppb.SecretField{Name: name, Label: flabel, Shown: f.Secret != nil && !*f.Secret, Multiline: f.Multiline})
	}
	wait := secretWait
	if in.TimeoutS > 0 {
		wait = time.Duration(in.TimeoutS) * time.Second
	}
	return r, wait, nil
}

// openSecretRequestCmd handles command "request.secret": it opens a
// SecretRequest on the named session and returns its request id. Values
// still go only through "request.answerSecret".
func (a *App) openSecretRequestCmd(_ context.Context, c state.Call) error {
	var m apppb.OpenSecretRequest
	if err := proto.Unmarshal(c.Payload, &m); err != nil {
		return invalid("malformed payload")
	}
	if m.Value != nil || m.GetTimeoutS() != 0 || m.GetDelivery() != "" {
		return invalid("value, timeout_s and delivery are for sessions' agents")
	}
	if a.Secrets == "" {
		return &state.Rejection{Code: "unavailable", Message: "this Node keeps no secrets"}
	}
	s, err := loadSession(c.Tx, m.GetSessionId())
	if err != nil {
		return err
	}
	in := secretArgs{Label: m.GetLabel(), Reason: m.GetReason(), URL: m.GetUrl()}
	for _, f := range m.GetFields() {
		secret := !f.GetShown()
		in.Fields = append(in.Fields, secretFieldArg{
			Name:      f.GetName(),
			Label:     f.GetLabel(),
			Secret:    &secret,
			Multiline: f.GetMultiline(),
		})
	}
	card, _, err := secretCard(in)
	if err != nil {
		return invalid(strings.TrimPrefix(err.Error(), "invalid: "))
	}
	r := &apppb.Request{
		Id:        newRequestID(),
		SessionId: s.GetId(),
		CreatedMs: time.Now().UnixMilli(),
		Kind:      &apppb.Request_Secret{Secret: card},
	}
	b, err := proto.Marshal(r)
	if err != nil {
		return err
	}
	if err := c.Tx.Put(requests, r.GetId(), b); err != nil {
		return err
	}
	if err := requestOpened(c.Tx, s, r, false); err != nil {
		return err
	}
	out, err := proto.Marshal(&apppb.SecretRequestOpened{RequestId: r.GetId()})
	if err != nil {
		return err
	}
	return setCallResult(c, out)
}

// webPage says whether u is a page a card may link to.
func webPage(u string) bool {
	p, err := url.Parse(u)
	return err == nil && len(u) <= maxSecretURL && (p.Scheme == "http" || p.Scheme == "https") && p.Host != "" && p.User == nil
}
