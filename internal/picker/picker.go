// Package picker suggests movies: it reads Plex's movies hourly, with
// IMDb's ratings, and, when asked, what the members watching saw, to choose
// among the rest.
package picker

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"math/rand/v2"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/errgroup"

	"github.com/rrvieira/unseen/internal/imdb"
	"github.com/rrvieira/unseen/internal/movies"
	"github.com/rrvieira/unseen/internal/plex"
	"github.com/rrvieira/unseen/internal/store"
)

const (
	// Count is how many movies are suggested at once.
	Count = 3
	// syncInterval is how often the library is read, and retryInterval how
	// soon after it failed.
	syncInterval  = time.Hour
	retryInterval = 10 * time.Minute
	// ratingsMaxAge is how long IMDb's ratings are used before they are
	// read again: they change slowly.
	ratingsMaxAge = 24 * time.Hour
	// maxMinutes bounds the longest length asked for.
	maxMinutes = 600
)

var (
	// ErrNotConfigured is returned until Plex is set up.
	ErrNotConfigured = errors.New("picker: not set up")
	// ErrNotReady is returned until the library was read once.
	ErrNotReady = errors.New("picker: the library wasn't read yet")
	// ErrNotFound is returned for a movie the library doesn't hold, or that
	// isn't hidden.
	ErrNotFound = errors.New("picker: no such movie")
)

// InvalidError reports a request that can't be answered, as it says.
type InvalidError struct{ Reason string }

func (e *InvalidError) Error() string { return e.Reason }

// Plex is the server, as its owner.
type Plex interface {
	Server(ctx context.Context) (plex.Server, error)
	Sections(ctx context.Context) ([]string, error)
	Movies(ctx context.Context, section string) ([]plex.Entry, error)
	// MoviesAs lists the movies of a library as the account of token.
	MoviesAs(ctx context.Context, token, section string) ([]plex.Entry, error)
	Metadata(ctx context.Context, ratingKeys []string) ([]movies.Movie, error)
	Poster(ctx context.Context, thumb string, width, height int) (io.ReadCloser, string, error)
}

// IMDb rates movies.
type IMDb interface {
	Ratings(ctx context.Context, ids []string) (map[string]imdb.Rating, error)
}

// Household tells who may be watching, and how each reaches the server.
type Household interface {
	Members(ctx context.Context) ([]plex.Member, error)
	Token(ctx context.Context, id int64) (string, error)
}

// Store keeps what was suggested, and what never to.
type Store interface {
	LastPick(ctx context.Context) (store.Pick, bool, error)
	SavePick(ctx context.Context, p store.Pick) error
	Suggested(ctx context.Context) (map[movies.Key]time.Time, error)
	Hidden(ctx context.Context) ([]store.Hidden, error)
	Hide(ctx context.Context, h store.Hidden) error
	Unhide(ctx context.Context, key movies.Key) (bool, error)
}

// Config is what the picker works with.
type Config struct {
	// Connection identifies the connection to Plex: the library is read
	// anew when it changes.
	Connection string
	Plex       Plex
	IMDb       IMDb
	Household  Household
	// Members are who watch unless asked otherwise, none for the owner.
	Members []int64
	// Cooldown is how long a movie suggested stays off the suggestions,
	// unless too few others are left.
	Cooldown time.Duration
}

// library is the library as last read.
type library struct {
	machineID string
	sections  []string
	// entries are the movies by rating key, with when they last changed.
	entries map[string]entry
	readAt  time.Time
}

type entry struct {
	updatedAt int64
	movie     movies.Movie
}

// Picker suggests movies. Its exported fields must be set before use, and
// not changed afterwards.
type Picker struct {
	Store  Store
	Logger *slog.Logger

	// now returns the current time, which is time.Now when nil.
	now func() time.Time
	// rand chooses, a new random one each time when nil.
	rand *rand.Rand

	// reading is held while the library is read, so that reads don't
	// overlap.
	reading sync.Mutex
	wake    chan struct{}
	once    sync.Once

	mu  sync.Mutex
	cfg *Config
	// generation counts the configurations, so that a read started under
	// an older one is dropped.
	generation int
	lib        *library
	ratings    map[string]imdb.Rating
	ratedAt    time.Time
	status     Status
}

