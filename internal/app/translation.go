package app

import (
	"context"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/uri"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// TextProcessor processes a single piece of untrusted text without an
// agent session, callbacks or tools. It must honor cancellation.
type TextProcessor func(context.Context, *apppb.TextRequest) (string, error)

const translationDialect = "openai.chat_completions"

var languageCode = regexp.MustCompile(`^[a-zA-Z]{2,3}(-[a-zA-Z0-9]{2,8}){0,2}$`)

func translationProvider(tx state.Tx, id string) (*apppb.Provider, error) {
	p, err := loadProvider(tx, id)
	if err != nil || p.Kind != apppb.ProviderKind_PROVIDER_KIND_ENDPOINT || !slices.Contains(p.Dialects, translationDialect) {
		return nil, invalid("choose a Chat Completions endpoint")
	}
	return p, nil
}

func (a *App) translationCommand(_ context.Context, c state.Call) error {
	if !device(c.Peer) {
		return forbidden()
	}
	var m apppb.SetTranslation
	if proto.Unmarshal(c.Payload, &m) != nil || m.SessionId == "" || m.Disable && m.Settings != nil {
		return invalid("invalid translation settings")
	}
	session, err := loadSession(c.Tx, m.SessionId)
	if err != nil {
		return err
	}
	q, err := loadQueue(c.Tx, m.SessionId)
	if err != nil {
		return err
	}
	if s := m.Settings; s != nil {
		if s.Ai == "" {
			s.Ai = "en"
		}
		if !languageCode.MatchString(s.Mine) || !languageCode.MatchString(s.Ai) || len(s.Model) > maxProviderModel || strings.TrimSpace(s.Model) == "" || strings.ContainsFunc(s.Model, unicode.IsControl) {
			return invalid("choose language codes and a model")
		}
		p, err := translationProvider(c.Tx, s.Provider)
		if err != nil {
			return err
		}
		if s.Revision != 0 && s.Revision != p.UpdatedMs {
			return invalid("the endpoint changed; choose it again")
		}
		if a.ProcessText == nil {
			return invalid("text processing is unavailable")
		}
		s.Name, s.Revision = p.Name, p.UpdatedMs
	}
	if m.Disable || m.Settings != nil {
		if err := a.changeTranslation(q, session, m.Settings); err != nil {
			return err
		}
	}
	result := &apppb.TranslationStatus{Settings: q.index.Translation, Failed: q.translationFailures(nil)}
	// Keep a command result small even when the rolling display cache is full.
	copies, err := q.displayCopies("")
	if err != nil {
		return err
	}
	for _, v := range slices.Backward(copies) {
		if proto.Size(result)+proto.Size(v) > 32<<10 || len(result.Recent) == 10 {
			break
		}
		result.Recent = append(result.Recent, v)
	}
	return setCallResult(c, mustMarshal(result))
}

func (q *sessionQueue) translationFailures(peer *keywire.Peer) []*apppb.ResolveTranslation {
	var out []*apppb.ResolveTranslation
	for _, e := range append(slices.Clone(q.index.Steering), q.starting()) {
		if d := e.GetTranslation(); d.GetFailed() && (peer == nil || ownsGuest(e.Guest, *peer)) {
			out = append(out, &apppb.ResolveTranslation{Id: e.Id, Attempt: d.Attempt})
		}
	}
	return out
}

func (a *App) resolveTranslation(tx state.Tx, peer keywire.Peer, m *apppb.ResolveTranslation) error {
	q, err := loadQueue(tx, m.SessionId)
	if err != nil {
		return err
	}
	if m.Dismiss {
		if err := q.dismissPending(peer, m.Id); err != nil {
			return err
		}
		a.touch(q.session)
		return nil
	}
	e := q.translating(m.Id)
	d := e.GetTranslation()
	if !d.GetFailed() || d.Attempt != m.Attempt {
		return &state.Rejection{Code: "conflict", Message: "translation is no longer waiting for this choice"}
	}
	if !device(peer) && !ownsGuest(e.Guest, peer) {
		return forbidden()
	}
	if m.Original {
		q.acceptOriginal(e)
	} else {
		if q.index.Translation == nil {
			return invalid("enable translation to retry")
		}
		e.Translation = draftTranslation(q.index.Translation, e.Text)
	}
	if err := q.save(); err != nil {
		return err
	}
	a.touch(q.session)
	return nil
}

// Keep the selected text as a ready result until handoff. An edit replaces
// the entire draft, and a steer still needs its delivery receipt.
func (q *sessionQueue) acceptOriginal(e *apppb.QueuedMessage) {
	e.Translation = &apppb.TranslationDraft{Settings: q.index.Translation, Attempt: uri.NewID().String(), Result: e.Text}
}

func draftTranslation(s *apppb.TranslationSettings, text string) *apppb.TranslationDraft {
	if s == nil || text == "" {
		return nil
	}
	return &apppb.TranslationDraft{Settings: s, Attempt: uri.NewID().String()}
}

const timeoutCorrection = "The first attempt timed out. Return the translation directly."

func (a *App) translate(ctx context.Context, id string, s *apppb.TranslationSettings, direction, text string, files []*apppb.Attachment) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	source, target := s.Mine, s.Ai
	if direction == "in" {
		source, target = target, source
	}
	if baseLanguage(source) == baseLanguage(target) {
		return text, nil
	}
	var req apppb.TextRequest
	var masked string
	var restore func(string) (string, error)
	var prose string
	if direction == "in" {
		masked, req.MarkerTypes, restore = markdownParts(text).mask(text, &prose)
	} else {
		// An incomplete paste cannot safely hide source-language prose,
		// even when the entire message would become a single marker.
		if strings.Contains(text, "```") || strings.Contains(text, "~~~") {
			_, open := verbatimSpans(text, nil)
			if open != "" {
				return "", errUnclosedFence
			}
		}
		masked, req.MarkerTypes, restore = maskText(text, files)
	}
	if !needsTranslation(masked, source, target) {
		// A path or identifier may have swallowed the entire instruction.
		// Check the original before allowing a draft through untranslated.
		if direction == "out" && maskedSource(text, source, target) {
			return "", errTranslation
		}
		return text, nil
	}
	if err := a.srv.Update(ctx, func(tx state.Tx) error {
		q, err := loadQueue(tx, id)
		if err != nil || !proto.Equal(q.index.Translation, s) {
			return errTranslation
		}
		p, err := translationProvider(tx, s.Provider)
		if err != nil || p.UpdatedMs != s.Revision {
			return errTranslation
		}
		dest, err := a.reached(p, translationDialect)
		if err != nil {
			return errTranslation
		}
		req.BaseUrl = dest.BaseURL
		if !p.NoKey {
			req.SecretFile = dest.SecretFile
		}
		return nil
	}); err != nil || a.ProcessText == nil {
		return "", errTranslation
	}
	req.Text, req.Direction, req.Source, req.Target, req.Model = masked, direction, source, target, s.Model
	// Only the first call gets its own shorter deadline. A timeout or
	// validation failure can spend the rest of the original budget once.
	for attempt := 0; attempt < 2; attempt++ {
		call := ctx
		var finish context.CancelFunc
		if attempt == 0 {
			call, finish = context.WithTimeout(ctx, 10*time.Second)
		}
		reply, err := a.ProcessText(call, &req)
		timedOut := call.Err() == context.DeadlineExceeded
		if finish != nil {
			finish()
		}
		if ctx.Err() != nil {
			return "", errTranslation
		}
		if attempt == 0 && timedOut && err != nil {
			req.Feedback = timeoutCorrection
			continue
		}
		if err != nil {
			return "", errTranslation
		}
		reply = stripExtraBrackets(text, reply)
		var result string
		if strings.EqualFold(strings.TrimSpace(reply), strings.TrimSpace(masked)) ||
			residual(markers.ReplaceAllString(withoutCopiedQuotes(masked, reply), " "), source, target) {
			err = errUntranslated
		} else {
			result, err = restore(reply)
			if direction != "in" {
				prose = result
			}
			if err == nil && residual(visibleProse(withoutCopiedQuotes(text, prose), files), source, target) {
				err = errUntranslated
			}
		}
		// Check restored markers too. A leading newline may already have
		// failed line validation, but the command needs specific feedback.
		candidate := result
		if err == errEmptyLine {
			candidate = reply
		}
		if strings.HasPrefix(strings.TrimSpace(candidate), "<vandra-message") {
			err = errMessageReply
		} else if direction == "out" && strings.HasPrefix(strings.TrimSpace(candidate), "/") {
			var command bool
			if checkErr := a.srv.Update(ctx, func(tx state.Tx) error {
				var readErr error
				command, readErr = translatedCommand(tx, id, candidate)
				return readErr
			}); checkErr != nil {
				return "", errTranslation
			}
			if command {
				err = errCommandReply
			}
		}
		if err == nil {
			return result, nil
		}
		req.Feedback = err.Error()
	}
	return "", errTranslation
}
