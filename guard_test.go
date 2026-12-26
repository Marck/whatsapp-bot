package main

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/types"
)

// The numbers below are made up.
var (
	community = types.NewJID("100", types.GroupServer)
	announce  = types.NewJID("101", types.GroupServer)
	chat      = types.NewJID("102", types.GroupServer)
	loose     = types.NewJID("200", types.GroupServer)
	other     = types.NewJID("300", types.GroupServer)

	self    = types.NewJID("1", types.HiddenUserServer)
	admin   = types.NewJID("2", types.HiddenUserServer)
	dutch   = types.NewJID("3", types.HiddenUserServer)
	foreign = types.NewJID("4", types.HiddenUserServer)
	hidden  = types.NewJID("5", types.HiddenUserServer)

	dutchPN   = types.NewJID("31600000000", types.DefaultUserServer)
	foreignPN = types.NewJID("15550100000", types.DefaultUserServer)
	adminPN   = types.NewJID("15550100001", types.DefaultUserServer)
)

type fake struct {
	groups    map[types.JID]*types.GroupInfo
	phones    map[types.JID]string
	infoErr   map[types.JID]error
	removeErr []error // returned one by one, then nil
	calls     []string
}

func (f *fake) IsSelf(user types.JID) bool { return user == self }
func (f *fake) JoinedGroups(context.Context) ([]*types.GroupInfo, error) {
	return []*types.GroupInfo{f.groups[community], f.groups[loose]}, nil
}
func (f *fake) GroupInfo(_ context.Context, group types.JID) (*types.GroupInfo, error) {
	if err := f.infoErr[group]; err != nil {
		return nil, err
	}
	return f.groups[group], nil
}
func (f *fake) SubGroups(context.Context, types.JID) ([]types.JID, error) {
	return []types.JID{announce, chat}, nil
}
func (f *fake) Phone(_ context.Context, user types.JID) (string, error) { return f.phones[user], nil }
func (f *fake) remove(call string) error {
	f.calls = append(f.calls, call)
	if len(f.removeErr) == 0 {
		return nil
	}
	err := f.removeErr[0]
	f.removeErr = f.removeErr[1:]
	return err
}
func (f *fake) RemoveFromGroup(_ context.Context, group, user types.JID) error {
	return f.remove("group " + group.User + " " + user.User)
}
func (f *fake) RemoveFromCommunity(_ context.Context, community, user types.JID) error {
	return f.remove("community " + community.User + " " + user.User)
}
func (f *fake) Block(_ context.Context, user types.JID) error {
	f.calls = append(f.calls, "block "+user.User)
	return nil
}

func setup(t *testing.T, env map[string]string) (*Guard, *fake, *bytes.Buffer) {
	t.Helper()
	defaults := map[string]string{"PROTECTED_GROUPS": "100,200", "DRY_RUN": "false"}
	cfg, err := loadConfig(func(key string) string {
		if v, ok := env[key]; ok {
			return v
		}
		return defaults[key]
	})
	if err != nil {
		t.Fatal(err)
	}
	group := func(jid types.JID, name string, members ...types.GroupParticipant) *types.GroupInfo {
		info := &types.GroupInfo{JID: jid, Participants: append(members,
			types.GroupParticipant{JID: self, LID: self, IsAdmin: true},
			types.GroupParticipant{JID: admin, LID: admin, PhoneNumber: adminPN, IsAdmin: true},
		)}
		info.Name = name
		return info
	}
	f := &fake{
		groups: map[types.JID]*types.GroupInfo{
			community: group(community, "Community"),
			announce:  group(announce, "Announcements"),
			chat:      group(chat, "Chat"),
			loose:     group(loose, "Loose group"),
		},
		phones: map[types.JID]string{
			dutch: dutchPN.User, dutchPN: dutchPN.User,
			foreign: foreignPN.User, foreignPN: foreignPN.User, admin: adminPN.User,
		},
		infoErr: map[types.JID]error{},
	}
	f.groups[community].IsParent = true
	f.groups[announce].IsDefaultSubGroup = true
	var out bytes.Buffer
	g := NewGuard(cfg, f, slog.New(slog.NewTextHandler(&out, &slog.HandlerOptions{Level: slog.LevelDebug})))
	g.retryDelays, g.pace = []time.Duration{0, 0}, 0
	return g, f, &out
}

