package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/openvandra/vandra/internal/apppb"
)

const (
	maxUIBytes         = 32 << 10
	maxUIFallbackBytes = 4 << 10
	maxUIMessages      = 16
	maxUIJSONDepth     = 24
	maxUIComponents    = 64
	maxUITreeDepth     = 16
	maxUIIDBytes       = 128
)

func (a *App) offerUI() {
	a.offer("ui_show", a.uiShowTool)
}

type uiToolOutput struct {
	// Retain the current hint when regenerating a merged summary.
	hint string
	Text string        `json:"text"`
	A2UI uiToolPayload `json:"a2ui"`
}

type uiToolPayload struct {
	Version         string           `json:"version"`
	SurfaceID       string           `json:"surfaceId"`
	Messages        []map[string]any `json:"messages"`
	CatalogMessages []map[string]any `json:"catalogMessages,omitempty"`
	Ignored         []string         `json:"ignored,omitempty"`
}

func (a *App) uiShowTool(ctx context.Context, session string, args json.RawMessage) (string, error) {
	var q apppb.ShowUI
	if err := toolRequest("ui_show", args, &q); err != nil {
		return "", err
	}
	if !validID(session) {
		return "", invalid("session id required")
	}
	out, err := validateShowUI(q.GetMessages(), q.GetFallback())
	if err != nil {
		return "", err
	}
	if err := a.foldUI(ctx, session, out); err != nil {
		return "", err
	}
	b, err := json.Marshal(out)
	return string(b), err
}

