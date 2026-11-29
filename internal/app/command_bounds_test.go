package app

import (
	"fmt"
	"strings"
	"testing"

	"github.com/Bowl42/vandra/internal/app/internal/apppb"
	"google.golang.org/protobuf/proto"
)

func commandList() []*apppb.Command {
	list := []*apppb.Command{
		nil, {}, {Name: strings.Repeat("x", 65)},
		{Name: "tidy", Description: strings.Repeat("木", 171), ArgumentHint: strings.Repeat("林", 43)},
		{Name: "tidy", Description: "second"},
	}
	for i := range 260 {
		list = append(list, &apppb.Command{Name: fmt.Sprintf("tree-%d", i)})
	}
	return list
}

func checkCommandList(t *testing.T, list []*apppb.Command) {
	t.Helper()
	if len(list) != 256 {
		t.Fatalf("commands: got %d, want 256", len(list))
	}
	want := &apppb.Command{Name: "tidy", Description: strings.Repeat("木", 170), ArgumentHint: strings.Repeat("林", 42)}
	if !proto.Equal(list[0], want) {
		t.Fatalf("first command %v, want %v", list[0], want)
	}
	for i, c := range list[1:] {
		if want := fmt.Sprintf("tree-%d", i); c.GetName() != want {
			t.Fatalf("command %d: got %q, want %q", i+1, c.GetName(), want)
		}
	}
}

func TestBoundedCommandsCopiesEntries(t *testing.T) {
	list := commandList()
	before := &apppb.SessionCommands{Commands: list}
	want := proto.Clone(before)
	bounded := boundedCommands(list)
	checkCommandList(t, bounded)
	if !proto.Equal(before, want) {
		t.Fatal("bounding changed the caller's list")
	}
	bounded[0].Name = "count"
	if !proto.Equal(before, want) {
		t.Fatal("bounded commands share entries with the caller's list")
	}
}

func TestBoundedCommandsValidatesNames(t *testing.T) {
	for _, name := range []string{"", strings.Repeat("x", 65), strings.Repeat("木", 22), "bad\xff", "a b", "a\tb", "a\nb", "a\u00a0b", "a\u2028b", "a\x00b", "a\x7fb", "a\u0085b", "/tidy", "a/b"} {
		t.Run(fmt.Sprintf("%q", name), func(t *testing.T) {
			if got := boundedCommands([]*apppb.Command{{Name: name}}); len(got) != 0 {
				t.Fatalf("accepted name %q", name)
			}
		})
	}
	for _, name := range []string{"tidy", "tree-count", "修剪", strings.Repeat("x", 64)} {
		t.Run(name, func(t *testing.T) {
			want := &apppb.Command{Name: name, Description: strings.Repeat("x", 512), ArgumentHint: strings.Repeat("y", 128)}
			got := boundedCommands([]*apppb.Command{want})
			if len(got) != 1 || !proto.Equal(got[0], want) {
				t.Fatalf("command at limits: %v, want %v", got, want)
			}
		})
	}
}
