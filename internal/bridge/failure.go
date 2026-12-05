package bridge

import (
	"fmt"
	"regexp"
	"strconv"

	"github.com/Bowl42/vandra/internal/apppb"
)

// maxTokens bounds the token counts a failure carries.
const maxTokens = 1 << 40

// TooLong is a conversation of tokens longer than window, either zero
// when not known: what the requester's agent compacts on.
func TooLong(tokens, window int64) *apppb.BridgeError {
	tokens, window = clampTokens(tokens), clampTokens(window)
	return &apppb.BridgeError{Kind: apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_INVALID, Reason: apppb.BridgeErrorReason_BRIDGE_ERROR_REASON_CONTEXT_LENGTH,
		Message: TooLongMessage(tokens, window), Tokens: tokens, Window: window}
}

// TooLongMessage words a conversation too long as Anthropic's Messages API
// does, which Claude Code reads to compact: an older requester's front,
// which knows no reason, still passes it on as it is.
func TooLongMessage(tokens, window int64) string {
	if tokens > 0 && window > 0 {
		return fmt.Sprintf("prompt is too long: %d tokens > %d maximum", tokens, window)
	}
	return "prompt is too long"
}

var tooLong = regexp.MustCompile(`(?i)prompt is too long(?::\s*(\d{1,15})\s*tokens\s*>\s*(\d{1,15})\s*maximum)?`)

// ParseTooLong reads an agent's report of a prompt too long, with its
// numbers if it gives them.
func ParseTooLong(msg string) (tokens, window int64, ok bool) {
	m := tooLong.FindStringSubmatch(msg)
	if m == nil {
		return 0, 0, false
	}
	tokens, _ = strconv.ParseInt(m[1], 10, 64)
	window, _ = strconv.ParseInt(m[2], 10, 64)
	return tokens, window, true
}

func clampTokens(n int64) int64 { return min(max(n, 0), maxTokens) }

// GuestFailure is f as one who borrows through an Exit sees it when the
// lender hides its engine's words: of a closed set of kinds, in words of
// the Exit's own, with only the numbers the kind carries. Nothing of the
// engine's own message, which may name the lender's paths, endpoints or
// account, goes on.
func GuestFailure(f *apppb.BridgeError) *apppb.BridgeError {
	out := guestFailure(f)
	// When it may be tried again is a number, and the requester's to know.
	out.ResetMs = max(f.GetResetMs(), 0)
	return out
}

func guestFailure(f *apppb.BridgeError) *apppb.BridgeError {
	switch {
	case f.GetKind() == apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_INVALID && f.GetReason() == apppb.BridgeErrorReason_BRIDGE_ERROR_REASON_CONTEXT_LENGTH:
		return TooLong(f.GetTokens(), f.GetWindow())
	case f.GetKind() == apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_INVALID:
		return &apppb.BridgeError{Kind: f.Kind, Message: "the Exit's model cannot answer this request as asked"}
	case f.GetKind() == apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_QUOTA:
		return &apppb.BridgeError{Kind: f.Kind, Message: "the plan lent through this Exit has reached its usage limit"}
	case f.GetKind() == apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_BUSY:
		return &apppb.BridgeError{Kind: f.Kind, Message: "the Exit's model is overloaded; try again shortly"}
	case f.GetKind() == apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_REFUSED && f.GetReason() == apppb.BridgeErrorReason_BRIDGE_ERROR_REASON_MODEL_NOT_OFFERED:
		return &apppb.BridgeError{Kind: f.Kind, Reason: f.Reason, Message: "this Exit does not offer the model asked for"}
	case f.GetKind() == apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_REFUSED:
		return &apppb.BridgeError{Kind: f.Kind, Message: "this Exit does not answer this request"}
	}
	// The lender's own sign-in failing, or anything else, is the Exit's
	// to fix: never the borrower's sign-in.
	return &apppb.BridgeError{Kind: apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_FAILED, Message: "the Exit engine could not answer this turn"}
}

// MaxFailureMessage bounds the words of a failure lent through an Exit.
const MaxFailureMessage = 4096

// LentFailure is f as one who borrows through an Exit sees it unless the
// lender hides its engine's words: the engine's own kind, reason, numbers
// and message, the message bounded. A conversation too long keeps the
// wording the requester's agent compacts on, and the lender's own sign-in
// failing is still the Exit's failure, never the borrower's sign-in.
func LentFailure(f *apppb.BridgeError) *apppb.BridgeError {
	if f.GetKind() == apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_INVALID && f.GetReason() == apppb.BridgeErrorReason_BRIDGE_ERROR_REASON_CONTEXT_LENGTH {
		out := TooLong(f.GetTokens(), f.GetWindow())
		out.ResetMs = max(f.GetResetMs(), 0)
		return out
	}
	kind := f.GetKind()
	if kind == apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_AUTH {
		kind = apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_FAILED
	}
	return &apppb.BridgeError{Kind: kind, Reason: f.GetReason(), Message: Bound(f.GetMessage(), MaxFailureMessage),
		ResetMs: max(f.GetResetMs(), 0), Tokens: clampTokens(f.GetTokens()), Window: clampTokens(f.GetWindow())}
}

// Bound cuts s to at most n bytes, on a character's boundary.
func Bound(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && s[n]&0xc0 == 0x80 {
		n--
	}
	return s[:n]
}
