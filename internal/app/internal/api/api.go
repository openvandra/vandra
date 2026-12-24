// Package api reads the catalogue of Vandra's API, declared once in
// proto/vandra/app/v1/api.proto: every operation's name, kind, request
// and response, who may call it and its description, and the state
// surfaces the Node serves. Registration, authorization and agent tools
// are made from it.
package api

import (
	_ "embed"
	"fmt"
	"slices"
	"strings"

	"github.com/Bowl42/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/descriptorpb"
)

// Callers is a set of kinds of caller.
type Callers uint8

const (
	ByDevice Callers = 1 << iota
	ByNode
	ByGuest
	BySession
	ByToken
)

func (c Callers) Has(k Callers) bool { return c&k != 0 }

func callersOf(kinds []apppb.CallerKind) Callers {
	var c Callers
	for _, k := range kinds {
		switch k {
		case apppb.CallerKind_CALLER_KIND_DEVICE:
			c |= ByDevice
		case apppb.CallerKind_CALLER_KIND_NODE:
			c |= ByNode
		case apppb.CallerKind_CALLER_KIND_GUEST:
			c |= ByGuest
		case apppb.CallerKind_CALLER_KIND_SESSION:
			c |= BySession
		case apppb.CallerKind_CALLER_KIND_TOKEN:
			c |= ByToken
		}
	}
	return c
}

// Method is one declared operation.
type Method struct {
	Name    string
	Kind    apppb.MethodKind
	Callers Callers
	Level   apppb.ShareLevel
	// TokenLevel is the least a token's level must be to call it.
	TokenLevel  apppb.TokenLevel
	Permanent   bool
	Description string
	// TokenDescription is what a token's caller is told it does, where
	// Description is written for sessions' agents; else empty.
	TokenDescription string
	Input, Output    protoreflect.MessageDescriptor
	// Frames is, for a channel, what each frame its caller sends is, or nil.
	Frames protoreflect.MessageDescriptor
	// Session is the request field naming the session it acts on, or nil.
	Session protoreflect.FieldDescriptor
}

// ForToken is what a token's caller is told the method does.
func (m *Method) ForToken() string {
	if m.TokenDescription != "" {
		return m.TokenDescription
	}
	return m.Description
}

// Tool is the name an agent knows the method's tool by.
func (m *Method) Tool() string { return ToolName(m.Name) }

// ToolName is the tool name of the method named name.
func ToolName(name string) string { return strings.ReplaceAll(name, ".", "_") }

// Surface is one declared collection, log, blob prefix or feed.
type Surface struct {
	Name    string
	Prefix  bool
	Kind    apppb.SurfaceKind
	Row     string
	Callers Callers
	// Permanent refuses a device paired only for a while.
	Permanent   bool
	Description string
}

// Matches says whether name is the surface's, or under its prefix.
func (s *Surface) Matches(name string) bool {
	if s.Prefix {
		return strings.HasPrefix(name, s.Name)
	}
	return name == s.Name
}

// Catalogue is a service's declarations.
type Catalogue struct {
	Service  protoreflect.ServiceDescriptor
	methods  []*Method
	byName   map[string]*Method
	byTool   map[string]*Method
	surfaces []*Surface
}

// descriptors are api.proto's file and those it imports, with their
// comments, as a FileDescriptorSet: make gen builds it.
//
//go:embed catalogue.binpb
var descriptors []byte

// Node is the catalogue of the API a Node serves.
var Node = mustLoad(apppb.File_vandra_app_v1_api_proto.Services().ByName("Vandra"))

func mustLoad(sd protoreflect.ServiceDescriptor) *Catalogue {
	c, err := load(sd)
	if err != nil {
		panic(err)
	}
	return c
}

