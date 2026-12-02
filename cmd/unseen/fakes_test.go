package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"
)

// fakeMovie is a movie of the fake library.
type fakeMovie struct {
	ratingKey string
	imdbID    string // "" for none: Plex's own ID stands in.
	title     string
	year      int
	minutes   int
	genres    []string
	saga      string
	// plexRating is the IMDb rating Plex holds, which IMDb's own replaces.
	plexRating float64
}

// The fake library: the Alien saga, and movies of other genres.
var fakeMovies = []fakeMovie{
	{"1", "tt0078748", "Alien", 1979, 117, []string{"Horror", "Science Fiction"}, "Alien Collection", 8.4},
	{"2", "tt0090605", "Aliens", 1986, 137, []string{"Action", "Science Fiction"}, "Alien Collection", 8.3},
	{"3", "tt0113277", "Heat", 1995, 170, []string{"Crime", "Thriller"}, "", 8.0},
	{"4", "tt1049413", "Up", 2009, 96, []string{"Animation", "Comedy"}, "", 8.2},
	{"5", "tt0211915", "Amélie", 2001, 122, []string{"Comedy", "Romance"}, "", 8.3},
	{"6", "tt1109624", "Paddington", 2014, 95, []string{"Comedy", "Family"}, "", 7.3},
	{"7", "tt0443706", "Zodiac", 2007, 157, []string{"Crime", "Mystery"}, "", 7.7},
	{"8", "", "Coco", 2017, 105, []string{"Animation", "Family"}, "", 0},
}

// imdbRatings are IMDb's ratings: Heat has none, so Plex's stands in.
var imdbRatings = map[string][2]float64{
	"tt0078748": {8.5, 1_000_000},
	"tt0090605": {8.4, 800_000},
	"tt1049413": {8.3, 1_200_000},
	"tt0211915": {8.3, 800_000},
	"tt1109624": {7.3, 100_000},
	"tt0443706": {7.7, 600_000},
}

// The accounts: the owner, their partner in the Plex Home, and a friend the
// server is shared with.
const (
	ownerID, partnerID, friendID = 10, 20, 30
	ownerToken                   = "owner-token"
	partnerToken                 = "partner-token"
	friendToken                  = "friend-token"
	machineID                    = "machine1"
)

// fakeServices impersonates plex.test, plex.tv and graphql.imdb.com, and
// fails the test on a request to any other host.
type fakeServices struct {
	t *testing.T

	mu sync.Mutex
	// seen are the rating keys each account saw, or started (true).
	seen map[string]map[string]bool
	// imdbDown fails IMDb.
	imdbDown bool
	// metadataRead counts the movies whose metadata was read.
	metadataRead int
}

func newFakeServices(t *testing.T) *fakeServices {
	return &fakeServices{
		t: t,
		seen: map[string]map[string]bool{
			ownerToken:   {"5": false, "7": true},
			partnerToken: {"1": false, "6": false},
			friendToken:  {"4": false},
		},
	}
}

func (f *fakeServices) RoundTrip(r *http.Request) (*http.Response, error) {
	w := httptest.NewRecorder()
	switch r.URL.Host {
	case "plex.test":
		f.plex(w, r)
	case "plex.tv":
		f.plexTV(w, r)
	case "graphql.imdb.com":
		f.imdb(w, r)
	default:
		f.t.Errorf("unexpected request to %s", r.URL)
		w.WriteHeader(http.StatusBadGateway)
	}
	return w.Result(), nil
}

