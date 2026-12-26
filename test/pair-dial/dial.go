package main

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/openvandra/keywire/go"
)

func findOwner(roster *keywire.Roster, name string) (keywire.Owner, error) {
	for _, owner := range roster.Owners() {
		if owner.Name == name {
			return owner, nil
		}
	}
	return keywire.Owner{}, fmt.Errorf("no owner named %q in saved roster", name)
}

func dialOwner(ctx context.Context, n *keywire.Network, roster *keywire.Roster, name string) (keywire.Key, error) {
	owner, err := findOwner(roster, name)
	if err != nil {
		return keywire.Key{}, err
	}
	if len(owner.Endpoints) == 0 {
		return keywire.Key{}, fmt.Errorf("owner %s has no published endpoints", name)
	}
	var failures []string
	for _, endpoint := range owner.Endpoints {
		attempt, cancel := context.WithTimeout(ctx, time.Second)
		err := n.Connect(attempt, endpoint, owner.NoiseKey)
		cancel()
		if err == nil {
			return owner.NoiseKey, nil
		}
		failures = append(failures, fmt.Sprintf("%s: %v", endpoint, err))
	}
	return keywire.Key{}, fmt.Errorf("no endpoint admits device at %s (%s)", name, strings.Join(failures, "; "))
}
