package api

import (
	"testing"

	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// A token's request is refused for setting a token_omit field of its own
// message, the top level alone (authorizeTokenScope). One nested in a
// field a token may set would be left out of its schema but not refused,
// so none is: one added must be refused at its depth too.
func TestNoTokenOmitFieldIsNestedInATokensRequest(t *testing.T) {
	var walk func(md protoreflect.MessageDescriptor, path string, seen map[protoreflect.FullName]bool)
	walk = func(md protoreflect.MessageDescriptor, path string, seen map[protoreflect.FullName]bool) {
		if seen[md.FullName()] {
			return
		}
		seen[md.FullName()] = true
		defer delete(seen, md.FullName())
		for i := range md.Fields().Len() {
			f := md.Fields().Get(i)
			if omit, _ := proto.GetExtension(f.Options(), apppb.E_TokenOmit).(bool); omit {
				if len(seen) > 1 {
					t.Errorf("%s.%s is token_omit, nested", path, f.Name())
				}
				continue
			}
			if f.Message() != nil {
				walk(f.Message(), path+"."+string(f.Name()), seen)
			}
		}
	}
	for _, m := range Node.Methods() {
		if m.Callers.Has(ByToken) {
			walk(m.Input, m.Name, map[protoreflect.FullName]bool{})
		}
	}
}