func TestJoin(t *testing.T) {
	removed := []string{"community 100 4", "block 4"}
	tests := []struct {
		name  string
		env   map[string]string
		group types.JID
		user  types.JID
		want  []string
	}{
		{"dutch number stays", nil, chat, dutch, nil},
		{"foreign number leaves the whole community", nil, chat, foreign, removed},
		{"foreign number in the announcement group", nil, announce, foreign, removed},
		{"join reported on the community itself", nil, community, foreign, removed},
		{"group outside a community", nil, loose, foreign, []string{"group 200 4", "block 4"}},
		{"join reported by phone number", nil, loose, foreignPN, []string{"group 200 15550100000", "block 15550100000"}},
		{"unprotected group", nil, other, foreign, nil},
		{"admin stays", nil, chat, admin, nil},
		{"bot itself stays", nil, chat, self, nil},
		{"hidden number stays by default", nil, chat, hidden, nil},
		{"hidden number removed on request", map[string]string{"REMOVE_HIDDEN_NUMBERS": "true"}, chat, hidden, []string{"community 100 5", "block 5"}},
		{"dry run", map[string]string{"DRY_RUN": "true"}, chat, foreign, nil},
		{"dry run is the default", map[string]string{"DRY_RUN": ""}, chat, foreign, nil},
		{"without block", map[string]string{"BLOCK": "false"}, chat, foreign, removed[:1]},
		{"allowed number", map[string]string{"ALLOWED_NUMBERS": "+1 555 010 0000"}, chat, foreign, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g, f, _ := setup(t, tt.env)
			g.reload(t.Context())
			g.joined(t.Context(), tt.group, []types.JID{tt.user})
			if !slices.Equal(f.calls, tt.want) {
				t.Errorf("calls = %q, want %q", f.calls, tt.want)
			}
		})
	}
}

func TestJoinLogsPhoneNumber(t *testing.T) {
	g, _, out := setup(t, nil)
	g.reload(t.Context())
	g.joined(t.Context(), chat, []types.JID{dutch})
	if !strings.Contains(out.String(), "phone=+"+dutchPN.User) {
		t.Errorf("phone number missing from the log:\n%s", out)
	}
}

func TestPhoneFromMemberList(t *testing.T) {
	g, f, _ := setup(t, nil)
	delete(f.phones, foreign)
	f.groups[chat].Participants = append(f.groups[chat].Participants,
		types.GroupParticipant{JID: foreign, LID: foreign, PhoneNumber: foreignPN})
	g.reload(t.Context())
	g.joined(t.Context(), chat, []types.JID{foreign})
	if want := []string{"community 100 4", "block 4"}; !slices.Equal(f.calls, want) {
		t.Errorf("calls = %q, want %q", f.calls, want)
	}
}

func TestRemoveErrors(t *testing.T) {
	remove, block := "community 100 4", "block 4"
	tests := []struct {
		name string
		errs []error
		want []string
		log  string
	}{
		{"temporary error is retried", []error{whatsmeow.ErrNotConnected}, []string{remove, remove, block}, "member removed"},
		{"retries end", []error{whatsmeow.ErrIQTimedOut, whatsmeow.ErrIQTimedOut, whatsmeow.ErrIQTimedOut}, []string{remove, remove, remove, block}, "could not remove"},
		{"not an admin is final", []error{errNotAdmin}, []string{remove, block}, "could not remove"},
		{"already gone", []error{errNotMember}, []string{remove, block}, "already gone"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g, f, out := setup(t, nil)
			f.removeErr = tt.errs
			g.reload(t.Context())
			g.joined(t.Context(), chat, []types.JID{foreign})
			if !slices.Equal(f.calls, tt.want) {
				t.Errorf("calls = %q, want %q", f.calls, tt.want)
			}
			if !strings.Contains(out.String(), tt.log) {
				t.Errorf("log misses %q:\n%s", tt.log, out)
			}
		})
	}
}

