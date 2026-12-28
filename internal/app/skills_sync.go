package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

func loadSkillTombstone(tx state.Tx, id string) (*apppb.SkillStamp, bool, error) {
	b, ok, err := tx.Get(skillDeletedCol, id)
	if err != nil || !ok {
		return nil, false, err
	}
	st := &apppb.SkillStamp{}
	if err := proto.Unmarshal(b, st); err != nil {
		return nil, false, err
	}
	return st, true, nil
}

func putSkillTombstone(tx state.Tx, id string, updatedMs int64) error {
	all, err := ids(tx, skillDeletedCol)
	if err != nil {
		return err
	}
	if !slices.Contains(all, id) {
		all = append(all, id)
	}
	if err := putMessage(tx, skillDeletedCol, id, &apppb.SkillStamp{
		Id:        id,
		UpdatedMs: updatedMs,
		Deleted:   true,
	}); err != nil {
		return err
	}
	return saveIDs(tx, skillDeletedCol, all)
}

func clearSkillTombstone(tx state.Tx, id string) error {
	if err := tx.Delete(skillDeletedCol, id); err != nil {
		return err
	}
	all, err := ids(tx, skillDeletedCol)
	if err != nil {
		return err
	}
	return saveIDs(tx, skillDeletedCol, slices.DeleteFunc(all, func(x string) bool { return x == id }))
}

// skillSyncDigest hashes every synchronized field of s (content hash plus
// metadata/settings such as name, description, enabled, agents, note, and
// source) so concurrent updates with the same millisecond timestamp never miss
// metadata-only changes.
func skillSyncDigest(s *apppb.Skill) string {
	d := sha256.New()
	writeField := func(v string) {
		d.Write([]byte(v))
		d.Write([]byte{0})
	}
	writeField(s.GetContentHash())
	writeField(s.GetName())
	writeField(s.GetDescription())
	if s.GetEnabled() {
		writeField("1")
	} else {
		writeField("0")
	}
	writeField(s.GetNote())
	for _, a := range s.GetAgents() {
		writeField(a)
	}
	d.Write([]byte{1})
	if src := s.GetSource(); src != nil {
		writeField(src.GetKind())
		writeField(src.GetRepo())
		writeField(src.GetRef())
		writeField(src.GetSubpath())
		writeField(src.GetCommit())
	}
	return hex.EncodeToString(d.Sum(nil))
}

func skillStampOf(s *apppb.Skill) *apppb.SkillStamp {
	return &apppb.SkillStamp{
		Id:          s.GetId(),
		UpdatedMs:   s.GetUpdatedMs(),
		ContentHash: skillSyncDigest(s),
	}
}

// skillNameWins defines a deterministic total order between two distinct
// shared skills that independently claimed the same skill name on peer Nodes.
func skillNameWins(candidate, existing *apppb.Skill) bool {
	if candidate.GetUpdatedMs() != existing.GetUpdatedMs() {
		return candidate.GetUpdatedMs() > existing.GetUpdatedMs()
	}
	if cd, ed := skillSyncDigest(candidate), skillSyncDigest(existing); cd != ed {
		return cd > ed
	}
	return candidate.GetId() > existing.GetId()
}

func skillStampMap(tx state.Tx) (map[string]*apppb.SkillStamp, error) {
	out := map[string]*apppb.SkillStamp{}
	all, err := listAllSkills(tx)
	if err != nil {
		return nil, err
	}
	for _, s := range all {
		if s.GetLocal() {
			continue
		}
		out[s.GetId()] = skillStampOf(s)
	}
	delIDs, err := ids(tx, skillDeletedCol)
	if err != nil {
		return nil, err
	}
	for _, id := range delIDs {
		st, ok, err := loadSkillTombstone(tx, id)
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		if cur, exists := out[id]; !exists || st.GetUpdatedMs() > cur.GetUpdatedMs() {
			out[id] = st
		}
	}
	return out, nil
}

func skillStampNewer(theirs, ours *apppb.SkillStamp) bool {
	if ours == nil {
		return true
	}
	if theirs.GetUpdatedMs() != ours.GetUpdatedMs() {
		return theirs.GetUpdatedMs() > ours.GetUpdatedMs()
	}
	if theirs.GetDeleted() != ours.GetDeleted() {
		return theirs.GetDeleted()
	}
	return theirs.GetContentHash() > ours.GetContentHash()
}