func (f *fakeServices) plex(w http.ResponseWriter, r *http.Request) {
	if r.URL.Query().Has("X-Plex-Token") {
		f.t.Errorf("%s: the token is in the URL", r.URL.Path)
	}
	token := r.Header.Get("X-Plex-Token")
	if _, ok := f.seen[token]; !ok {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	if r.Method != http.MethodGet {
		f.t.Errorf("unexpected %s %s", r.Method, r.URL)
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	path := r.URL.Path
	switch {
	case path == "/":
		fmt.Fprintf(w, `{"MediaContainer":{"friendlyName":"Home","version":"1.43","machineIdentifier":%q,"myPlexUsername":"owner@example.com"}}`, machineID)
	case path == "/library/sections":
		io.WriteString(w, `{"MediaContainer":{"Directory":[{"key":"1","type":"movie"},{"key":"2","type":"show"}]}}`)
	case path == "/library/sections/1/all":
		if r.URL.Query().Get("type") != "1" {
			f.t.Errorf("listed without type=1: %s", r.URL)
		}
		f.mu.Lock()
		seen := f.seen[token]
		var entries []string
		for _, m := range fakeMovies {
			e := fmt.Sprintf(`{"ratingKey":%q,"updatedAt":100`, m.ratingKey)
			if started, ok := seen[m.ratingKey]; ok {
				if started {
					e += `,"viewOffset":600000`
				} else {
					e += `,"viewCount":1`
				}
			}
			entries = append(entries, e+"}")
		}
		f.mu.Unlock()
		fmt.Fprintf(w, `{"MediaContainer":{"totalSize":%d,"Metadata":[%s]}}`, len(entries), strings.Join(entries, ","))
	case strings.HasPrefix(path, "/library/metadata/"):
		var items []string
		for _, k := range strings.Split(strings.TrimPrefix(path, "/library/metadata/"), ",") {
			for _, m := range fakeMovies {
				if m.ratingKey == k {
					items = append(items, m.metadata())
				}
			}
		}
		f.mu.Lock()
		f.metadataRead += len(items)
		f.mu.Unlock()
		fmt.Fprintf(w, `{"MediaContainer":{"Metadata":[%s]}}`, strings.Join(items, ","))
	case path == "/photo/:/transcode":
		w.Header().Set("Content-Type", "image/jpeg")
		io.WriteString(w, "poster of "+r.URL.Query().Get("url"))
	default:
		f.t.Errorf("unexpected request to %s", r.URL)
		w.WriteHeader(http.StatusNotFound)
	}
}

func (m fakeMovie) metadata() string {
	var genres []string
	for _, g := range m.genres {
		genres = append(genres, fmt.Sprintf(`{"tag":%q}`, g))
	}
	guids := `"Guid":[{"id":"tmdb://1"}]`
	if m.imdbID != "" {
		guids = fmt.Sprintf(`"Guid":[{"id":"imdb://%s"},{"id":"tmdb://1"}]`, m.imdbID)
	}
	saga := ""
	if m.saga != "" {
		saga = fmt.Sprintf(`,"Collection":[{"tag":%q,"guid":"plex://collection/alien"}]`, m.saga)
	}
	rating := ""
	if m.plexRating > 0 {
		rating = fmt.Sprintf(`,"audienceRating":%.1f,"audienceRatingImage":"imdb://image.rating"`, m.plexRating)
	}
	return fmt.Sprintf(`{"ratingKey":%q,"type":"movie","guid":"plex://movie/m%s","title":%q,"year":%d,"originallyAvailableAt":"%d-06-01",`+
		`"duration":%d,"summary":"About %s.","contentRating":"pt/M/12","thumb":"/library/metadata/%s/thumb/123",`+
		`"Genre":[%s],%s%s%s}`,
		m.ratingKey, m.ratingKey, m.title, m.year, m.year, m.minutes*60000, m.title, m.ratingKey,
		strings.Join(genres, ","), guids, saga, rating)
}

func (f *fakeServices) plexTV(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("X-Plex-Client-Identifier") == "" {
		f.t.Errorf("%s: no client identifier", r.URL.Path)
	}
	if r.Header.Get("X-Plex-Token") != ownerToken {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	switch r.URL.Path {
	case "/api/v2/user":
		fmt.Fprintf(w, `{"id":%d,"title":"Owner","username":"owner","email":"owner@example.com"}`, ownerID)
	case "/api/v2/home/users":
		fmt.Fprintf(w, `{"users":[{"id":%d,"title":"Owner"},{"id":%d,"title":"Partner"}]}`, ownerID, partnerID)
	case "/api/servers/" + machineID + "/shared_servers":
		fmt.Fprintf(w, `<?xml version="1.0" encoding="UTF-8"?>
<MediaContainer size="2">
<SharedServer userID="%d" accessToken=%q/>
<SharedServer userID="%d" accessToken=%q/>
</MediaContainer>`, partnerID, partnerToken, friendID, friendToken)
	default:
		f.t.Errorf("unexpected request to %s", r.URL)
		w.WriteHeader(http.StatusNotFound)
	}
}

var imdbIDs = regexp.MustCompile(`"(tt\d+)"`)

func (f *fakeServices) imdb(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	down := f.imdbDown
	f.mu.Unlock()
	if down {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	var body struct {
		Query string `json:"query"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		f.t.Error(err)
	}
	var titles []string
	for _, m := range imdbIDs.FindAllStringSubmatch(body.Query, -1) {
		if r, ok := imdbRatings[m[1]]; ok {
			titles = append(titles, fmt.Sprintf(`{"id":%q,"ratingsSummary":{"aggregateRating":%.1f,"voteCount":%d}}`, m[1], r[0], int(r[1])))
		} else {
			titles = append(titles, fmt.Sprintf(`{"id":%q,"ratingsSummary":{"aggregateRating":null,"voteCount":0}}`, m[1]))
		}
	}
	fmt.Fprintf(w, `{"data":{"titles":[%s]}}`, strings.Join(titles, ","))
}
