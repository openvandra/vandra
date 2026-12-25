package node

import (
	"encoding/json"

	"github.com/openvandra/keywire/go"
)

// pairData is what a device brings in keywire.PairRequest.Data when it
// pairs: its OS, the Node password a knock may bring instead of waiting
// for a person, and the handoff it answers. keywire bounds Data to
// MaxPairData; this is Vandra's encoding of it, and the web client mirrors
// it.
type pairData struct {
	Admission string `json:"admission,omitempty"`
	Evidence  []byte `json:"evidence,omitempty"`
	OS        string `json:"os,omitempty"`
	Password  string `json:"password,omitempty"`
}

// encodePairData encodes d for keywire.PairRequest.Data.
func encodePairData(d pairData) []byte {
	b, _ := json.Marshal(d)
	return b
}

// decodePairData reads what a device brought, leniently: a request that
// says nothing it understands pairs as a plain device.
func decodePairData(b []byte) pairData {
	var d pairData
	if len(b) == 0 {
		return d
	}
	_ = json.Unmarshal(b, &d)
	return d
}

// deviceMeta is what a paired device's member record says of it: its OS.
func deviceMeta(req keywire.PairRequest) []byte {
	return osMeta(decodePairData(req.Data).OS)
}