type skillStamper struct{ a *App }

func (q skillStamper) Query(ctx context.Context, _ keywire.Peer, args []byte) ([]byte, error) {
	if proto.Unmarshal(args, &apppb.ListSkillStamps{}) != nil {
		return nil, invalid("malformed query")
	}
	out := &apppb.SkillStamps{}
	err := q.a.srv.Update(ctx, func(tx state.Tx) error {
		stamps, err := skillStampMap(tx)
		if err != nil {
			return err
		}
		for _, st := range stamps {
			out.Stamps = append(out.Stamps, st)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return proto.Marshal(out)
}

type skillPuller struct{ a *App }

func (q skillPuller) Query(ctx context.Context, _ keywire.Peer, args []byte) ([]byte, error) {
	m := &apppb.PullSkills{}
	if err := proto.Unmarshal(args, m); err != nil {
		return nil, invalid("malformed query")
	}
	out := &apppb.SharedSkills{}
	budget := state.DefaultLimits().MaxQueryResult - 64
	size := 0
	err := q.a.srv.Update(ctx, func(tx state.Tx) error {
		for _, id := range m.GetIds() {
			if !validID(id) {
				continue
			}
			s, ok, err := loadSkill(tx, id)
			if err != nil {
				return err
			}
			if ok && !s.GetLocal() {
				n := proto.Size(s) + 16
				if len(out.Skills)+len(out.Deleted) > 0 && size+n > budget {
					break
				}
				if n > budget {
					continue
				}
				out.Skills = append(out.Skills, s)
				size += n
				continue
			}
			if st, dok, err := loadSkillTombstone(tx, id); err != nil {
				return err
			} else if dok {
				n := proto.Size(st) + 16
				if len(out.Skills)+len(out.Deleted) > 0 && size+n > budget {
					break
				}
				if n > budget {
					continue
				}
				out.Deleted = append(out.Deleted, st)
				size += n
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return proto.Marshal(out)
}

type skillsTold struct{ a *App }

func (q skillsTold) Query(_ context.Context, _ keywire.Peer, args []byte) ([]byte, error) {
	if proto.Unmarshal(args, &apppb.SkillsChanged{}) != nil {
		return nil, invalid("malformed query")
	}
	signal(q.a.skillsPull)
	return nil, nil
}

func (a *App) skillsSyncLoop(ctx context.Context) {
	if a.Nodes == nil {
		return
	}
	tick := time.NewTicker(syncEvery)
	defer tick.Stop()
	a.pullAllSkills(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			a.pullAllSkills(ctx)
		case <-a.skillsPull:
			a.pullAllSkills(ctx)
		case <-a.skillsChanged:
			select {
			case <-ctx.Done():
				return
			case <-time.After(syncSettle):
			}
			a.eachOtherNode(ctx, func(ctx context.Context, cl *state.Client) {
				_, _ = cl.Query(ctx, skillChangedQuery, nil)
			})
		}
	}
}

func (a *App) pullAllSkills(ctx context.Context) {
	a.eachOtherNode(ctx, func(ctx context.Context, cl *state.Client) {
		raw, err := cl.Query(ctx, skillStampsQuery, nil)
		if err != nil {
			return
		}
		theirs := &apppb.SkillStamps{}
		if proto.Unmarshal(raw, theirs) != nil {
			return
		}
		var want []string
		var tombstones []*apppb.SkillStamp
		_ = a.srv.Update(ctx, func(tx state.Tx) error {
			ours, err := skillStampMap(tx)
			if err != nil {
				return err
			}
			for _, st := range theirs.GetStamps() {
				if !validID(st.GetId()) {
					continue
				}
				// Never overwrite a Node-local skill with a remote copy or tombstone.
				if cur, ok, _ := loadSkill(tx, st.GetId()); ok && cur.GetLocal() {
					continue
				}
				if skillStampNewer(st, ours[st.GetId()]) {
					if st.GetDeleted() {
						tombstones = append(tombstones, st)
					} else {
						want = append(want, st.GetId())
					}
				}
			}
			return nil
		})
		slices.Sort(want)
		applyBatch := func(batchTombstones []*apppb.SkillStamp, pulled *apppb.SharedSkills) bool {
			if len(batchTombstones) == 0 && (pulled == nil || (len(pulled.GetSkills()) == 0 && len(pulled.GetDeleted()) == 0)) {
				return false
			}
			var changed bool
			_ = a.srv.Update(ctx, func(tx state.Tx) error {
				ours, err := skillStampMap(tx)
				if err != nil {
					return err
				}
				allIDs, err := ids(tx, skillsCol)
				if err != nil {
					return err
				}
				applyDelete := func(st *apppb.SkillStamp) error {
					if !validID(st.GetId()) {
						return nil
					}
					if cur, ok, _ := loadSkill(tx, st.GetId()); ok && cur.GetLocal() {
						return nil
					}
					if !skillStampNewer(st, ours[st.GetId()]) {
						return nil
					}
					if err := tx.Delete(skillsCol, st.GetId()); err != nil {
						return err
					}
					allIDs = slices.DeleteFunc(allIDs, func(x string) bool { return x == st.GetId() })
					if err := putSkillTombstone(tx, st.GetId(), st.GetUpdatedMs()); err != nil {
						return err
					}
					ours[st.GetId()] = st
					changed = true
					return nil
				}
				for _, st := range batchTombstones {
					if err := applyDelete(st); err != nil {
						return err
					}
				}
				if pulled != nil {
					for _, st := range pulled.GetDeleted() {
						if err := applyDelete(st); err != nil {
							return err
						}
					}
					byName := map[string]*apppb.Skill{}
					if existingSkills, err := listAllSkills(tx); err == nil {
						for _, cur := range existingSkills {
							byName[cur.GetName()] = cur
						}
					}
					for _, s := range pulled.GetSkills() {
						if s == nil || !validID(s.GetId()) || s.GetLocal() || !validSkillName(s.GetName()) {
							continue
						}
						if cur, ok, _ := loadSkill(tx, s.GetId()); ok && cur.GetLocal() {
							continue
						}
						st := skillStampOf(s)
						if !skillStampNewer(st, ours[s.GetId()]) {
							continue
						}
						if len(s.GetContent()) > maxSkillContentBytes || proto.Size(s) > maxSkillRecordBytes {
							continue
						}
						if _, err := cleanSkillFiles(s.GetFiles(), len(s.GetContent())); err != nil {
							continue
						}
						// Resolve independent name collisions across Nodes deterministically.
						if conflict := byName[s.GetName()]; conflict != nil && conflict.GetId() != s.GetId() {
							if conflict.GetLocal() {
								continue
							}
							tombMs := max(s.GetUpdatedMs(), conflict.GetUpdatedMs())
							if !skillNameWins(s, conflict) {
								if err := putSkillTombstone(tx, s.GetId(), tombMs); err != nil {
									return err
								}
								ours[s.GetId()] = &apppb.SkillStamp{Id: s.GetId(), UpdatedMs: tombMs, Deleted: true}
								changed = true
								continue
							}
							if err := tx.Delete(skillsCol, conflict.GetId()); err != nil {
								return err
							}
							allIDs = slices.DeleteFunc(allIDs, func(x string) bool { return x == conflict.GetId() })
							if err := putSkillTombstone(tx, conflict.GetId(), tombMs); err != nil {
								return err
							}
							ours[conflict.GetId()] = &apppb.SkillStamp{Id: conflict.GetId(), UpdatedMs: tombMs, Deleted: true}
							delete(byName, conflict.GetName())
						}
						if err := putMessage(tx, skillsCol, s.GetId(), s); err != nil {
							return err
						}
						if !slices.Contains(allIDs, s.GetId()) {
							allIDs = append(allIDs, s.GetId())
						}
						_ = clearSkillTombstone(tx, s.GetId())
						ours[s.GetId()] = st
						byName[s.GetName()] = s
						changed = true
					}
				}
				if changed {
					return saveIDs(tx, skillsCol, allIDs)
				}
				return nil
			})
			return changed
		}

		anyChanged := false
		if len(tombstones) > 0 {
			anyChanged = applyBatch(tombstones, nil) || anyChanged
		}
		remaining := want
		for len(remaining) > 0 {
			req, _ := proto.Marshal(&apppb.PullSkills{Ids: remaining})
			b, err := cl.Query(ctx, skillPullQuery, req)
			if err != nil {
				break
			}
			pulled := &apppb.SharedSkills{}
			if proto.Unmarshal(b, pulled) != nil {
				break
			}
			seen := map[string]bool{}
			for _, s := range pulled.GetSkills() {
				seen[s.GetId()] = true
			}
			for _, st := range pulled.GetDeleted() {
				seen[st.GetId()] = true
			}
			if len(seen) == 0 {
				break
			}
			anyChanged = applyBatch(nil, pulled) || anyChanged
			next := remaining[:0]
			for _, id := range remaining {
				if !seen[id] {
					next = append(next, id)
				}
			}
			remaining = next
		}
		if anyChanged {
			signal(a.skillsReconcile)
		}
	})
}

// --- Skill Hub settings network sync ---

func skillSettingsSum(s *apppb.SkillSettings) [32]byte {
	b, _ := proto.MarshalOptions{Deterministic: true}.Marshal(s)
	return sha256.Sum256(b)
}

func skillSettingsNewer(x, y *apppb.SkillSettings) bool {
	if x.GetChangedMs() != y.GetChangedMs() {
		return x.GetChangedMs() > y.GetChangedMs()
	}
	xs, ys := skillSettingsSum(x), skillSettingsSum(y)
	return bytes.Compare(xs[:], ys[:]) > 0
}

type skillSettingsSharer struct{ a *App }

func (q skillSettingsSharer) Query(ctx context.Context, _ keywire.Peer, args []byte) ([]byte, error) {
	if proto.Unmarshal(args, &apppb.GetSharedSkillSettings{}) != nil {
		return nil, invalid("malformed query")
	}
	var out *apppb.SkillSettings
	err := q.a.srv.Update(ctx, func(tx state.Tx) error {
		var err error
		out, err = loadSkillSettings(tx)
		return err
	})
	if err != nil {
		return nil, err
	}
	return proto.Marshal(out)
}

type skillSettingsTold struct{ a *App }

func (q skillSettingsTold) Query(_ context.Context, _ keywire.Peer, args []byte) ([]byte, error) {
	if proto.Unmarshal(args, &apppb.SkillSettingsChanged{}) != nil {
		return nil, invalid("malformed query")
	}
	signal(q.a.skillSettingsPull)
	return nil, nil
}

func (a *App) skillSettingsSyncLoop(ctx context.Context) {
	if a.Nodes == nil {
		return
	}
	tick := time.NewTicker(syncEvery)
	defer tick.Stop()
	a.pullAllSkillSettings(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			a.pullAllSkillSettings(ctx)
		case <-a.skillSettingsPull:
			a.pullAllSkillSettings(ctx)
		case <-a.skillSettingsChanged:
			select {
			case <-ctx.Done():
				return
			case <-time.After(syncSettle):
			}
			a.eachOtherNode(ctx, func(ctx context.Context, cl *state.Client) {
				_, _ = cl.Query(ctx, skillSettingsChangedQuery, nil)
			})
		}
	}
}

func (a *App) pullAllSkillSettings(ctx context.Context) {
	a.eachOtherNode(ctx, func(ctx context.Context, cl *state.Client) {
		b, err := cl.Query(ctx, skillSettingsSharedQuery, nil)
		if err != nil {
			return
		}
		theirs := &apppb.SkillSettings{}
		if proto.Unmarshal(b, theirs) != nil || theirs.GetChangedMs() <= 0 {
			return
		}
		var changed bool
		_ = a.srv.Update(ctx, func(tx state.Tx) error {
			held, err := loadSkillSettings(tx)
			if err != nil || !skillSettingsNewer(theirs, held) {
				return err
			}
			changed = true
			return putMessage(tx, skillSettingsCol, skillSettingsID, theirs)
		})
		if changed {
			signal(a.skillsReconcile)
		}
	})
}
