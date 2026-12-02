package plex

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/rrvieira/unseen/internal/movies"
)

// A movie as the server details it: Plex's own "guid" before the "Guid" of
// other databases, as the NAS answers.
const metadataJSON = `{"MediaContainer":{"size":3,"Metadata":[
{"ratingKey":"22253","type":"movie","guid":"plex://movie/5d776826","title":"28 Days Later","year":2002,
 "originallyAvailableAt":"2002-11-01","duration":6837832,"summary":"Rage.","contentRating":"pt/M/18",
 "thumb":"/library/metadata/22253/thumb/1793507063","audienceRating":7.5,"audienceRatingImage":"imdb://image.rating",
 "Genre":[{"tag":"Horror"},{"tag":"Science Fiction"}],
 "Collection":[{"tag":"28 Days/Weeks/Years Later Collection","guid":"plex://collection/5ec2f5dd"},{"tag":"Zombies","guid":"collection://abc"}],
 "Guid":[{"id":"imdb://tt0289043"},{"id":"tmdb://170"}],
 "Rating":[{"image":"imdb://image.rating","value":7.6,"type":"audience"},{"image":"rottentomatoes://image.rating.ripe","value":8.7,"type":"critic"}]},
{"ratingKey":"7","type":"movie","guid":"plex://movie/abc123","title":"No IDs","contentRating":"PG-13",
 "audienceRating":6.1,"audienceRatingImage":"themoviedb://image.rating","Media":[{"duration":5400000}]},
{"ratingKey":"8","type":"collection","guid":"plex://collection/x","title":"A collection"}]}}`

func newTestClient(t *testing.T, h http.HandlerFunc) *Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("X-Plex-Token") != "" {
			t.Errorf("%s: the token is in the URL", r.URL.Path)
		}
		if r.Header.Get("X-Plex-Client-Identifier") != "unseen-test" {
			t.Errorf("%s: no client identifier", r.URL.Path)
		}
		h(w, r)
	}))
	t.Cleanup(srv.Close)
	c := New(Config{URL: srv.URL + "/", Token: "owner-token", ClientID: "unseen-test"}, srv.Client())
	c.tvURL = srv.URL
	return c
}

func TestMetadata(t *testing.T) {
	var paths []string
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		io.WriteString(w, metadataJSON)
	})
	got, err := c.Metadata(context.Background(), []string{"22253", "7", "8"})
	if err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(paths) != "[/library/metadata/22253,7,8]" {
		t.Errorf("paths = %v, want one request for the three", paths)
	}
	want := []movies.Movie{
		{
			Key: "tt0289043", RatingKey: "22253", Title: "28 Days Later", Year: 2002,
			Released: time.Date(2002, 11, 1, 0, 0, 0, 0, time.UTC), Duration: 6837832 * time.Millisecond,
			Summary: "Rage.", Genres: []string{"Horror", "Science Fiction"}, ContentRating: "M/18", IMDbID: "tt0289043",
			Rating:      7.6,
			Collections: []movies.Collection{{ID: "plex://collection/5ec2f5dd", Title: "28 Days/Weeks/Years Later Collection"}},
			Thumb:       "/library/metadata/22253/thumb/1793507063",
		},
		{Key: "plex-abc123", RatingKey: "7", Title: "No IDs", ContentRating: "PG-13", Duration: 90 * time.Minute},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Metadata =\n%+v\nwant\n%+v", got, want)
	}
}

func TestMetadataBatches(t *testing.T) {
	var paths []string
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		io.WriteString(w, `{"MediaContainer":{}}`)
	})
	keys := make([]string, 250)
	for i := range keys {
		keys[i] = fmt.Sprint(i + 1)
	}
	if _, err := c.Metadata(context.Background(), keys); err != nil {
		t.Fatal(err)
	}
	if len(paths) != 3 || !strings.HasPrefix(paths[2], "/library/metadata/201,") || strings.Count(paths[2], ",") != 49 {
		t.Errorf("%d requests, want 3 of up to 100 movies", len(paths))
	}
	if _, err := c.Metadata(context.Background(), []string{"1/../2"}); err == nil {
		t.Error("an invalid rating key was sent")
	}
}