func load(sd protoreflect.ServiceDescriptor) (*Catalogue, error) {
	if sd == nil {
		return nil, fmt.Errorf("api: service not declared")
	}
	c := &Catalogue{Service: sd, byName: map[string]*Method{}, byTool: map[string]*Method{}}
	ms := sd.Methods()
	for i := range ms.Len() {
		md := ms.Get(i)
		o, _ := proto.GetExtension(md.Options(), apppb.E_Method).(*apppb.Method)
		if o == nil || o.GetName() == "" || o.GetKind() == apppb.MethodKind_METHOD_KIND_UNSPECIFIED || len(o.GetCallers()) == 0 || o.GetDescription() == "" {
			return nil, fmt.Errorf("api: %s is not fully declared", md.FullName())
		}
		if strings.Count(o.GetName(), ".") != 1 || strings.HasPrefix(o.GetName(), ".") || strings.HasSuffix(o.GetName(), ".") {
			return nil, fmt.Errorf("api: %s: name %q is not <namespace>.<verb>", md.FullName(), o.GetName())
		}
		m := &Method{
			Name: o.GetName(), Kind: o.GetKind(), Callers: callersOf(o.GetCallers()), Level: o.GetLevel(),
			TokenLevel: o.GetTokenLevel(), Permanent: o.GetPermanent(), Description: o.GetDescription(),
			TokenDescription: o.GetTokenDescription(), Input: md.Input(), Output: md.Output(),
		}
		if m.TokenDescription != "" && !m.Callers.Has(ByToken) {
			return nil, fmt.Errorf("api: %s: a token description goes with token callers", m.Name)
		}
		if f := o.GetFrames(); f != "" {
			d, err := protoregistry.GlobalFiles.FindDescriptorByName(protoreflect.FullName(f))
			fd, ok := d.(protoreflect.MessageDescriptor)
			if err != nil || !ok || m.Kind != apppb.MethodKind_METHOD_KIND_CHANNEL {
				return nil, fmt.Errorf("api: %s: frames %q is not a message of a channel", m.Name, f)
			}
			m.Frames = fd
		}
		streams := md.IsStreamingClient() || md.IsStreamingServer()
		switch m.Kind {
		case apppb.MethodKind_METHOD_KIND_CHANNEL, apppb.MethodKind_METHOD_KIND_WATCH:
			if !md.IsStreamingServer() {
				return nil, fmt.Errorf("api: %s streams but is not declared streaming", m.Name)
			}
		default:
			if streams {
				return nil, fmt.Errorf("api: %s is declared streaming but is not a channel or watch", m.Name)
			}
		}
		if m.Callers.Has(ByGuest) && m.Level == apppb.ShareLevel_SHARE_LEVEL_UNSPECIFIED {
			return nil, fmt.Errorf("api: %s admits guests without a level", m.Name)
		}
		if m.Callers.Has(ByToken) != (m.TokenLevel != apppb.TokenLevel_TOKEN_LEVEL_UNSPECIFIED) {
			return nil, fmt.Errorf("api: %s: a token level goes with token callers, and only with them", m.Name)
		}
		if m.Callers.Has(ByToken) && m.Kind != apppb.MethodKind_METHOD_KIND_QUERY && m.Kind != apppb.MethodKind_METHOD_KIND_COMMAND {
			return nil, fmt.Errorf("api: %s: tokens call queries and commands only", m.Name)
		}
		fields := m.Input.Fields()
		for j := range fields.Len() {
			f := fields.Get(j)
			if on, _ := proto.GetExtension(f.Options(), apppb.E_Session).(bool); on {
				if m.Session != nil || f.Kind() != protoreflect.StringKind || f.IsList() {
					return nil, fmt.Errorf("api: %s: one string field names the session", m.Name)
				}
				m.Session = f
			}
		}
		if _, dup := c.byName[m.Name]; dup {
			return nil, fmt.Errorf("api: %s declared twice", m.Name)
		}
		c.methods = append(c.methods, m)
		c.byName[m.Name] = m
		c.byTool[m.Tool()] = m
	}
	for _, s := range proto.GetExtension(sd.Options(), apppb.E_Surface).([]*apppb.Surface) {
		if s.GetName() == "" && !s.GetPrefix() || s.GetKind() == apppb.SurfaceKind_SURFACE_KIND_UNSPECIFIED || len(s.GetCallers()) == 0 || s.GetDescription() == "" {
			return nil, fmt.Errorf("api: surface %q is not fully declared", s.GetName())
		}
		if row := s.GetRow(); row != "" {
			if _, err := protoregistry.GlobalFiles.FindDescriptorByName(protoreflect.FullName(row)); err != nil {
				return nil, fmt.Errorf("api: surface %q: row %q is not a message", s.GetName(), row)
			}
		}
		c.surfaces = append(c.surfaces, &Surface{
			Name: s.GetName(), Prefix: s.GetPrefix(), Kind: s.GetKind(), Row: s.GetRow(),
			Callers: callersOf(s.GetCallers()), Permanent: s.GetPermanent(), Description: s.GetDescription(),
		})
	}
	return c, nil
}

