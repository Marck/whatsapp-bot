package main

import (
	"context"
	"errors"
	"fmt"

	"go.mau.fi/whatsmeow"
	waBinary "go.mau.fi/whatsmeow/binary"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
)

// waClient implements WhatsApp on top of a linked device session.
type waClient struct{ cli *whatsmeow.Client }

func (w waClient) IsSelf(user types.JID) bool {
	if user.IsEmpty() {
		return false
	}
	user = user.ToNonAD()
	return user == w.cli.Store.GetJID().ToNonAD() || user == w.cli.Store.GetLID().ToNonAD()
}

func (w waClient) JoinedGroups(ctx context.Context) ([]*types.GroupInfo, error) {
	return w.cli.GetJoinedGroups(ctx)
}

func (w waClient) GroupInfo(ctx context.Context, group types.JID) (*types.GroupInfo, error) {
	return w.cli.GetGroupInfo(ctx, group)
}

func (w waClient) SubGroups(ctx context.Context, community types.JID) ([]types.JID, error) {
	targets, err := w.cli.GetSubGroups(ctx, community)
	if err != nil {
		return nil, err
	}
	groups := make([]types.JID, len(targets))
	for i, target := range targets {
		groups[i] = target.JID
	}
	return groups, nil
}

func (w waClient) Phone(ctx context.Context, user types.JID) (string, error) {
	switch user.Server {
	case types.DefaultUserServer:
		return user.User, nil
	case types.HiddenUserServer:
		pn, err := w.cli.Store.LIDs.GetPNForLID(ctx, user)
		return pn.User, err
	}
	return "", nil
}

func (w waClient) RemoveFromGroup(ctx context.Context, group, user types.JID) error {
	result, err := w.cli.UpdateGroupParticipants(ctx, group, []types.JID{user}, whatsmeow.ParticipantChangeRemove)
	if err != nil {
		return removeError(err)
	}
	for _, p := range result {
		if p.Error != 0 {
			return codeError(p.Error)
		}
	}
	return nil
}

func (w waClient) RemoveFromCommunity(ctx context.Context, community, user types.JID) error {
	// whatsmeow has no call for this. Its own remove leaves out linked_groups,
	// which is what makes WhatsApp also remove the user from every group in the
	// community, so the request is built here.
	resp, err := w.cli.DangerousInternals().SendGroupIQ(ctx, "set", community, communityRemoveNode(user)) //nolint:staticcheck // "deprecated" only marks it as low level
	if err != nil {
		return removeError(err)
	}
	return parseRemoveResponse(resp)
}

func (w waClient) Block(ctx context.Context, user types.JID) error {
	_, err := w.cli.UpdateBlocklist(ctx, user, events.BlocklistChangeActionBlock, "")
	return err
}

func communityRemoveNode(user types.JID) waBinary.Node {
	return waBinary.Node{
		Tag:   "remove",
		Attrs: waBinary.Attrs{"linked_groups": "true"},
		Content: []waBinary.Node{{
			Tag:   "participant",
			Attrs: waBinary.Attrs{"jid": user},
		}},
	}
}

func parseRemoveResponse(resp *waBinary.Node) error {
	remove, ok := resp.GetOptionalChildByTag("remove")
	if !ok {
		return errors.New("WhatsApp sent an unexpected answer to the removal")
	}
	for _, p := range remove.GetChildrenByTag("participant") {
		if code := p.AttrGetter().OptionalInt("error"); code != 0 {
			return codeError(code)
		}
	}
	return nil
}

// codeError explains a per-member error code in the answer to a removal.
func codeError(code int) error {
	switch code {
	case 403:
		return errNotAdmin
	case 404, 409:
		return errNotMember
	}
	return &whatsmeow.IQError{Code: code, Text: "member not removed"}
}

// removeError explains an error for the whole removal request.
func removeError(err error) error {
	if errors.Is(err, whatsmeow.ErrIQForbidden) || errors.Is(err, whatsmeow.ErrIQNotAuthorized) {
		return fmt.Errorf("%w: %w", errNotAdmin, err)
	}
	return err
}

// isTemporary reports whether trying again later can help.
func isTemporary(err error) bool {
	var disconnected *whatsmeow.DisconnectedError
	if errors.Is(err, whatsmeow.ErrIQTimedOut) || errors.Is(err, whatsmeow.ErrNotConnected) || errors.As(err, &disconnected) {
		return true
	}
	var iq *whatsmeow.IQError
	return errors.As(err, &iq) && (iq.Code == 429 || iq.Code >= 500)
}