func TestMovies(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/library/sections/1/all" || r.URL.Query().Get("type") != "1" {
			t.Errorf("unexpected %s", r.URL)
		}
		if r.Header.Get("X-Plex-Token") != "member-token" {
			t.Error("not asked as the member")
		}
		io.WriteString(w, `{"MediaContainer":{"totalSize":3,"Metadata":[
{"ratingKey":"1","updatedAt":10},
{"ratingKey":"2","updatedAt":20,"viewCount":2},
{"ratingKey":"3","updatedAt":30,"viewOffset":120000}]}}`)
	})
	got, err := c.As("member-token").Movies(context.Background(), "1")
	if err != nil {
		t.Fatal(err)
	}
	want := []Entry{{"1", 10, false}, {"2", 20, true}, {"3", 30, true}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Movies = %+v, want %+v", got, want)
	}
}

func TestHouseholdAndTokens(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v2/user":
			io.WriteString(w, `{"id":10,"title":"Owner","username":"owner"}`)
		case "/api/v2/home/users":
			io.WriteString(w, `{"users":[{"id":10,"title":"Owner"},{"id":20,"title":"Partner"},{"id":30,"username":"kid"}]}`)
		case "/api/servers/machine1/shared_servers":
			if r.Header.Get("Accept") != "application/xml" {
				t.Error("not asked for XML")
			}
			io.WriteString(w, `<?xml version="1.0" encoding="UTF-8"?>
<MediaContainer size="2">
<SharedServer id="1" username="friend" userID="40" accessToken="friend-token" name="Home"><Section key="1"/></SharedServer>
<SharedServer id="2" username="Partner" userID="20" accessToken="partner-token" name="Home"/>
</MediaContainer>`)
		default:
			t.Errorf("unexpected %s", r.URL)
			w.WriteHeader(http.StatusNotFound)
		}
	})
	members, err := c.Household(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := []Member{{ID: 10, Name: "Owner", Owner: true}, {ID: 20, Name: "Partner"}, {ID: 30, Name: "kid"}}
	if !reflect.DeepEqual(members, want) {
		t.Errorf("Household = %+v, want %+v", members, want)
	}
	tokens, err := c.Tokens(context.Background(), "machine1")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(tokens, map[int64]string{20: "partner-token", 40: "friend-token"}) {
		t.Errorf("Tokens = %v", tokens)
	}
}

func TestHouseholdAlone(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v2/user" {
			io.WriteString(w, `{"id":10,"username":"owner"}`)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	})
	members, err := c.Household(context.Background())
	if err != nil || !reflect.DeepEqual(members, []Member{{ID: 10, Name: "owner", Owner: true}}) {
		t.Errorf("Household = %+v, %v, want the owner alone", members, err)
	}
}

func TestPoster(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if r.URL.Path != "/photo/:/transcode" || q.Get("url") != "/library/metadata/1/thumb/2" || q.Get("width") != "300" {
			t.Errorf("unexpected %s", r.URL)
		}
		w.Header().Set("Content-Type", "image/jpeg")
		io.WriteString(w, "jpeg")
	})
	body, ct, err := c.Poster(context.Background(), "/library/metadata/1/thumb/2", 300, 450)
	if err != nil {
		t.Fatal(err)
	}
	defer body.Close()
	b, _ := io.ReadAll(body)
	if string(b) != "jpeg" || ct != "image/jpeg" {
		t.Errorf("Poster = %q, %q", b, ct)
	}
}

func TestWatchURL(t *testing.T) {
	got := WatchURL("4f92", "22253")
	if want := "https://app.plex.tv/desktop/#!/server/4f92/details?key=%2Flibrary%2Fmetadata%2F22253"; got != want {
		t.Errorf("WatchURL = %s, want %s", got, want)
	}
}
