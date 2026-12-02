package household

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/rrvieira/unseen/internal/plex"
	"github.com/rrvieira/unseen/internal/store"
)

type fakeSource struct {
	members      []plex.Member
	tokens       map[int64]string
	err          error
	asked, token int
}

func (f *fakeSource) Household(context.Context) ([]plex.Member, error) {
	f.asked++
	return f.members, f.err
}

func (f *fakeSource) Server(context.Context) (plex.Server, error) {
	return plex.Server{MachineID: "machine"}, f.err
}

func (f *fakeSource) Tokens(_ context.Context, machineID string) (map[int64]string, error) {
	f.token++
	if machineID != "machine" {
		return nil, errors.New("wrong server")
	}
	return f.tokens, f.err
}

func newHousehold(t *testing.T) (*Household, *time.Time) {
	t.Helper()
	db, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "unseen.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	now := time.Date(2026, 12, 2, 21, 0, 0, 0, time.UTC)
	h := &Household{Store: db, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	h.now = func() time.Time { return now }
	return h, &now
}

func TestMembers(t *testing.T) {
	h, now := newHousehold(t)
	ctx := context.Background()
	src := &fakeSource{members: []plex.Member{{ID: 1, Name: "Owner", Owner: true}, {ID: 2, Name: "Partner"}}}
	h.SetSource(src, "owner-token")

	got, err := h.Members(ctx)
	if err != nil || !reflect.DeepEqual(got, src.members) {
		t.Fatalf("Members = %+v, %v", got, err)
	}
	h.Members(ctx)
	if src.asked != 1 {
		t.Errorf("asked %d times within the hour, want once", src.asked)
	}

	// plex.tv fails: the last members stand in, from the store after a
	// restart too.
	*now = now.Add(2 * time.Hour)
	src.err = errors.New("down")
	if got, err := h.Members(ctx); err != nil || len(got) != 2 {
		t.Errorf("Members while plex.tv fails = %+v, %v", got, err)
	}
	restarted, _ := newHousehold(t)
	restarted.Store = h.Store
	restarted.SetSource(src, "owner-token")
	if got, err := restarted.Members(ctx); err != nil || len(got) != 2 {
		t.Errorf("Members after a restart = %+v, %v", got, err)
	}
}

func TestToken(t *testing.T) {
	h, now := newHousehold(t)
	ctx := context.Background()
	src := &fakeSource{
		members: []plex.Member{{ID: 1, Name: "Owner", Owner: true}, {ID: 2, Name: "Partner"}, {ID: 3, Name: "Guest"}},
		tokens:  map[int64]string{2: "partner-token"},
	}
	h.SetSource(src, "owner-token")

	if tok, err := h.Token(ctx, 1); err != nil || tok != "owner-token" {
		t.Errorf("owner's token = %q, %v", tok, err)
	}
	if tok, err := h.Token(ctx, 2); err != nil || tok != "partner-token" {
		t.Errorf("partner's token = %q, %v", tok, err)
	}
	h.Token(ctx, 2)
	if src.token != 1 {
		t.Errorf("tokens asked for %d times within the hour, want once", src.token)
	}
	if _, err := h.Token(ctx, 3); err == nil {
		t.Error("a member the server isn't shared with got a token")
	}
	if _, err := h.Token(ctx, 4); err == nil {
		t.Error("a stranger got a token")
	}
	*now = now.Add(2 * time.Hour)
	src.tokens = map[int64]string{2: "new-token"}
	if tok, _ := h.Token(ctx, 2); tok != "new-token" {
		t.Errorf("token after an hour = %q, want the new one", tok)
	}
}