// validateShowUI parses and validates an A2UI v1.0 payload, enforces hard size,
// count, nesting, cycle, and security limits, and returns canonical JSON plus a
// plain-text fallback for non-A2UI clients.
func validateShowUI(rawMessages, fallback string) (*uiToolOutput, error) {
	raw := strings.TrimSpace(rawMessages)
	if raw == "" {
		return nil, invalid("messages: A2UI v1.0 JSON is required")
	}
	if len(rawMessages) > maxUIBytes {
		return nil, invalid(fmt.Sprintf("messages exceeds %d byte limit", maxUIBytes))
	}
	fallback = strings.TrimSpace(fallback)
	if len(fallback) > maxUIFallbackBytes {
		return nil, invalid(fmt.Sprintf("fallback exceeds %d byte limit", maxUIFallbackBytes))
	}
	// The optional outer array transports envelopes. Count containers
	// from each envelope, including ignored RPCs, just like the renderer.
	depth := maxUIJSONDepth
	if raw[0] == '[' {
		depth++
	}
	if err := checkJSONDepth([]byte(raw), depth); err != nil {
		return nil, err
	}
	envelopes, err := decodeUIEnvelopes([]byte(raw))
	if err != nil {
		return nil, err
	}
	if len(envelopes) == 0 {
		return nil, invalid("messages must contain at least one A2UI envelope")
	}
	if len(envelopes) > maxUIMessages {
		return nil, invalid(fmt.Sprintf("at most %d A2UI messages per call", maxUIMessages))
	}

	type surfaceState struct {
		components map[string]map[string]any
		dataModel  any
		deleted    bool
	}
	surfaces := map[string]*surfaceState{}
	var surfaceOrder []string
	getSurface := func(id string) *surfaceState {
		s, ok := surfaces[id]
		if !ok {
			s = &surfaceState{components: map[string]map[string]any{}, dataModel: map[string]any{}}
			surfaces[id] = s
			surfaceOrder = append(surfaceOrder, id)
		}
		return s
	}

	var canonical []map[string]any
	var ignored []string
	recordIgnored := func(entry string) {
		if !slices.Contains(ignored, entry) {
			ignored = append(ignored, entry)
		}
	}
	totalComponents := 0
	primarySurface := ""

	for i, env := range envelopes {
		ver, _ := env["version"].(string)
		if ver != "1.0" {
			return nil, invalid(fmt.Sprintf("message %d: version must be \"1.0\"", i))
		}
		var keys []string
		for k := range env {
			if k != "version" {
				keys = append(keys, k)
			}
		}
		if len(keys) != 1 {
			return nil, invalid(fmt.Sprintf("message %d: expected exactly one message key", i))
		}
		kind := keys[0]
		if err := checkBindings(env[kind]); err != nil {
			return nil, err
		}
		if kind != "createSurface" && kind != "agentFunctionResponse" && kind != "callRendererFunction" {
			if body, ok := env[kind].(map[string]any); ok {
				if catalog, ok := body["catalogId"]; ok && catalog != "basic" && catalog != uiBasicCatalog {
					return nil, invalid("unsupported catalogId on update")
				}
			}
		}
		switch kind {
		case "callRendererFunction", "agentFunctionResponse":
			recordIgnored("envelope:" + kind)
			continue
		case "createSurface":
			body, ok := env[kind].(map[string]any)
			if !ok {
				return nil, invalid(fmt.Sprintf("message %d: createSurface must be an object", i))
			}
			sid, err := requireSurfaceID(body, i)
			if err != nil {
				return nil, err
			}
			if catalog, ok := body["catalogId"]; ok {
				switch catalog {
				case uiDataCatalog:
					out, err := dataSurface(envelopes, body, sid)
					if err != nil {
						return nil, err
					}
					out.Text = withUIHint(fallback, out.Text)
					return boundUIResult(out)
				case "basic", uiBasicCatalog:
				default:
					return nil, invalid("unsupported catalogId, use Basic or urn:agentui:data:1")
				}
			}
			if primarySurface == "" {
				primarySurface = sid
			}
			s := getSurface(sid)
			s.components = map[string]map[string]any{}
			s.dataModel = map[string]any{}
			s.deleted = false
			if dm, hasDM := body["dataModel"]; hasDM {
				dmObj, ok := dm.(map[string]any)
				if !ok {
					return nil, invalid(fmt.Sprintf("message %d: dataModel must be a JSON object", i))
				}
				s.dataModel = cloneUIValue(dmObj)
			}
			if rawComps, hasComps := body["components"]; hasComps {
				comps, err := validateComponentsList(rawComps, i, recordIgnored)
				if err != nil {
					return nil, err
				}
				totalComponents += len(comps)
				if totalComponents > maxUIComponents {
					return nil, invalid(fmt.Sprintf("at most %d components allowed", maxUIComponents))
				}
				for _, comp := range comps {
					cid := comp["id"].(string)
					s.components[cid] = comp
				}
				if len(s.components) > maxUIComponents {
					return nil, invalid(fmt.Sprintf("surface %s exceeds %d components", sid, maxUIComponents))
				}
			}
			canonical = append(canonical, env)
		case "updateComponents":
			body, ok := env[kind].(map[string]any)
			if !ok {
				return nil, invalid(fmt.Sprintf("message %d: updateComponents must be an object", i))
			}
			sid, err := requireSurfaceID(body, i)
			if err != nil {
				return nil, err
			}
			if primarySurface == "" {
				primarySurface = sid
			}
			comps, err := validateComponentsList(body["components"], i, recordIgnored)
			if err != nil {
				return nil, err
			}
			totalComponents += len(comps)
			if totalComponents > maxUIComponents {
				return nil, invalid(fmt.Sprintf("at most %d components allowed", maxUIComponents))
			}
			s := getSurface(sid)
			s.deleted = false
			for _, comp := range comps {
				cid := comp["id"].(string)
				s.components[cid] = comp
			}
			if len(s.components) > maxUIComponents {
				return nil, invalid(fmt.Sprintf("surface %s exceeds %d components", sid, maxUIComponents))
			}
			canonical = append(canonical, env)
		case "updateDataModel":
			body, ok := env[kind].(map[string]any)
			if !ok {
				return nil, invalid(fmt.Sprintf("message %d: updateDataModel must be an object", i))
			}
			sid, err := requireSurfaceID(body, i)
			if err != nil {
				return nil, err
			}
			if primarySurface == "" {
				primarySurface = sid
			}
			path := "/"
			if rawPath, ok := body["path"]; ok {
				p, ok := rawPath.(string)
				if !ok {
					return nil, invalid(fmt.Sprintf("message %d: path must be a string", i))
				}
				path = p
			}
			val, hasVal := body["value"]
			if !hasVal {
				return nil, invalid(fmt.Sprintf("message %d: updateDataModel requires value", i))
			}
			s := getSurface(sid)
			if len(splitJSONPointer(path)) > 24 {
				return nil, invalid("path exceeds 24 segments")
			}
			s.dataModel = applyJSONPointer(s.dataModel, path, cloneUIValue(val))
			canonical = append(canonical, env)
		case "deleteSurface":
			body, ok := env[kind].(map[string]any)
			if !ok {
				return nil, invalid(fmt.Sprintf("message %d: deleteSurface must be an object", i))
			}
			sid, err := requireSurfaceID(body, i)
			if err != nil {
				return nil, err
			}
			if primarySurface == "" {
				primarySurface = sid
			}
			s := getSurface(sid)
			s.components = map[string]map[string]any{}
			s.dataModel = map[string]any{}
			s.deleted = true
			canonical = append(canonical, env)
		default:
			return nil, invalid(fmt.Sprintf("message %d: unknown message key %q", i, kind))
		}
		if len(surfaceOrder) > 1 {
			return nil, invalid("only one surfaceId per call")
		}
		if kind == "createSurface" || kind == "updateComponents" {
			if err := validateComponentGraph(surfaces[primarySurface].components); err != nil {
				return nil, invalid(fmt.Sprintf("message %d: %s", i, err))
			}
		}
	}

	if len(canonical) == 0 {
		return nil, invalid("expected a surface, not just RPC messages")
	}

	var parts []string
	for _, sid := range surfaceOrder {
		s := surfaces[sid]
		if s.deleted || len(s.components) == 0 {
			continue
		}
		if uiHasCreate(canonical) {
			for _, c := range s.components {
				if c["component"] != "Button" {
					continue
				}
				id, _ := c["child"].(string)
				title := s.components[id]
				caption := uiButtonTitle(title, s.dataModel)
				if title["component"] != "Text" || caption == "" {
					return nil, invalid("a button needs a Text child with a visible label")
				}
				if utf8.RuneCountInString(caption) > 60 {
					return nil, invalid("a button title must be at most 60 characters")
				}
			}
		}
		if summary := summarizeSurface(s.components, s.dataModel); summary != "" {
			parts = append(parts, summary)
		}
	}
	text := strings.Join(parts, "\n\n")
	if text == "" {
		if canonical[len(canonical)-1]["deleteSurface"] != nil {
			text = "Interactive card removed."
		} else {
			text = "Interactive card shown."
		}
	}
	return boundUIResult(&uiToolOutput{
		hint: fallback,
		Text: withUIHint(fallback, text),
		A2UI: uiToolPayload{
			Version:   "1.0",
			SurfaceID: primarySurface,
			Messages:  canonical,
			Ignored:   ignored,
		},
	})
}

