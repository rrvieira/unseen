// Package plex reads a Plex Media Server: its movies, and which of them each
// member of the household saw. It also asks plex.tv who lives in the Plex
// Home of the server's owner, and for their tokens.
package plex

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/rrvieira/unseen/internal/httpjson"
	"github.com/rrvieira/unseen/internal/movies"
)

const (
	plexTV = "https://plex.tv"
	// pageSize is how many entries a request lists at most.
	pageSize = 500
	// batchSize is how many items a request reads the metadata of. 150
	// movies take the NAS 4 s and 2.8 MB.
	batchSize = 100
	// product names Unseen to Plex, as in plex.tv's list of the devices
	// signed in.
	product = "Unseen"
	// authURL is the page of plex.tv where the owner lets a PIN sign in.
	authURL = "https://app.plex.tv/auth"
)

// Config tells how to reach the server: its address, and the token of its
// owner's account, which plex.tv also takes.
type Config struct {
	URL   string
	Token string
	// ClientID identifies this Unseen to Plex, which ties the tokens it
	// signs in for to it. Each installation needs its own, kept.
	ClientID string
}

// Client reads a Plex Media Server, as the account of its token.
type Client struct {
	baseURL  string
	token    string
	clientID string
	http     *http.Client
	tvURL    string
	pageSize int
}

// New returns a Client of the server cfg tells, which sends its requests
// through hc.
func New(cfg Config, hc *http.Client) *Client {
	return &Client{
		baseURL:  strings.TrimRight(cfg.URL, "/"),
		token:    cfg.Token,
		clientID: cfg.ClientID,
		http:     hc,
		tvURL:    plexTV,
		pageSize: pageSize,
	}
}

// As returns a Client of the same server, as the account of token: the
// server tells each account what it saw.
func (c *Client) As(token string) *Client {
	other := *c
	other.token = token
	return &other
}

// Server is what a server tells about itself.
type Server struct {
	Name    string
	Version string
	// MachineID identifies it on plex.tv.
	MachineID string
	// Owner is the plex.tv user name or email of its owner, "" if it has
	// none.
	Owner string
}

// Server returns what the server tells about itself, which tells that it
// can be reached and takes the token.
func (c *Client) Server(ctx context.Context) (Server, error) {
	var r container[struct {
		FriendlyName      string `json:"friendlyName"`
		Version           string `json:"version"`
		MachineIdentifier string `json:"machineIdentifier"`
		MyPlexUsername    string `json:"myPlexUsername"`
	}]
	if err := c.get(ctx, "/", nil, &r); err != nil {
		return Server{}, err
	}
	mc := r.MediaContainer
	return Server{Name: mc.FriendlyName, Version: mc.Version, MachineID: mc.MachineIdentifier, Owner: mc.MyPlexUsername}, nil
}

// Sections returns the keys of the movie libraries.
func (c *Client) Sections(ctx context.Context) ([]string, error) {
	var r container[struct {
		Directories []struct {
			Key  string `json:"key"`
			Type string `json:"type"`
		} `json:"Directory"`
	}]
	if err := c.get(ctx, "/library/sections", nil, &r); err != nil {
		return nil, err
	}
	var keys []string
	for _, d := range r.MediaContainer.Directories {
		if d.Type == "movie" {
			keys = append(keys, d.Key)
		}
	}
	return keys, nil
}

// Entry is a movie as a library lists it, for the account of the token.
type Entry struct {
	RatingKey string
	// UpdatedAt changes whenever its metadata does.
	UpdatedAt int64
	// Seen tells whether the account watched it, played past the watched
	// threshold or marked by hand, or started it.
	Seen bool
}

// Movies lists the movies of the library with the given key.
func (c *Client) Movies(ctx context.Context, section string) ([]Entry, error) {
	type entry struct {
		RatingKey  string `json:"ratingKey"`
		UpdatedAt  int64  `json:"updatedAt"`
		ViewCount  int    `json:"viewCount"`
		ViewOffset int64  `json:"viewOffset"`
	}
	// Type 1 leaves the collections out.
	all, err := getAll[entry](ctx, c, "/library/sections/"+url.PathEscape(section)+"/all", url.Values{"type": {"1"}})
	if err != nil {
		return nil, err
	}
	entries := make([]Entry, len(all))
	for i, e := range all {
		entries[i] = Entry{RatingKey: e.RatingKey, UpdatedAt: e.UpdatedAt, Seen: e.ViewCount > 0 || e.ViewOffset > 0}
	}
	return entries, nil
}

