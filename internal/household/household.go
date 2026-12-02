// Package household tells who lives in the house, the users of the Plex
// Home of the server's owner, and the token with which each reaches the
// server, which then tells what they saw. Both are asked for at most
// hourly; the last members obtained stand in when they can't be.
package household

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/rrvieira/unseen/internal/plex"
)

// maxAge is how long what was obtained is used before asking again.
const maxAge = time.Hour

// Source tells who lives in the house, and their tokens: plex.tv.
type Source interface {
	Household(ctx context.Context) ([]plex.Member, error)
	Server(ctx context.Context) (plex.Server, error)
	Tokens(ctx context.Context, machineID string) (map[int64]string, error)
}

// Store keeps the last list of members obtained.
type Store interface {
	// Members reports false when no list was ever saved.
	Members(ctx context.Context) ([]plex.Member, bool, error)
	SaveMembers(ctx context.Context, members []plex.Member) error
}

// Household keeps the members of the household. Its exported fields must
// be set before use, and not changed afterwards.
type Household struct {
	Store  Store
	Logger *slog.Logger

	// now returns the current time, which is time.Now when nil.
	now func() time.Time

	mu         sync.Mutex
	source     Source
	ownerToken string
	members    []plex.Member
	fetchedAt  time.Time
	tokens     map[int64]string
	tokensAt   time.Time
}

// SetSource sets where the members are asked for from now on, with the
// owner's token, and forgets what was obtained, so that the next call asks.
func (h *Household) SetSource(src Source, ownerToken string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.source, h.ownerToken = src, ownerToken
	h.fetchedAt, h.tokens, h.tokensAt = time.Time{}, nil, time.Time{}
}

// Members returns the members of the household, the owner first: as asked
// for in the last hour, or else as the source tells now. When it can't, the
// last list obtained stands in, as long as there is one.
func (h *Household) Members(ctx context.Context) ([]plex.Member, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.membersLocked(ctx)
}

func (h *Household) membersLocked(ctx context.Context) ([]plex.Member, error) {
	if h.members != nil && h.clock().Sub(h.fetchedAt) < maxAge {
		return h.members, nil
	}
	if h.source == nil {
		return h.last(ctx, nil)
	}
	members, err := h.source.Household(ctx)
	if err != nil {
		return h.last(ctx, err)
	}
	if !slices.Equal(members, h.members) {
		if err := h.Store.SaveMembers(ctx, members); err != nil {
			return nil, err
		}
		h.Logger.Info("household members", "members", names(members))
	}
	h.members, h.fetchedAt = members, h.clock()
	return members, nil
}

// Last returns the members obtained last, without asking, or nil if none
// were yet.
func (h *Household) Last() []plex.Member {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.members
}

// last returns the last members obtained, since fetching them failed with
// err, or returns err when there are none. h.mu must be held.
func (h *Household) last(ctx context.Context, err error) ([]plex.Member, error) {
	if h.members == nil {
		saved, found, loadErr := h.Store.Members(ctx)
		if loadErr != nil {
			return nil, loadErr
		}
		if !found {
			return nil, err
		}
		h.members = saved
	}
	if err != nil {
		h.Logger.Warn("can't ask plex.tv for the household members: the last ones obtained stand in", "error", err)
		// Asked again in a while rather than at every request.
		h.fetchedAt = h.clock().Add(-maxAge + 5*time.Minute)
	}
	return h.members, nil
}

// Token returns the token with which the member with the given ID reaches
// the server.
func (h *Household) Token(ctx context.Context, id int64) (string, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	members, err := h.membersLocked(ctx)
	if err != nil {
		return "", err
	}
	i := slices.IndexFunc(members, func(m plex.Member) bool { return m.ID == id })
	if i < 0 {
		return "", fmt.Errorf("no member of the household has the ID %d", id)
	}
	if members[i].Owner {
		return h.ownerToken, nil
	}
	if token, ok := h.tokens[id]; ok && h.clock().Sub(h.tokensAt) < maxAge {
		return token, nil
	}
	if h.source == nil {
		return "", errors.New("not set up: no Plex server")
	}
	srv, err := h.source.Server(ctx)
	if err != nil {
		return "", err
	}
	tokens, err := h.source.Tokens(ctx, srv.MachineID)
	if err != nil {
		return "", err
	}
	h.tokens, h.tokensAt = tokens, h.clock()
	token, ok := tokens[id]
	if !ok {
		return "", fmt.Errorf("plex.tv has no token of %s for this server: is it shared with them?", members[i].Name)
	}
	return token, nil
}

func (h *Household) clock() time.Time {
	if h.now != nil {
		return h.now()
	}
	return time.Now()
}

func names(members []plex.Member) []string {
	n := make([]string, len(members))
	for i, m := range members {
		n[i] = m.Name
	}
	return n
}
