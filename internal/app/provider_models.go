package app

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Bowl42/modelwire/auth"
	"github.com/Bowl42/modelwire/catalog"
	"github.com/Bowl42/modelwire/dialect"
	"github.com/Bowl42/modelwire/neutral"
	"github.com/Bowl42/modelwire/upstream"
	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const (
	providerModelsQuery = "provider.models"
	modelsTimeout       = 15 * time.Second
	maxModelsBody       = 4 << 20
	// maxListedModels bounds a list; a router lists a few hundred.
	maxListedModels = 2000
	maxModelPages   = 8
)

type providerModelLister struct{ a *App }

func (q providerModelLister) Query(ctx context.Context, _ keywire.Peer, args []byte) ([]byte, error) {
	var m apppb.ListProviderModels
	if err := proto.Unmarshal(args, &m); err != nil {
		return nil, invalid("malformed provider.models query")
	}
	target, err := checkTarget(m.GetTarget())
	if err != nil {
		return nil, err
	}
	dialects, err := providerDialects(m.GetDialects())
	if err != nil {
		return nil, err
	}
	secret := m.GetSecret()
	if len(secret) > maxSecret {
		return nil, invalid("the key must be one line of at most 8 KiB")
	}
	if m.GetNoKey() {
		if secret, err = keyOf(&apppb.SaveProvider{NoKey: true, Secret: secret}, target); err != nil {
			return nil, err
		}
	}
	if secret == "" {
		if secret, err = q.a.savedKey(ctx, m.GetId(), target); err != nil {
			return nil, err
		}
	}
	u, err := resolveTarget(target, dialects)
	if err != nil {
		return nil, targetRejection(err)
	}
	ctx, cancel := context.WithTimeout(ctx, modelsTimeout)
	defer cancel()
	out := &apppb.ProviderModelList{Listed: map[string]*apppb.ModelIds{}, Errors: map[string]string{}}
	if m.GetId() != "" {
		if ids, ok := q.a.providerPluginModels(ctx, m.GetId(), true); ok {
			for _, d := range dialects {
				out.Listed[d] = &apppb.ModelIds{Ids: ids}
			}
			return proto.Marshal(out)
		}
	}
	listed, failed := listDialects(ctx, u, dialects, secret)
	for d, ids := range listed {
		out.Listed[d] = &apppb.ModelIds{Ids: ids}
	}
	// When a dialect-translating provider plugin is active (or another dialect
	// on the same provider already listed models cleanly), backfill dialects
	// whose vendor endpoint lacks /v1/models instead of surfacing spurious 404s.
	var fallback []string
	for _, d := range dialects {
		if ids := listed[d]; len(ids) > 0 {
			fallback = ids
			break
		}
	}
	for d, err := range failed {
		if len(fallback) > 0 && q.a.providerPluginConfigured() {
			out.Listed[d] = &apppb.ModelIds{Ids: fallback}
			continue
		}
		out.Errors[d] = err.Error()
	}
	return proto.Marshal(out)
}

// savedKey is the key of endpoint id, which goes only where it is saved
// to: devices never read keys, so none may send one elsewhere.
func (a *App) savedKey(ctx context.Context, id string, target *apppb.ProviderTarget) (string, error) {
	p, secret, err := a.endpointKey(ctx, id)
	if err != nil {
		return "", err
	}
	if p == nil || p.GetNoKey() {
		return "", invalid("listing models needs a key or a saved endpoint with a key")
	}
	if !proto.Equal(p.GetTarget(), target) {
		return "", invalid("a changed target needs the key")
	}
	return secret, nil
}

