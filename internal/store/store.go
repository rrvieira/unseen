// Package store keeps Unseen's own state in SQLite: the settings, when each
// movie was last suggested, the last suggestions, the movies never to
// suggest, and the last members of the household obtained. Times are stored
// in UTC.
package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/rrvieira/unseen/internal/movies"
	"github.com/rrvieira/unseen/internal/plex"
	"github.com/rrvieira/unseen/internal/settings"

	_ "modernc.org/sqlite" // Registers the "sqlite" database/sql driver.
)

// migrations bring the schema up to date: migration i takes a database from
// version i, as recorded in its user_version, to version i+1. Once released,
// a migration must never change: add another one instead.
var migrations = [][]string{
	{
		// A single row: the JSON settings.Settings.
		`CREATE TABLE settings (
	id         INTEGER PRIMARY KEY CHECK (id = 1),
	value      TEXT NOT NULL,
	updated_at TIMESTAMP NOT NULL
)`,
		// Named JSON values: the Plex client ID, the members of the
		// household and the last suggestions.
		`CREATE TABLE state (
	name       TEXT PRIMARY KEY,
	value      TEXT NOT NULL,
	updated_at TIMESTAMP NOT NULL
)`,
		// When each movie was last suggested, by movies.Key.
		`CREATE TABLE suggested (
	key          TEXT PRIMARY KEY,
	title        TEXT NOT NULL,
	suggested_at TIMESTAMP NOT NULL
)`,
		// The movies never to suggest, by movies.Key.
		`CREATE TABLE hidden (
	key       TEXT PRIMARY KEY,
	title     TEXT NOT NULL,
	year      INTEGER NOT NULL,
	hidden_at TIMESTAMP NOT NULL
)`,
	},
}

// The names of the values of the state table.
const (
	stateClientID = "plexClientId"
	stateMembers  = "members"
	stateLastPick = "lastPick"
)

// Pick is a suggestion of a few movies, as stored: its fields' JSON names
// must not change.
type Pick struct {
	At time.Time `json:"at"`
	// Members, Genres and MaxMinutes are what it was asked for.
	Members    []int64  `json:"members"`
	Genres     []string `json:"genres"`
	MaxMinutes int      `json:"maxMinutes"`
	// Movies are the movies suggested, and Titles their titles, to record
	// when they were.
	Movies []movies.Key `json:"movies"`
	Titles []string     `json:"-"`
	// Matching and Repeated are those of movies.Result.
	Matching int `json:"matching"`
	Repeated int `json:"repeated"`
}

// Hidden is a movie never to suggest.
type Hidden struct {
	Key      movies.Key
	Title    string
	Year     int
	HiddenAt time.Time
}

// Store is Unseen's SQLite database.
type Store struct {
	db  *sql.DB
	now func() time.Time
}

// Open opens, creating it if needed, the SQLite database at path.
func Open(ctx context.Context, path string) (*Store, error) {
	// The settings hold a credential: a new database is made readable by
	// its owner only, and SQLite gives its -wal and -shm files the same
	// mode. If this fails, opening the database below reports why.
	if f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600); err == nil {
		_ = f.Close() // Nothing was written.
	}

	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)")
	if err != nil {
		return nil, fmt.Errorf("store: opening %s: %w", path, err)
	}
	// SQLite allows one writer at a time; a single connection avoids
	// SQLITE_BUSY errors altogether.
	db.SetMaxOpenConns(1)

	if err := migrate(ctx, db); err != nil {
		return nil, errors.Join(fmt.Errorf("store: initializing %s: %w", path, err), db.Close())
	}
	return &Store{db: db, now: time.Now}, nil
}

// migrate runs the migrations db has not run yet, each in a transaction.
func migrate(ctx context.Context, db *sql.DB) error {
	var version int
	if err := db.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&version); err != nil {
		return err
	}
	for ; version < len(migrations); version++ {
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		// PRAGMA statements take no parameters.
		for _, stmt := range append(migrations[version], fmt.Sprintf(`PRAGMA user_version = %d`, version+1)) {
			if _, err := tx.ExecContext(ctx, stmt); err != nil {
				return errors.Join(fmt.Errorf("migrating to version %d: %w", version+1, err), tx.Rollback())
			}
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	return nil
}

// Close closes the database.
func (s *Store) Close() error {
	return s.db.Close()
}

// Settings returns the settings saved last. A field that the version of
// Unseen that saved them did not have yet takes its default. It reports
// false when no settings were ever saved.
func (s *Store) Settings(ctx context.Context) (settings.Settings, bool, error) {
	var value string
	err := s.db.QueryRowContext(ctx, `SELECT value FROM settings WHERE id = 1`).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return settings.Settings{}, false, nil
	}
	if err != nil {
		return settings.Settings{}, false, fmt.Errorf("store: loading settings: %w", err)
	}
	st := settings.Defaults()
	if err := json.Unmarshal([]byte(value), &st); err != nil {
		return settings.Settings{}, false, fmt.Errorf("store: decoding settings: %w", err)
	}
	return st, true, nil
}

// SaveSettings saves st in place of the settings saved before.
func (s *Store) SaveSettings(ctx context.Context, st settings.Settings) error {
	b, err := json.Marshal(st)
	if err != nil {
		return fmt.Errorf("store: saving settings: %w", err)
	}
	if _, err := s.db.ExecContext(ctx,
		`INSERT INTO settings (id, value, updated_at) VALUES (1, ?, ?)
ON CONFLICT (id) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`,
		string(b), s.now().UTC(),
	); err != nil {
		return fmt.Errorf("store: saving settings: %w", err)
	}
	return nil
}

