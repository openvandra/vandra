package app_test

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

type translationReadStore struct {
	*state.MemStore
	gets, batches atomic.Int32
	writing       atomic.Bool
}

type translationReadTx struct {
	state.StoreTx
	store *translationReadStore
}

func (s *translationReadStore) Update(ctx context.Context, fn func(state.StoreTx) error) error {
	return s.MemStore.Update(ctx, func(tx state.StoreTx) error {
		s.writing.Store(true)
		defer s.writing.Store(false)
		return fn(translationReadTx{tx, s})
	})
}

func (tx translationReadTx) Get(name, id string) (state.Row, bool, error) {
	if name == "queue/"+sessionID && (id == "translations" || strings.HasPrefix(id, "translation:")) {
		tx.store.gets.Add(1)
	}
	return tx.StoreTx.Get(name, id)
}

func (s *translationReadStore) ReadRows(ctx context.Context, name string, after uint64, limit, maxBytes int) (state.Page, error) {
	if name == "queue/"+sessionID {
		if s.writing.Load() {
			return state.Page{}, fmt.Errorf("guest read inside write transaction")
		}
		s.batches.Add(1)
	}
	return s.MemStore.ReadRows(ctx, name, after, limit, maxBytes)
}

func TestTranslationGuestBatchAfterUnrelatedWrite(t *testing.T) {
	f := sharing(t)
	_, peer := f.invite(t, whole(apppb.ShareLevel_SHARE_LEVEL_MESSAGE))
	store := &translationReadStore{MemStore: f.Store.(*state.MemStore)}
	f.App = app.New(app.Offered{ID: "fake", Agent: f.agent})
	srv, err := state.Open(f.ctx, state.Options{Store: store, Limits: app.Limits(), QueryTimeout: app.QueryTimeout, Collections: f.App.Collections(), Feeds: f.App.Feeds()})
	must(t, err)
	must(t, f.App.Register(srv))
	f.Server = srv
	const collection = "queue/" + sessionID
	cache := new(apppb.TranslationCache)
	for n := range 16 {
		key := fmt.Sprintf("translation:%d", n)
		cache.Slots = append(cache.Slots, &apppb.TranslationSlot{Key: key})
		must(t, f.Server.Update(f.ctx, func(tx state.Tx) error {
			for i := range 64 {
				id := key
				v := &apppb.TranslationCopy{Source: "a", Text: "甲"}
				if i > 0 {
					id += fmt.Sprintf(":part:%d", i)
				} else {
					v.Item = key
					v.Turn = "1"
				}
				b, err := proto.Marshal(v)
				if err != nil {
					return err
				}
				if err = tx.Put(collection, id, b); err != nil {
					return err
				}
			}
			return nil
		}))
	}
	must(t, f.Put(f.ctx, collection, "translations", cache))
	refresh := func() {
		page, err := f.ReadGuestEntities(f.ctx, peer, prefix(peer), 0, 10, 1<<20)
		must(t, err)
		var shared apppb.SharedSession
		must(t, proto.Unmarshal(page.Rows[0].Data, &shared))
		if len(shared.Translations) != 0 {
			t.Fatal("guest saw an item outside the transcript")
		}
	}
	refresh()
	store.gets.Store(0)
	store.batches.Store(0)
	// A write to any collection wakes the subscribed guest's row view.
	must(t, f.Put(f.ctx, "queue/other", "index", &apppb.QueueIndex{Paused: true}))
	refresh()
	gets, batches := store.gets.Load(), store.batches.Load()
	t.Logf("guest refresh: 1024 blocks, %d transactional gets, %d batches", gets, batches)
	if gets != 0 || batches != 1 {
		t.Fatalf("want one batch outside the write transaction, got %d transactional gets and %d batches", gets, batches)
	}
}
