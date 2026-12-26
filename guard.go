package main

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"time"

	"go.mau.fi/whatsmeow/types"
)

var (
	errNotMember = errors.New("not a member (anymore)")
	errNotAdmin  = errors.New("the bot account is not an admin there")
)

// WhatsApp is everything the guard needs from WhatsApp. The real one is in
// whatsapp.go, the tests use a fake.
type WhatsApp interface {
	IsSelf(user types.JID) bool
	JoinedGroups(ctx context.Context) ([]*types.GroupInfo, error)
	GroupInfo(ctx context.Context, group types.JID) (*types.GroupInfo, error)
	SubGroups(ctx context.Context, community types.JID) ([]types.JID, error)
	// Phone returns the digits of the phone number, or "" when it is unknown.
	Phone(ctx context.Context, user types.JID) (string, error)
	RemoveFromGroup(ctx context.Context, group, user types.JID) error
	// RemoveFromCommunity removes the user from the community and all its groups.
	RemoveFromCommunity(ctx context.Context, community, user types.JID) error
	Block(ctx context.Context, user types.JID) error
}

// place is one protected group.
type place struct {
	name      string
	community types.JID // empty for a group outside a community
}

// task is a join to check, or a request to reload the group list.
type task struct {
	reload bool
	group  types.JID
	users  []types.JID
}

// Guard checks everyone who joins a protected group. Run handles all tasks one
// by one, so no field below needs a lock.
type Guard struct {
	cfg   *Config
	wa    WhatsApp
	log   *slog.Logger
	tasks chan task

	places          map[types.JID]place
	admins          map[types.JID]bool
	incomplete      bool // a configured group could not be loaded
	existingChecked bool

	retryDelays []time.Duration
	pace        time.Duration // pause after a removal, WhatsApp limits the rate
}

func NewGuard(cfg *Config, wa WhatsApp, log *slog.Logger) *Guard {
	return &Guard{
		cfg: cfg, wa: wa, log: log,
		tasks:       make(chan task, 1024),
		places:      map[types.JID]place{},
		admins:      map[types.JID]bool{},
		retryDelays: []time.Duration{5 * time.Second, 30 * time.Second, 2 * time.Minute},
		pace:        2 * time.Second,
	}
}

// Reload refreshes the list of protected groups and their admins.
func (g *Guard) Reload() { g.tasks <- task{reload: true} }

// Joined queues new members of a group for a check.
func (g *Guard) Joined(group types.JID, users []types.JID) {
	g.tasks <- task{group: group, users: users}
}

// Run handles the queued tasks until ctx ends.
func (g *Guard) Run(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case t := <-g.tasks:
			if t.reload {
				g.reload(ctx)
			} else {
				g.joined(ctx, t.group, t.users)
			}
		}
	}
}

func (g *Guard) reload(ctx context.Context) {
	if len(g.cfg.Groups) == 0 {
		g.listGroups(ctx)
		return
	}
	places, admins := map[types.JID]place{}, map[types.JID]bool{}
	var infos []*types.GroupInfo
	incomplete := false

	add := func(jid, community types.JID) *types.GroupInfo {
		var info *types.GroupInfo
		err := g.retry(ctx, func() (err error) {
			info, err = g.wa.GroupInfo(ctx, jid)
			return err
		})
		if err != nil {
			g.log.Warn("cannot read group, is the bot a member?", "group", jid, "error", err)
			return nil
		}
		places[jid] = place{name: info.Name, community: community}
		infos = append(infos, info)
		for _, p := range info.Participants {
			if p.IsAdmin || p.IsSuperAdmin {
				admins[p.JID], admins[p.LID], admins[p.PhoneNumber] = true, true, true
			}
		}
		return info
	}

	for _, jid := range g.cfg.Groups {
		info := add(jid, types.EmptyJID)
		if info == nil {
			incomplete = true
			continue
		}
		if !info.IsParent {
			g.warnIfNotAdmin(info)
			continue
		}
		places[jid] = place{name: info.Name, community: jid}
		var subs []types.JID
		err := g.retry(ctx, func() (err error) {
			subs, err = g.wa.SubGroups(ctx, jid)
			return err
		})
		if err != nil {
			g.log.Error("cannot list the groups of the community", "community", info.Name, "error", err)
			incomplete = true
			continue
		}
		for _, sub := range subs {
			subInfo := add(sub, jid)
			if subInfo == nil {
				// Still protect it: joins may be reported even if reading failed.
				places[sub] = place{name: sub.String(), community: jid}
			} else if subInfo.IsDefaultSubGroup {
				g.warnIfNotAdmin(subInfo) // community admins are the admins of this group
			}
		}
	}
	delete(admins, types.EmptyJID)

	if incomplete { // keep what was known, half a list would leave groups unprotected
		for jid, p := range g.places {
			if _, ok := places[jid]; !ok {
				places[jid] = p
			}
		}
		for jid := range g.admins {
			admins[jid] = true
		}
	}
	g.places, g.admins, g.incomplete = places, admins, incomplete
	g.log.Info("protected groups loaded", "groups", len(places), "admins_known", len(admins) > 0, "complete", !incomplete, "dry_run", g.cfg.DryRun)

	if g.cfg.CheckExisting && !g.existingChecked && !incomplete {
		g.existingChecked = true
		g.checkExisting(ctx, infos)
	}
}

