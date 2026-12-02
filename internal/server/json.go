package server

import (
	"strings"
	"time"

	"github.com/rrvieira/unseen/internal/movies"
	"github.com/rrvieira/unseen/internal/picker"
	"github.com/rrvieira/unseen/internal/plex"
	"github.com/rrvieira/unseen/internal/settings"
	"github.com/rrvieira/unseen/internal/store"
)

type statusJSON struct {
	// Configured is false until Plex is set up.
	Configured bool `json:"configured"`
	// Members are the household, as last obtained from plex.tv.
	Members []plex.Member `json:"members"`
	Library libraryJSON   `json:"library"`
}

type libraryJSON struct {
	Reading bool       `json:"reading"`
	ReadAt  *time.Time `json:"readAt,omitempty"`
	Next    *time.Time `json:"next,omitempty"`
	// Error tells why the last read failed, if it did.
	Error  string `json:"error,omitempty"`
	Movies int    `json:"movies"`
	// RatedAt is when IMDb's ratings were last read, and RatingsError why
	// they couldn't be since, if so.
	RatedAt      *time.Time `json:"ratedAt,omitempty"`
	RatingsError string     `json:"ratingsError,omitempty"`
}

// picksJSON is what the page of suggestions starts from.
type picksJSON struct {
	Members []plex.Member `json:"members"`
	// DefaultMembers are who watch unless chosen otherwise.
	DefaultMembers []int64     `json:"defaultMembers"`
	Genres         []genreJSON `json:"genres"`
	Last           *pickJSON   `json:"last,omitempty"`
	CooldownDays   int         `json:"cooldownDays"`
}

type genreJSON struct {
	Name   string `json:"name"`
	Movies int    `json:"movies"`
}

type pickJSON struct {
	At         time.Time `json:"at"`
	Members    []int64   `json:"members"`
	Genres     []string  `json:"genres"`
	MaxMinutes int       `json:"maxMinutes"`
	// Matching is how many movies could have been suggested, and Repeated
	// how many of those suggested were already, recently.
	Matching int         `json:"matching"`
	Repeated int         `json:"repeated"`
	Movies   []movieJSON `json:"movies"`
}

type movieJSON struct {
	Key           movies.Key `json:"key"`
	Title         string     `json:"title"`
	Year          int        `json:"year,omitempty"`
	Minutes       int        `json:"minutes,omitempty"`
	Genres        []string   `json:"genres"`
	Summary       string     `json:"summary"`
	ContentRating string     `json:"contentRating,omitempty"`
	// Rating is IMDb's, and Votes how many it averages, 0 when unknown.
	Rating float64 `json:"rating,omitempty"`
	Votes  int     `json:"votes,omitempty"`
	// Collection names its saga, if any.
	Collection string `json:"collection,omitempty"`
	PosterURL  string `json:"posterUrl,omitempty"`
	// PlexURL is the page of app.plex.tv that plays it.
	PlexURL string `json:"plexUrl"`
	IMDbURL string `json:"imdbUrl,omitempty"`
	// Hidden tells it is never to be suggested again.
	Hidden bool `json:"hidden,omitempty"`
}

func suggestionsToJSON(s picker.Suggestions) *pickJSON {
	p := &pickJSON{
		At:         s.Pick.At,
		Members:    s.Pick.Members,
		Genres:     s.Pick.Genres,
		MaxMinutes: s.Pick.MaxMinutes,
		Matching:   s.Pick.Matching,
		Repeated:   s.Pick.Repeated,
		Movies:     []movieJSON{},
	}
	if p.Members == nil {
		p.Members = []int64{}
	}
	if p.Genres == nil {
		p.Genres = []string{}
	}
	for _, m := range s.Movies {
		p.Movies = append(p.Movies, movieToJSON(m, s.MachineID, s.Hidden[m.Key]))
	}
	return p
}

func movieToJSON(m movies.Movie, machineID string, hidden bool) movieJSON {
	j := movieJSON{
		Key:           m.Key,
		Title:         m.Title,
		Year:          m.Year,
		Minutes:       int(m.Duration.Round(time.Minute) / time.Minute),
		Genres:        m.Genres,
		Summary:       m.Summary,
		ContentRating: m.ContentRating,
		Rating:        m.Rating,
		Votes:         m.Votes,
		PlexURL:       plex.WatchURL(machineID, m.RatingKey),
		Hidden:        hidden,
	}
	if j.Genres == nil {
		j.Genres = []string{}
	}
	if len(m.Collections) > 0 {
		j.Collection = m.Collections[0].Title
	}
	if m.Thumb != "" {
		j.PosterURL = posterURL(m.RatingKey, m.Thumb)
	}
	if m.IMDbID != "" {
		j.IMDbURL = "https://www.imdb.com/title/" + m.IMDbID + "/"
	}
	return j
}

// posterURL returns the address of the poster of a movie. It ends with the
// poster's version, the end of its path on the server, a time, so that
// browsers may keep it until it changes.
func posterURL(ratingKey, thumb string) string {
	version := thumb[strings.LastIndexByte(thumb, '/')+1:]
	if version == "" || strings.ContainsAny(version, "?#") {
		version = "0"
	}
	return "/api/posters/" + ratingKey + "/" + version
}

type hiddenJSON struct {
	Key      movies.Key `json:"key"`
	Title    string     `json:"title"`
	Year     int        `json:"year,omitempty"`
	HiddenAt time.Time  `json:"hiddenAt"`
}

func hiddenToJSON(list []store.Hidden) []hiddenJSON {
	resp := make([]hiddenJSON, len(list))
	for i, h := range list {
		resp[i] = hiddenJSON{Key: h.Key, Title: h.Title, Year: h.Year, HiddenAt: h.HiddenAt}
	}
	return resp
}

type plexSignInJSON struct {
	ID int64 `json:"id"`
	// URL is the page of plex.tv where the owner lets Unseen sign in.
	URL       string    `json:"url"`
	ExpiresAt time.Time `json:"expiresAt"`
}

// plexAccountJSON tells whether a sign-in is done, and, once it is, the
// token it got and the account's name.
type plexAccountJSON struct {
	Done    bool   `json:"done"`
	Token   string `json:"token,omitempty"`
	Account string `json:"account,omitempty"`
}

type plexTestJSON struct {
	Name    string        `json:"name"`
	Version string        `json:"version"`
	Members []plex.Member `json:"members"`
}

// settingsJSON is the JSON form of the settings. The credentials are left
// out: Secrets tells which are set instead.
type settingsJSON struct {
	Settings settings.Settings `json:"settings"`
	Secrets  map[string]bool   `json:"secrets"`
	// Problems tells what keeps the settings from being used, by field.
	Problems settings.Problems `json:"problems"`
}

func settingsToJSON(st settings.Settings) settingsJSON {
	redacted, secrets := st.Redacted()
	if redacted.Picks.Members == nil {
		redacted.Picks.Members = []int64{}
	}
	problems := settings.Problems{}
	if _, err := st.Config(); err != nil {
		problems, _ = settings.AsProblems(err)
	}
	return settingsJSON{Settings: redacted, Secrets: secrets, Problems: problems}
}

// timePtr returns a pointer to t, or nil when it is zero, which JSON leaves
// out.
func timePtr(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}