// endpointKey reads endpoint id's row and its key in one update, as a
// save writes them, so that a key is never paired with a target other
// than the one it was saved with; p is nil if there is no such endpoint
// or key.
func (a *App) endpointKey(ctx context.Context, id string) (p *apppb.Provider, secret string, _ error) {
	err := a.srv.Update(ctx, func(tx state.Tx) error {
		row, err := loadProvider(tx, id)
		if isNotFound(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if row.GetKind() != apppb.ProviderKind_PROVIDER_KIND_ENDPOINT {
			return nil
		}
		b, err := os.ReadFile(a.keyFile(row))
		if err != nil {
			return nil
		}
		p, secret = row, string(b)
		return nil
	})
	return p, secret, err
}

var modelsClient = &http.Client{
	// A redirect would carry the key to wherever it points.
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

// listDialects lists u's models for each of dialects, asking each list
// once where several dialects share it; a dialect whose list fails has
// its error instead.
func listDialects(ctx context.Context, u *upstream.Upstream, dialects []string, key string) (map[string][]string, map[string]error) {
	type answer struct {
		ids []string
		err error
	}
	asked := map[string]answer{}
	listed, failed := map[string][]string{}, map[string]error{}
	for _, d := range dialects {
		r, err := u.Dialect(d)
		if err != nil {
			failed[d] = err
			continue
		}
		ml := modelListing(r)
		at := strings.Join([]string{strconv.Itoa(int(ml.How)), ml.Dialect, ml.BaseURL, ml.URL}, " ")
		got, ok := asked[at]
		if !ok {
			got.ids, got.err = listModels(ctx, ml, key)
			asked[at] = got
		}
		if got.err != nil {
			failed[d] = got.err
		} else {
			listed[d] = got.ids
		}
	}
	return listed, failed
}

// Some catalog endpoints serve a compatible API without a separate
// listing entry. Try its usual list only at the resolved chat base,
// with the same authentication. An explicit catalog decision wins.
func modelListing(d *upstream.Dialect) upstream.ModelList {
	if d.Models.How != upstream.ModelsUnknown {
		return d.Models
	}
	var name string
	switch d.Name {
	case "anthropic.messages":
		name = "anthropic.models"
	case "openai.responses", "openai.chat_completions":
		name = "openai.models"
	default:
		return d.Models
	}
	return upstream.ModelList{How: upstream.ModelsByConvention, Dialect: name,
		BaseURL: d.BaseURL, Auth: d.Auth, Region: d.Region}
}

// listModels reads the models list ml says a target has, page by page
// up to maxListedModels, signed with the key in every way it takes one.
func listModels(ctx context.Context, ml upstream.ModelList, key string) ([]string, error) {
	switch ml.How {
	case upstream.ModelsByDialect, upstream.ModelsByConvention:
	case upstream.ModelsNone:
		return nil, errors.New("the provider lists no models")
	default:
		return nil, errors.New("how the provider lists its models is not known")
	}
	api, err := dialect.Lookup[*dialect.Models](ml.Dialect)
	if err != nil {
		return nil, err
	}
	var signers []auth.Signer
	for _, a := range ml.Auth {
		if !slices.Contains([]string{"bearer", "header", "query", catalog.AuthNone}, a.Kind) {
			continue
		}
		if s, err := ml.Signer(a, upstream.Credential{Key: key}); err == nil {
			signers = append(signers, s)
		}
	}
	if len(signers) == 0 {
		return nil, errors.New("the models list takes no API key")
	}
	var page *neutral.Page
	var limit *int
	if ml.Dialect == "anthropic.models" {
		// Its pages are of twenty unless asked for more.
		limit = new(1000)
		page = &neutral.Page{Limit: limit}
	}
	var ids []string
	for range maxModelPages {
		req, _, err := api.NewRequest(ctx, &neutral.ModelsRequest{Page: page}, dialect.WithBaseURL(ml.BaseURL))
		if err != nil {
			if ids != nil {
				break
			}
			return nil, err
		}
		for _, s := range signers {
			if err := s.Sign(req); err != nil {
				return nil, err
			}
		}
		list, err := readModels(api, req)
		if err != nil {
			return nil, err
		}
		for _, m := range list.Models {
			if validModel(m.ID) && !slices.Contains(ids, m.ID) && len(ids) < maxListedModels {
				ids = append(ids, m.ID)
			}
		}
		if ids == nil {
			ids = []string{}
		}
		if !list.HasMore || len(ids) >= maxListedModels {
			break
		}
		if list.Next == "" && list.Last == "" {
			break
		}
		page = &neutral.Page{After: cmp.Or(list.Next, list.Last), Limit: limit}
	}
	slices.Sort(ids)
	return ids, nil
}

func readModels(api *dialect.Models, req *http.Request) (*neutral.ModelList, error) {
	res, err := modelsClient.Do(req)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return nil, errors.New("no answer")
		}
		return nil, errors.New("unreachable")
	}
	defer func() { _ = res.Body.Close() }()
	list, err := api.ReadResponse(res, dialect.WithMaxBody(maxModelsBody))
	var ne *neutral.Error
	switch {
	case errors.As(err, &ne) && ne.Status != 0:
		return nil, fmt.Errorf("HTTP %d", ne.Status)
	case err != nil:
		return nil, errors.New("not a list of models")
	}
	return list, nil
}
