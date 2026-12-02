package movies

import (
	"math"
	"math/rand/v2"
	"slices"
	"testing"
	"time"
)

var now = time.Date(2026, 12, 2, 21, 0, 0, 0, time.UTC)

func date(y int, m time.Month, d int) time.Time { return time.Date(y, m, d, 0, 0, 0, 0, time.UTC) }

func movie(key string, genres ...string) Movie {
	return Movie{Key: Key(key), RatingKey: key, Title: key, Genres: genres, Duration: 100 * time.Minute}
}

func saga(m Movie, released time.Time, id string) Movie {
	m.Released = released
	m.Year = released.Year()
	m.Collections = append(m.Collections, Collection{ID: id, Title: id})
	return m
}

func keys(ms []Movie) []Key {
	ks := make([]Key, len(ms))
	for i, m := range ms {
		ks[i] = m.Key
	}
	return ks
}

func TestCandidates(t *testing.T) {
	lotr1 := saga(movie("lotr1"), date(2001, 12, 19), "lotr")
	lotr2 := saga(movie("lotr2"), date(2002, 12, 18), "lotr")
	lotr3 := saga(movie("lotr3"), date(2003, 12, 17), "lotr")
	extended := lotr1
	extended.RatingKey = "lotr1-extended"
	alien := movie("alien")
	library := []Movie{lotr3, alien, lotr2, lotr1, extended}

	tests := []struct {
		name         string
		seen, hidden map[Key]bool
		want         []Key
	}{
		{"only the first of a saga", nil, nil, []Key{"alien", "lotr1"}},
		{"the next once the first is seen", map[Key]bool{"lotr1": true}, nil, []Key{"alien", "lotr2"}},
		{"the next once the first is hidden", nil, map[Key]bool{"lotr1": true}, []Key{"alien", "lotr2"}},
		{"none once all are seen", map[Key]bool{"lotr1": true, "lotr2": true, "lotr3": true, "alien": true}, nil, nil},
		{"order by release, not by how they're listed", map[Key]bool{"lotr2": true}, nil, []Key{"alien", "lotr1"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := keys(Candidates(library, tt.seen, tt.hidden))
			slices.Sort(got)
			if !slices.Equal(got, tt.want) {
				t.Errorf("Candidates = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestCandidatesInTwoSagas(t *testing.T) {
	// A movie in two sagas waits for the first of both.
	a := saga(movie("a"), date(2000, 1, 1), "one")
	b := saga(saga(movie("b"), date(2001, 1, 1), "one"), date(2001, 1, 1), "two")
	c := saga(movie("c"), date(1999, 1, 1), "two")
	got := keys(Candidates([]Movie{a, b, c}, map[Key]bool{"a": true}, nil))
	if !slices.Equal(got, []Key{"c"}) {
		t.Errorf("Candidates = %v, want [c]", got)
	}
}

func TestFilterMatch(t *testing.T) {
	m := movie("m", "Comedy", "Romance")
	tests := []struct {
		name string
		f    Filter
		m    Movie
		want bool
	}{
		{"no filter", Filter{}, m, true},
		{"one of the genres", Filter{Genres: []string{"Horror", "romance"}}, m, true},
		{"none of the genres", Filter{Genres: []string{"Horror"}}, m, false},
		{"short enough", Filter{MaxDuration: 100 * time.Minute}, m, true},
		{"too long", Filter{MaxDuration: 99 * time.Minute}, m, false},
		{"unknown length", Filter{MaxDuration: 2 * time.Hour}, Movie{Genres: m.Genres}, false},
	}
	for _, tt := range tests {
		if got := tt.f.Match(tt.m); got != tt.want {
			t.Errorf("%s: Match = %v, want %v", tt.name, got, tt.want)
		}
	}
}

func TestChooseCooldown(t *testing.T) {
	library := []Movie{movie("a"), movie("b"), movie("c"), movie("d"), movie("e")}
	req := Request{
		Suggested: map[Key]time.Time{
			"a": now.Add(-24 * time.Hour),
			"b": now.Add(-72 * time.Hour),
			"c": now.Add(-48 * time.Hour),
			"d": now.Add(-8 * 24 * time.Hour), // Over.
		},
		Cooldown: 7 * 24 * time.Hour,
		Now:      now,
		Count:    3,
	}
	for seed := range uint64(20) {
		res := Choose(library, req, rand.New(rand.NewPCG(seed, 0)))
		got := keys(res.Movies)
		// d and e first, in either order, then the one suggested longest ago.
		if len(got) != 3 || !slices.Contains(got[:2], "d") || !slices.Contains(got[:2], "e") || got[2] != "b" {
			t.Fatalf("seed %d: Choose = %v, want d and e, then b", seed, got)
		}
		if res.Matching != 5 || res.Repeated != 1 {
			t.Fatalf("seed %d: Matching %d, Repeated %d, want 5 and 1", seed, res.Matching, res.Repeated)
		}
	}
}

func TestChooseFewerThanAsked(t *testing.T) {
	res := Choose([]Movie{movie("a", "Horror"), movie("b", "Comedy")}, Request{Filter: Filter{Genres: []string{"Comedy"}}, Now: now, Count: 3}, rand.New(rand.NewPCG(1, 2)))
	if got := keys(res.Movies); !slices.Equal(got, []Key{"b"}) || res.Matching != 1 {
		t.Errorf("Choose = %v, matching %d, want [b] and 1", got, res.Matching)
	}
}

func TestChooseVaried(t *testing.T) {
	library := []Movie{
		// Whatever is chosen first, movies sharing nothing with it are left.
		movie("drama1", "Drama"), movie("drama2", "Drama", "Romance"),
		movie("comedy1", "Comedy"), movie("comedy2", "Comedy", "Romance"),
		movie("horror1", "Horror", "Thriller"), movie("thriller1", "Thriller"),
	}
	for seed := range uint64(200) {
		res := Choose(library, Request{Now: now, Count: 3}, rand.New(rand.NewPCG(seed, 7)))
		seen := map[string]bool{}
		for _, m := range res.Movies {
			for _, g := range m.Genres {
				if seen[g] {
					t.Fatalf("seed %d: %v share %s", seed, keys(res.Movies), g)
				}
				seen[g] = true
			}
		}
	}
}

func TestChooseVariedFallsBackToMainGenre(t *testing.T) {
	// Every movie is a drama: the main genres differ instead.
	library := []Movie{movie("a", "Drama"), movie("b", "Drama"), movie("c", "Crime", "Drama"), movie("d", "Comedy", "Drama")}
	for seed := range uint64(100) {
		res := Choose(library, Request{Now: now, Count: 3}, rand.New(rand.NewPCG(seed, 3)))
		main := map[string]int{}
		for _, m := range res.Movies {
			main[m.Genres[0]]++
		}
		if len(res.Movies) != 3 || main["Drama"] != 1 {
			t.Fatalf("seed %d: Choose = %v, want one main drama", seed, keys(res.Movies))
		}
	}
}

func TestChooseFavorsTheBetterRated(t *testing.T) {
	good, bad := movie("good"), movie("bad")
	good.Rating, good.Votes = 8, 1_000_000
	bad.Rating, bad.Votes = 6, 1_000_000
	r := rand.New(rand.NewPCG(1, 2))
	const draws = 10000
	var goods int
	for range draws {
		if Choose([]Movie{good, bad}, Request{Now: now, Count: 1}, r).Movies[0].Key == "good" {
			goods++
		}
	}
	// Weights about 16 and 4.
	if share := float64(goods) / draws; share < 0.77 || share > 0.83 {
		t.Errorf("the better rated was chosen %.2f of the time, want about 0.8", share)
	}
}

func TestWeight(t *testing.T) {
	const mean = 6.5
	rated := func(rating float64, votes int) Movie { return Movie{Rating: rating, Votes: votes} }
	tests := []struct {
		name string
		m    Movie
		want float64
	}{
		{"many votes", rated(8, 10_000_000), 15.98},
		{"few votes stay near the mean", rated(9, 100), 6.37},
		{"no votes: Plex's rating", rated(7, 0), 9},
		{"no rating: the mean", Movie{}, 6.25},
		{"bad ones still have a chance", rated(3, 1_000_000), 0.25},
	}
	for _, tt := range tests {
		if got := Weight(tt.m, mean); math.Abs(got-tt.want) > 0.01 {
			t.Errorf("%s: Weight = %.2f, want %.2f", tt.name, got, tt.want)
		}
	}
}
