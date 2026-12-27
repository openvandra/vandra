package app

import "testing"

func TestTranslationReceiptCannotDispatchTwice(t *testing.T) {
	f := newFixture(t)
	create(f)
	m := send("first")
	m.SentId = sid
	f.must("session.send", m)
	f.started("first")
	f.must("session.send", m)
	if len(f.queue(sid)) != 0 {
		t.Fatal("duplicate was queued")
	}
	f.agent.release <- nil
}