// listGroups is the setup mode: without PROTECTED_GROUPS the bot only shows what it could protect.
func (g *Guard) listGroups(ctx context.Context) {
	groups, err := g.wa.JoinedGroups(ctx)
	if err != nil {
		g.log.Error("cannot list groups", "error", err)
		return
	}
	g.log.Warn("PROTECTED_GROUPS is empty, so nothing is protected. Put one or more of these IDs in PROTECTED_GROUPS and restart", "found", len(groups))
	for _, info := range groups {
		kind := "group"
		switch {
		case info.IsParent:
			kind = "community"
		case !info.LinkedParentJID.IsEmpty():
			kind = "group in community " + info.LinkedParentJID.String()
		}
		g.log.Info("available", "id", info.JID, "name", info.Name, "type", kind)
	}
}

func (g *Guard) warnIfNotAdmin(info *types.GroupInfo) {
	for _, p := range info.Participants {
		if (p.IsAdmin || p.IsSuperAdmin) && (g.wa.IsSelf(p.JID) || g.wa.IsSelf(p.LID) || g.wa.IsSelf(p.PhoneNumber)) {
			return
		}
	}
	g.log.Error("the bot account does not look like an admin, so it cannot remove anyone", "group", info.Name)
}

func (g *Guard) joined(ctx context.Context, group types.JID, users []types.JID) {
	if _, ok := g.places[group]; !ok && g.incomplete {
		g.reload(ctx)
	}
	if _, ok := g.places[group]; !ok {
		g.log.Debug("join in a group that is not protected", "group", group)
		return
	}
	for _, user := range users {
		user = user.ToNonAD()
		phone := g.phone(ctx, group, user)
		_ = g.check(ctx, group, user, phone)
	}
}

func (g *Guard) checkExisting(ctx context.Context, infos []*types.GroupInfo) {
	g.log.Info("checking the current members")
	type membership struct{ user, target types.JID }
	seen := map[membership]bool{}
	for _, info := range infos {
		// A person in several groups of one community needs a single check,
		// because a removal covers all of them.
		target := g.places[info.JID].community
		if target.IsEmpty() {
			target = info.JID
		}
		for _, p := range info.Participants {
			key := membership{p.JID, target}
			if seen[key] {
				continue
			}
			seen[key] = true
			phone := p.PhoneNumber.User
			if phone == "" {
				phone = g.phone(ctx, info.JID, p.JID)
			}
			if err := g.check(ctx, info.JID, p.JID, phone); errors.Is(err, errNotAdmin) || ctx.Err() != nil {
				g.log.Error("stopped checking the current members", "error", err)
				return
			}
		}
	}
	g.log.Info("checked the current members", "checks", len(seen))
}

// phone finds the number behind a user. WhatsApp often reports a join with an
// anonymous ID (LID); the number then comes from the local store or, failing
// that, from the member list, where admins can see it.
func (g *Guard) phone(ctx context.Context, group, user types.JID) string {
	phone, err := g.wa.Phone(ctx, user)
	if phone != "" {
		return phone
	}
	if err != nil {
		g.log.Warn("phone number lookup failed, trying the member list", "user", user, "error", err)
	}
	err = g.retry(ctx, func() error {
		info, err := g.wa.GroupInfo(ctx, group)
		if err != nil {
			return err
		}
		for _, p := range info.Participants {
			if p.JID == user || p.LID == user {
				phone = p.PhoneNumber.User
			}
		}
		return nil
	})
	if err != nil {
		g.log.Error("cannot read the member list", "group", group, "error", err)
	}
	return phone
}

// check applies the rules to one member and removes them if needed.
func (g *Guard) check(ctx context.Context, group, user types.JID, phone string) error {
	where := g.places[group]
	number := "hidden"
	if phone != "" {
		number = "+" + phone
	}
	log := g.log.With("phone", number, "user", user, "group", where.name)

	switch {
	case g.wa.IsSelf(user):
		return nil
	case g.admins[user]:
		log.Info("member is an admin, left alone")
		return nil
	case phone == "" && !g.cfg.RemoveHidden:
		log.Warn("member has a hidden phone number, please check by hand")
		return nil
	case phone != "" && g.cfg.Allowed(phone):
		log.Info("member allowed")
		return nil
	case g.cfg.DryRun:
		log.Warn("DRY_RUN: member would be removed", "would_block", g.cfg.Block)
		return nil
	}

	removeErr := g.retry(ctx, func() error {
		if where.community.IsEmpty() {
			return g.wa.RemoveFromGroup(ctx, group, user)
		}
		return g.wa.RemoveFromCommunity(ctx, where.community, user)
	})
	switch {
	case removeErr == nil:
		log.Warn("member removed", "whole_community", !where.community.IsEmpty())
	case errors.Is(removeErr, errNotMember):
		log.Info("member was already gone")
	default:
		log.Error("could not remove member, please do it by hand", "error", removeErr)
	}
	if g.cfg.Block {
		if err := g.retry(ctx, func() error { return g.wa.Block(ctx, user) }); err != nil {
			log.Error("could not block member", "error", err)
		} else {
			log.Warn("member blocked")
		}
	}
	sleep(ctx, g.pace)
	return removeErr
}

// retry repeats fn after a temporary problem, such as a lost connection.
func (g *Guard) retry(ctx context.Context, fn func() error) error {
	err := fn()
	for _, delay := range g.retryDelays {
		if err == nil || !isTemporary(err) || !sleep(ctx, delay) {
			break
		}
		g.log.Debug("retrying after a temporary problem", "error", strings.TrimSpace(err.Error()))
		err = fn()
	}
	return err
}

// sleep returns false when ctx ended first.
func sleep(ctx context.Context, d time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(d):
		return true
	}
}
