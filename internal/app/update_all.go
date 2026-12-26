package app

import (
	"context"
	"crypto/sha256"
	"errors"
	"slices"
	"strings"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/uri"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const updateAllCommand = "node.updateAll"

// The HTTP and MCP transports share keywire's command ledger. Child
// installs use a separate namespace so a retry cannot become a new install.
func updateCommandID(token, method, operation string) [16]byte {
	sum := sha256.Sum256([]byte("vandra.update\x00" + token + "\x00" + method + "\x00" + operation))
	return [16]byte(sum[:16])
}

func validUpdateID(id string) bool {
	return len(id) > 0 && len(id) <= 128 && strings.TrimSpace(id) != "" && printable(id)
}

// updateConsent is what the caller of an install explicitly allowed.
type updateConsent struct {
	force       bool
	retrySHA256 string
}

// inspectAndApply reuses the CLI's signed plan. A check never calls
// CheckUpdate, which can automatically install a required release.
func (a *App) inspectAndApply(ctx context.Context, id keywire.NodeID, install bool, consent updateConsent) (*apppb.Update, error) {
	plan, err := a.OwnerUpdate(ctx, id, true, nil)
	if err != nil {
		return nil, err
	}
	u := plan.Current
	if u.State == apppb.UpdateState_UPDATE_STATE_ERROR {
		// A failed fetch is not a permanent rejection of this operation.
		return nil, errors.New(u.Error)
	}
	if u.Unsupported != "" && install {
		return nil, &state.Rejection{Code: "unavailable", Message: u.Unsupported}
	}
	if u.State == apppb.UpdateState_UPDATE_STATE_READY || u.State == apppb.UpdateState_UPDATE_STATE_DOWNLOADING {
		return u, nil
	}
	u.Available = plan.GetTarget().GetVersion()
	u.AvailableSha256 = plan.GetTarget().GetSha256()
	if plan.Target == nil {
		u.AvailableRefused = false
		u.LastFailure = nil
	}
	u.CheckedMs = time.Now().UnixMilli()
	if consent.retrySHA256 != "" && consent.retrySHA256 != plan.GetTarget().GetSha256() {
		return nil, updateChanged
	}
	if !install || plan.Target == nil {
		return u, nil
	}
	if u.AvailableRefused && consent.retrySHA256 == "" {
		return nil, updateRefused
	}
	plan.Target.Force, plan.Target.RetryRefused = consent.force, consent.retrySHA256 != ""
	result, err := a.OwnerUpdate(ctx, id, false, plan.Target)
	if err != nil {
		return nil, err
	}
	return result.Current, nil
}

// updateBatch selects only roster owners. A device can submit the subset
// whose agent operations have ended. Tokens cannot supply this field.
func (a *App) updateBatch(ctx context.Context, peer keywire.Peer, args []byte) ([]byte, error) {
	var q apppb.UpdateAll
	if proto.Unmarshal(args, &q) != nil || !validUpdateID(q.OperationId) {
		return nil, invalid("a valid operationId is required")
	}
	t, token := tokenFrom(ctx, peer)
	if token && (t.GetScope().GetNetwork() == nil || len(q.Nodes) != 0) {
		return nil, asRejection(errTokenScope)
	}
	owners := a.scopeNodes(nil)
	if len(q.Nodes) > len(owners) {
		return nil, invalid("too many update targets")
	}
	wanted := make(map[string]bool, len(q.Nodes))
	for _, key := range q.Nodes {
		wanted[key] = true
	}
	var targets []keywire.NodeID
	for _, id := range slices.Concat(owners[1:], owners[:1]) {
		key := uri.ID(id).String()
		if len(q.Nodes) == 0 || wanted[key] {
			targets = append(targets, id)
		}
	}
	if len(q.Nodes) > 0 && len(targets) != len(q.Nodes) {
		return nil, invalid("unknown or duplicate update target")
	}
	var result apppb.UpdateAllResult
	for _, id := range targets {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		row := &apppb.NodeUpdateResult{Node: uri.ID(id).String(), Name: a.nodeLabel(id)}
		var err error
		if token {
			// A remote Node checks its own copy of the token, including revocation.
			method, _ := tokenMethod(updateInstallQuery)
			child := updateCommandID(t.Id, updateAllCommand+"/"+row.Node, q.OperationId)
			var b []byte
			b, err = a.tokenCallAt(ctx, id, t, method, child, mustMarshal(&apppb.InstallUpdate{OperationId: q.OperationId, Force: q.Force}), false)
			if err == nil {
				row.Update = &apppb.Update{}
				err = proto.Unmarshal(b, row.Update)
			}
		} else {
			row.Update, err = a.inspectAndApply(ctx, id, true, updateConsent{force: q.Force})
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		// Do not record a completed batch for a retryable child failure.
		// Successful installs replay from their own ledger on retry.
		if token && transientUpdateFailure(err) {
			return nil, err
		}
		if err != nil {
			_, row.Code, row.Error = apiFailure(err)
			row.Error = truncate(row.Error, maxErrorMessage)
		}
		result.Results = append(result.Results, row)
	}
	return proto.Marshal(&result)
}

func transientUpdateFailure(err error) bool {
	var f *state.Failure
	return errors.As(err, &f) && (f.Code == "internal" || f.Code == "timeout")
}
