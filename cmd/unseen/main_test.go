package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"
)

// app is a running Unseen.
type app struct {
	t    *testing.T
	base string
}

// start runs Unseen with its database at dbPath, against services, until
// the test ends or the returned function is called.
func start(t *testing.T, dbPath string, services http.RoundTripper) (*app, func()) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	env := map[string]string{"DATABASE_PATH": dbPath, "LOG_LEVEL": "debug"}
	assets := fstest.MapFS{"index.html": {Data: []byte("<!doctype html><title>Unseen</title>")}}
	done := make(chan error, 1)
	go func() {
		done <- run(ctx, func(k string) string { return env[k] }, io.Discard, ln, services, assets)
	}()
	stop := func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("run: %v", err)
		}
	}
	t.Cleanup(func() {
		if ctx.Err() == nil {
			stop()
		}
	})
	return &app{t: t, base: "http://" + ln.Addr().String()}, stop
}

// call sends a request with body as JSON, unless nil, checks the status
// code, and decodes the response into out, unless nil.
func (a *app) call(method, path string, body any, want int, out any) {
	a.t.Helper()
	var r io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			a.t.Fatal(err)
		}
		r = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, a.base+path, r)
	if err != nil {
		a.t.Fatal(err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		a.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != want {
		a.t.Fatalf("%s %s: status %d, want %d: %s", method, path, resp.StatusCode, want, b)
	}
	if out != nil {
		if err := json.Unmarshal(b, out); err != nil {
			a.t.Fatalf("%s %s: %v: %s", method, path, err, b)
		}
	}
}

type status struct {
	Configured bool `json:"configured"`
	Library    struct {
		ReadAt       *time.Time `json:"readAt"`
		Movies       int        `json:"movies"`
		Error        string     `json:"error"`
		RatingsError string     `json:"ratingsError"`
	} `json:"library"`
}

type movie struct {
	Key           string   `json:"key"`
	Title         string   `json:"title"`
	Year          int      `json:"year"`
	Minutes       int      `json:"minutes"`
	Genres        []string `json:"genres"`
	ContentRating string   `json:"contentRating"`
	Rating        float64  `json:"rating"`
	Votes         int      `json:"votes"`
	Collection    string   `json:"collection"`
	PosterURL     string   `json:"posterUrl"`
	PlexURL       string   `json:"plexUrl"`
	Hidden        bool     `json:"hidden"`
}

type pick struct {
	Members  []int64  `json:"members"`
	Genres   []string `json:"genres"`
	Matching int      `json:"matching"`
	Repeated int      `json:"repeated"`
	Movies   []movie  `json:"movies"`
}

type picks struct {
	Members []struct {
		ID    int64  `json:"id"`
		Name  string `json:"name"`
		Owner bool   `json:"owner"`
	} `json:"members"`
	DefaultMembers []int64 `json:"defaultMembers"`
	Genres         []struct {
		Name   string `json:"name"`
		Movies int    `json:"movies"`
	} `json:"genres"`
	Last         *pick `json:"last"`
	CooldownDays int   `json:"cooldownDays"`
}

func titles(p pick) []string {
	var t []string
	for _, m := range p.Movies {
		t = append(t, m.Title)
	}
	slices.Sort(t)
	return t
}

// waitRead waits for the library to be read.
func (a *app) waitRead() status {
	a.t.Helper()
	for range 200 {
		var st status
		a.call(http.MethodGet, "/api/status", nil, http.StatusOK, &st)
		if st.Library.ReadAt != nil {
			return st
		}
		time.Sleep(20 * time.Millisecond)
	}
	a.t.Fatal("the library wasn't read")
	return status{}
}

func (a *app) suggest(members []int64, genres []string, maxMinutes int) pick {
	a.t.Helper()
	var p pick
	a.call(http.MethodPost, "/api/picks", map[string]any{"members": members, "genres": genres, "maxMinutes": maxMinutes}, http.StatusOK, &p)
	return p
}

func TestEndToEnd(t *testing.T) {
	services := newFakeServices(t)
	dbPath := filepath.Join(t.TempDir(), "unseen.db")
	a, stop := start(t, dbPath, services)

	// Not set up: nothing to suggest.
	var st status
	a.call(http.MethodGet, "/api/status", nil, http.StatusOK, &st)
	if st.Configured {
		t.Fatal("configured before any settings")
	}
	a.call(http.MethodPost, "/api/picks", map[string]any{"members": []int{ownerID}}, http.StatusConflict, nil)

	// A token of the partner, who doesn't own the server, is refused.
	a.call(http.MethodPost, "/api/settings/plex/test", map[string]string{"url": "http://plex.test", "token": partnerToken}, http.StatusBadGateway, nil)
	var found struct {
		Name    string `json:"name"`
		Members []struct {
			Name string `json:"name"`
		} `json:"members"`
	}
	a.call(http.MethodPost, "/api/settings/plex/test", map[string]string{"url": "http://plex.test", "token": ownerToken}, http.StatusOK, &found)
	if found.Name != "Home" || len(found.Members) != 2 {
		t.Errorf("test = %+v", found)
	}

	var saved struct {
		Settings struct {
			Plex struct {
				Token string `json:"token"`
			} `json:"plex"`
		} `json:"settings"`
		Secrets  map[string]bool   `json:"secrets"`
		Problems map[string]string `json:"problems"`
	}
	a.call(http.MethodPut, "/api/settings", map[string]any{
		"plex":  map[string]string{"url": "http://plex.test/", "token": ownerToken},
		"picks": map[string]any{"members": []int{}, "cooldownDays": 7},
	}, http.StatusOK, &saved)
	if saved.Settings.Plex.Token != "" || !saved.Secrets["plex.token"] || len(saved.Problems) > 0 {
		t.Fatalf("saved = %+v", saved)
	}
	st = a.waitRead()
	if st.Library.Movies != 8 || st.Library.Error != "" || st.Library.RatingsError != "" {
		t.Fatalf("status = %+v", st.Library)
	}

	var p picks
	a.call(http.MethodGet, "/api/picks", nil, http.StatusOK, &p)
	if len(p.Members) != 2 || !p.Members[0].Owner || p.Members[1].Name != "Partner" {
		t.Errorf("members = %+v", p.Members)
	}
	if !slices.Equal(p.DefaultMembers, []int64{ownerID}) || p.Last != nil || p.CooldownDays != 7 {
		t.Errorf("picks = %+v", p)
	}
	if len(p.Genres) != 10 || p.Genres[0].Name != "Action" || p.Genres[2].Name != "Comedy" || p.Genres[2].Movies != 3 {
		t.Errorf("genres = %+v", p.Genres)
	}

	// The owner saw Amélie and started Zodiac; of the Alien saga, only Alien
	// comes first. The friend's views don't count.
	ownerCandidates := []string{"Alien", "Coco", "Heat", "Paddington", "Up"}
	first := a.suggest([]int64{ownerID}, nil, 0)
	if first.Matching != 5 || first.Repeated != 0 || len(first.Movies) != 3 {
		t.Fatalf("first = %+v", first)
	}
	for _, title := range titles(first) {
		if !slices.Contains(ownerCandidates, title) {
			t.Errorf("suggested %s", title)
		}
	}
	// Then the two left, and one of the first again.
	second := a.suggest([]int64{ownerID}, nil, 0)
	if second.Matching != 5 || second.Repeated != 1 || len(second.Movies) != 3 {
		t.Fatalf("second = %+v", second)
	}
	fresh := titles(pick{Movies: second.Movies[:2]})
	for _, title := range fresh {
		if slices.Contains(titles(first), title) {
			t.Errorf("%s suggested again, while others were left", title)
		}
	}

	// With the partner, who saw Alien: Aliens comes next; Paddington, which
	// they saw, is out.
	both := a.suggest([]int64{ownerID, partnerID}, []string{"Science Fiction"}, 0)
	if got := titles(both); !slices.Equal(got, []string{"Aliens"}) || both.Matching != 1 {
		t.Errorf("both, science fiction = %v, matching %d", got, both.Matching)
	}
	m := both.Movies[0]
	if m.Rating != 8.4 || m.Votes != 800_000 || m.Collection != "Alien Collection" || m.ContentRating != "M/12" || m.Minutes != 137 || m.Year != 1986 {
		t.Errorf("Aliens = %+v", m)
	}
	if want := "https://app.plex.tv/desktop/#!/server/machine1/details?key=%2Flibrary%2Fmetadata%2F2"; m.PlexURL != want {
		t.Errorf("plexUrl = %s, want %s", m.PlexURL, want)
	}
	if m.PosterURL != "/api/posters/2/123" {
		t.Errorf("posterUrl = %s", m.PosterURL)
	}
	resp, err := http.Get(a.base + m.PosterURL)
	if err != nil {
		t.Fatal(err)
	}
	poster, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if string(poster) != "poster of /library/metadata/2/thumb/123" || resp.Header.Get("Content-Type") != "image/jpeg" {
		t.Errorf("poster = %q, %s", poster, resp.Header.Get("Content-Type"))
	}

	// Short enough, and of any of the genres.
	short := a.suggest([]int64{ownerID}, []string{"Comedy", "Animation"}, 100)
	if got := titles(short); !slices.Equal(got, []string{"Paddington", "Up"}) {
		t.Errorf("short comedies = %v", got)
	}
	// Heat has no rating on IMDb: Plex's stands in, without votes.
	heat := a.suggest([]int64{ownerID}, []string{"Thriller"}, 0)
	if len(heat.Movies) != 1 || heat.Movies[0].Rating != 8.0 || heat.Movies[0].Votes != 0 {
		t.Errorf("Heat = %+v", heat.Movies)
	}

	// Never Up again, until allowed.
	up := short.Movies[slices.IndexFunc(short.Movies, func(m movie) bool { return m.Title == "Up" })]
	a.call(http.MethodPost, "/api/hidden", map[string]string{"key": up.Key}, http.StatusNoContent, nil)
	if got := titles(a.suggest([]int64{ownerID}, []string{"Comedy"}, 0)); !slices.Equal(got, []string{"Paddington"}) {
		t.Errorf("comedies with Up hidden = %v", got)
	}
	var hidden []struct {
		Key   string `json:"key"`
		Title string `json:"title"`
	}
	a.call(http.MethodGet, "/api/hidden", nil, http.StatusOK, &hidden)
	if len(hidden) != 1 || hidden[0].Title != "Up" {
		t.Errorf("hidden = %+v", hidden)
	}
	a.call(http.MethodPost, "/api/hidden", map[string]string{"key": "tt404"}, http.StatusNotFound, nil)

	// Invalid requests.
	a.call(http.MethodPost, "/api/picks", map[string]any{"members": []int{}}, http.StatusBadRequest, nil)
	a.call(http.MethodPost, "/api/picks", map[string]any{"members": []int{friendID}}, http.StatusBadRequest, nil)
	a.call(http.MethodPost, "/api/picks", map[string]any{"members": []int{ownerID}, "maxMinutes": -1}, http.StatusBadRequest, nil)

	// The last suggestions, with Up hidden, and the settings outlive a
	// restart, and IMDb failing leaves Plex's ratings.
	last := a.suggest([]int64{ownerID}, []string{"Animation"}, 0)
	stop()
	services.mu.Lock()
	services.imdbDown = true
	services.mu.Unlock()
	a, _ = start(t, dbPath, services)
	st = a.waitRead()
	if !st.Configured || !strings.Contains(st.Library.RatingsError, "503") {
		t.Errorf("status after a restart = %+v", st)
	}
	a.call(http.MethodGet, "/api/picks", nil, http.StatusOK, &p)
	if p.Last == nil || !slices.Equal(titles(*p.Last), titles(last)) {
		t.Fatalf("last = %+v, want %v", p.Last, titles(last))
	}
	for _, m := range p.Last.Movies {
		if m.Title == "Up" && (!m.Hidden || m.Rating != 8.2 || m.Votes != 0) {
			t.Errorf("Up after a restart = %+v", m)
		}
	}
	a.call(http.MethodDelete, "/api/hidden/"+up.Key, nil, http.StatusNoContent, nil)
	a.call(http.MethodDelete, "/api/hidden/"+up.Key, nil, http.StatusNotFound, nil)
}

func TestFirstStart(t *testing.T) {
	a, _ := start(t, filepath.Join(t.TempDir(), "unseen.db"), newFakeServices(t))
	var health string
	resp, err := http.Get(a.base + "/api/health")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if health = string(b); health != "ok" {
		t.Errorf("health = %q", health)
	}
	var settings struct {
		Problems map[string]string `json:"problems"`
	}
	a.call(http.MethodGet, "/api/settings", nil, http.StatusOK, &settings)
	if settings.Problems["plex.url"] == "" || settings.Problems["plex.token"] == "" {
		t.Errorf("problems = %v", settings.Problems)
	}
	a.call(http.MethodGet, "/api/nothing", nil, http.StatusNotFound, nil)
	a.call(http.MethodPut, "/api/settings", map[string]any{"plex": map[string]string{"url": "plex.test"}}, http.StatusUnprocessableEntity, nil)
	// The page, for any path but the API's.
	resp, err = http.Get(a.base + "/hidden")
	if err != nil {
		t.Fatal(err)
	}
	b, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if !strings.Contains(string(b), "<title>Unseen</title>") {
		t.Errorf("/hidden = %q", b)
	}
}