// Status tells how the library was read.
type Status struct {
	Configured bool
	Reading    bool
	// ReadAt is when the library was read last, Next when it is next.
	ReadAt time.Time
	Next   time.Time
	// Error tells why the last read failed, if it did.
	Error  string
	Movies int
	// RatedAt is when IMDb's ratings were last read, and RatingsError why
	// they couldn't be since, if so.
	RatedAt      time.Time
	RatingsError string
}

// Configure has the picker work with cfg from now on, and read the library
// again: anew, without what was read before, when the connection to Plex
// changed. A nil cfg stops it.
func (p *Picker) Configure(cfg *Config) {
	p.mu.Lock()
	if cfg == nil || p.cfg == nil || p.cfg.Connection != cfg.Connection {
		p.lib = nil
		p.status = Status{RatedAt: p.ratedAt, RatingsError: p.status.RatingsError}
	}
	p.cfg = cfg
	p.generation++
	p.status.Configured, p.status.Reading = cfg != nil, false
	p.mu.Unlock()
	p.Wake()
}

// Wake has the library read now, unless it is being read.
func (p *Picker) Wake() {
	select {
	case p.wakeChan() <- struct{}{}:
	default:
	}
}

func (p *Picker) wakeChan() chan struct{} {
	p.once.Do(func() { p.wake = make(chan struct{}, 1) })
	return p.wake
}

// Run reads the library hourly, and when woken, until ctx is done.
func (p *Picker) Run(ctx context.Context) error {
	wake := p.wakeChan()
	timer := time.NewTimer(syncInterval)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-wake:
		case <-timer.C:
		}
		next := syncInterval
		if err := p.Refresh(ctx); err != nil && !errors.Is(err, ErrNotConfigured) {
			next = retryInterval
		}
		p.mu.Lock()
		p.status.Next = p.clock().Add(next)
		p.mu.Unlock()
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
		timer.Reset(next)
	}
}

// Status tells how the library was read.
func (p *Picker) Status() Status {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.status
}

