package imdb

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
)

// fakeIMDb answers the titles asked for: those ending in 0 have no rating,
// and the others are rated by their last digit.
func fakeIMDb(t *testing.T, batches *[]int) *httptest.Server {
	ids := regexp.MustCompile(`"(tt\d+)"`)
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(clientNameHeader) == "" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		var body struct {
			Query string `json:"query"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		asked := ids.FindAllStringSubmatch(body.Query, -1)
		*batches = append(*batches, len(asked))
		var titles []string
		for _, m := range asked {
			id := m[1]
			last := id[len(id)-1] - '0'
			if last == 0 {
				titles = append(titles, fmt.Sprintf(`{"id":%q,"ratingsSummary":{"aggregateRating":null,"voteCount":0}}`, id))
			} else {
				titles = append(titles, fmt.Sprintf(`{"id":%q,"ratingsSummary":{"aggregateRating":%d.5,"voteCount":%d}}`, id, last, int(last)*1000))
			}
		}
		fmt.Fprintf(w, `{"data":{"titles":[%s]}}`, strings.Join(titles, ","))
	}))
}

func TestRatings(t *testing.T) {
	var batches []int
	srv := fakeIMDb(t, &batches)
	defer srv.Close()
	c := New(srv.Client())
	c.endpoint = srv.URL

	var ids []string
	for i := range 600 {
		ids = append(ids, fmt.Sprintf("tt%07d", i))
	}
	got, err := c.Ratings(context.Background(), ids)
	if err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(batches) != "[250 250 100]" {
		t.Errorf("batches = %v, want [250 250 100]", batches)
	}
	if len(got) != 540 {
		t.Errorf("got %d ratings, want 540: those ending in 0 have none", len(got))
	}
	if r := got["tt0000123"]; r != (Rating{Value: 3.5, Votes: 3000}) {
		t.Errorf("tt0000123 = %+v", r)
	}
}

func TestRatingsErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"errors":[{"message":"Too many ids. Maximum: 250, was: 500."}]}`)
	}))
	defer srv.Close()
	c := New(srv.Client())
	c.endpoint = srv.URL
	_, err := c.Ratings(context.Background(), []string{"tt0133093"})
	if err == nil || !strings.Contains(err.Error(), "Too many ids") {
		t.Errorf("err = %v, want the API's message", err)
	}
}
