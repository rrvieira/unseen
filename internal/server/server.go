// Package server serves the web UI, where the household gets movies
// suggested and the owner sets Unseen up, and the JSON API behind it.
package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/rrvieira/unseen/internal/movies"
	"github.com/rrvieira/unseen/internal/picker"
	"github.com/rrvieira/unseen/internal/plex"
	"github.com/rrvieira/unseen/internal/settings"
	"github.com/rrvieira/unseen/internal/store"
)

const (
	// maxBody bounds the size of request bodies.
	maxBody = 64 << 10
	// The size posters are scaled to fit: twice what the page shows, for
	// screens of high density.
	posterWidth, posterHeight = 600, 900
)

// Picker suggests movies.
type Picker interface {
	Status() picker.Status
	Refresh(ctx context.Context) error
	Suggest(ctx context.Context, req picker.Request) (picker.Suggestions, error)
	Last(ctx context.Context) (picker.Suggestions, bool, error)
	Genres() []picker.Genre
	Members(ctx context.Context) ([]plex.Member, []int64, error)
	Hide(ctx context.Context, key movies.Key) error
	Unhide(ctx context.Context, key movies.Key) error
	Hidden(ctx context.Context) ([]store.Hidden, error)
	Poster(ctx context.Context, ratingKey string, width, height int) (io.ReadCloser, string, error)
}

// Household tells who lives in the house.
type Household interface {
	Last() []plex.Member
}

// PlexServer is what a test of the connection to Plex finds.
type PlexServer struct {
	Name    string
	Version string
	Members []plex.Member
}

// PlexSignIn is a sign-in to plex.tv under way: the owner lets it at URL.
type PlexSignIn struct {
	ID        int64
	URL       string
	ExpiresAt time.Time
}

// PlexAccount is what a sign-in to plex.tv got: a token of the account, and
// its name.
type PlexAccount struct {
	Token string
	Name  string
}

// SettingsService keeps the settings, and puts changes to them into effect.
type SettingsService interface {
	Settings() settings.Settings
	// UpdateSettings changes the settings to s, as settings.Settings.Update
	// does, and returns them as saved. It returns settings.Problems, and
	// changes nothing, when s cannot be used.
	UpdateSettings(ctx context.Context, s settings.Settings) (settings.Settings, error)
	// TestPlex reaches the Plex server at p, and plex.tv, with the saved
	// token when p has none. It returns settings.Problems when p cannot be
	// used.
	TestPlex(ctx context.Context, p settings.Plex) (PlexServer, error)
	// StartPlexSignIn asks plex.tv for a PIN to sign in with.
	StartPlexSignIn(ctx context.Context) (PlexSignIn, error)
	// CheckPlexSignIn tells whether the sign-in with the given ID is done,
	// with what it got once it is. It returns plex.ErrPinExpired for one
	// that isn't waiting.
	CheckPlexSignIn(ctx context.Context, id int64) (PlexAccount, bool, error)
}

// Services are what the API relies on.
type Services struct {
	Picker    Picker
	Household Household
	Settings  SettingsService
}

type server struct {
	Services
	logger *slog.Logger
}

// New returns the handler of the web UI and of its API, which relies on svc.
// assets holds the built UI and must contain index.html.
func New(svc Services, assets fs.FS, logger *slog.Logger) (http.Handler, error) {
	ui, err := spa(assets)
	if err != nil {
		return nil, err
	}
	s := &server{Services: svc, logger: logger}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/health", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write([]byte("ok"))
	})
	mux.HandleFunc("GET /api/status", s.status)
	mux.HandleFunc("POST /api/refresh", s.refresh)
	mux.HandleFunc("GET /api/picks", s.picks)
	mux.HandleFunc("POST /api/picks", s.suggest)
	mux.HandleFunc("GET /api/posters/{ratingKey}/{version}", s.poster)
	mux.HandleFunc("GET /api/hidden", s.hidden)
	mux.HandleFunc("POST /api/hidden", s.hide)
	mux.HandleFunc("DELETE /api/hidden/{key}", s.unhide)
	mux.HandleFunc("GET /api/settings", s.settings)
	mux.HandleFunc("PUT /api/settings", s.updateSettings)
	mux.HandleFunc("POST /api/settings/plex/test", s.testPlex)
	mux.HandleFunc("POST /api/settings/plex/signin", s.startPlexSignIn)
	mux.HandleFunc("GET /api/settings/plex/signin/{id}", s.checkPlexSignIn)
	for _, method := range []string{http.MethodGet, http.MethodPost, http.MethodPut, http.MethodDelete} {
		mux.HandleFunc(method+" /api/", func(w http.ResponseWriter, r *http.Request) {
			writeError(w, http.StatusNotFound, "not found")
		})
	}
	mux.Handle("GET /", ui)

	// Other sites can't have browsers send Unseen requests that change
	// anything.
	cop := http.NewCrossOriginProtection()
	cop.SetDenyHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeError(w, http.StatusForbidden, "cross-origin requests are not allowed")
	}))
	return withHeaders(cop.Handler(mux)), nil
}

