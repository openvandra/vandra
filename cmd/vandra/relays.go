package main

import "github.com/Bowl42/vandra/internal/node"

func (o nodeOptions) relayConfig() (*[]string, error) {
	if o.relays == nil || len(*o.relays) == 0 {
		return nil, nil
	}
	urls, err := node.ValidateRelays([]string(*o.relays))
	if err != nil {
		return nil, err
	}
	return &urls, nil
}