// A short, valid input can grow after HTML escaping, number normalization
// and the addition of a plain-text representation. Check both actual wires.
func boundUIResult(out *uiToolOutput) (*uiToolOutput, error) {
	wire := out.A2UI.Messages
	if out.A2UI.CatalogMessages != nil {
		wire = out.A2UI.CatalogMessages
	}
	batch, err := encodeUIBatch(wire)
	if err != nil {
		return nil, err
	}
	if len(batch) > maxUIBytes {
		return nil, invalid("normalized messages exceed 32768 bytes")
	}
	encoded, err := json.Marshal(out)
	if err != nil {
		return nil, err
	}
	if len(encoded) > 64<<10 {
		return nil, invalid("encoded card exceeds 65536 bytes, shorten the content")
	}
	return out, nil
}

func checkBindings(value any) error {
	switch v := value.(type) {
	case map[string]any:
		if path, ok := v["@path"].(string); ok && len(splitJSONPointer(path)) > 24 {
			return invalid("binding path exceeds 24 segments")
		}
		for _, child := range v {
			if err := checkBindings(child); err != nil {
				return err
			}
		}
	case []any:
		for _, child := range v {
			if err := checkBindings(child); err != nil {
				return err
			}
		}
	}
	return nil
}

func checkJSONDepth(data []byte, limit int) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	depth := 0
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return invalid("invalid JSON: " + err.Error())
		}
		if d, ok := tok.(json.Delim); ok {
			switch d {
			case '{', '[':
				depth++
				if depth > limit {
					return invalid(fmt.Sprintf("JSON nesting exceeds depth limit %d", limit))
				}
			case '}', ']':
				depth--
			}
		}
	}
}

