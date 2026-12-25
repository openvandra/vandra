package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash/crc32"
	"math/big"
	"strconv"
	"strings"
	"time"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

// A device outside the app makes a token as tokens.proto describes it,
// from that description alone: a client written from the spec.
const base62 = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"

func toBase62(b []byte, n int) string {
	v := new(big.Int).SetBytes(b)
	out := make([]byte, n)
	d, sixtyTwo := new(big.Int), big.NewInt(62)
	for i := n - 1; i >= 0; i-- {
		v.DivMod(v, sixtyTwo, d)
		out[i] = base62[d.Int64()]
	}
	return string(out)
}

// newToken draws a token, and answers it with its id and hash.
func newToken() (token, id string, hash [32]byte) {
	var raw [40]byte
	_, _ = rand.Read(raw[:])
	body := "vandra_" + toBase62(raw[:], 54)
	var check [4]byte
	c := crc32.ChecksumIEEE([]byte(body))
	check[0], check[1], check[2], check[3] = byte(c>>24), byte(c>>16), byte(c>>8), byte(c)
	token = body + toBase62(check[:], 6)
	return token, hex.EncodeToString(raw[:8]), sha256.Sum256([]byte(token))
}

var levels = map[string]apppb.TokenLevel{
	"read":    apppb.TokenLevel_TOKEN_LEVEL_READ,
	"message": apppb.TokenLevel_TOKEN_LEVEL_MESSAGE,
	"control": apppb.TokenLevel_TOKEN_LEVEL_CONTROL,
}

// parseScope reads network, node, project=DIR or session=ID.
func parseScope(s string) (*apppb.TokenScope, error) {
	kind, target, _ := strings.Cut(s, "=")
	switch kind {
	case "network":
		return &apppb.TokenScope{Kind: &apppb.TokenScope_Network{Network: &apppb.TokenNetwork{}}}, nil
	case "node":
		return &apppb.TokenScope{Kind: &apppb.TokenScope_Node{Node: &apppb.TokenNode{}}}, nil
	case "project":
		return &apppb.TokenScope{Kind: &apppb.TokenScope_Project{Project: &apppb.TokenProject{Dir: target}}}, nil
	case "session":
		return &apppb.TokenScope{Kind: &apppb.TokenScope_Session{Session: target}}, nil
	}
	return nil, fmt.Errorf("unknown scope %q", s)
}

// createToken makes a token as Settings does, and prints it and its id:
// token <name> <level> <scope> <seconds>.
func createToken(ctx context.Context, cl *state.Client, args []string) error {
	if len(args) != 4 {
		return errors.New("usage: token <name> <read|message|control> <network|node|project=DIR|session=ID> <seconds>")
	}
	level, ok := levels[args[1]]
	if !ok {
		return fmt.Errorf("unknown level %q", args[1])
	}
	scope, err := parseScope(args[2])
	if err != nil {
		return err
	}
	seconds, err := strconv.Atoi(args[3])
	if err != nil {
		return err
	}
	token, id, hash := newToken()
	b, _ := proto.Marshal(&apppb.CreateToken{Id: id, Hash: hash[:], Name: args[0], Scope: scope, Level: level,
		ExpiresMs: time.Now().Add(time.Duration(seconds) * time.Second).UnixMilli()})
	var cmd [16]byte
	_, _ = rand.Read(cmd[:])
	answer, err := cl.CommandResult(ctx, cmd, "token.create", b)
	if err != nil {
		return err
	}
	kept := &apppb.Token{}
	if err := proto.Unmarshal(answer, kept); err != nil || kept.GetId() != id {
		return fmt.Errorf("the Node kept another token: %v", err)
	}
	fmt.Println("token", token)
	fmt.Println("id", id)
	return nil
}

func revokeToken(ctx context.Context, cl *state.Client, id string) error {
	b, _ := proto.Marshal(&apppb.RevokeToken{Id: id})
	var cmd [16]byte
	_, _ = rand.Read(cmd[:])
	return cl.Command(ctx, cmd, "token.revoke", b)
}

// setLANAPI turns the API's answering plain HTTP from the local network
// on or off, as Settings does.
func setLANAPI(ctx context.Context, cl *state.Client, on bool) error {
	b, _ := proto.Marshal(&apppb.SetLanApi{Enabled: on})
	var cmd [16]byte
	_, _ = rand.Read(cmd[:])
	return cl.Command(ctx, cmd, "node.setLanApi", b)
}

// printCalls prints the token calls feed, one call as JSON a line.
func printCalls(ctx context.Context, cl *state.Client) error {
	var from *state.FeedCursor
	for {
		b, err := cl.ReadFeed(ctx, "token-calls", from, 500)
		if err != nil {
			return err
		}
		for _, e := range b.Entries {
			call := &apppb.TokenCall{}
			if err := proto.Unmarshal(e.Data, call); err != nil {
				return err
			}
			j, _ := protojson.Marshal(call)
			fmt.Println(string(j))
		}
		if len(b.Entries) == 0 {
			return nil
		}
		from = &b.Cursor
	}
}
