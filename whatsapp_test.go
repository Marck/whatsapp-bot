package main

import (
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"go.mau.fi/whatsmeow"
	waBinary "go.mau.fi/whatsmeow/binary"
	"go.mau.fi/whatsmeow/store/sqlstore"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
)

// Without linked_groups the member would stay in the groups of the community.
func TestCommunityRemoveNode(t *testing.T) {
	want := `<remove linked_groups="true"><participant jid="4@lid"/></remove>`
	node := communityRemoveNode(foreign)
	if got := node.String(); got != want {
		t.Errorf("node = %s, want %s", got, want)
	}
}

func TestParseRemoveResponse(t *testing.T) {
	answer := func(attrs waBinary.Attrs) *waBinary.Node {
		return &waBinary.Node{Tag: "iq", Content: []waBinary.Node{{Tag: "remove", Content: []waBinary.Node{{Tag: "participant", Attrs: attrs}}}}}
	}
	if err := parseRemoveResponse(answer(waBinary.Attrs{"jid": foreign})); err != nil {
		t.Errorf("success gave %v", err)
	}
	for code, want := range map[string]error{"403": errNotAdmin, "404": errNotMember, "409": errNotMember} {
		if err := parseRemoveResponse(answer(waBinary.Attrs{"error": code})); !errors.Is(err, want) {
			t.Errorf("code %s gave %v, want %v", code, err, want)
		}
	}
	if err := parseRemoveResponse(answer(waBinary.Attrs{"error": "500"})); err == nil || !isTemporary(err) {
		t.Errorf("code 500 gave %v, want a temporary error", err)
	}
	if err := parseRemoveResponse(&waBinary.Node{Tag: "iq"}); err == nil || isTemporary(err) {
		t.Errorf("empty answer gave %v, want a final error", err)
	}
}

func TestIsTemporary(t *testing.T) {
	for _, err := range []error{whatsmeow.ErrIQRateOverLimit, whatsmeow.ErrIQServiceUnavailable, whatsmeow.ErrIQDisconnected, fmt.Errorf("wrapped: %w", whatsmeow.ErrNotConnected)} {
		if !isTemporary(err) {
			t.Errorf("%v should be temporary", err)
		}
	}
	for _, err := range []error{whatsmeow.ErrIQForbidden, removeError(whatsmeow.ErrIQForbidden), errNotMember, whatsmeow.ErrIQNotFound} {
		if isTemporary(err) {
			t.Errorf("%v should be final", err)
		}
	}
	if !errors.Is(removeError(whatsmeow.ErrIQForbidden), errNotAdmin) {
		t.Error("forbidden should mean not an admin")
	}
}

// Uses the real store, so it also proves that the pure Go SQLite driver works
// with whatsmeow, including the schema upgrade and the LID lookup.
func TestSessionStore(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	db, err := openDB(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	container := sqlstore.NewWithDB(db, "sqlite3", nil)
	if err := container.Upgrade(t.Context()); err != nil {
		t.Fatal(err)
	}
	stat, err := os.Stat(filepath.Join(dir, "session.db"))
	if err != nil {
		t.Fatal(err)
	}
	if stat.Mode().Perm()&0o077 != 0 {
		t.Errorf("session is readable by others: %v", stat.Mode())
	}

	device, err := container.GetFirstDevice(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	device.ID = &types.JID{User: "31600000001", Device: 2, Server: types.DefaultUserServer}
	device.LID = types.JID{User: "1", Device: 2, Server: types.HiddenUserServer}
	device.LIDs = container.LIDMap // set by whatsmeow once the device is linked
	if err := device.LIDs.PutLIDMapping(t.Context(), foreign, foreignPN); err != nil {
		t.Fatal(err)
	}
	wa := waClient{whatsmeow.NewClient(device, nil)}
	for user, want := range map[types.JID]string{foreign: foreignPN.User, dutchPN: dutchPN.User, hidden: ""} {
		if got, err := wa.Phone(t.Context(), user); err != nil || got != want {
			t.Errorf("Phone(%v) = %q, %v, want %q", user, got, err, want)
		}
	}
	if !wa.IsSelf(self) || !wa.IsSelf(device.ID.ToNonAD()) || wa.IsSelf(foreign) || wa.IsSelf(types.EmptyJID) {
		t.Error("IsSelf is wrong")
	}
}

func TestHandleEvent(t *testing.T) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	for _, tt := range []struct {
		name   string
		evt    any
		reload int
		join   int
		fatal  bool
	}{
		{"connected", &events.Connected{}, 1, 0, false},
		{"join", &events.GroupInfo{JID: chat, Join: []types.JID{foreign}}, 0, 1, false},
		{"leave", &events.GroupInfo{JID: chat, Leave: []types.JID{foreign}}, 0, 0, false},
		{"new admin", &events.GroupInfo{JID: chat, Promote: []types.JID{foreign}}, 1, 0, false},
		{"new group in the community", &events.GroupInfo{JID: community, Link: &types.GroupLinkChange{}}, 1, 0, false},
		{"bot added to a group", &events.JoinedGroup{}, 1, 0, false},
		{"unlinked", &events.LoggedOut{}, 0, 0, true},
		{"client outdated", &events.ClientOutdated{}, 0, 0, true},
		{"message", &events.Message{}, 0, 0, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			g, _, _ := setup(t, nil)
			fatal := make(chan error, 1)
			handleEvent(tt.evt, g, log, fatal)
			reloads, joins := 0, 0
			for len(g.tasks) > 0 {
				if (<-g.tasks).reload {
					reloads++
				} else {
					joins++
				}
			}
			if reloads != tt.reload || joins != tt.join || (len(fatal) == 1) != tt.fatal {
				t.Errorf("reloads=%d joins=%d fatal=%d, want %d %d %v", reloads, joins, len(fatal), tt.reload, tt.join, tt.fatal)
			}
		})
	}
}

func TestHealth(t *testing.T) {
	for healthy, want := range map[bool]int{true: http.StatusOK, false: http.StatusServiceUnavailable} {
		rec := httptest.NewRecorder()
		healthServer(8080, func() bool { return healthy }).Handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
		if rec.Code != want {
			t.Errorf("healthy=%v gave %d, want %d", healthy, rec.Code, want)
		}
	}
}
