package app

import (
	"context"
	"errors"
	"fmt"
	"strings"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

type archiveRequest struct {
	id      string
	cascade bool
	review  *apppb.ArchiveReviewed
	caller  *starter
	token   *apppb.Token
	command state.UnlockedCall
}

func (a *App) archiveCommand(ctx context.Context, command state.UnlockedCall) error {
	request := archiveRequest{command: command}
	request.token, _ = tokenFrom(ctx, command.Peer)
	switch command.Name {
	case "session.archive":
		var message apppb.ArchiveSession
		if proto.Unmarshal(command.Payload, &message) != nil {
			return invalid("malformed payload")
		}
		request.id, request.cascade = message.SessionId, message.Cascade
	case "session.archiveLeaf", "session.archiveReviewed":
		request.review = &apppb.ArchiveReviewed{}
		if command.Name == "session.archiveLeaf" {
			var leaf apppb.ArchiveLeaf
			if proto.Unmarshal(command.Payload, &leaf) != nil {
				return invalid("malformed payload")
			}
			request.review.SessionId, request.review.CancelOnly = leaf.SessionId, leaf.CancelOnly
		} else if proto.Unmarshal(command.Payload, request.review) != nil {
			return invalid("malformed payload")
		}
		request.id, request.cascade = request.review.SessionId, true
	default:
		return forbidden()
	}
	out, err := a.archive(withActor(WithoutTx(ctx), deviceActor(command.Peer)), &request)
	if err != nil || out.Refusal == nil {
		return err
	}
	if request.token == nil && ctx.Value(localArchiveKey{}) != true {
		return &state.Rejection{Code: codeHasDescendants, Message: truncate(out.GetRefusal(), 256)}
	}
	return archiveResult(command, out)
}

func archiveResult(command state.UnlockedCall, out *apppb.ArchiveResult) error {
	data, err := proto.Marshal(out)
	if err != nil {
		return err
	}
	return setUnlockedResult(command, data)
}

func (a *App) archiveAccess(tx state.Tx, request *archiveRequest, session *apppb.Session) error {
	if caller := request.caller; caller != nil {
		if a.mayActOn(tx, *caller, session) || session.Id == request.id && a.startedRemotely(tx, *caller, session) {
			return nil
		}
		return notStartedRefusal("archives only those it started")
	}
	if request.command.Peer.Role == keywire.RoleGuest && session.Id != request.id || request.token != nil && !a.scopeReaches(request.token.GetScope(), session) {
		return &state.Rejection{Code: "forbidden", Message: "archive includes a session the caller may not reach"}
	}
	return nil
}

func (a *App) archiveTree(tx state.Tx, request *archiveRequest) ([]*apppb.Session, *apppb.AuditEvent, error) {
	var audit *apppb.AuditEvent
	command := request.command
	if command.Peer.Role == keywire.RoleGuest {
		share, grant, err := a.authorizeGuest(tx, command.Peer, command.Name, command.Payload)
		if err != nil {
			return nil, nil, err
		}
		request.id = grant.GetSession()
		audit = &apppb.AuditEvent{Kind: apppb.AuditKind_AUDIT_KIND_GUEST_CHANGED, Share: share.GetId(), Session: request.id, Guest: guestIdentity(share, command.Peer), Reason: command.Name}
	}
	root, err := loadSession(tx, request.id)
	if err != nil {
		return nil, nil, err
	}
	if err := a.archiveAccess(tx, request, root); err != nil {
		return nil, nil, err
	}
	children, err := a.descendants(tx, root)
	if err != nil {
		return nil, nil, err
	}
	listed := []*apppb.Session{root}
	expected := make(map[string]bool, len(request.review.GetDescendants()))
	for _, id := range request.review.GetDescendants() {
		expected[id] = true
	}
	matched := 0
	for _, child := range children {
		if child.Unlisted {
			continue
		}
		listed = append(listed, child)
		if expected[child.Id] {
			matched++
		}
	}
	if request.review != nil && (matched != len(listed)-1 || matched != len(request.review.Descendants)) {
		return nil, nil, &state.Rejection{Code: codeHasDescendants, Message: "The listed descendants do not match this request. Review them before trying again."}
	}
	for _, child := range listed[1:] {
		if err := a.archiveAccess(tx, request, child); err != nil {
			return nil, nil, err
		}
	}
	return listed, audit, nil
}

func (a *App) archive(ctx context.Context, request *archiveRequest) (*apppb.ArchiveResult, error) {
	plan := make(map[string]*archiveCandidate)
	defer a.releaseArchive(plan)
	out := &apppb.ArchiveResult{Status: "archived"}
	var listed []*apppb.Session
	wakes := ""
	if request.review.GetCancelOnly() {
		// Asking the agent may read a whole transcript, so only for who may
		// archive the session, and of the one a guest's share covers.
		if err := a.update(ctx, func(tx state.Tx) (err error) {
			listed, _, err = a.archiveTree(tx, request)
			return err
		}); err != nil {
			return nil, err
		}
		wakes = a.wakesRefusal(ctx, listed[0])
	}
	err := a.update(ctx, func(tx state.Tx) error {
		var audit *apppb.AuditEvent
		var err error
		listed, audit, err = a.archiveTree(tx, request)
		if err != nil {
			return err
		}
		root := listed[0]
		if request.review.GetCancelOnly() {
			if len(root.Background) != 0 {
				return archiveRefusal(archiveBackground)
			}
			if wakes != "" {
				return archiveRefusal(wakes)
			}
			if _, reason := a.archiveAgent(root.Agent); reason != "" {
				return archiveRefusal(reason)
			}
			if a.stopAsked(root.Id) || a.stopBusy(root.Id) {
				return archiveRefusal(archiveChanging)
			}
			if err := a.cancel(tx, &apppb.CancelTurn{SessionId: root.Id}); err != nil {
				return err
			}
			if audit != nil {
				return a.auditEvent(tx, audit)
			}
			return nil
		}
		if !request.cascade && len(listed) > 1 {
			var names []string
			for _, child := range listed[1:] {
				names = append(names, fmt.Sprintf("%s %q", child.Id, child.Title))
			}
			out.Status = codeHasDescendants
			out.Refusal = proto.String("review listed descendants before setting cascade=true to archive idle ones: " + strings.Join(names, ", "))
			return nil
		}
		for i, session := range listed {
			if i > 0 && len(session.GetWatches()) > 0 {
				plan[session.Id] = &archiveCandidate{session: session, reason: archiveWatches}
				continue
			}
			candidate, err := a.reserveArchive(tx, session)
			if err != nil {
				return err
			}
			plan[session.Id] = candidate
		}
		return nil
	})
	if err != nil || out.Refusal != nil || request.review.GetCancelOnly() {
		return out, err
	}
	if err := a.prepareArchives(ctx, listed, plan); err != nil {
		return nil, err
	}
	var archivedIDs []string
	var archiveSeq uint64
	err = a.update(ctx, func(tx state.Tx) error {
		archivedIDs = nil
		archiveSeq = 0
		current, audit, err := a.archiveTree(tx, request)
		if err != nil {
			return err
		}
		if !request.cascade && len(current) > 1 {
			return &state.Rejection{Code: codeHasDescendants, Message: "The session gained descendants. Review them and retry."}
		}
		var idle []*apppb.Session
		for _, session := range current {
			reason, err := a.recheckArchive(tx, session, plan[session.Id])
			if err != nil {
				return err
			}
			if session.Id == request.id {
				if reason != "" {
					return archiveRefusal(reason)
				}
				continue
			}
			if reason == "" && len(session.GetWatches()) > 0 {
				reason = archiveWatches
			}
			if reason != "" {
				out.Kept = append(out.Kept, &apppb.ArchiveResult_Kept{Id: session.Id, Title: session.Title, Reason: reason})
				continue
			}
			idle = append(idle, session)
			out.Cascaded = append(out.Cascaded, &apppb.ArchiveResult_Descendant{Id: session.Id, Title: session.Title})
		}
		if request.command.Name == "session.archive" || request.command.Name == "session.archiveReviewed" {
			if err := archiveResult(request.command, out); err != nil {
				return err
			}
		}
		if err := a.unlistAll(tx, current[0], idle); err != nil {
			return err
		}
		// Record the serialized tx sequence point so committed archive retires
		// only viewers authorized before this archive, preserving viewers that
		// registered earlier but complete authorization after a restore.
		archivedIDs = make([]string, 0, 1+len(idle))
		archivedIDs = append(archivedIDs, current[0].Id)
		for _, child := range idle {
			archivedIDs = append(archivedIDs, child.Id)
		}
		archiveSeq = a.pluginTerminals.nextSeq()
		if audit != nil {
			return a.auditEvent(tx, audit)
		}
		return nil
	})
	if err == nil && archiveSeq > 0 {
		for _, id := range archivedIDs {
			a.pluginTerminals.retireBeforeSeq(id, archiveSeq)
		}
	}
	if err != nil {
		stopped := 0
		for _, child := range listed[1:] {
			if plan[child.Id].stopped {
				stopped++
			}
		}
		if stopped > 0 {
			note := fmt.Sprintf(" Stopped processes for %d idle child sessions. Each restarts automatically on its next message.", stopped)
			if stopped == 1 {
				note = " Stopped the process for 1 idle child session. It restarts automatically on its next message."
			}
			var rejection *state.Rejection
			if errors.As(err, &rejection) {
				copy := *rejection
				copy.Message += note
				return nil, &copy
			}
			return nil, fmt.Errorf("%w%s", err, note)
		}
	}
	return out, err
}
