package bridge

import (
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/openvandra/vandra/internal/apppb"
)

// Cause is why a bridged request failed, as a log line says it: a class
// from a closed set and, where the model's API answered, its HTTP status
// and error type. Nothing of the conversation, nor of a key, is in it; an
// engine's own words are only matched, never kept.
type Cause struct {
	// Class is one of the Cause* classes.
	Class string
	// Status and Type are the model API's, where it answered: 429 and
	// "rate_limit_error".
	Status int
	Type   string
	// Exit is how an engine's process ended, as "exit status 1" or
	// "signal: killed".
	Exit string
	// Waited is the timeout that ran out, for a timeout.
	Waited time.Duration
}

// The classes of Cause.
const (
	CauseAPI             = "api_error"          // the model's API answered with an error
	CauseInvalidRequest  = "invalid_request"    // the model rejected the request as invalid
	CauseTooLong         = "prompt_too_long"    // the conversation is longer than the model's window
	CauseOverloaded      = "overloaded"         // the model is overloaded
	CauseUsageLimit      = "usage_limit"        // the plan or key is out of its limits
	CauseAuth            = "auth"               // the engine's sign-in was refused
	CauseStreamCut       = "stream_interrupted" // the model's answer broke off
	CauseConnection      = "connection"         // the engine could not reach the model
	CauseUpstreamTimeout = "upstream_timeout"   // the engine's request to the model timed out
	CauseModelStart      = "timeout_model_start"
	CauseAnswerClose     = "timeout_answer_close"
	CauseEngineExited    = "engine_exited"    // the engine's process ended
	CauseEngineEnded     = "engine_ended"     // the engine ended its turn with no answer
	CauseEngineIO        = "engine_io"        // the engine could not be started or given the request
	CauseCancelled       = "cancelled"        // the requester went away or stopped the request
	CauseRequesterGone   = "requester_gone"   // the answer could not be passed on to the requester
	CauseUnwritable      = "unwritable"       // the requester's API cannot carry the answer
	CauseDeadline        = "deadline"         // a deadline of the bridge's own ran out
	CauseRefused         = "refused"          // the engine or Exit turned the request away
	CauseBusy            = "busy"             // the engine had no room for the request
	CauseLinkLost        = "link_lost"        // the link between the Nodes broke
	CauseExitUnreachable = "exit_unreachable" // the Exit's Node could not be reached
	CauseNoStop          = "no_stop"          // the answer ended without a stop
	CauseUnknown         = "unknown"
)

// ExitOffline begins what a requester is told when the Exit's Node cannot
// be reached at all, before any of an answer.
const ExitOffline = "the Exit is offline"

// Attrs are c as a log line's attributes, under stable keys, those not
// known left out.
func (c Cause) Attrs() []any {
	attrs := []any{"cause", c.Class}
	if c.Status != 0 {
		attrs = append(attrs, "status", c.Status)
	}
	switch c.Type {
	case "api_error", "overloaded_error", "rate_limit_error", "authentication_error", "invalid_request_error", "permission_error", "not_found_error":
		attrs = append(attrs, "error_type", c.Type)
	}
	if strings.HasPrefix(c.Exit, "exit status ") || c.Exit == "signal: killed" || c.Exit == "signal: terminated" {
		attrs = append(attrs, "exit", c.Exit)
	}
	if c.Waited != 0 {
		attrs = append(attrs, "waited", c.Waited.String())
	}
	return attrs
}

var (
	apiStatus = regexp.MustCompile(`(?i)API Error:\s*(\d{3})\b`)
	// The error's own type, as Anthropic's and OpenAI's bodies name it:
	// "overloaded_error", "invalid_request_error".
	apiType  = regexp.MustCompile(`"type"\s*:\s*"([a-z_]{1,40}_error)"`)
	exitWord = regexp.MustCompile(`\((exit status -?\d{1,4}|signal: [a-z ]{1,24})\)`)
)

// ParseCause reads the cause of an engine's report of a failure, as
// Claude Code words it ("API Error: 529 {...overloaded_error...}", "API
// Error: Server error mid-response", "Request timed out"): only what the
// set of classes, a status and an error type can say.
func ParseCause(msg string) Cause {
	c := Cause{Class: CauseUnknown}
	if m := apiStatus.FindStringSubmatch(msg); m != nil {
		c.Status, _ = strconv.Atoi(m[1])
		c.Class = CauseAPI
	}
	if m := apiType.FindAllStringSubmatch(msg, -1); m != nil {
		c.Type = m[len(m)-1][1]
		c.Class = CauseAPI
	}
	low := strings.ToLower(msg)
	switch {
	case strings.HasPrefix(msg, ExitOffline):
		c.Class = CauseExitUnreachable
	case tooLong.MatchString(msg):
		c.Class = CauseTooLong
	case c.Status == 400 || c.Type == "invalid_request_error":
		// API keys can hit a spending cap or run out of credit under
		// the same 400 as an invalid token limit.
		if strings.Contains(low, "usage limit") || strings.Contains(low, "credit balance is too low") {
			c.Class = CauseUsageLimit
		} else {
			c.Class = CauseInvalidRequest
		}
	case c.Status == 529 || c.Type == "overloaded_error" || strings.Contains(low, "overloaded"):
		c.Class = CauseOverloaded
	case c.Status == 429 || c.Type == "rate_limit_error" || strings.Contains(low, "limit"):
		c.Class = CauseUsageLimit
	case c.Status == 401 || c.Status == 403 || strings.Contains(low, "auth") || strings.Contains(low, "log in") || strings.Contains(low, "login"):
		c.Class = CauseAuth
	// A link's failure the requester's Node reported as a 500.
	case strings.Contains(low, "stream reset") || strings.Contains(low, "ended the answer early") ||
		strings.Contains(low, "broken pipe") || strings.Contains(low, "closed network connection"):
		c.Class = CauseLinkLost
	case c.Class == CauseAPI:
	case strings.Contains(low, "mid-response"):
		c.Class = CauseStreamCut
	case strings.Contains(low, "timed out") || strings.Contains(low, "timeout"):
		c.Class = CauseUpstreamTimeout
	case strings.Contains(low, "connection") || strings.Contains(low, "network") || strings.Contains(low, "fetch failed") || strings.Contains(low, "econn"):
		c.Class = CauseConnection
	}
	return c
}

// ExitCause is an engine's process ending, as its error says: how it
// exited, and what it said on its way out, as ParseCause reads it.
func ExitCause(err error) Cause {
	c := Cause{Class: CauseEngineExited}
	if err == nil {
		return c
	}
	said := ParseCause(err.Error())
	c.Status, c.Type = said.Status, said.Type
	if m := exitWord.FindStringSubmatch(err.Error()); m != nil {
		c.Exit = m[1]
	}
	return c
}

// FailureCause is the cause a bridge's failure, as the requester is told
// it, says: by its kind and reason, and its message as ParseCause reads
// it, which an Exit hiding its engine's words leaves unknown.
func FailureCause(f *apppb.BridgeError) Cause {
	c := ParseCause(f.GetMessage())
	if f.GetReason() == apppb.BridgeErrorReason_BRIDGE_ERROR_REASON_CONTEXT_LENGTH {
		c.Class = CauseTooLong
	}
	if c.Class != CauseUnknown {
		return c
	}
	switch f.GetKind() {
	case apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_QUOTA:
		c.Class = CauseUsageLimit
	case apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_AUTH:
		c.Class = CauseAuth
	case apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_BUSY:
		c.Class = CauseBusy
	case apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_REFUSED:
		c.Class = CauseRefused
	}
	return c
}
