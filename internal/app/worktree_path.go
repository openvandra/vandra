package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"

	"github.com/openvandra/keywire/go/state"
)

// readableWorktree is worktreeDirectory for one asked about: of a private
// one, neither what it holds nor whether it is there is told.
func (a *App) readableWorktree(ctx context.Context, path string) error {
	if cleanAbs(path) {
		if _, err := resolveReadablePath(newPathFilter(ctx, a), path); rejectionCode(err) == "forbidden" {
			return err
		}
	}
	return worktreeDirectory(path)
}

func worktreeDirectory(path string) error {
	if !cleanAbs(path) {
		return invalid("path must be an absolute, clean path")
	}
	if st, err := os.Stat(path); err != nil || !st.IsDir() {
		return &state.Rejection{Code: "not_found", Message: "not a directory: " + truncate(path, 256)}
	}
	return nil
}

// Git reports real paths; preserve the spelling of the containing checkout.
func checkoutSpelling(queried, checkout string) string {
	realQuery, err := filepath.EvalSymlinks(queried)
	if err != nil {
		return checkout
	}
	realCheckout, err := filepath.EvalSymlinks(checkout)
	if err != nil {
		return checkout
	}
	rel, err := filepath.Rel(realCheckout, realQuery)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return checkout
	}
	if rel == "." {
		return queried
	}
	for range strings.Split(rel, string(filepath.Separator)) {
		queried = filepath.Dir(queried)
	}
	return queried
}
