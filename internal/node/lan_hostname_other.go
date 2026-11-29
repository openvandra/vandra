//go:build !darwin

package node

import (
	"context"
	"os"
	"strings"
)

func lanHostName(context.Context) (string, error) {
	name, err := os.Hostname()
	label, _, _ := strings.Cut(name, ".")
	return label, err
}
