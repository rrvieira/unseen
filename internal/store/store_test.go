package store

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/rrvieira/unseen/internal/movies"
	"github.com/rrvieira/unseen/internal/plex"
	"github.com/rrvieira/unseen/internal/settings"
)

func open(t *testing.T) (*Store, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "unseen.db")
	s, err := Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s, path
}

func TestOpenIsPrivate(t *testing.T) {
	_, path := open(t)
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if mode := info.Mode().Perm(); mode != 0o600 {
		t.Errorf("mode = %v, want 0600", mode)
	}
}

func TestSettings(t *testing.T) {
	s, path := open(t)
	ctx := context.Background()
	if _, found, err := s.Settings(ctx); err != nil || found {
		t.Fatalf("Settings = %v, %v, want none", found, err)
	}
	st := settings.Defaults()
	st.Plex = settings.Plex{URL: "http://plex:32400", Token: "secret"}
	st.Picks.Members = []int64{10, 20}
	if err := s.SaveSettings(ctx, st); err != nil {
		t.Fatal(err)
	}
	s.Close()

	s, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	got, found, err := s.Settings(ctx)
	if err != nil || !found || !reflect.DeepEqual(got, st) {
		t.Errorf("Settings = %+v, %v, %v, want %+v", got, found, err, st)
	}
}

func TestPlexClientID(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	id, err := s.PlexClientID(ctx)
	if err != nil || !strings.HasPrefix(id, "unseen-") {
		t.Fatalf("PlexClientID = %q, %v", id, err)
	}
	if again, _ := s.PlexClientID(ctx); again != id {
		t.Errorf("PlexClientID changed: %q, then %q", id, again)
	}
}

func TestMembers(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	members := []plex.Member{{ID: 1, Name: "Owner", Owner: true}, {ID: 2, Name: "Partner"}}
	if err := s.SaveMembers(ctx, members); err != nil {
		t.Fatal(err)
	}
	got, found, err := s.Members(ctx)
	if err != nil || !found || !reflect.DeepEqual(got, members) {
		t.Errorf("Members = %+v, %v, %v", got, found, err)
	}
}

func TestPicks(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	if _, found, err := s.LastPick(ctx); err != nil || found {
		t.Fatalf("LastPick = %v, %v, want none", found, err)
	}
	first := time.Date(2026, 12, 1, 21, 0, 0, 0, time.UTC)
	p := Pick{At: first, Members: []int64{1}, Genres: []string{}, Movies: []movies.Key{"tt1", "tt2", "tt3"}, Titles: []string{"One", "Two", "Three"}, Matching: 40}
	if err := s.SavePick(ctx, p); err != nil {
		t.Fatal(err)
	}
	second := first.Add(time.Hour)
	p2 := Pick{At: second, Members: []int64{1, 2}, Genres: []string{"Comedy"}, MaxMinutes: 120, Movies: []movies.Key{"tt3", "tt4"}, Titles: []string{"Three", "Four"}, Matching: 2, Repeated: 1}
	if err := s.SavePick(ctx, p2); err != nil {
		t.Fatal(err)
	}

	last, found, err := s.LastPick(ctx)
	p2.Titles = nil
	if err != nil || !found || !reflect.DeepEqual(last, p2) {
		t.Errorf("LastPick = %+v, %v, %v, want %+v", last, found, err, p2)
	}
	suggested, err := s.Suggested(ctx)
	if err != nil {
		t.Fatal(err)
	}
	want := map[movies.Key]time.Time{"tt1": first, "tt2": first, "tt3": second, "tt4": second}
	if len(suggested) != len(want) {
		t.Fatalf("Suggested = %v, want %v", suggested, want)
	}
	for k, at := range want {
		if !suggested[k].Equal(at) {
			t.Errorf("%s suggested at %v, want %v", k, suggested[k], at)
		}
	}
}

func TestHidden(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	at := time.Date(2026, 12, 2, 21, 0, 0, 0, time.UTC)
	for i, h := range []Hidden{{Key: "tt1", Title: "One", Year: 1999}, {Key: "tt2", Title: "Two", Year: 2001}} {
		h.HiddenAt = at.Add(time.Duration(i) * time.Minute)
		if err := s.Hide(ctx, h); err != nil {
			t.Fatal(err)
		}
	}
	// Hiding again keeps when it was first.
	if err := s.Hide(ctx, Hidden{Key: "tt1", Title: "One", Year: 1999, HiddenAt: at.Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	hidden, err := s.Hidden(ctx)
	if err != nil || len(hidden) != 2 || hidden[0].Key != "tt2" || !hidden[1].HiddenAt.Equal(at) || hidden[1].Year != 1999 {
		t.Fatalf("Hidden = %+v, %v", hidden, err)
	}
	if ok, err := s.Unhide(ctx, "tt1"); err != nil || !ok {
		t.Errorf("Unhide = %v, %v", ok, err)
	}
	if ok, err := s.Unhide(ctx, "tt1"); err != nil || ok {
		t.Errorf("Unhide again = %v, %v, want false", ok, err)
	}
	if hidden, _ := s.Hidden(ctx); len(hidden) != 1 {
		t.Errorf("Hidden = %+v, want tt2 alone", hidden)
	}
}
