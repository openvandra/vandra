package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"slices"
	"strings"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// maxGuestUpload bounds one file a guest writes to send.
const maxGuestUpload = 10 << 20

// shareWrites keeps the files guests write to send a shared session.
type shareWrites struct{ a *App }

func (s shareWrites) MaxBlob(ctx context.Context, peer keywire.Peer, prefix string) (int64, error) {
	_, g, rest, err := s.a.guestName(ctx, peer, prefix)
	if err != nil {
		return 0, err
	}
	if rest != "upload" || g.GetLevel() < apppb.ShareLevel_SHARE_LEVEL_MESSAGE {
		return 0, forbidden()
	}
	return maxGuestUpload, nil
}

func (s shareWrites) WriteBlob(ctx context.Context, peer keywire.Peer, _ string, data []byte) (string, error) {
	a := s.a
	if len(data) > maxGuestUpload {
		return "", forbidden()
	}
	sum := sha256.Sum256(data)
	raw := uploadPrefix + hex.EncodeToString(sum[:])
	kept := ""
	err := a.srv.Update(ctx, func(tx state.Tx) error {
		s, g, err := a.guestGrant(tx, peer, peer.Guest.Share[:])
		if err != nil {
			return err
		}
		if g.GetLevel() < apppb.ShareLevel_SHARE_LEVEL_MESSAGE {
			return forbidden()
		}
		collection := "uploads/" + hexShare(peer.Guest.Share)
		list, err := ids(tx, collection)
		if err != nil {
			return err
		}
		key := hex.EncodeToString(peer.Key[:]) + "/" + raw
		if !slices.Contains(list, key) {
			if len(list) >= maxGuestUploads {
				return busy()
			}
			list = append(list, key)
		}
		if kept, err = a.keepUpload(ctx, data); err != nil {
			return err
		}
		// The guest's claim is to the file kept, which must be the one
		// counted and named.
		if kept != raw {
			return errors.New("the file kept is not the one sent")
		}
		if err := putMessage(tx, sharePrivate, collection+"/"+blobKey(key), guestIdentity(s, peer)); err != nil {
			return err
		}
		return saveIDs(tx, collection, list)
	})
	if err != nil {
		return "", err
	}
	return sharePrefix(peer) + kept, nil
}

func (a *App) guestAttachments(tx state.Tx, peer keywire.Peer, text string, attachments []*apppb.Attachment) ([]*apppb.Attachment, error) {
	if len(attachments) > maxAttachments {
		return nil, invalid("too many attachments")
	}
	out := make([]*apppb.Attachment, 0, len(attachments))
	for _, at := range attachments {
		raw, ok := strings.CutPrefix(at.GetBlob(), sharePrefix(peer))
		if !ok || !strings.HasPrefix(raw, uploadPrefix) {
			return nil, forbidden()
		}
		key := hex.EncodeToString(peer.Key[:]) + "/" + raw
		b, ok, err := tx.Get(sharePrivate, "uploads/"+hexShare(peer.Guest.Share)+"/"+blobKey(key))
		if err != nil {
			return nil, err
		}
		guest := &apppb.Guest{}
		if !ok || proto.Unmarshal(b, guest) != nil || !bytes.Equal(guest.GetDevice(), peer.Key[:]) {
			return nil, forbidden()
		}
		copy := proto.CloneOf(at)
		copy.Blob = raw
		out = append(out, copy)
	}
	return a.up().attach(text, out)
}
