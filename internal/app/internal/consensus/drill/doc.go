package drill

import (
	"crypto/sha256"
	"encoding/json"

	"github.com/Bowl42/vandra/internal/app/internal/consensus"
)

// maxOps bounds the operation ledger kept in the document.
const maxOps = 1024

// Item is one versioned entry of the document.
type Item struct {
	Value string   `json:"value"`
	Rev   Revision `json:"rev"`
}

// Doc is the replicated state machine: what every Node applies from the
// log, snapshots and hashes.
type Doc struct {
	Epoch      consensus.Epoch        `json:"epoch"`
	Applied    uint64                 `json:"applied"`
	Items      map[string]Item        `json:"items"`
	Grants     map[string]Grant       `json:"grants"`
	Records    map[string]Restriction `json:"records"`
	Ops        map[string]Result      `json:"ops"`
	OpOrder    []string               `json:"op_order"`
	Recovering bool                   `json:"recovering"`
	Suspended  map[string]bool        `json:"suspended"`
}

func newDoc(epoch consensus.Epoch) *Doc {
	return &Doc{
		Epoch:     epoch,
		Items:     map[string]Item{},
		Grants:    map[string]Grant{},
		Records:   map[string]Restriction{},
		Ops:       map[string]Result{},
		Suspended: map[string]bool{},
	}
}

func (d *Doc) encode() []byte {
	b, err := json.Marshal(d)
	if err != nil {
		panic(err)
	}
	return b
}

func decodeDoc(b []byte) (*Doc, error) {
	d := newDoc(consensus.Epoch{})
	if err := json.Unmarshal(b, d); err != nil {
		return nil, err
	}
	return d, nil
}

func (d *Doc) clone() *Doc {
	c, err := decodeDoc(d.encode())
	if err != nil {
		panic(err)
	}
	return c
}

// Hash covers the replicated state only; never a Node's own restrictions
// not yet committed, and not the applied index it is compared at.
func (d *Doc) Hash() [32]byte {
	c := *d
	c.Applied = 0
	return sha256.Sum256(c.encode())
}

func grantKey(target, perm string) string { return "grant/" + target + "/" + perm }

// apply runs one committed command. It is deterministic: every check
// reads only the document and the entry.
func (d *Doc) apply(index uint64, c Command) Result {
	rev := Revision{Epoch: d.Epoch, Index: index}
	dig := c.digest()
	if prev, ok := d.Ops[c.Op]; ok {
		if prev.Digest != dig {
			return Result{Code: OpConflict, Digest: dig}
		}
		return prev
	}
	res := d.run(rev, c)
	res.Digest = dig
	d.Ops[c.Op] = res
	d.OpOrder = append(d.OpOrder, c.Op)
	if len(d.OpOrder) > maxOps {
		delete(d.Ops, d.OpOrder[0])
		d.OpOrder = d.OpOrder[1:]
	}
	return res
}

func (d *Doc) run(rev Revision, c Command) Result {
	switch c.Kind {
	case KindPut:
		cur, ok := d.Items[c.Key]
		if c.IfAbsent && ok {
			return Result{Code: Exists, Rev: cur.Rev}
		}
		if c.IfRevision != nil && (!ok || cur.Rev != *c.IfRevision) {
			return Result{Code: RevisionMismatch, Rev: cur.Rev}
		}
		d.Items[c.Key] = Item{Value: c.Value, Rev: rev}
	case KindGrant:
		if c.Grant == nil || d.Recovering {
			return Result{Code: Refused}
		}
		k := grantKey(c.Grant.Target, c.Grant.Perm)
		d.Grants[k] = *c.Grant
		delete(d.Suspended, k)
	case KindRestrict:
		r := c.Restriction
		if r == nil {
			return Result{Code: Refused}
		}
		if r.Hi > d.Records[r.Key()].Hi {
			d.Records[r.Key()] = *r
		}
	case KindConfirm:
		d.Recovering = false
	case KindAllow:
		delete(d.Suspended, c.Key)
	default:
		return Result{Code: Refused}
	}
	return Result{Code: OK, Rev: rev}
}
