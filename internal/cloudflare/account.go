package cloudflare

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
)

// Account is a Cloudflare account the token can reach.
type Account struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// AccountChoiceError is returned when the token reaches several accounts
// and the caller named none of them.
type AccountChoiceError struct {
	Accounts []Account
}

func (e *AccountChoiceError) Error() string {
	names := make([]string, len(e.Accounts))
	for i, a := range e.Accounts {
		names[i] = a.Name
	}
	return "cloudflare: the API token reaches several accounts; choose one of " + strings.Join(names, ", ")
}

// ErrNoAccount is a token that reaches no account.
var ErrNoAccount = errors.New("cloudflare: the API token reaches no account")

var accountID = regexp.MustCompile(`^[0-9a-f]{32}$`)

// verify checks that Cloudflare accepts the token and that it is active.
func (c *client) verify(ctx context.Context) error {
	var token struct {
		Status string `json:"status"`
	}
	if err := c.call(ctx, "GET", "/user/tokens/verify", "", nil, &token); err != nil {
		if errors.Is(err, ErrBadToken) || errors.Is(err, ErrPermission) {
			return fmt.Errorf("%w: %w", ErrBadToken, err)
		}
		return err
	}
	if token.Status != "active" {
		return fmt.Errorf("%w: it is %s", ErrBadToken, token.Status)
	}
	return nil
}

// account returns the account to deploy into: the one named, or the only
// one the token reaches.
func (c *client) account(ctx context.Context, named string) (string, error) {
	if named != "" {
		if !accountID.MatchString(named) {
			return "", fmt.Errorf("cloudflare: account id %q is not 32 hex digits", named)
		}
		return named, nil
	}
	accounts, err := c.accounts(ctx)
	if err != nil {
		return "", err
	}
	switch len(accounts) {
	case 0:
		return "", ErrNoAccount
	case 1:
		return accounts[0].ID, nil
	}
	return "", &AccountChoiceError{Accounts: accounts}
}

// Accounts checks the token and lists the accounts it reaches, so that the
// caller can choose one before deploying.
func Accounts(ctx context.Context, token string) ([]Account, error) {
	return newClient(token).reachable(ctx)
}

func (c *client) reachable(ctx context.Context) ([]Account, error) {
	if err := c.verify(ctx); err != nil {
		return nil, err
	}
	return c.accounts(ctx)
}

func (c *client) accounts(ctx context.Context) ([]Account, error) {
	// One page is enough: past one account the caller has to choose anyway.
	var accounts []Account
	if err := c.call(ctx, "GET", "/accounts?per_page=50", "", nil, &accounts); err != nil {
		return nil, err
	}
	for _, a := range accounts {
		if !accountID.MatchString(a.ID) {
			return nil, fmt.Errorf("cloudflare: account id %q is not 32 hex digits", a.ID)
		}
	}
	return accounts, nil
}
