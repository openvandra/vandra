package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/vandra/internal/app"
)

// parseInvite reads an invite link or its twin that says where its Node
// is, as a browser on the Node's page would.
func parseInvite(link string) (device, keywire.Key, []byte, string, error) {
	inv, page, err := app.ParseInviteLink(link)
	if err != nil || len(inv.Secret) == 0 {
		return device{}, keywire.Key{}, nil, "", errors.New("malformed invite link")
	}
	at := inv.At
	if at == "" {
		at = page
	}
	if at == "" {
		return device{}, keywire.Key{}, nil, "", errors.New("the invite does not say where its Node is")
	}
	var d device
	d.Network = inv.Network
	return d, inv.Key, inv.Secret, strings.Replace(at, "http", "ws", 1) + "/ws", nil
}

func pair(link, path string) error {
	d, remote, secret, endpoint, err := parseInvite(link)
	if err != nil {
		return err
	}
	d.Keypair, err = keywire.GenerateKeypair()
	if err != nil {
		return err
	}
	n, roster, err := d.open()
	if err != nil {
		return err
	}
	defer func() { _ = n.Close() }()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	data, _ := json.Marshal(struct {
		OS string `json:"os,omitempty"`
	}{OS: runtime.GOOS})
	_, err = n.Pair(ctx, endpoint, remote, secret, keywire.PairRequest{Kind: keywire.PairDevice, Name: "pair-dial", Data: data}, func(code string) { fmt.Println("code", code) })
	if err != nil {
		fmt.Println("refused")
		return err
	}
	if path != "" {
		if err := n.SyncRoster(ctx, remote); err != nil {
			return fmt.Errorf("pulling roster: %w", err)
		}
		if _, _, ok := roster.Admit(d.Keypair.Public); !ok {
			return errors.New("pairing roster does not admit the device")
		}
		d.Records = roster.Records()
		if err := d.save(path); err != nil {
			return err
		}
	}
	fmt.Println("paired", d.Keypair.Public.String())
	return nil
}
