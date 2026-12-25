package app

import (
	"context"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// pending is newest first. Publish the head and its dependants in the
// same transaction, including when the head ends or is canceled.
func publishQueue(tx state.Tx, pending []*apppb.AgentOperation) error {
	if len(pending) == 0 {
		return nil
	}
	head := pending[len(pending)-1]
	wait := head.Wait
	if wait.GetOperation() != head.Id || head.Phase != apppb.AgentPhase_AGENT_PHASE_WAITING {
		wait = &apppb.AgentWait{Operation: head.Id, Agent: head.Agent, Phase: head.Phase, Refreshing: head.Phase == apppb.AgentPhase_AGENT_PHASE_WAITING}
	}
	for _, op := range pending {
		if op.Phase == apppb.AgentPhase_AGENT_PHASE_WAITING && !proto.Equal(op.Wait, wait) {
			op.Wait = wait
			if err := putProto(tx, agentOperations, op.Id, op); err != nil {
				return err
			}
		}
	}
	return nil
}

const agentOperationsQuery = "agent.operations"

type operationLister struct{ a *App }

// Only the device collection carries installer details and requester keys.
func (q operationLister) Query(ctx context.Context, _ keywire.Peer, _ []byte) ([]byte, error) {
	var out apppb.ListedAgentOperations
	err := q.a.srv.Update(ctx, func(tx state.Tx) error {
		ops, err := loadOperations(tx)
		if err != nil {
			return err
		}
		out.Operations = nil
		for _, op := range ops {
			out.Operations = append(out.Operations, &apppb.ListedAgentOperation{Id: op.Id, Agent: op.Agent, Phase: op.Phase, Wait: op.Wait, ErrorCode: op.Error.GetCode()})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return proto.Marshal(&out)
}
