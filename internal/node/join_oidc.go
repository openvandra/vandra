package node

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"golang.org/x/oauth2"
)

var joinHTTP = &http.Client{Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func enrollmentOrigin(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || len(raw) > 2048 || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || (u.EscapedPath() != "" && u.EscapedPath() != "/") || u.ForceQuery || u.RawQuery != "" || strings.Contains(raw, "#") {
		return ""
	}
	return "https://" + u.Host
}

func joinRequest(ctx context.Context, method, endpoint, body string) (*http.Response, error) {
	r, err := http.NewRequestWithContext(ctx, method, endpoint, strings.NewReader(body))
	if err != nil {
		return nil, err
	}
	return joinHTTP.Do(r)
}

// Authenticate the advertised HTTPS origin before making a request to it.
func discoverEnrollment(ctx context.Context, invite joinInvite) (string, error) {
	challenge := oauth2.GenerateVerifier()
	addr := strings.TrimSuffix(strings.Replace(invite.url, "ws://", "http://", 1), "/ws")
	res, err := joinRequest(ctx, "GET", addr+"/vandra?enrollment="+challenge, "")
	if err != nil {
		return "", ctx.Err()
	}
	defer func() { _ = res.Body.Close() }()
	var probe probeAnswer
	if res.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(res.Body, 128<<10)).Decode(&probe) != nil || probe.Enrollment == nil {
		return "", nil
	}
	return probe.Enrollment.verify(invite, challenge)
}

func joinWithOIDC(ctx context.Context, invite joinInvite, base, name string, out io.Writer) (joinInvite, []byte, error) {
	pinned := invite.url != ""
	if base == "" {
		if strings.HasPrefix(invite.url, "wss://") {
			base = strings.TrimSuffix(strings.Replace(invite.url, "wss://", "https://", 1), "/ws")
		} else {
			var err error
			base, err = discoverEnrollment(ctx, invite)
			if err != nil || base == "" {
				return invite, nil, err
			}
		}
	}
	res, err := joinRequest(ctx, "GET", base+"/auth/oidc/providers", "")
	if err != nil {
		if pinned && ctx.Err() == nil {
			return invite, nil, nil
		}
		return invite, nil, err
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK || res.Header.Get("Vandra-Node-Enrollment") != "1" {
		if pinned {
			return invite, nil, nil
		}
		return invite, nil, errors.New("node: this address does not offer OIDC Node enrollment")
	}
	var providers []struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 2048)).Decode(&providers); err != nil {
		return invite, nil, err
	}
	if len(providers) == 0 {
		if pinned {
			return invite, nil, nil
		}
		return invite, nil, errors.New("node: no OIDC provider is available")
	}
	var target joinInvite
	target.url = strings.Replace(base, "https://", "wss://", 1) + "/ws"
	network, e1 := hex.DecodeString(res.Header.Get("Vandra-Network"))
	key, e2 := hex.DecodeString(res.Header.Get("Vandra-Node"))
	if e1 != nil || e2 != nil || len(network) != 32 || len(key) != 32 {
		return invite, nil, errors.New("node: invalid OIDC pairing target")
	}
	copy(target.network[:], network)
	copy(target.remote[:], key)
	if pinned && (target.remote != invite.remote || target.network != invite.network) {
		return invite, nil, errors.New("node: OIDC target differs from the invite")
	}
	verifier := oauth2.GenerateVerifier()
	q := url.Values{"name": {name}, "challenge": {oauth2.S256ChallengeFromVerifier(verifier)}}
	if _, err := fmt.Fprintln(out, "Sign in:", base+"/join-node?"+q.Encode()); err != nil {
		return invite, nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return invite, nil, ctx.Err()
		case <-ticker.C:
		}
		res, err := joinRequest(ctx, "POST", base+"/auth/oidc/node/redeem", verifier)
		if err != nil {
			return invite, nil, err
		}
		var evidence string
		if res.StatusCode == http.StatusOK {
			err = json.NewDecoder(io.LimitReader(res.Body, 256)).Decode(&evidence)
		}
		_ = res.Body.Close()
		if res.StatusCode == http.StatusAccepted || res.StatusCode == http.StatusServiceUnavailable {
			continue
		}
		if res.StatusCode == http.StatusForbidden {
			return invite, nil, errors.New("node: OIDC sign-in was denied")
		}
		if res.StatusCode != http.StatusOK || err != nil || len(evidence) != 43 {
			return invite, nil, errors.New("node: OIDC enrollment failed")
		}
		return target, encodePairData(pairData{Admission: "oidc", Evidence: []byte(evidence)}), nil
	}
}
