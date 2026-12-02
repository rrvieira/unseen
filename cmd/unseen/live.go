package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"

	"github.com/rrvieira/unseen/internal/household"
	"github.com/rrvieira/unseen/internal/imdb"
	"github.com/rrvieira/unseen/internal/picker"
	"github.com/rrvieira/unseen/internal/plex"
	"github.com/rrvieira/unseen/internal/server"
	"github.com/rrvieira/unseen/internal/settings"
	"github.com/rrvieira/unseen/internal/store"
)

// live keeps the settings, and gives the picker and the household the
// clients they configure whenever they change. Clients are never changed:
// new ones replace them.
type live struct {
	store     *store.Store
	household *household.Household
	picker    *picker.Picker
	http      *http.Client
	logger    *slog.Logger
	// clientID identifies this Unseen to Plex.
	clientID string

	// mu serializes the changes of the settings.
	mu       sync.Mutex
	settings settings.Settings
	// signIns holds the IDs of the plex.tv PINs this Unseen asked for and
	// that didn't sign in yet: only those are checked, and the token of
	// each is handed out once.
	signIns map[int64]bool
}

// load puts the saved settings into effect. On the first start there are
// none: the defaults are saved.
func (l *live) load(ctx context.Context) error {
	clientID, err := l.store.PlexClientID(ctx)
	if err != nil {
		return err
	}
	l.clientID = clientID
	saved, found, err := l.store.Settings(ctx)
	if err != nil {
		return err
	}
	if !found {
		saved = settings.Defaults()
		if err := l.store.SaveSettings(ctx, saved); err != nil {
			return err
		}
	}

	l.mu.Lock()
	defer l.mu.Unlock()
	l.settings = saved
	if err := l.apply(saved); err != nil {
		problems, _ := settings.AsProblems(err)
		l.logger.Warn("the settings are incomplete: finish them on the web page to start",
			"fields", strings.Join(slices.Sorted(maps.Keys(problems)), ","))
	}
	return nil
}

// apply gives the picker and the household what s configures, unless s
// cannot be used. l.mu must be held.
func (l *live) apply(s settings.Settings) error {
	cfg, err := s.Config()
	if err != nil {
		return err
	}
	cfg.Plex.ClientID = l.clientID
	px := plex.New(cfg.Plex, l.http)
	l.household.SetSource(px, cfg.Plex.Token)
	l.picker.Configure(&picker.Config{
		Connection: cfg.Plex.URL + "\x00" + cfg.Plex.Token,
		Plex:       px,
		IMDb:       imdb.New(l.http),
		Household:  l.household,
		Members:    cfg.Members,
		Cooldown:   cfg.Cooldown,
	})
	return nil
}

// Settings returns the current settings.
func (l *live) Settings() settings.Settings {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.settings
}

// UpdateSettings saves the settings changed to next, and puts them into
// effect.
func (l *live) UpdateSettings(ctx context.Context, next settings.Settings) (settings.Settings, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	updated, err := l.settings.Update(next)
	if err != nil {
		return settings.Settings{}, err
	}
	if err := l.store.SaveSettings(ctx, updated); err != nil {
		return settings.Settings{}, err
	}
	l.settings = updated
	if err := l.apply(updated); err != nil {
		// Update checked them already.
		return settings.Settings{}, err
	}
	l.logger.Info("settings changed")
	return updated, nil
}

// TestPlex reaches the Plex server at p, and asks plex.tv for the members of
// the household.
func (l *live) TestPlex(ctx context.Context, p settings.Plex) (server.PlexServer, error) {
	cfg, err := l.Settings().PlexConnection(p)
	if err != nil {
		return server.PlexServer{}, err
	}
	cfg.ClientID = l.clientID
	px := plex.New(cfg, l.http)
	srv, err := px.Server(ctx)
	if err != nil {
		return server.PlexServer{}, err
	}
	// Only the owner may ask plex.tv for the tokens of the others, which
	// tell what they saw.
	account, err := px.Account(ctx)
	if err != nil {
		return server.PlexServer{}, err
	}
	if !account.Owns(srv) {
		return server.PlexServer{}, fmt.Errorf("the token is %s's, not the account that owns %s", account.Name, srv.Name)
	}
	members, err := px.Household(ctx)
	if err != nil {
		return server.PlexServer{}, err
	}
	return server.PlexServer{Name: srv.Name, Version: srv.Version, Members: members}, nil
}

// StartPlexSignIn asks plex.tv for a PIN, for the owner to let Unseen sign
// in with at the URL returned.
func (l *live) StartPlexSignIn(ctx context.Context) (server.PlexSignIn, error) {
	px := plex.New(plex.Config{ClientID: l.clientID}, l.http)
	pin, err := px.NewPin(ctx)
	if err != nil {
		return server.PlexSignIn{}, err
	}
	l.mu.Lock()
	if l.signIns == nil {
		l.signIns = map[int64]bool{}
	}
	l.signIns[pin.ID] = true
	l.mu.Unlock()
	return server.PlexSignIn{ID: pin.ID, URL: px.AuthURL(pin.Code), ExpiresAt: pin.ExpiresAt}, nil
}

// CheckPlexSignIn tells whether the owner let the PIN with the given ID sign
// in, and returns its token, and the account's name, once they did. It
// returns plex.ErrPinExpired for a PIN this Unseen isn't waiting for.
func (l *live) CheckPlexSignIn(ctx context.Context, id int64) (server.PlexAccount, bool, error) {
	l.mu.Lock()
	waiting := l.signIns[id]
	l.mu.Unlock()
	if !waiting {
		return server.PlexAccount{}, false, plex.ErrPinExpired
	}
	px := plex.New(plex.Config{ClientID: l.clientID}, l.http)
	pin, err := px.CheckPin(ctx, id)
	if errors.Is(err, plex.ErrPinExpired) {
		l.forgetSignIn(id)
	}
	if err != nil || pin.Token == "" {
		return server.PlexAccount{}, false, err
	}
	l.forgetSignIn(id)
	account, err := plex.New(plex.Config{Token: pin.Token, ClientID: l.clientID}, l.http).Account(ctx)
	if err != nil {
		return server.PlexAccount{}, false, err
	}
	l.logger.Info("signed in to plex.tv", "account", account.Name)
	return server.PlexAccount{Token: pin.Token, Name: account.Name}, true, nil
}

func (l *live) forgetSignIn(id int64) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.signIns, id)
}