func decodeUIEnvelopes(data []byte) ([]map[string]any, error) {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return nil, invalid("empty JSON")
	}
	if trimmed[0] == '[' {
		var list []map[string]any
		dec := json.NewDecoder(bytes.NewReader(trimmed))
		if err := dec.Decode(&list); err != nil {
			return nil, invalid("invalid JSON array: " + err.Error())
		}
		if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
			return nil, invalid("unexpected trailing data after JSON array")
		}
		return list, nil
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	var list []map[string]any
	for {
		var obj map[string]any
		err := dec.Decode(&obj)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, invalid("invalid JSON object: " + err.Error())
		}
		if obj == nil {
			return nil, invalid("A2UI message must be a JSON object")
		}
		list = append(list, obj)
		if len(list) > maxUIMessages {
			return nil, invalid(fmt.Sprintf("at most %d A2UI messages per call", maxUIMessages))
		}
	}
	return list, nil
}

func requireSurfaceID(body map[string]any, msgIndex int) (string, error) {
	sid, _ := body["surfaceId"].(string)
	if strings.TrimSpace(sid) == "" || len(sid) > maxUIIDBytes {
		return "", invalid(fmt.Sprintf("message %d: surfaceId must be 1 to %d bytes", msgIndex, maxUIIDBytes))
	}
	return sid, nil
}

func validateComponentsList(raw any, msgIndex int, recordIgnored func(string)) ([]map[string]any, error) {
	arr, ok := raw.([]any)
	if !ok || len(arr) == 0 {
		return nil, invalid(fmt.Sprintf("message %d: components must be a non-empty array", msgIndex))
	}
	if len(arr) > maxUIComponents {
		return nil, invalid(fmt.Sprintf("message %d: at most %d components allowed", msgIndex, maxUIComponents))
	}
	out := make([]map[string]any, 0, len(arr))
	for j, entry := range arr {
		comp, ok := entry.(map[string]any)
		if !ok {
			return nil, invalid(fmt.Sprintf("message %d component %d: must be an object", msgIndex, j))
		}
		id, _ := comp["id"].(string)
		if strings.TrimSpace(id) == "" || len(id) > maxUIIDBytes {
			return nil, invalid(fmt.Sprintf("message %d component %d: id must be 1 to %d bytes", msgIndex, j, maxUIIDBytes))
		}
		kind, _ := comp["component"].(string)
		if strings.TrimSpace(kind) == "" || len(kind) > maxUIIDBytes || kind == "Surface" {
			return nil, invalid(fmt.Sprintf("message %d component %q: invalid component type", msgIndex, id))
		}
		if kind == "ChoicePicker" {
			opts, _ := comp["options"].([]any)
			if len(opts) > 64 {
				return nil, invalid("at most 64 options")
			}
			seen := map[string]bool{}
			for _, v := range opts {
				option, _ := v.(map[string]any)
				key, ok := option["value"].(string)
				if !ok || key == "" || seen[key] {
					return nil, invalid("choice values must be unique nonempty strings")
				}
				seen[key] = true
			}
		}
		if kind == "Chart" || kind == "Table" {
			return nil, invalid("Table and Chart require catalogId urn:agentui:data:1")
		}
		if kind == "TextField" {
			if v, _ := comp["variant"].(string); v == "obscured" {
				return nil, invalid(fmt.Sprintf("message %d component %q: obscured TextField is not supported; use request_secret for credentials", msgIndex, id))
			}
		}
		if kind == "TextField" {
			if v, ok := comp["variant"]; ok && v != "shortText" && v != "longText" && v != "number" {
				return nil, invalid("TextField accepts shortText, longText or number only")
			}
		}
		sanitizeComponentCalls(comp, recordIgnored)
		out = append(out, comp)
	}
	return out, nil
}