// Refresh reads the library now: what changed in it since the last time,
// and IMDb's ratings of the movies new, or of all once a day.
func (p *Picker) Refresh(ctx context.Context) error {
	p.reading.Lock()
	defer p.reading.Unlock()

	p.mu.Lock()
	cfg, gen, old := p.cfg, p.generation, p.lib
	ratings, ratedAt := p.ratings, p.ratedAt
	if cfg != nil {
		p.status.Reading = true
	}
	p.mu.Unlock()
	if cfg == nil {
		return ErrNotConfigured
	}

	lib, err := p.read(ctx, cfg, old)
	var ratingsErr error
	if err == nil {
		ratings, ratedAt, ratingsErr = p.rate(ctx, cfg, lib, ratings, ratedAt)
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	if gen != p.generation {
		// Configured again meanwhile: the next read counts.
		return nil
	}
	p.status.Reading = false
	if err != nil && ctx.Err() != nil {
		// Stopping.
		return ctx.Err()
	}
	if err != nil {
		p.status.Error = err.Error()
		p.Logger.Error("reading the library", "error", err)
		return err
	}
	p.lib, p.ratings, p.ratedAt = lib, ratings, ratedAt
	p.status.Error, p.status.ReadAt, p.status.Movies = "", lib.readAt, len(lib.entries)
	p.status.RatedAt = ratedAt
	p.status.RatingsError = ""
	if ratingsErr != nil {
		p.status.RatingsError = ratingsErr.Error()
		p.Logger.Warn("reading IMDb's ratings: Plex's stand in", "error", ratingsErr)
	}
	return nil
}

// read reads the movies of the server, the metadata of those new or
// changed since old.
func (p *Picker) read(ctx context.Context, cfg *Config, old *library) (*library, error) {
	srv, err := cfg.Plex.Server(ctx)
	if err != nil {
		return nil, err
	}
	sections, err := cfg.Plex.Sections(ctx)
	if err != nil {
		return nil, err
	}
	if old == nil || old.machineID != srv.MachineID {
		old = &library{}
	}
	lib := &library{machineID: srv.MachineID, sections: sections, entries: map[string]entry{}, readAt: p.clock()}
	var changed []string
	updated := map[string]int64{}
	for _, s := range sections {
		listed, err := cfg.Plex.Movies(ctx, s)
		if err != nil {
			return nil, err
		}
		for _, e := range listed {
			if prev, ok := old.entries[e.RatingKey]; ok && prev.updatedAt == e.UpdatedAt {
				lib.entries[e.RatingKey] = prev
				continue
			}
			changed = append(changed, e.RatingKey)
			updated[e.RatingKey] = e.UpdatedAt
		}
	}
	if len(changed) > 0 {
		details, err := cfg.Plex.Metadata(ctx, changed)
		if err != nil {
			return nil, err
		}
		for _, m := range details {
			lib.entries[m.RatingKey] = entry{updatedAt: updated[m.RatingKey], movie: m}
		}
	}
	p.Logger.Info("library read", "movies", len(lib.entries), "changed", len(changed))
	return lib, nil
}

// rate gives the movies of lib IMDb's ratings: those read before, unless a
// day old, and those of the movies new. When IMDb can't be read, the
// ratings read before stand in, or else Plex's.
func (p *Picker) rate(ctx context.Context, cfg *Config, lib *library, ratings map[string]imdb.Rating, ratedAt time.Time) (map[string]imdb.Rating, time.Time, error) {
	stale := p.clock().Sub(ratedAt) >= ratingsMaxAge
	var ids []string
	for _, e := range lib.entries {
		id := e.movie.IMDbID
		if _, known := ratings[id]; id != "" && (stale || !known) {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	ids = slices.Compact(ids)
	var err error
	if len(ids) > 0 {
		var got map[string]imdb.Rating
		got, err = cfg.IMDb.Ratings(ctx, ids)
		if err == nil {
			ratings = maps.Clone(ratings)
			if ratings == nil {
				ratings = map[string]imdb.Rating{}
			}
			maps.Copy(ratings, got)
			if stale {
				ratedAt = p.clock()
			}
		}
	}
	for k, e := range lib.entries {
		if r, ok := ratings[e.movie.IMDbID]; ok {
			e.movie.Rating, e.movie.Votes = r.Value, r.Votes
			lib.entries[k] = e
		}
	}
	return ratings, ratedAt, err
}

// Request is what to suggest movies for.
type Request struct {
	// Members are the plex.tv account IDs of who is watching.
	Members []int64
	// Genres are those of which the movies must have one, any when empty.
	Genres []string
	// MaxMinutes is the longest the movies may be, any when 0.
	MaxMinutes int
}

// Suggestions are movies suggested.
type Suggestions struct {
	Pick store.Pick
	// Movies are those of Pick, as the library holds them now: those gone
	// are left out.
	Movies []movies.Movie
	// Hidden are those of Movies hidden since.
	Hidden map[movies.Key]bool
	// MachineID is the server's, for links to it.
	MachineID string
}

// Suggest suggests movies none of the members watching saw.
func (p *Picker) Suggest(ctx context.Context, req Request) (Suggestions, error) {
	cfg, lib, err := p.current()
	if err != nil {
		return Suggestions{}, err
	}
	if len(req.Members) == 0 {
		return Suggestions{}, &InvalidError{"Choose who is watching"}
	}
	if req.MaxMinutes < 0 || req.MaxMinutes > maxMinutes {
		return Suggestions{}, &InvalidError{fmt.Sprintf("The length must be from 0 to %d minutes", maxMinutes)}
	}
	household, err := cfg.Household.Members(ctx)
	if err != nil {
		return Suggestions{}, err
	}
	for _, id := range req.Members {
		if !slices.ContainsFunc(household, func(m plex.Member) bool { return m.ID == id }) {
			return Suggestions{}, &InvalidError{fmt.Sprintf("No member of the household has the ID %d: reload the page", id)}
		}
	}

	seen, listed, err := p.seen(ctx, cfg, lib, req.Members)
	if err != nil {
		return Suggestions{}, err
	}
	hidden, err := p.hiddenKeys(ctx)
	if err != nil {
		return Suggestions{}, err
	}
	suggested, err := p.Store.Suggested(ctx)
	if err != nil {
		return Suggestions{}, err
	}

	var present []movies.Movie
	for _, k := range slices.Sorted(maps.Keys(lib.entries)) {
		if listed[k] {
			present = append(present, lib.entries[k].movie)
		}
	}
	now := p.clock()
	res := movies.Choose(present, movies.Request{
		Filter:    movies.Filter{Genres: req.Genres, MaxDuration: time.Duration(req.MaxMinutes) * time.Minute},
		Seen:      seen,
		Hidden:    hidden,
		Suggested: suggested,
		Cooldown:  cfg.Cooldown,
		Now:       now,
		Count:     Count,
	}, p.random())

	if req.Genres == nil {
		req.Genres = []string{}
	}
	pick := store.Pick{
		At:         now,
		Members:    req.Members,
		Genres:     req.Genres,
		MaxMinutes: req.MaxMinutes,
		Movies:     []movies.Key{},
		Matching:   res.Matching,
		Repeated:   res.Repeated,
	}
	for _, m := range res.Movies {
		pick.Movies = append(pick.Movies, m.Key)
		pick.Titles = append(pick.Titles, m.Title)
	}
	if err := p.Store.SavePick(ctx, pick); err != nil {
		return Suggestions{}, err
	}
	p.Logger.Info("suggested", "movies", pick.Titles, "matching", res.Matching, "repeated", res.Repeated)
	return Suggestions{Pick: pick, Movies: res.Movies, Hidden: map[movies.Key]bool{}, MachineID: lib.machineID}, nil
}

// seen returns the movies any of the members saw, and the rating keys of
// those the server lists, which the library may not have read yet.
func (p *Picker) seen(ctx context.Context, cfg *Config, lib *library, members []int64) (map[movies.Key]bool, map[string]bool, error) {
	views := make([][]plex.Entry, len(members))
	g, gctx := errgroup.WithContext(ctx)
	for i, id := range members {
		g.Go(func() error {
			token, err := cfg.Household.Token(gctx, id)
			if err != nil {
				return err
			}
			for _, s := range lib.sections {
				listed, err := cfg.Plex.MoviesAs(gctx, token, s)
				if err != nil {
					return err
				}
				views[i] = append(views[i], listed...)
			}
			return nil
		})
	}
	if err := g.Wait(); err != nil {
		return nil, nil, err
	}

	seen, listed := map[movies.Key]bool{}, map[string]bool{}
	unknown := false
	for _, view := range views {
		for _, e := range view {
			listed[e.RatingKey] = true
			known, ok := lib.entries[e.RatingKey]
			if !ok {
				unknown = true
				continue
			}
			if e.Seen {
				seen[known.movie.Key] = true
			}
		}
	}
	if unknown {
		// Movies added since the library was read: read it again for the
		// next time.
		p.Wake()
	}
	return seen, listed, nil
}

// Last returns the last suggestions, as the library holds them now. It
// reports false when there were none yet.
func (p *Picker) Last(ctx context.Context) (Suggestions, bool, error) {
	_, lib, err := p.current()
	if err != nil {
		return Suggestions{}, false, err
	}
	pick, found, err := p.Store.LastPick(ctx)
	if err != nil || !found {
		return Suggestions{}, false, err
	}
	hidden, err := p.hiddenKeys(ctx)
	if err != nil {
		return Suggestions{}, false, err
	}
	s := Suggestions{Pick: pick, Hidden: map[movies.Key]bool{}, MachineID: lib.machineID}
	for _, k := range pick.Movies {
		if m, ok := lib.find(k); ok {
			s.Movies = append(s.Movies, m)
			if hidden[k] {
				s.Hidden[k] = true
			}
		}
	}
	return s, true, nil
}

// Genre is a genre of the library.
type Genre struct {
	Name string
	// Movies is how many movies of the library have it.
	Movies int
}

// Genres returns the genres of the library, by name.
func (p *Picker) Genres() []Genre {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.lib == nil {
		return []Genre{}
	}
	counts := map[string]int{}
	keys := map[movies.Key]bool{}
	for _, e := range p.lib.entries {
		if keys[e.movie.Key] {
			continue
		}
		keys[e.movie.Key] = true
		for _, g := range e.movie.Genres {
			counts[g]++
		}
	}
	genres := []Genre{}
	for _, name := range slices.Sorted(maps.Keys(counts)) {
		genres = append(genres, Genre{Name: name, Movies: counts[name]})
	}
	return genres
}

// Members returns the members of the household, and those watching by
// default: the owner when none are set, or none of those set is a member
// any more.
func (p *Picker) Members(ctx context.Context) ([]plex.Member, []int64, error) {
	p.mu.Lock()
	cfg := p.cfg
	p.mu.Unlock()
	if cfg == nil {
		return nil, nil, ErrNotConfigured
	}
	members, err := cfg.Household.Members(ctx)
	if err != nil {
		return nil, nil, err
	}
	defaults := []int64{}
	for _, id := range cfg.Members {
		if slices.ContainsFunc(members, func(m plex.Member) bool { return m.ID == id }) {
			defaults = append(defaults, id)
		}
	}
	if len(defaults) == 0 {
		for _, m := range members {
			if m.Owner {
				defaults = append(defaults, m.ID)
			}
		}
	}
	return members, defaults, nil
}

// Hide has the movie with the given key never suggested.
func (p *Picker) Hide(ctx context.Context, key movies.Key) error {
	_, lib, err := p.current()
	if err != nil {
		return err
	}
	m, ok := lib.find(key)
	if !ok {
		return ErrNotFound
	}
	return p.Store.Hide(ctx, store.Hidden{Key: key, Title: m.Title, Year: m.Year, HiddenAt: p.clock()})
}

// Unhide lets the movie with the given key be suggested again.
func (p *Picker) Unhide(ctx context.Context, key movies.Key) error {
	ok, err := p.Store.Unhide(ctx, key)
	if err == nil && !ok {
		return ErrNotFound
	}
	return err
}

// Hidden returns the movies never to suggest, those hidden last first.
func (p *Picker) Hidden(ctx context.Context) ([]store.Hidden, error) {
	return p.Store.Hidden(ctx)
}

// Poster returns the poster of the movie with the given rating key, scaled
// to fit width by height, and its media type. The caller closes it.
func (p *Picker) Poster(ctx context.Context, ratingKey string, width, height int) (io.ReadCloser, string, error) {
	cfg, lib, err := p.current()
	if err != nil {
		return nil, "", err
	}
	e, ok := lib.entries[ratingKey]
	if !ok || e.movie.Thumb == "" {
		return nil, "", ErrNotFound
	}
	return cfg.Plex.Poster(ctx, e.movie.Thumb, width, height)
}

// current returns the configuration and the library, or why there are
// none.
func (p *Picker) current() (*Config, *library, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.cfg == nil {
		return nil, nil, ErrNotConfigured
	}
	if p.lib == nil {
		return nil, nil, ErrNotReady
	}
	return p.cfg, p.lib, nil
}

func (p *Picker) hiddenKeys(ctx context.Context) (map[movies.Key]bool, error) {
	list, err := p.Store.Hidden(ctx)
	if err != nil {
		return nil, err
	}
	hidden := map[movies.Key]bool{}
	for _, h := range list {
		hidden[h.Key] = true
	}
	return hidden, nil
}

// find returns a movie with the given key: of its editions, the one with
// the lowest rating key.
func (l *library) find(key movies.Key) (movies.Movie, bool) {
	var found []movies.Movie
	for _, e := range l.entries {
		if e.movie.Key == key {
			found = append(found, e.movie)
		}
	}
	if len(found) == 0 {
		return movies.Movie{}, false
	}
	return slices.MinFunc(found, func(a, b movies.Movie) int {
		return cmp.Or(cmp.Compare(len(a.RatingKey), len(b.RatingKey)), strings.Compare(a.RatingKey, b.RatingKey))
	}), true
}

func (p *Picker) random() *rand.Rand {
	if p.rand != nil {
		return p.rand
	}
	return rand.New(rand.NewPCG(rand.Uint64(), rand.Uint64()))
}

func (p *Picker) clock() time.Time {
	if p.now != nil {
		return p.now()
	}
	return time.Now()
}
