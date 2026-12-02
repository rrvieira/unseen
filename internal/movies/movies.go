// Package movies chooses what to suggest: a few movies of the library that
// nobody watching has seen, favoring the better rated. It is pure: it
// neither reads nor stores anything.
package movies

import (
	"cmp"
	"math/rand/v2"
	"slices"
	"strings"
	"time"
)

// Key names a movie in what is stored: its IMDb ID, or else an ID Plex
// gives it. Editions of a movie share it. It never holds a slash, so that
// it fits in a URL path.
type Key string

// Movie is a movie of the library.
type Movie struct {
	Key Key
	// RatingKey is the server's ID of the item, which links to it.
	RatingKey string
	Title     string
	Year      int
	// Released is when it was first released, zero when unknown.
	Released time.Time
	Duration time.Duration
	Summary  string
	// Genres are Plex's, the main one first.
	Genres []string
	// ContentRating is the age rating, e.g. "M/16", "" when unknown.
	ContentRating string
	IMDbID        string
	// Rating is IMDb's, 0 when unknown, and Votes how many it averages, 0
	// when unknown too, as for the rating Plex holds.
	Rating float64
	Votes  int
	// Collections are the sagas it belongs to.
	Collections []Collection
	// Thumb is the path of its poster on the server, "" when it has none.
	Thumb string
}

// Collection is a saga: the movies of a series, like "The Lord of the Rings
// Collection".
type Collection struct {
	// ID is Plex's, from the movie database it matched the movies with.
	ID    string
	Title string
}

// Filter narrows what may be suggested.
type Filter struct {
	// Genres are those of which the movie must have one, any when empty.
	Genres []string
	// MaxDuration is the longest the movie may be, any when 0.
	MaxDuration time.Duration
}

// Match tells whether m passes f.
func (f Filter) Match(m Movie) bool {
	if f.MaxDuration > 0 && (m.Duration <= 0 || m.Duration > f.MaxDuration) {
		return false
	}
	if len(f.Genres) == 0 {
		return true
	}
	for _, g := range m.Genres {
		if slices.ContainsFunc(f.Genres, func(want string) bool { return strings.EqualFold(want, g) }) {
			return true
		}
	}
	return false
}

// Request is what Choose needs besides the library.
type Request struct {
	Filter Filter
	// Seen are the movies someone watching saw, or started.
	Seen map[Key]bool
	// Hidden are the movies never to suggest.
	Hidden map[Key]bool
	// Suggested tells when movies were last suggested: those suggested
	// within Cooldown are only suggested when too few others are left.
	Suggested map[Key]time.Time
	Cooldown  time.Duration
	Now       time.Time
	// Count is how many to choose.
	Count int
}

// Result is what Choose chose.
type Result struct {
	Movies []Movie
	// Matching is how many movies could be suggested, in cooldown or not.
	Matching int
	// Repeated is how many of Movies were suggested within the cooldown,
	// since too few others were left: those suggested longest ago.
	Repeated int
}

// Choose chooses req.Count movies of library to suggest, at random, the
// better rated more likely. It leaves out:
//
//   - movies seen or hidden;
//   - in a saga, every movie but the first, by release, not seen nor hidden:
//     its sequels wait until it is seen;
//   - movies that don't pass the filter;
//   - movies suggested within the cooldown, unless too few are left.
//
// Without a filter of genres, it chooses movies of different genres as far
// as it can.
func Choose(library []Movie, req Request, r *rand.Rand) Result {
	candidates := Candidates(library, req.Seen, req.Hidden)
	var fresh, recent []Movie
	for _, m := range candidates {
		if !req.Filter.Match(m) {
			continue
		}
		if at, ok := req.Suggested[m.Key]; ok && req.Now.Sub(at) < req.Cooldown {
			recent = append(recent, m)
		} else {
			fresh = append(fresh, m)
		}
	}

	picked := draw(fresh, req.Count, len(req.Filter.Genres) == 0, meanRating(library), r)
	res := Result{Movies: picked, Matching: len(fresh) + len(recent)}
	slices.SortStableFunc(recent, func(a, b Movie) int { return req.Suggested[a.Key].Compare(req.Suggested[b.Key]) })
	for _, m := range recent {
		if len(res.Movies) >= req.Count {
			break
		}
		res.Movies = append(res.Movies, m)
		res.Repeated++
	}
	return res
}