// sanitizeComponentCalls records and ignores unsupported functionCall actions
// (such as openUrl) and @call dynamic function expressions.
func sanitizeComponentCalls(comp map[string]any, recordIgnored func(string)) {
	if act, ok := comp["action"].(map[string]any); ok {
		if event, ok := act["event"].(map[string]any); ok {
			delete(event, "userMessage")
			if fields, ok := event["context"].(map[string]any); ok {
				for k, v := range fields {
					binding, _ := v.(map[string]any)
					if _, ok := binding["@path"].(string); !ok || len(binding) != 1 {
						delete(fields, k)
					}
				}
			} else {
				delete(event, "context")
			}
		}
		if fc, hasFC := act["functionCall"].(map[string]any); hasFC {
			name, _ := fc["@call"].(string)
			if name == "" {
				name = "unknown"
			}
			recordIgnored("functionCall:" + name)
			delete(act, "functionCall")
		}
	}
	if _, hasChecks := comp["@checks"]; hasChecks {
		recordIgnored("directive:@checks")
	}
	scanFunctionCalls(comp, recordIgnored)
}

func scanFunctionCalls(v any, recordIgnored func(string)) {
	switch x := v.(type) {
	case map[string]any:
		if callName, ok := x["@call"].(string); ok && callName != "" {
			recordIgnored("call:" + callName)
		}
		for _, child := range x {
			scanFunctionCalls(child, recordIgnored)
		}
	case []any:
		for _, item := range x {
			scanFunctionCalls(item, recordIgnored)
		}
	}
}

func componentChildIDs(comp map[string]any) []string {
	var ids []string
	add := func(v any) {
		if s, ok := v.(string); ok && s != "" {
			ids = append(ids, s)
		}
	}
	add(comp["child"])
	add(comp["trigger"])
	add(comp["content"])
	switch ch := comp["children"].(type) {
	case []any:
		for _, item := range ch {
			add(item)
		}
	case map[string]any:
		add(ch["componentId"])
	}
	if tabs, ok := comp["tabs"].([]any); ok {
		for _, t := range tabs {
			if tm, ok := t.(map[string]any); ok {
				add(tm["child"])
			}
		}
	}
	return ids
}

func validateComponentGraph(components map[string]map[string]any) error {
	const (
		unvisited = 0
		visiting  = 1
		visited   = 2
	)
	color := make(map[string]int, len(components))
	memoDepth := make(map[string]int, len(components))
	expanded := make(map[string]int, len(components))
	var dfs func(id string) (int, error)
	dfs = func(id string) (int, error) {
		if color[id] == visiting {
			return 0, fmt.Errorf("component cycle detected at %q", id)
		}
		if color[id] == visited {
			return memoDepth[id], nil
		}
		comp, ok := components[id]
		if !ok {
			return 0, nil
		}
		color[id] = visiting
		maxChild := 0
		options, _ := comp["options"].([]any)
		expanded[id] = 1 + len(options)
		if expanded[id] > 256 {
			return 0, fmt.Errorf("expanded surface exceeds 256 nodes")
		}
		for _, childID := range componentChildIDs(comp) {
			d, err := dfs(childID)
			if err != nil {
				return 0, err
			}
			expanded[id] += expanded[childID]
			if expanded[id] > 256 {
				return 0, fmt.Errorf("expanded surface exceeds 256 nodes")
			}
			if d > maxChild {
				maxChild = d
			}
		}
		color[id] = visited
		depth := 1 + maxChild
		if depth > maxUITreeDepth {
			return 0, fmt.Errorf("component nesting depth %d exceeds limit %d", depth, maxUITreeDepth)
		}
		memoDepth[id] = depth
		return depth, nil
	}
	for id := range components {
		if color[id] == unvisited {
			if _, err := dfs(id); err != nil {
				return err
			}
		}
	}
	return nil
}

