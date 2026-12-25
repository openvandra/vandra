package app

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

type fakePassword struct{ set func(string) (bool, error) }

func (p fakePassword) SetPassword(password string) (bool, error) { return p.set(password) }

func TestPasswordSetPublishesWhetherTheNodeHasOne(t *testing.T) {
	f := newFixture(t)
	var heard []string
	f.app.Password = fakePassword{func(p string) (bool, error) {
		heard = append(heard, p)
		if len(p) < 8 && p != "" {
			return false, fmt.Errorf("%w: too short", ErrPassword)
		}
		return p != "", nil
	}}
	set := func(p string) ([]byte, error) {
		args, _ := proto.Marshal(&apppb.SetPassword{Password: p})
		return (passwordSetter{f.app}).Query(f.ctx, peerOf(1, keywire.RoleMember), args)
	}
	row := func() bool {
		var got apppb.Password
		if err := proto.Unmarshal(f.rows(passwordName)[passwordName], &got); err != nil {
			t.Fatal(err)
		}
		return got.GetEnabled()
	}
	if _, err := set("open sesame"); err != nil || !row() {
		t.Fatalf("set: %v, row %v", err, row())
	}
	var rejection *state.Rejection
	if _, err := set("short"); !errors.As(err, &rejection) || rejection.Code != "invalid" || !row() {
		t.Fatalf("a short password: %v, row %v", err, row())
	}
	if _, err := set(strings.Repeat("x", keywire.MaxPairData+1)); !errors.As(err, &rejection) || len(heard) != 2 {
		t.Fatalf("an overlong password reached the Node: %v", err)
	}
	if _, err := set(""); err != nil || row() {
		t.Fatalf("off: %v, row %v", err, row())
	}
	f.app.Password = nil
	if _, err := set("open sesame"); !errors.As(err, &rejection) || rejection.Code != "unavailable" {
		t.Fatalf("without a Password: %v", err)
	}
}
