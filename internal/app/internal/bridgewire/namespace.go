package bridgewire

import (
	"errors"

	"github.com/Bowl42/modelwire/dialect"
	"github.com/Bowl42/modelwire/dialect/anthropic"
	"github.com/Bowl42/modelwire/neutral"
)

// Qualified is the name a namespace's tool goes by in a turn, which keeps
// the namespace in sight of the model and two namespaces' tools apart.
func Qualified(namespace, name string) string {
	if namespace == "" || namespace == "functions" {
		return name
	}
	return namespace + "__" + name
}

// Flatten is r as a turn carries it, without OpenAI Responses' namespace
// tools: each namespace's tools, and the calls and results naming them, go
// by their qualified names, and modelwire's first remedy for a dialect
// without namespaces (Anthropic's Messages stands for it) makes them tools
// of their own. Tools whose names are still alike are an error.
func Flatten(r *neutral.Request) (*neutral.Request, error) {
	if !namespaced(r) {
		return r, nil
	}
	q, err := qualify(r)
	if err != nil {
		return nil, err
	}
	c, err := anthropic.Messages.Check(dialect.NewSnapshot(q))
	if err != nil {
		return nil, err
	}
	var ns []dialect.Issue
	for _, is := range c.Encoding {
		if is.Code == dialect.LossNamespace || is.Code == dialect.LossToolCallNamespace {
			ns = append(ns, is)
		}
	}
	return c.Apply(dialect.FirstActions(ns)...)
}

func namespaced(r *neutral.Request) bool {
	for _, t := range r.Tools {
		if t.Tools != nil {
			return true
		}
	}
	for _, m := range r.Messages {
		for _, p := range m.Parts {
			if p.ToolCall != nil && p.ToolCall.Namespace != "" || p.ToolResult != nil && p.ToolResult.Namespace != "" {
				return true
			}
		}
	}
	return false
}

// qualify is a copy of r whose namespaces' tools, calls and results go by
// their qualified names; r is left as its client sent it.
func qualify(r *neutral.Request) (*neutral.Request, error) {
	q := *r
	q.Tools = make([]neutral.Tool, len(r.Tools))
	seen := map[string]bool{}
	name := func(n string) error {
		if seen[n] {
			return errors.New("duplicate tool name: " + n)
		}
		seen[n] = true
		return nil
	}
	for i, t := range r.Tools {
		if t.Tools != nil {
			children := make([]neutral.Tool, len(t.Tools))
			for j, c := range t.Tools {
				c.Name = Qualified(t.Name, c.Name)
				if err := name(c.Name); err != nil {
					return nil, err
				}
				children[j] = c
			}
			t.Tools = children
		} else if t.Builtin == "" && t.Raw == nil {
			if err := name(t.Name); err != nil {
				return nil, err
			}
		}
		q.Tools[i] = t
	}
	q.Messages = make([]neutral.Message, len(r.Messages))
	for i, m := range r.Messages {
		parts, copied := m.Parts, false
		for j, p := range m.Parts {
			switch {
			case p.ToolCall != nil && p.ToolCall.Namespace != "":
				c := *p.ToolCall
				c.Name = Qualified(c.Namespace, c.Name)
				p.ToolCall = &c
			case p.ToolResult != nil && p.ToolResult.Namespace != "" && p.ToolResult.Name != "":
				res := *p.ToolResult
				res.Name = Qualified(res.Namespace, res.Name)
				p.ToolResult = &res
			default:
				continue
			}
			if !copied {
				parts, copied = append([]neutral.Part(nil), m.Parts...), true
			}
			parts[j] = p
		}
		m.Parts = parts
		q.Messages[i] = m
	}
	return &q, nil
}

// called is the namespace and own name of the tool a call names, by the
// name a turn gives it.
type called struct{ namespace, name string }

// flattened is each tool of r by the name a turn gives it, with the
// namespace and own name a call to it names back to r's client.
func flattened(r *neutral.Request) (map[string]neutral.Tool, map[string]called) {
	tools, calls := map[string]neutral.Tool{}, map[string]called{}
	for _, t := range r.Tools {
		if t.Tools == nil {
			tools[t.Name] = t
			continue
		}
		for _, c := range t.Tools {
			q := Qualified(t.Name, c.Name)
			tools[q], calls[q] = c, called{t.Name, c.Name}
		}
	}
	return tools, calls
}