// Candidates returns the movies of library that may be suggested, filters
// aside: one per key, neither seen nor hidden, and only the first of each
// saga.
func Candidates(library []Movie, seen, hidden map[Key]bool) []Movie {
	var unseen []Movie
	keys := map[Key]bool{}
	for _, m := range library {
		if keys[m.Key] {
			// Another edition.
			continue
		}
		keys[m.Key] = true
		if !seen[m.Key] && !hidden[m.Key] {
			unseen = append(unseen, m)
		}
	}

	// The first unseen movie of each saga, by release.
	first := map[string]Movie{}
	for _, m := range unseen {
		for _, c := range m.Collections {
			if f, ok := first[c.ID]; !ok || earlier(m, f) {
				first[c.ID] = m
			}
		}
	}
	return slices.DeleteFunc(unseen, func(m Movie) bool {
		for _, c := range m.Collections {
			if first[c.ID].Key != m.Key {
				return true
			}
		}
		return false
	})
}

// earlier tells whether a came out before b.
func earlier(a, b Movie) bool {
	if !a.Released.IsZero() && !b.Released.IsZero() && !a.Released.Equal(b.Released) {
		return a.Released.Before(b.Released)
	}
	if a.Year != b.Year && a.Year != 0 && b.Year != 0 {
		return a.Year < b.Year
	}
	return cmp.Or(strings.Compare(a.Title, b.Title), strings.Compare(string(a.Key), string(b.Key))) < 0
}

// draw chooses up to n movies of pool at random, each as likely as its
// weight. When varied, each has no genre in common with those chosen
// before, or else a different main genre, as far as pool allows.
func draw(pool []Movie, n int, varied bool, mean float64, r *rand.Rand) []Movie {
	left := slices.Clone(pool)
	var picked []Movie
	for len(picked) < n && len(left) > 0 {
		choices := left
		if varied {
			choices = differing(left, picked)
		}
		m := weighted(choices, mean, r)
		picked = append(picked, m)
		left = slices.DeleteFunc(left, func(o Movie) bool { return o.Key == m.Key })
	}
	return picked
}

// differing returns the movies of pool that share no genre with those
// picked, or else those whose main genre differs from theirs, or else pool.
func differing(pool, picked []Movie) []Movie {
	genres, main := map[string]bool{}, map[string]bool{}
	for _, m := range picked {
		for i, g := range m.Genres {
			genres[g] = true
			if i == 0 {
				main[g] = true
			}
		}
	}
	none := slices.DeleteFunc(slices.Clone(pool), func(m Movie) bool {
		return slices.ContainsFunc(m.Genres, func(g string) bool { return genres[g] })
	})
	if len(none) > 0 {
		return none
	}
	other := slices.DeleteFunc(slices.Clone(pool), func(m Movie) bool { return len(m.Genres) > 0 && main[m.Genres[0]] })
	if len(other) > 0 {
		return other
	}
	return pool
}

// weighted returns a movie of pool, which mustn't be empty, each as likely
// as its weight.
func weighted(pool []Movie, mean float64, r *rand.Rand) Movie {
	weights := make([]float64, len(pool))
	var total float64
	for i, m := range pool {
		weights[i] = Weight(m, mean)
		total += weights[i]
	}
	x := r.Float64() * total
	for i, w := range weights {
		if x < w {
			return pool[i]
		}
		x -= w
	}
	return pool[len(pool)-1]
}

// priorVotes is how many votes a rating needs to count as much as the
// library's mean: a rating of few votes stays near it, so that an obscure
// movie rated 9 by a hundred people doesn't outweigh a classic.
const priorVotes = 10000

// Weight tells how likely m is to be chosen, against the others: the square
// of its rating, weighed by its votes, past 4, so that a movie rated 8 is
// four times as likely as one rated 6. A movie without a rating weighs as
// one of the library's mean rating.
func Weight(m Movie, mean float64) float64 {
	rating := mean
	switch {
	case m.Rating > 0 && m.Votes > 0:
		v := float64(m.Votes)
		rating = (v*m.Rating + priorVotes*mean) / (v + priorVotes)
	case m.Rating > 0:
		// Plex's copy of the rating, without its votes.
		rating = m.Rating
	}
	d := max(rating-4, 0.5)
	return d * d
}

// defaultMean stands for the mean rating of a library without ratings.
const defaultMean = 6.5

// meanRating returns the mean rating of the movies rated.
func meanRating(library []Movie) float64 {
	var sum float64
	var n int
	for _, m := range library {
		if m.Rating > 0 {
			sum += m.Rating
			n++
		}
	}
	if n == 0 {
		return defaultMean
	}
	return sum / float64(n)
}
