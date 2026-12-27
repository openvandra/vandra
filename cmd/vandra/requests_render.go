package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/encoding/protojson"
)

// fetchPendingRequests reads the Node's "requests" collection and returns
// unanswered requests, optionally filtered to one session, oldest first.
func fetchPendingRequests(ctx context.Context, cl sessionClient, sessionID string) ([]*apppb.Request, error) {
	answer, err := cl.call(ctx, "requests", "", nil)
	if err != nil {
		return nil, err
	}
	var page struct {
		Rows []struct {
			ID   string          `json:"id"`
			Data json.RawMessage `json:"data"`
		} `json:"rows"`
	}
	if err := json.Unmarshal(answer, &page); err != nil {
		return nil, errors.New("invalid requests collection from Node")
	}
	var pending []*apppb.Request
	for _, row := range page.Rows {
		var r apppb.Request
		if err := protojson.Unmarshal(row.Data, &r); err != nil {
			continue
		}
		if r.GetAnswer() != nil {
			continue
		}
		if sessionID != "" && r.GetSessionId() != sessionID {
			continue
		}
		pending = append(pending, &r)
	}
	slices.SortFunc(pending, func(a, b *apppb.Request) int {
		return cmp.Or(cmp.Compare(a.GetCreatedMs(), b.GetCreatedMs()), cmp.Compare(a.GetId(), b.GetId()))
	})
	return pending, nil
}

func findPendingRequest(ctx context.Context, cl sessionClient, reqID string) (*apppb.Request, error) {
	list, err := fetchPendingRequests(ctx, cl, "")
	if err != nil {
		return nil, err
	}
	for _, r := range list {
		if r.GetId() == reqID {
			return r, nil
		}
	}
	return nil, fmt.Errorf("not_found: pending request %s not found", sanitizeTerminal(reqID, false))
}

func requestKindLabel(r *apppb.Request) string {
	switch r.GetKind().(type) {
	case *apppb.Request_Permission:
		return "permission"
	case *apppb.Request_Questions:
		return "questions"
	case *apppb.Request_Start:
		return "start"
	case *apppb.Request_Secret:
		return "secret"
	default:
		return "unknown"
	}
}

func requestToJSON(r *apppb.Request) map[string]any {
	out := map[string]any{
		"id":        r.GetId(),
		"session":   r.GetSessionId(),
		"kind":      requestKindLabel(r),
		"createdMs": r.GetCreatedMs(),
	}
	switch k := r.GetKind().(type) {
	case *apppb.Request_Permission:
		p := k.Permission
		opts := make([]map[string]string, 0, len(p.GetOptions()))
		for _, o := range p.GetOptions() {
			opts = append(opts, map[string]string{
				"id":    o.GetId(),
				"label": o.GetLabel(),
				"kind":  optionKindLabel(o.GetKind()),
			})
		}
		out["permission"] = map[string]any{
			"tool":           p.GetTool(),
			"title":          p.GetTitle(),
			"detail":         p.GetDetail(),
			"input":          p.GetInput(),
			"inputTruncated": p.GetInputTruncated(),
			"options":        opts,
		}
	case *apppb.Request_Questions:
		qs := make([]map[string]any, 0, len(k.Questions.GetQuestions()))
		for _, q := range k.Questions.GetQuestions() {
			cs := make([]map[string]string, 0, len(q.GetChoices()))
			for _, c := range q.GetChoices() {
				cs = append(cs, map[string]string{"label": c.GetLabel(), "description": c.GetDescription()})
			}
			qs = append(qs, map[string]any{
				"id":       q.GetId(),
				"header":   q.GetHeader(),
				"text":     q.GetText(),
				"multiple": q.GetMultiple(),
				"other":    q.GetOther(),
				"choices":  cs,
			})
		}
		out["questions"] = qs
	case *apppb.Request_Secret:
		s := k.Secret
		out["secret"] = map[string]any{
			"label":  s.GetLabel(),
			"reason": s.GetReason(),
			"url":    s.GetUrl(),
		}
	case *apppb.Request_Start:
		s := k.Start
		out["start"] = map[string]any{
			"agent":  s.GetChoice().GetAgent(),
			"cwd":    s.GetChoice().GetCwd(),
			"prompt": s.GetPrompt(),
		}
	}
	return out
}

