// Package settings holds what Unseen is set up with on its web page: how to
// reach Plex, who watches unless the page says otherwise, and how long a
// suggestion stays away. They are saved in the database, and can change
// while Unseen runs.
package settings

import (
	"errors"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/rrvieira/unseen/internal/plex"
)

// Settings are the settings as saved and edited. They are stored as JSON:
// their field names must not change.
type Settings struct {
	Plex  Plex  `json:"plex"`
	Picks Picks `json:"picks"`
}

// Plex tells how to reach the Plex Media Server.
type Plex struct {
	URL string `json:"url"`
	// Token is the token of the server owner's account.
	Token string `json:"token"`
}

// Picks tells how movies are suggested.
type Picks struct {
	// Members are the plex.tv account IDs of who watches, unless the page
	// says otherwise: the owner when there are none.
	Members []int64 `json:"members"`
	// CooldownDays is how long a movie suggested stays off the suggestions,
	// unless too few others are left.
	CooldownDays int `json:"cooldownDays"`
}

// maxCooldownDays bounds Picks.CooldownDays.
const maxCooldownDays = 365

// Defaults returns the settings Unseen starts with. Plex has no default.
func Defaults() Settings {
	return Settings{Picks: Picks{Members: []int64{}, CooldownDays: 7}}
}

// Config is what valid settings configure.
type Config struct {
	Plex plex.Config
	// Members are who watches by default, none for the owner.
	Members  []int64
	Cooldown time.Duration
}

// Config returns what s configures, or Problems telling what is missing or
// invalid in it.
func (s Settings) Config() (Config, error) {
	s = s.Normalized()
	c := checker{problems: Problems{}}
	cfg := Config{
		Plex:    plex.Config{URL: c.url("plex.url", s.Plex.URL), Token: c.required("plex.token", s.Plex.Token)},
		Members: s.Picks.Members,
	}
	if d := s.Picks.CooldownDays; d < 0 || d > maxCooldownDays {
		c.problems.add("picks.cooldownDays", fmt.Sprintf("Enter from 0 to %d days", maxCooldownDays))
	} else {
		cfg.Cooldown = time.Duration(d) * 24 * time.Hour
	}
	if len(c.problems) > 0 {
		return Config{}, c.problems
	}
	return cfg, nil
}

// Update returns next, as it replaces s. The Plex token left empty in next
// is kept from s, unless the address changed: since the web page has no
// authentication, anyone who can reach it could otherwise have it sent
// elsewhere. It returns Problems when next cannot be used, in which case
// nothing must change.
func (s Settings) Update(next Settings) (Settings, error) {
	cur, next := s.Normalized(), next.Normalized()
	problems := Problems{}
	var ok bool
	if next.Plex.Token, ok = keep(cur.Plex.URL, cur.Plex.Token, next.Plex.URL, next.Plex.Token); !ok {
		problems.add("plex.token", "Enter the token again, since the address changed")
	}
	if _, err := next.Config(); err != nil {
		if invalid, ok := AsProblems(err); ok {
			for field, msg := range invalid {
				problems.add(field, msg)
			}
		}
	}
	if len(problems) > 0 {
		return Settings{}, problems
	}
	return next, nil
}

// PlexConnection returns how to reach the Plex server at p, before s is
// changed to it: a token left empty is that of s, as Update keeps it. It
// returns Problems when p cannot be used.
func (s Settings) PlexConnection(p Plex) (plex.Config, error) {
	cur := s.Normalized().Plex
	p = Settings{Plex: p}.Normalized().Plex
	c := checker{problems: Problems{}}
	token, ok := keep(cur.URL, cur.Token, p.URL, p.Token)
	if !ok {
		c.problems.add("plex.token", "Enter the token again, since the address changed")
	}
	cfg := plex.Config{URL: c.url("plex.url", p.URL), Token: c.required("plex.token", token)}
	if len(c.problems) > 0 {
		return plex.Config{}, c.problems
	}
	return cfg, nil
}

// keep returns the secret to use with nextURL: nextSecret, or else the
// current one while the address stays the same. It reports false when the
// address changed, with no secret given, while there was one: it must be
// given again.
func keep(curURL, curSecret, nextURL, nextSecret string) (string, bool) {
	switch {
	case nextSecret != "":
		return nextSecret, true
	case nextURL != curURL:
		return "", curSecret == ""
	default:
		return curSecret, true
	}
}

// Redacted returns a copy of s without its credentials, which never leave
// Unseen, and tells which of them are set, by field.
func (s Settings) Redacted() (Settings, map[string]bool) {
	set := map[string]bool{"plex.token": s.Plex.Token != ""}
	s.Plex.Token = ""
	return s, set
}

// Normalized returns s with surrounding spaces trimmed, an address without
// a trailing slash, and each member once.
func (s Settings) Normalized() Settings {
	s.Plex.URL = strings.TrimRight(strings.TrimSpace(s.Plex.URL), "/")
	s.Plex.Token = strings.TrimSpace(s.Plex.Token)
	members := []int64{}
	for _, id := range s.Picks.Members {
		if !slices.Contains(members, id) {
			members = append(members, id)
		}
	}
	s.Picks.Members = members
	return s
}

// Problems tells what is missing or invalid in settings, by field. Fields are
// named by their JSON path, e.g. "plex.url", and the messages are shown on
// the web page as they are.
type Problems map[string]string

func (p Problems) Error() string {
	var b strings.Builder
	b.WriteString("invalid settings")
	for i, field := range slices.Sorted(maps.Keys(p)) {
		sep := "; "
		if i == 0 {
			sep = ": "
		}
		fmt.Fprintf(&b, "%s%s: %s", sep, field, p[field])
	}
	return b.String()
}

// add records a problem of field, unless it has one already.
func (p Problems) add(field, msg string) {
	if _, ok := p[field]; !ok {
		p[field] = msg
	}
}

// AsProblems returns the Problems err holds, if any.
func AsProblems(err error) (Problems, bool) {
	return errors.AsType[Problems](err)
}

// checker checks values and collects what is wrong with them.
type checker struct {
	problems Problems
}

func (c *checker) required(field, v string) string {
	if v == "" {
		c.problems.add(field, "Required")
	}
	return v
}

func (c *checker) url(field, v string) string {
	if c.required(field, v) == "" {
		return ""
	}
	if u, err := url.Parse(v); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		c.problems.add(field, "Enter an address starting with http:// or https://")
	}
	return v
}