func TestReloadKeepsGroupsAfterFailure(t *testing.T) {
	g, f, _ := setup(t, nil)
	g.reload(t.Context())
	f.infoErr[community] = errors.New("boom")
	g.reload(t.Context())
	g.joined(t.Context(), chat, []types.JID{foreign, admin})
	if want := []string{"community 100 4", "block 4"}; !slices.Equal(f.calls, want) {
		t.Errorf("calls = %q, want %q", f.calls, want)
	}
}

func TestJoinRetriesFailedReload(t *testing.T) {
	g, f, _ := setup(t, nil)
	f.infoErr[community] = errors.New("boom")
	g.reload(t.Context())
	delete(f.infoErr, community)
	g.joined(t.Context(), chat, []types.JID{foreign})
	if len(f.calls) == 0 {
		t.Error("the join was missed")
	}
}

func TestUnreadableSubGroupIsStillProtected(t *testing.T) {
	g, f, _ := setup(t, nil)
	f.infoErr[chat] = whatsmeow.ErrNotInGroup
	g.reload(t.Context())
	g.joined(t.Context(), chat, []types.JID{foreign})
	if len(f.calls) == 0 {
		t.Error("the join was missed")
	}
}

func TestCheckExisting(t *testing.T) {
	member := func(lid, pn types.JID) types.GroupParticipant {
		return types.GroupParticipant{JID: lid, LID: lid, PhoneNumber: pn}
	}
	for _, tt := range []struct {
		value  string
		groups string
		want   []string
	}{
		{"false", "100,200", nil},
		{"true", "100,200", []string{"community 100 4", "block 4", "group 200 4", "block 4"}},
		{"true", "200,100", []string{"group 200 4", "block 4", "community 100 4", "block 4"}},
	} {
		t.Run(tt.value+" "+tt.groups, func(t *testing.T) {
			g, f, _ := setup(t, map[string]string{"CHECK_EXISTING": tt.value, "PROTECTED_GROUPS": tt.groups})
			for _, jid := range []types.JID{announce, chat, loose} {
				f.groups[jid].Participants = append(f.groups[jid].Participants, member(foreign, foreignPN), member(dutch, dutchPN))
			}
			g.reload(t.Context())
			g.reload(t.Context()) // only the first load checks everyone
			if !slices.Equal(f.calls, tt.want) {
				t.Errorf("calls = %q, want %q", f.calls, tt.want)
			}
		})
	}
	t.Run("stops when not an admin", func(t *testing.T) {
		g, f, _ := setup(t, map[string]string{"CHECK_EXISTING": "true"})
		f.removeErr = []error{errNotAdmin}
		f.groups[chat].Participants = append(f.groups[chat].Participants, member(foreign, foreignPN), member(foreignPN, foreignPN))
		g.reload(t.Context())
		if want := []string{"community 100 4", "block 4"}; !slices.Equal(f.calls, want) {
			t.Errorf("calls = %q, want %q", f.calls, want)
		}
	})
}

func TestSetupModeListsGroups(t *testing.T) {
	g, f, out := setup(t, map[string]string{"PROTECTED_GROUPS": ""})
	g.reload(t.Context())
	g.joined(t.Context(), chat, []types.JID{foreign})
	if len(f.calls) != 0 {
		t.Errorf("calls = %q, want none", f.calls)
	}
	if !strings.Contains(out.String(), "id=100@g.us") {
		t.Errorf("community ID missing from the log:\n%s", out)
	}
}

func TestWarnsWhenBotIsNotAdmin(t *testing.T) {
	g, f, out := setup(t, nil)
	g.reload(t.Context())
	if strings.Contains(out.String(), "does not look like an admin") {
		t.Errorf("unexpected warning:\n%s", out)
	}
	f.groups[announce].Participants = nil
	g.reload(t.Context())
	if !strings.Contains(out.String(), "does not look like an admin") {
		t.Errorf("warning missing:\n%s", out)
	}
}