func optionKindLabel(k apppb.OptionKind) string {
	switch k {
	case apppb.OptionKind_OPTION_KIND_ALLOW_ONCE:
		return "allow"
	case apppb.OptionKind_OPTION_KIND_REJECT:
		return "reject"
	case apppb.OptionKind_OPTION_KIND_REJECT_AND_STOP:
		return "reject_and_stop"
	default:
		return "unspecified"
	}
}

// writeRequestDetail prints the full details of a pending request so the
// user sees everything that will execute before deciding.
func writeRequestDetail(w io.Writer, r *apppb.Request) {
	_, _ = fmt.Fprintf(w, "request %s  session %s  [%s]\n",
		sanitizeTerminal(r.GetId(), false),
		sanitizeTerminal(r.GetSessionId(), false),
		requestKindLabel(r),
	)
	switch k := r.GetKind().(type) {
	case *apppb.Request_Permission:
		p := k.Permission
		if p.GetTool() != "" {
			_, _ = fmt.Fprintf(w, "  tool: %s\n", sanitizeTerminal(p.GetTool(), false))
		}
		if p.GetTitle() != "" {
			_, _ = fmt.Fprintf(w, "  title: %s\n", sanitizeTerminal(p.GetTitle(), false))
		}
		if p.GetDetail() != "" {
			_, _ = fmt.Fprintf(w, "  detail:\n%s\n", indentLines(sanitizeTerminal(p.GetDetail(), true), "    "))
		}
		if p.GetInput() != "" {
			_, _ = fmt.Fprintf(w, "  input:\n%s\n", indentLines(sanitizeTerminal(p.GetInput(), true), "    "))
		}
		if p.GetInputTruncated() {
			_, _ = fmt.Fprintln(w, "  warning: tool input was truncated by the Node")
		}
		_, _ = fmt.Fprintln(w, "  options:")
		for i, o := range p.GetOptions() {
			_, _ = fmt.Fprintf(w, "    %d. %s  (%s) [%s]\n",
				i+1,
				sanitizeTerminal(o.GetId(), false),
				sanitizeTerminal(o.GetLabel(), false),
				optionKindLabel(o.GetKind()),
			)
		}
	case *apppb.Request_Questions:
		for _, q := range k.Questions.GetQuestions() {
			header := sanitizeTerminal(q.GetHeader(), false)
			if header != "" {
				_, _ = fmt.Fprintf(w, "  question %s (%s): %s\n", sanitizeTerminal(q.GetId(), false), header, sanitizeTerminal(q.GetText(), true))
			} else {
				_, _ = fmt.Fprintf(w, "  question %s: %s\n", sanitizeTerminal(q.GetId(), false), sanitizeTerminal(q.GetText(), true))
			}
			for i, c := range q.GetChoices() {
				if c.GetDescription() != "" {
					_, _ = fmt.Fprintf(w, "    %d. %s — %s\n", i+1, sanitizeTerminal(c.GetLabel(), false), sanitizeTerminal(c.GetDescription(), false))
				} else {
					_, _ = fmt.Fprintf(w, "    %d. %s\n", i+1, sanitizeTerminal(c.GetLabel(), false))
				}
			}
			var hints []string
			if q.GetMultiple() {
				hints = append(hints, "multiple choices allowed")
			}
			if q.GetOther() {
				hints = append(hints, "free-text answer allowed")
			}
			if len(hints) > 0 {
				_, _ = fmt.Fprintf(w, "    (%s)\n", strings.Join(hints, ", "))
			}
		}
	case *apppb.Request_Secret:
		s := k.Secret
		_, _ = fmt.Fprintf(w, "  secret: %s\n", sanitizeTerminal(s.GetLabel(), false))
		if s.GetReason() != "" {
			_, _ = fmt.Fprintf(w, "  reason: %s\n", sanitizeTerminal(s.GetReason(), true))
		}
	case *apppb.Request_Start:
		s := k.Start
		_, _ = fmt.Fprintf(w, "  start agent: %s  cwd: %s\n", sanitizeTerminal(s.GetChoice().GetAgent(), false), sanitizeTerminal(s.GetChoice().GetCwd(), false))
		if s.GetPrompt() != "" {
			_, _ = fmt.Fprintf(w, "  prompt:\n%s\n", indentLines(sanitizeTerminal(s.GetPrompt(), true), "    "))
		}
	}
}

func indentLines(s, prefix string) string {
	lines := strings.Split(s, "\n")
	for i := range lines {
		lines[i] = prefix + lines[i]
	}
	return strings.Join(lines, "\n")
}