func (s *server) status(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.statusJSON())
}

func (s *server) statusJSON() statusJSON {
	st := s.Picker.Status()
	members := s.Household.Last()
	if members == nil {
		members = []plex.Member{}
	}
	return statusJSON{
		Configured: st.Configured,
		Members:    members,
		Library: libraryJSON{
			Reading:      st.Reading,
			ReadAt:       timePtr(st.ReadAt),
			Next:         timePtr(st.Next),
			Error:        st.Error,
			Movies:       st.Movies,
			RatedAt:      timePtr(st.RatedAt),
			RatingsError: st.RatingsError,
		},
	}
}

// refresh reads the library now, and answers once it is read.
func (s *server) refresh(w http.ResponseWriter, r *http.Request) {
	if s.writePickerError(w, "reading the library", s.Picker.Refresh(r.Context())) {
		return
	}
	writeJSON(w, http.StatusOK, s.statusJSON())
}

// picks answers with what the page of suggestions needs: who may watch,
// the genres, and the last suggestions.
func (s *server) picks(w http.ResponseWriter, r *http.Request) {
	members, defaults, err := s.Picker.Members(r.Context())
	if s.writePickerError(w, "listing the members", err) {
		return
	}
	resp := picksJSON{
		Members:        members,
		DefaultMembers: defaults,
		Genres:         []genreJSON{},
		CooldownDays:   s.Settings.Settings().Picks.CooldownDays,
	}
	for _, g := range s.Picker.Genres() {
		resp.Genres = append(resp.Genres, genreJSON{Name: g.Name, Movies: g.Movies})
	}
	last, found, err := s.Picker.Last(r.Context())
	if err != nil && !errors.Is(err, picker.ErrNotReady) {
		s.writePickerError(w, "loading the last suggestions", err)
		return
	}
	if found {
		resp.Last = suggestionsToJSON(last)
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *server) suggest(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Members    []int64  `json:"members"`
		Genres     []string `json:"genres"`
		MaxMinutes int      `json:"maxMinutes"`
	}
	if !decodeBody(w, r, &body) {
		return
	}
	got, err := s.Picker.Suggest(r.Context(), picker.Request(body))
	if s.writePickerError(w, "suggesting", err) {
		return
	}
	writeJSON(w, http.StatusOK, suggestionsToJSON(got))
}

// poster answers with the poster of a movie, which the page can't get from
// Plex itself, since that takes the token.
func (s *server) poster(w http.ResponseWriter, r *http.Request) {
	ratingKey := r.PathValue("ratingKey")
	if _, err := strconv.ParseUint(ratingKey, 10, 64); err != nil {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	body, contentType, err := s.Picker.Poster(r.Context(), ratingKey, posterWidth, posterHeight)
	if err != nil {
		if errors.Is(err, picker.ErrNotFound) || errors.Is(err, picker.ErrNotReady) || errors.Is(err, picker.ErrNotConfigured) {
			writeError(w, http.StatusNotFound, "not found")
		} else if !errors.Is(err, context.Canceled) {
			s.logger.Warn("getting a poster", "ratingKey", ratingKey, "error", err)
			writeError(w, http.StatusBadGateway, err.Error())
		}
		return
	}
	defer body.Close()
	if !strings.HasPrefix(contentType, "image/") {
		contentType = "image/jpeg"
	}
	w.Header().Set("Content-Type", contentType)
	// Its address changes with it.
	w.Header().Set("Cache-Control", "private, max-age=31536000, immutable")
	// A failed copy means the client went away: there is nothing to do.
	_, _ = io.Copy(w, body)
}

func (s *server) hidden(w http.ResponseWriter, r *http.Request) {
	list, err := s.Picker.Hidden(r.Context())
	if s.writePickerError(w, "listing the hidden", err) {
		return
	}
	writeJSON(w, http.StatusOK, hiddenToJSON(list))
}

func (s *server) hide(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Key movies.Key `json:"key"`
	}
	if !decodeBody(w, r, &body) {
		return
	}
	if s.writePickerError(w, "hiding", s.Picker.Hide(r.Context(), body.Key)) {
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *server) unhide(w http.ResponseWriter, r *http.Request) {
	if s.writePickerError(w, "unhiding", s.Picker.Unhide(r.Context(), movies.Key(r.PathValue("key")))) {
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *server) settings(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, settingsToJSON(s.Settings.Settings()))
}

// updateSettings replaces the settings. Those left out of the request keep
// their values, as does the token left empty.
func (s *server) updateSettings(w http.ResponseWriter, r *http.Request) {
	next, _ := s.Settings.Settings().Redacted()
	if !decodeBody(w, r, &next) {
		return
	}
	saved, err := s.Settings.UpdateSettings(r.Context(), next)
	if problems, ok := settings.AsProblems(err); ok {
		writeProblems(w, problems)
		return
	}
	if err != nil {
		s.internalError(w, "saving settings", err)
		return
	}
	writeJSON(w, http.StatusOK, settingsToJSON(saved))
}

func (s *server) testPlex(w http.ResponseWriter, r *http.Request) {
	var p settings.Plex
	if !decodeBody(w, r, &p) {
		return
	}
	found, err := s.Settings.TestPlex(r.Context(), p)
	if s.writeTestError(w, "plex", err) {
		return
	}
	writeJSON(w, http.StatusOK, plexTestJSON(found))
}

func (s *server) startPlexSignIn(w http.ResponseWriter, r *http.Request) {
	si, err := s.Settings.StartPlexSignIn(r.Context())
	if s.writeTestError(w, "plex.tv", err) {
		return
	}
	writeJSON(w, http.StatusOK, plexSignInJSON(si))
}

// checkPlexSignIn tells whether the owner let Unseen sign in. Once they
// did, it answers with the token, once, for the page to save it with the
// settings.
func (s *server) checkPlexSignIn(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeError(w, http.StatusBadRequest, "invalid sign-in ID")
		return
	}
	account, done, err := s.Settings.CheckPlexSignIn(r.Context(), id)
	if errors.Is(err, plex.ErrPinExpired) {
		writeError(w, http.StatusGone, "The sign-in expired: start again")
		return
	}
	if s.writeTestError(w, "plex.tv", err) {
		return
	}
	writeJSON(w, http.StatusOK, plexAccountJSON{Done: done, Token: account.Token, Account: account.Name})
}