func splitJSONPointer(path string) []string {
	p := strings.TrimSpace(path)
	if p == "" || p == "/" {
		return nil
	}
	p = strings.TrimPrefix(p, "/")
	p = strings.TrimSuffix(p, "/")
	if p == "" {
		return nil
	}
	raw := strings.Split(p, "/")
	out := make([]string, 0, len(raw))
	for _, seg := range raw {
		if seg == "" {
			continue
		}
		seg = strings.ReplaceAll(seg, "~1", "/")
		seg = strings.ReplaceAll(seg, "~0", "~")
		out = append(out, seg)
	}
	return out
}

func resolveJSONPointer(root any, path string) (any, bool) {
	segs := splitJSONPointer(path)
	cur := root
	for _, seg := range segs {
		switch value := cur.(type) {
		case []any:
			i, err := strconv.ParseUint(seg, 10, 64)
			if err != nil || i >= uint64(len(value)) {
				return nil, false
			}
			cur = value[i]
		case map[string]any:
			next, exists := value[seg]
			if !exists {
				return nil, false
			}
			cur = next
		default:
			return nil, false
		}
	}
	return cur, true
}

// Projection updates must not rewrite earlier envelopes.
func cloneUIValue(v any) any {
	switch x := v.(type) {
	case map[string]any:
		y := make(map[string]any, len(x))
		for k, v := range x {
			y[k] = cloneUIValue(v)
		}
		return y
	case []any:
		y := make([]any, len(x))
		for i, v := range x {
			y[i] = cloneUIValue(v)
		}
		return y
	}
	return v
}

func applyJSONPointer(root any, path string, val any) any {
	segs := splitJSONPointer(path)
	if len(segs) == 0 {
		if val == nil {
			return map[string]any{}
		}
		return val
	}
	return setUIPath(root, segs, val)
}

// Array updates address existing elements only. The depth was checked
// before projection, so recursion is bounded by the pointer budget.
func setUIPath(root any, segs []string, val any) any {
	if len(segs) == 0 {
		return val
	}
	key := segs[0]
	if a, ok := root.([]any); ok {
		i, err := strconv.ParseUint(key, 10, 64)
		if err != nil || i >= uint64(len(a)) {
			return root
		}
		if len(segs) == 1 && val == nil {
			return slices.Delete(a, int(i), int(i)+1)
		}
		a[i] = setUIPath(a[i], segs[1:], val)
		return a
	}
	obj, ok := root.(map[string]any)
	if !ok {
		obj = map[string]any{}
	}
	if len(segs) == 1 && val == nil {
		delete(obj, key)
	} else {
		obj[key] = setUIPath(obj[key], segs[1:], val)
	}
	return obj
}

func resolveDynamicText(v any, dataModel any) string {
	switch x := v.(type) {
	case string:
		return x
	case map[string]any:
		if p, ok := x["@path"].(string); ok {
			val, found := resolveJSONPointer(dataModel, p)
			if !found || val == nil {
				return ""
			}
			switch s := val.(type) {
			case string:
				return s
			case bool:
				if s {
					return "true"
				}
				return "false"
			case float64:
				return fmt.Sprintf("%g", s)
			default:
				b, _ := json.Marshal(s)
				return string(b)
			}
		}
	}
	return ""
}

func withUIHint(hint, text string) string {
	if hint == "" {
		return text
	}
	return hint + "\n\n" + text
}

func uiBinding(v, model any) any {
	if b, ok := v.(map[string]any); ok {
		if _, call := b["@call"]; call {
			return nil
		}
		if path, ok := b["@path"].(string); ok {
			value, _ := resolveJSONPointer(model, path)
			return value
		}
	}
	return v
}

func uiLabel(v, model any) string {
	label, _ := uiBinding(v, model).(string)
	return label
}

// Keep this set in sync with the native renderer and the shared caption vectors.
// Invisible formatting and direction controls must not conceal an action suffix.
func uiCaptionSpace(r rune) bool {
	return unicode.IsSpace(r) || unicode.IsControl(r) ||
		r == 0xad || r == 0x34f || r == 0x61c || r == 0x115f || r == 0x1160 ||
		r >= 0x17b4 && r <= 0x17b5 || r >= 0x180b && r <= 0x180f ||
		r >= 0x200b && r <= 0x200f || r >= 0x202a && r <= 0x202e ||
		r >= 0x2060 && r <= 0x206f || r == 0x2800 || r == 0x3164 ||
		r >= 0xfe00 && r <= 0xfe0f || r == 0xfeff || r == 0xffa0 ||
		r >= 0xe0000 && r <= 0xe007f || r >= 0xe0100 && r <= 0xe01ef
}