// Methods lists the declared methods in the order declared.
func (c *Catalogue) Methods() []*Method { return c.methods }

// Method is the method named name.
func (c *Catalogue) Method(name string) (*Method, bool) {
	m, ok := c.byName[name]
	return m, ok
}

// ByTool is the method whose tool is named tool.
func (c *Catalogue) ByTool(tool string) (*Method, bool) {
	m, ok := c.byTool[tool]
	return m, ok
}

// Surface is the declared surface of kind name is, the longest prefix
// that matches it if none is named exactly.
func (c *Catalogue) Surface(kind apppb.SurfaceKind, name string) (*Surface, bool) {
	var best *Surface
	for _, s := range c.surfaces {
		if s.Kind != kind || !s.Matches(name) {
			continue
		}
		if !s.Prefix {
			return s, true
		}
		if best == nil || len(s.Name) > len(best.Name) {
			best = s
		}
	}
	return best, best != nil
}

// Surfaces lists the declared surfaces in the order declared.
func (c *Catalogue) Surfaces() []*Surface { return c.surfaces }

// Descriptors are the declarations, and the files of the messages they
// name, with their comments, as a FileDescriptorSet: only the methods and
// surfaces callers may use.
func Descriptors(callers Callers) ([]byte, error) {
	return descriptorsFor(callers, apppb.TokenLevel_TOKEN_LEVEL_MANAGE)
}

// TokenDescriptors are Descriptors for a token of level: the methods and
// surfaces tokens may use, of the methods only those level reaches.
func TokenDescriptors(level apppb.TokenLevel) ([]byte, error) {
	return descriptorsFor(ByToken, level)
}

func descriptorsFor(callers Callers, level apppb.TokenLevel) ([]byte, error) {
	var set descriptorpb.FileDescriptorSet
	if err := proto.Unmarshal(descriptors, &set); err != nil {
		return nil, err
	}
	for _, f := range set.GetFile() {
		for _, s := range f.GetService() {
			s.Method = slices.DeleteFunc(s.Method, func(m *descriptorpb.MethodDescriptorProto) bool {
				o, _ := proto.GetExtension(m.GetOptions(), apppb.E_Method).(*apppb.Method)
				return o == nil || callersOf(o.GetCallers())&callers == 0 ||
					callers == ByToken && o.GetTokenLevel() > level
			})
			if s.GetOptions() == nil {
				continue
			}
			var kept []*apppb.Surface
			for _, d := range proto.GetExtension(s.GetOptions(), apppb.E_Surface).([]*apppb.Surface) {
				if callersOf(d.GetCallers())&callers != 0 {
					kept = append(kept, d)
				}
			}
			proto.SetExtension(s.GetOptions(), apppb.E_Surface, kept)
		}
	}
	// api.proto's source locations point at what was removed: they go with
	// it. Of the other files', only those carrying a comment are kept, as
	// the rest would take the answer past a query's limit.
	for _, f := range set.GetFile() {
		if f.GetName() == apppb.File_vandra_app_v1_api_proto.Path() {
			f.SourceCodeInfo = nil
			continue
		}
		if info := f.GetSourceCodeInfo(); info != nil {
			info.Location = slices.DeleteFunc(info.Location, func(l *descriptorpb.SourceCodeInfo_Location) bool {
				return l.GetLeadingComments() == "" && l.GetTrailingComments() == "" && len(l.GetLeadingDetachedComments()) == 0
			})
		}
	}
	return proto.MarshalOptions{Deterministic: true}.Marshal(&set)
}