// MoviesAs lists the movies of the library with the given key, as the
// account of token.
func (c *Client) MoviesAs(ctx context.Context, token, section string) ([]Entry, error) {
	return c.As(token).Movies(ctx, section)
}

// Metadata returns the movies with the given rating keys, as the server
// knows them. Those it doesn't hold are left out.
func (c *Client) Metadata(ctx context.Context, ratingKeys []string) ([]movies.Movie, error) {
	var all []movies.Movie
	for start := 0; start < len(ratingKeys); start += batchSize {
		batch := ratingKeys[start:min(start+batchSize, len(ratingKeys))]
		for _, k := range batch {
			if _, err := strconv.ParseUint(k, 10, 64); err != nil {
				return nil, fmt.Errorf("plex: invalid rating key %q", k)
			}
		}
		var r container[struct {
			Metadata []metadata `json:"Metadata"`
		}]
		// The server reads several items at once, their keys separated by
		// commas, which errors leave out.
		err := c.getNamed(ctx, "/library/metadata/"+strings.Join(batch, ","), fmt.Sprintf("/library/metadata/(%d movies)", len(batch)), &r)
		if httpjson.IsStatus(err, http.StatusNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		for _, m := range r.MediaContainer.Metadata {
			if m.Type == "movie" {
				all = append(all, m.movie())
			}
		}
	}
	return all, nil
}

type metadata struct {
	RatingKey string `json:"ratingKey"`
	Type      string `json:"type"`
	// PlexGUID is Plex's own ID, "guid", and GUIDs those in other
	// databases, "Guid": encoding/json prefers the field whose name matches
	// exactly.
	PlexGUID      string `json:"guid"`
	Title         string `json:"title"`
	Year          int    `json:"year"`
	Released      string `json:"originallyAvailableAt"`
	Duration      int64  `json:"duration"`
	Summary       string `json:"summary"`
	ContentRating string `json:"contentRating"`
	Thumb         string `json:"thumb"`
	Genres        []tag  `json:"Genre"`
	Collections   []tag  `json:"Collection"`
	GUIDs         guids  `json:"Guid"`
	Ratings       []struct {
		Image string  `json:"image"`
		Value float64 `json:"value"`
		Type  string  `json:"type"`
	} `json:"Rating"`
	AudienceRating      float64 `json:"audienceRating"`
	AudienceRatingImage string  `json:"audienceRatingImage"`
	Media               []struct {
		Duration int64 `json:"duration"`
	} `json:"Media"`
}

type tag struct {
	Tag  string `json:"tag"`
	GUID string `json:"guid"`
}

// guids are the IDs of an item in other databases, e.g. "imdb://tt0133093".
type guids []struct {
	ID string `json:"id"`
}

// UnmarshalJSON decodes the list of an item's "Guid", and ignores a string,
// in case encoding/json hands it Plex's own "guid", which it would without
// a field of its own, since it matches names regardless of case.
func (g *guids) UnmarshalJSON(b []byte) error {
	if len(b) > 0 && b[0] == '"' {
		return nil
	}
	type plain guids
	return json.Unmarshal(b, (*plain)(g))
}

// sagaPrefix starts the IDs of the collections Plex makes from the movie
// database it matched the movies with: the sagas. Those made by hand, like
// "Christmas", aren't.
const sagaPrefix = "plex://collection/"

// imdbRating names IMDb's rating in Plex's ratings.
const imdbRating = "imdb://image.rating"

func (m metadata) movie() movies.Movie {
	mv := movies.Movie{
		RatingKey:     m.RatingKey,
		Title:         m.Title,
		Year:          m.Year,
		Summary:       m.Summary,
		ContentRating: contentRating(m.ContentRating),
		Thumb:         m.Thumb,
	}
	for _, g := range m.GUIDs {
		if id, ok := strings.CutPrefix(g.ID, "imdb://"); ok {
			mv.IMDbID = id
		}
	}
	mv.Key = key(mv.IMDbID, m.PlexGUID, m.RatingKey)
	if t, err := time.Parse(time.DateOnly, m.Released); err == nil {
		mv.Released = t
	}
	d := m.Duration
	if d == 0 && len(m.Media) > 0 {
		d = m.Media[0].Duration
	}
	mv.Duration = time.Duration(d) * time.Millisecond
	for _, g := range m.Genres {
		mv.Genres = append(mv.Genres, g.Tag)
	}
	for _, c := range m.Collections {
		if strings.HasPrefix(c.GUID, sagaPrefix) {
			mv.Collections = append(mv.Collections, movies.Collection{ID: c.GUID, Title: c.Tag})
		}
	}
	// IMDb's own rating replaces this one, with its votes, once read.
	for _, r := range m.Ratings {
		if r.Image == imdbRating && r.Type == "audience" {
			mv.Rating = r.Value
		}
	}
	if mv.Rating == 0 && m.AudienceRatingImage == imdbRating {
		mv.Rating = m.AudienceRating
	}
	return mv
}

// key returns the key of a movie: its IMDb ID, or else Plex's ID of it, or
// else the server's.
func key(imdbID, plexGUID, ratingKey string) movies.Key {
	if imdbID != "" {
		return movies.Key(imdbID)
	}
	if id, ok := strings.CutPrefix(plexGUID, "plex://movie/"); ok && id != "" && !strings.Contains(id, "/") {
		return movies.Key("plex-" + id)
	}
	return movies.Key("rk-" + ratingKey)
}

// contentRating returns an age rating without the country Plex prefixes it
// with, e.g. "M/16" for "pt/M/16".
func contentRating(r string) string {
	if country, rest, ok := strings.Cut(r, "/"); ok && len(country) == 2 && rest != "" {
		return rest
	}
	return r
}

// Poster returns the poster at thumb, a path on the server, scaled to fit
// width by height, and its media type. The caller closes it.
func (c *Client) Poster(ctx context.Context, thumb string, width, height int) (io.ReadCloser, string, error) {
	q := url.Values{
		"url":     {thumb},
		"width":   {strconv.Itoa(width)},
		"height":  {strconv.Itoa(height)},
		"minSize": {"1"},
		"upscale": {"1"},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+"/photo/:/transcode?"+q.Encode(), nil)
	if err != nil {
		return nil, "", fmt.Errorf("plex: poster: %w", err)
	}
	c.identify(req)
	resp, err := c.http.Do(req)
	if err != nil {
		if ue, ok := errors.AsType[*url.Error](err); ok {
			err = ue.Err
		}
		return nil, "", fmt.Errorf("plex: poster: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, "", fmt.Errorf("plex: poster: %w", &httpjson.StatusError{StatusCode: resp.StatusCode})
	}
	return resp.Body, resp.Header.Get("Content-Type"), nil
}

type container[T any] struct {
	MediaContainer T `json:"MediaContainer"`
}

// getAll lists every entry at path, a page at a time.
func getAll[T any](ctx context.Context, c *Client, path string, query url.Values) ([]T, error) {
	var all []T
	for start := 0; ; {
		q := url.Values{}
		maps.Copy(q, query)
		q.Set("X-Plex-Container-Start", strconv.Itoa(start))
		q.Set("X-Plex-Container-Size", strconv.Itoa(c.pageSize))
		var page container[struct {
			TotalSize int `json:"totalSize"`
			Metadata  []T `json:"Metadata"`
		}]
		if err := c.get(ctx, path, q, &page); err != nil {
			return nil, err
		}
		got := page.MediaContainer.Metadata
		all = append(all, got...)
		start += len(got)
		if len(got) < c.pageSize || start >= page.MediaContainer.TotalSize {
			return all, nil
		}
	}
}

// get decodes the JSON the server answers at path. The token goes in a
// header, so that it is never part of a URL that errors may tell.
func (c *Client) get(ctx context.Context, path string, query url.Values, out any) error {
	req, err := httpjson.NewRequest(ctx, http.MethodGet, c.baseURL+path, query, nil)
	if err != nil {
		return fmt.Errorf("plex: GET %s: %w", path, err)
	}
	return c.do(req, path, out)
}

// getNamed is get, with errors that tell name in place of path.
func (c *Client) getNamed(ctx context.Context, path, name string, out any) error {
	req, err := httpjson.NewRequest(ctx, http.MethodGet, c.baseURL+path, nil, nil)
	if err != nil {
		return fmt.Errorf("plex: GET %s: %w", name, err)
	}
	return c.do(req, name, out)
}

func (c *Client) do(req *http.Request, name string, out any) error {
	c.identify(req)
	if err := httpjson.Do(c.http, req, out); err != nil {
		return fmt.Errorf("plex: GET %s: %w", name, err)
	}
	return nil
}

// identify adds to req the token, if any, and who sends it, as every Plex
// client does.
func (c *Client) identify(req *http.Request) {
	if c.token != "" {
		req.Header.Set("X-Plex-Token", c.token)
	}
	req.Header.Set("X-Plex-Client-Identifier", c.clientID)
	req.Header.Set("X-Plex-Product", product)
	req.Header.Set("X-Plex-Device-Name", product)
}

// Member is someone who lives in the house: a user of the Plex Home of the
// server's owner.
type Member struct {
	// ID is their plex.tv account's.
	ID    int64  `json:"id"`
	Name  string `json:"name"`
	Owner bool   `json:"owner,omitempty"`
}

// Household returns the users of the Plex Home of the token's account, the
// server's owner, which plex.tv knows: the owner first.
func (c *Client) Household(ctx context.Context) ([]Member, error) {
	owner, err := c.account(ctx)
	if err != nil {
		return nil, err
	}
	members := []Member{{ID: owner.ID, Name: owner.name(), Owner: true}}
	var home struct {
		Users []tvUser `json:"users"`
	}
	err = c.tv(ctx, http.MethodGet, "/api/v2/home/users", nil, &home)
	if httpjson.IsStatus(err, http.StatusNotFound) {
		// Not in a Plex Home: the owner lives alone.
		return members, nil
	}
	if err != nil {
		return nil, err
	}
	for _, u := range home.Users {
		if u.ID != owner.ID {
			members = append(members, Member{ID: u.ID, Name: u.name()})
		}
	}
	return members, nil
}

// Tokens returns the tokens with which the accounts the server with the
// given machine ID is shared with, Plex Home users included, reach it, by
// account ID. Only its owner may ask. The owner's own isn't among them.
func (c *Client) Tokens(ctx context.Context, machineID string) (map[int64]string, error) {
	path := "/api/servers/" + url.PathEscape(machineID) + "/shared_servers"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.tvURL+path, nil)
	if err != nil {
		return nil, fmt.Errorf("plex.tv: GET %s: %w", path, err)
	}
	c.identify(req)
	// This older API only answers in XML.
	req.Header.Set("Accept", "application/xml")
	resp, err := c.http.Do(req)
	if err != nil {
		if ue, ok := errors.AsType[*url.Error](err); ok {
			err = ue.Err
		}
		return nil, fmt.Errorf("plex.tv: GET %s: %w", path, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		// The body may hold nothing useful, but never a token.
		return nil, fmt.Errorf("plex.tv: GET %s: %w", path, &httpjson.StatusError{StatusCode: resp.StatusCode})
	}
	var r struct {
		Shared []struct {
			UserID      int64  `xml:"userID,attr"`
			AccessToken string `xml:"accessToken,attr"`
		} `xml:"SharedServer"`
	}
	if err := xml.NewDecoder(resp.Body).Decode(&r); err != nil {
		return nil, fmt.Errorf("plex.tv: GET %s: decoding response: %w", path, err)
	}
	tokens := map[int64]string{}
	for _, s := range r.Shared {
		if s.AccessToken != "" {
			tokens[s.UserID] = s.AccessToken
		}
	}
	return tokens, nil
}

type tvUser struct {
	ID       int64  `json:"id"`
	Title    string `json:"title"`
	Username string `json:"username"`
	Email    string `json:"email"`
}

func (u tvUser) name() string {
	if u.Title != "" {
		return u.Title
	}
	if u.Username != "" {
		return u.Username
	}
	return strconv.FormatInt(u.ID, 10)
}

// account returns the account of the token.
func (c *Client) account(ctx context.Context) (tvUser, error) {
	var u tvUser
	err := c.tv(ctx, http.MethodGet, "/api/v2/user", nil, &u)
	return u, err
}

// Account is a plex.tv account.
type Account struct {
	// Name is how Plex shows it.
	Name     string
	Username string
	Email    string
}

// Owns tells whether the account owns srv.
func (a Account) Owns(srv Server) bool {
	return srv.Owner != "" && (strings.EqualFold(srv.Owner, a.Username) || strings.EqualFold(srv.Owner, a.Email))
}

// Account returns the account of the token, as plex.tv tells.
func (c *Client) Account(ctx context.Context) (Account, error) {
	u, err := c.account(ctx)
	if err != nil {
		return Account{}, err
	}
	return Account{Name: u.name(), Username: u.Username, Email: u.Email}, nil
}

func (c *Client) tv(ctx context.Context, method, path string, query url.Values, out any) error {
	req, err := httpjson.NewRequest(ctx, method, c.tvURL+path, query, nil)
	if err != nil {
		return fmt.Errorf("plex.tv: %s %s: %w", method, path, err)
	}
	c.identify(req)
	if err := httpjson.Do(c.http, req, out); err != nil {
		return fmt.Errorf("plex.tv: %s %s: %w", method, path, err)
	}
	return nil
}

// Pin is a request to sign in to plex.tv: once the owner lets it, at its
// AuthURL, it holds a token of their own for Unseen, which plex.tv lists
// among their devices, to revoke apart from the others.
type Pin struct {
	ID   int64
	Code string
	// Token is "" until the owner lets the PIN sign in.
	Token     string
	ExpiresAt time.Time
}

// ErrPinExpired is returned for a PIN plex.tv no longer knows.
var ErrPinExpired = errors.New("plex.tv: the sign-in expired: start again")

type pin struct {
	ID        int64     `json:"id"`
	Code      string    `json:"code"`
	AuthToken *string   `json:"authToken"`
	ExpiresAt time.Time `json:"expiresAt"`
}

func (p pin) pin() Pin {
	r := Pin{ID: p.ID, Code: p.Code, ExpiresAt: p.ExpiresAt}
	if p.AuthToken != nil {
		r.Token = *p.AuthToken
	}
	return r
}

// NewPin asks plex.tv for a PIN to sign in with. It needs no token.
func (c *Client) NewPin(ctx context.Context) (Pin, error) {
	var p pin
	if err := c.tv(ctx, http.MethodPost, "/api/v2/pins", url.Values{"strong": {"true"}}, &p); err != nil {
		return Pin{}, err
	}
	return p.pin(), nil
}

// CheckPin returns the PIN with the given ID, with its token once the owner
// let it sign in. It returns ErrPinExpired once plex.tv forgot it.
func (c *Client) CheckPin(ctx context.Context, id int64) (Pin, error) {
	var p pin
	err := c.tv(ctx, http.MethodGet, "/api/v2/pins/"+strconv.FormatInt(id, 10), nil, &p)
	if httpjson.IsStatus(err, http.StatusNotFound) {
		return Pin{}, ErrPinExpired
	}
	if err != nil {
		return Pin{}, err
	}
	return p.pin(), nil
}

// AuthURL returns the page where the owner lets the PIN with the given code
// sign in, as Unseen.
func (c *Client) AuthURL(code string) string {
	q := url.Values{"clientID": {c.clientID}, "code": {code}, "context[device][product]": {product}}
	// plex.tv reads them from the fragment.
	return authURL + "#?" + q.Encode()
}

// WatchURL returns the page of app.plex.tv that shows the item with the
// given rating key, of the server with the given machine ID, from which it
// is played.
func WatchURL(machineID, ratingKey string) string {
	return "https://app.plex.tv/desktop/#!/server/" + url.PathEscape(machineID) + "/details?key=" + url.QueryEscape("/library/metadata/"+ratingKey)
}