func uiButtonTitle(title map[string]any, model any) string {
	return strings.Join(strings.FieldsFunc(uiLabel(title["text"], model), uiCaptionSpace), " ")
}

func uiChecked(v any) bool {
	switch x := v.(type) {
	case bool:
		return x
	case string:
		return strings.EqualFold(x, "true")
	case float64:
		return x != 0
	case map[string]any:
		return x["valid"] == true
	}
	return false
}
func selectedUIValues(v any, multiple bool) map[string]bool {
	values, ok := v.([]any)
	if !ok {
		values = []any{v}
	}
	selected := map[string]bool{}
	for _, item := range values {
		if key, ok := item.(string); ok {
			selected[key] = true
			if !multiple {
				break
			}
		}
	}
	return selected
}

// Walk only rendered slots. Button text can share a node with another label.
func summarizeSurface(components map[string]map[string]any, model any) string {
	var lines, buttons []string
	seen := map[string]bool{}
	var walk func(string)
	walk = func(id string) {
		if seen[id] {
			return
		}
		seen[id] = true
		c := components[id]
		label := strings.TrimSpace(resolveDynamicText(c["label"], model))
		value := uiBinding(c["value"], model)
		switch c["component"] {
		case "Text":
			if t := strings.TrimSpace(resolveDynamicText(c["text"], model)); t != "" {
				lines = append(lines, t)
			}
		case "ChoicePicker":
			if label != "" {
				lines = append(lines, label)
			}
			selected := selectedUIValues(value, c["variant"] == "multipleSelection")
			opts, _ := c["options"].([]any)
			for _, item := range opts {
				opt, _ := item.(map[string]any)
				title := strings.TrimSpace(uiLabel(opt["label"], model))
				if title == "" {
					continue
				}
				key, _ := opt["value"].(string)
				if selected[key] {
					title += " (selected)"
				}
				lines = append(lines, "- "+title)
			}
		case "CheckBox":
			mark := "[ ]"
			if uiChecked(value) {
				mark = "[x]"
			}
			lines = append(lines, strings.TrimSpace(mark+" "+label))
		case "TextField":
			if label == "" {
				label = "Input"
			}
			t := ""
			if value != nil {
				if str, ok := value.(string); ok {
					t = str
				} else {
					raw, _ := json.Marshal(value)
					t = string(raw)
				}
			}
			if t == "" {
				t = "___"
			}
			lines = append(lines, label+": "+t)
		case "Button":
			child, _ := c["child"].(string)
			if text := uiButtonTitle(components[child], model); text != "" {
				buttons = append(buttons, text)
			}
		case "Card":
			child, _ := c["child"].(string)
			walk(child)
		case "Column", "Row":
			children, _ := c["children"].([]any)
			for _, child := range children {
				if key, ok := child.(string); ok {
					walk(key)
				}
			}
		}
	}
	walk("root")
	if len(buttons) > 0 {
		lines = append(lines, "Actions: "+strings.Join(buttons, " | "))
	}
	return strings.Join(lines, "\n")
}

func isUIToolCall(c *apppb.ToolCall) bool {
	if c == nil {
		return false
	}
	if c.GetNodeTool() != "" {
		return c.GetNodeTool() == "ui_show"
	}
	tool := c.GetTool()
	return tool == "ui_show" || strings.HasSuffix(tool, "_ui_show") || strings.HasSuffix(tool, ".ui_show")
}

func uiToolSummary(output string) (string, bool) {
	if !strings.Contains(output, `"a2ui"`) {
		return "", false
	}
	var parsed uiToolOutput
	if json.Unmarshal([]byte(output), &parsed) != nil {
		return "", false
	}
	if parsed.A2UI.Version != "1.0" || parsed.Text == "" {
		return "", false
	}
	return parsed.Text, true
}