// writeTestError replies with the error of a test of a connection, if not
// nil, and reports whether it did.
func (s *server) writeTestError(w http.ResponseWriter, name string, err error) bool {
	if err == nil {
		return false
	}
	if problems, ok := settings.AsProblems(err); ok {
		writeProblems(w, problems)
		return true
	}
	s.logger.Warn("testing a connection", "service", name, "error", err)
	writeError(w, http.StatusBadGateway, err.Error())
	return true
}

// writePickerError replies with err, if not nil, and reports whether it
// did.
func (s *server) writePickerError(w http.ResponseWriter, doing string, err error) bool {
	if err == nil {
		return false
	}
	if ie, ok := errors.AsType[*picker.InvalidError](err); ok {
		writeError(w, http.StatusBadRequest, ie.Error())
		return true
	}
	switch {
	case errors.Is(err, picker.ErrNotConfigured):
		writeError(w, http.StatusConflict, "Unseen isn't set up yet: finish its settings first")
	case errors.Is(err, picker.ErrNotReady):
		writeError(w, http.StatusConflict, "The library wasn't read yet: try again in a moment")
	case errors.Is(err, picker.ErrNotFound):
		writeError(w, http.StatusNotFound, "Not found: reload the page")
	case errors.Is(err, context.Canceled):
		// The client went away.
	default:
		// Plex or plex.tv failed.
		s.logger.Error(doing, "error", err)
		writeError(w, http.StatusBadGateway, err.Error())
	}
	return true
}

func (s *server) internalError(w http.ResponseWriter, doing string, err error) {
	s.logger.Error(doing, "error", err)
	writeError(w, http.StatusInternalServerError, err.Error())
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	// A failed write means the client went away: there is nothing to do.
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

// writeProblems replies that the request has problems, by field.
func writeProblems(w http.ResponseWriter, problems map[string]string) {
	writeJSON(w, http.StatusUnprocessableEntity, map[string]any{
		"error":    "Some fields are missing or invalid",
		"problems": problems,
	})
}

// decodeBody decodes the JSON body of r into v. When it can't, it replies with
// an error and returns false.
func decodeBody(w http.ResponseWriter, r *http.Request, v any) bool {
	if mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); mt != "application/json" {
		writeError(w, http.StatusUnsupportedMediaType, "expected a JSON body")
		return false
	}
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody))
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return false
	}
	return true
}

func withHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "SAMEORIGIN")
		h.Set("Referrer-Policy", "same-origin")
		next.ServeHTTP(w, r)
	})
}

// spa serves the built web UI. Paths that aren't files in assets get
// index.html, so the UI can route /settings itself.
func spa(assets fs.FS) (http.Handler, error) {
	index, err := fs.ReadFile(assets, "index.html")
	if err != nil {
		return nil, fmt.Errorf("server: loading the web UI: %w", err)
	}
	files := http.FileServerFS(assets)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(r.URL.Path, "/")
		if info, err := fs.Stat(assets, name); err == nil && info.Mode().IsRegular() && name != "index.html" {
			if strings.HasPrefix(name, "assets/") {
				// Vite names assets after their content.
				w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			}
			files.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		_, _ = w.Write(index)
	}), nil
}
