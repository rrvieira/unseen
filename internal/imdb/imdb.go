// Package imdb reads IMDb's ratings of titles, from the GraphQL API its web
// site uses.
package imdb

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/rrvieira/unseen/internal/httpjson"
)

const (
	graphQLURL = "https://graphql.imdb.com/"

	// batchSize is how many titles a request asks for: the API refuses more
	// ("Too many ids. Maximum: 250").
	batchSize = 250

	// graphql.imdb.com rejects requests without this header with a 403.
	clientNameHeader = "x-imdb-client-name"
	clientName       = "imdb-web-next-localized"
)

// Rating is IMDb's rating of a title.
type Rating struct {
	// Value is from 1 to 10.
	Value float64
	Votes int
}

// Client reads IMDb.
type Client struct {
	http     *http.Client
	endpoint string
}

// New returns a Client that sends its requests through hc.
func New(hc *http.Client) *Client {
	return &Client{http: hc, endpoint: graphQLURL}
}

// Ratings returns the ratings of the titles with the given IMDb IDs, e.g.
// "tt0133093", by ID. Titles without one, or unknown, are left out.
func (c *Client) Ratings(ctx context.Context, ids []string) (map[string]Rating, error) {
	ratings := map[string]Rating{}
	for start := 0; start < len(ids); start += batchSize {
		if err := c.ratings(ctx, ids[start:min(start+batchSize, len(ids))], ratings); err != nil {
			return nil, fmt.Errorf("imdb: ratings: %w", err)
		}
	}
	return ratings, nil
}

func (c *Client) ratings(ctx context.Context, ids []string, into map[string]Rating) error {
	quoted, err := json.Marshal(ids)
	if err != nil {
		return err
	}
	query := fmt.Sprintf(`query { titles(ids: %s) { id ratingsSummary { aggregateRating voteCount } } }`, quoted)
	req, err := httpjson.NewRequest(ctx, http.MethodPost, c.endpoint, nil, map[string]string{"query": query})
	if err != nil {
		return err
	}
	req.Header.Set(clientNameHeader, clientName)

	var resp struct {
		Data struct {
			Titles []*struct {
				ID             string `json:"id"`
				RatingsSummary *struct {
					AggregateRating *float64 `json:"aggregateRating"`
					VoteCount       int      `json:"voteCount"`
				} `json:"ratingsSummary"`
			} `json:"titles"`
		} `json:"data"`
		Errors []struct {
			Message string `json:"message"`
		} `json:"errors"`
	}
	if err := httpjson.Do(c.http, req, &resp); err != nil {
		return err
	}
	if len(resp.Errors) > 0 {
		msgs := make([]string, len(resp.Errors))
		for i, e := range resp.Errors {
			msgs[i] = e.Message
		}
		return fmt.Errorf("graphql: %s", strings.Join(msgs, "; "))
	}
	for _, t := range resp.Data.Titles {
		if t == nil || t.RatingsSummary == nil || t.RatingsSummary.AggregateRating == nil {
			continue
		}
		into[t.ID] = Rating{Value: *t.RatingsSummary.AggregateRating, Votes: t.RatingsSummary.VoteCount}
	}
	return nil
}
