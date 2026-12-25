package app

import (
	"encoding/json"
	"slices"
	"time"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/agentops"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const (
	agentConfigs = "agent-configs"
	// agentIndex holds the ids in agentConfigs, as "configs", and in
	// agentOperations, as "operations", oldest first, which a transaction
	// cannot list.
	agentIndex = "agent-index"
	// maxAgents bounds the agents a Node holds, removed ones included.
	maxAgents = 64
)

func loadIndex(tx state.Tx, name string) ([]string, error) {
	b, _, err := tx.Get(agentIndex, name)
	if err != nil || len(b) == 0 {
		return nil, err
	}
	var ids []string
	return ids, json.Unmarshal(b, &ids)
}

func saveIndex(tx state.Tx, name string, ids []string) error {
	b, err := json.Marshal(ids)
	if err != nil {
		return err
	}
	return tx.Put(agentIndex, name, b)
}

// loadConfig is agent id's row; nil if there is none.
func loadConfig(tx state.Tx, id string) (*apppb.AgentConfig, error) {
	b, ok, err := tx.Get(agentConfigs, id)
	if err != nil || !ok {
		return nil, err
	}
	c := &apppb.AgentConfig{}
	return c, proto.Unmarshal(b, c)
}

// saveConfig writes c, a new row counting toward maxAgents.
func saveConfig(tx state.Tx, c *apppb.AgentConfig) error {
	ids, err := loadIndex(tx, "configs")
	if err != nil {
		return err
	}
	if !slices.Contains(ids, c.GetId()) {
		if len(ids) >= maxAgents {
			return &state.Rejection{Code: "full", Message: "this Node holds at most 64 agents"}
		}
		if err := saveIndex(tx, "configs", append(ids, c.GetId())); err != nil {
			return err
		}
	}
	return putProto(tx, agentConfigs, c.GetId(), c)
}

// loadConfigs are every row, removed ones included, in the order added.
func loadConfigs(tx state.Tx) ([]*apppb.AgentConfig, error) {
	ids, err := loadIndex(tx, "configs")
	if err != nil {
		return nil, err
	}
	var out []*apppb.AgentConfig
	for _, id := range ids {
		c, err := loadConfig(tx, id)
		if err != nil {
			return nil, err
		}
		if c != nil {
			out = append(out, c)
		}
	}
	return out, nil
}

func loadOperation(tx state.Tx, id string) (*apppb.AgentOperation, error) {
	b, ok, err := tx.Get(agentOperations, id)
	if err != nil || !ok {
		return nil, err
	}
	op := &apppb.AgentOperation{}
	return op, proto.Unmarshal(b, op)
}

// loadOperations are every operation kept, oldest first.
func loadOperations(tx state.Tx) ([]*apppb.AgentOperation, error) {
	ids, err := loadIndex(tx, "operations")
	if err != nil {
		return nil, err
	}
	var out []*apppb.AgentOperation
	for _, id := range ids {
		op, err := loadOperation(tx, id)
		if err != nil {
			return nil, err
		}
		if op != nil {
			out = append(out, op)
		}
	}
	return out, nil
}

// saveOperation writes op, and drops the operations ended that are past
// agentops.MaxEnded or agentops.Kept.
func saveOperation(tx state.Tx, op *apppb.AgentOperation) error {
	ids, err := loadIndex(tx, "operations")
	if err != nil {
		return err
	}
	if !slices.Contains(ids, op.GetId()) {
		ids = append(ids, op.GetId())
	}
	if err := putProto(tx, agentOperations, op.GetId(), op); err != nil {
		return err
	}
	cutoff := time.Now().Add(-agentops.Kept).UnixMilli()
	ended := 0
	var kept []string
	var pending []*apppb.AgentOperation
	for i := len(ids) - 1; i >= 0; i-- {
		cur, err := loadOperation(tx, ids[i])
		if err != nil {
			return err
		}
		if cur == nil {
			continue
		}
		if agentops.Final(cur.GetPhase()) {
			if ended++; ended > agentops.MaxEnded || cur.GetEndedMs() < cutoff {
				if err := tx.Delete(agentOperations, ids[i]); err != nil {
					return err
				}
				continue
			}
		} else {
			pending = append(pending, cur)
		}
		kept = append(kept, ids[i])
	}
	if err := publishQueue(tx, pending); err != nil {
		return err
	}
	slices.Reverse(kept)
	return saveIndex(tx, "operations", kept)
}