// PlexClientID returns how this Unseen identifies itself to Plex, which
// ties the tokens it signs in for to it: random, made on the first call and
// kept.
func (s *Store) PlexClientID(ctx context.Context) (string, error) {
	var id string
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		found, err := s.state(ctx, tx, stateClientID, &id)
		if err != nil || found {
			return err
		}
		id = "unseen-" + rand.Text()
		return s.saveState(ctx, tx, stateClientID, id)
	})
	if err != nil {
		return "", fmt.Errorf("store: Plex client ID: %w", err)
	}
	return id, nil
}

// Members returns the members of the household obtained last. It reports
// false when none ever were.
func (s *Store) Members(ctx context.Context) ([]plex.Member, bool, error) {
	var members []plex.Member
	found, err := s.state(ctx, s.db, stateMembers, &members)
	return members, found, err
}

// SaveMembers saves the members of the household obtained last.
func (s *Store) SaveMembers(ctx context.Context, members []plex.Member) error {
	return s.saveState(ctx, s.db, stateMembers, members)
}

// LastPick returns the last suggestions. It reports false when there were
// none yet.
func (s *Store) LastPick(ctx context.Context) (Pick, bool, error) {
	var p Pick
	found, err := s.state(ctx, s.db, stateLastPick, &p)
	return p, found, err
}

// SavePick saves p as the last suggestions, and records that its movies
// were suggested at its time, at once.
func (s *Store) SavePick(ctx context.Context, p Pick) error {
	p.At = p.At.UTC()
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		for i, k := range p.Movies {
			var title string
			if i < len(p.Titles) {
				title = p.Titles[i]
			}
			if _, err := tx.ExecContext(ctx,
				`INSERT INTO suggested (key, title, suggested_at) VALUES (?, ?, ?)
ON CONFLICT (key) DO UPDATE SET title = excluded.title, suggested_at = excluded.suggested_at`,
				string(k), title, p.At); err != nil {
				return err
			}
		}
		return s.saveState(ctx, tx, stateLastPick, p)
	})
	if err != nil {
		return fmt.Errorf("store: saving the suggestions: %w", err)
	}
	return nil
}

// Suggested returns when each movie suggested was last.
func (s *Store) Suggested(ctx context.Context) (map[movies.Key]time.Time, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT key, suggested_at FROM suggested`)
	if err != nil {
		return nil, fmt.Errorf("store: reading the suggested: %w", err)
	}
	defer rows.Close()
	suggested := map[movies.Key]time.Time{}
	for rows.Next() {
		var (
			key string
			at  time.Time
		)
		if err := rows.Scan(&key, &at); err != nil {
			return nil, fmt.Errorf("store: reading the suggested: %w", err)
		}
		suggested[movies.Key(key)] = at
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: reading the suggested: %w", err)
	}
	return suggested, nil
}

// Hidden returns the movies never to suggest, those hidden last first.
func (s *Store) Hidden(ctx context.Context) ([]Hidden, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT key, title, year, hidden_at FROM hidden ORDER BY hidden_at DESC, key`)
	if err != nil {
		return nil, fmt.Errorf("store: reading the hidden: %w", err)
	}
	defer rows.Close()
	hidden := []Hidden{}
	for rows.Next() {
		var (
			h   Hidden
			key string
		)
		if err := rows.Scan(&key, &h.Title, &h.Year, &h.HiddenAt); err != nil {
			return nil, fmt.Errorf("store: reading the hidden: %w", err)
		}
		h.Key = movies.Key(key)
		hidden = append(hidden, h)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: reading the hidden: %w", err)
	}
	return hidden, nil
}

// Hide records a movie never to suggest. Hiding it again changes nothing.
func (s *Store) Hide(ctx context.Context, h Hidden) error {
	if _, err := s.db.ExecContext(ctx,
		`INSERT INTO hidden (key, title, year, hidden_at) VALUES (?, ?, ?, ?) ON CONFLICT (key) DO NOTHING`,
		string(h.Key), h.Title, h.Year, h.HiddenAt.UTC()); err != nil {
		return fmt.Errorf("store: hiding %s: %w", h.Key, err)
	}
	return nil
}

// Unhide lets a hidden movie be suggested again. It reports false when it
// wasn't hidden.
func (s *Store) Unhide(ctx context.Context, key movies.Key) (bool, error) {
	res, err := s.db.ExecContext(ctx, `DELETE FROM hidden WHERE key = ?`, string(key))
	if err != nil {
		return false, fmt.Errorf("store: unhiding %s: %w", key, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("store: unhiding %s: %w", key, err)
	}
	return n > 0, nil
}

// querier is what both *sql.DB and *sql.Tx query with.
type querier interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

// state decodes the state value with the given name into v. It reports
// false when there is none.
func (s *Store) state(ctx context.Context, q querier, name string, v any) (bool, error) {
	var value string
	err := q.QueryRowContext(ctx, `SELECT value FROM state WHERE name = ?`, name).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("store: loading %s: %w", name, err)
	}
	if err := json.Unmarshal([]byte(value), v); err != nil {
		return false, fmt.Errorf("store: decoding %s: %w", name, err)
	}
	return true, nil
}

// saveState saves v as the state value with the given name.
func (s *Store) saveState(ctx context.Context, q querier, name string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return fmt.Errorf("store: saving %s: %w", name, err)
	}
	if _, err := q.ExecContext(ctx,
		`INSERT INTO state (name, value, updated_at) VALUES (?, ?, ?)
ON CONFLICT (name) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`,
		name, string(b), s.now().UTC()); err != nil {
		return fmt.Errorf("store: saving %s: %w", name, err)
	}
	return nil
}

// inTx runs f in a transaction, committed when f succeeds.
func (s *Store) inTx(ctx context.Context, f func(*sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if err := f(tx); err != nil {
		return err
	}
	return tx.Commit()
}
