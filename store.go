package main

import (
	"database/sql"
	"strings"
	"time"

	_ "github.com/mattn/go-sqlite3"
)

// Issue states in the seen table.
const (
	stateBaseline = "baseline" // existed before we started watching
	statePending  = "pending"  // waiting to be alerted
	stateSent     = "sent"
	stateSkipped  = "skipped" // too old to be worth alerting
)

type Store struct{ db *sql.DB }

type Pending struct {
	Repo    string
	Number  int
	Title   string
	URL     string
	Labels  string
	Comment int
	FoundAt time.Time
}

func openStore(path string) (*Store, error) {
	db, err := sql.Open("sqlite3", path+"?_busy_timeout=5000&_journal_mode=WAL&_synchronous=FULL")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	_, err = db.Exec(`
CREATE TABLE IF NOT EXISTS seen (
  repo TEXT NOT NULL, number INTEGER NOT NULL, title TEXT, url TEXT, labels TEXT,
  comments INTEGER, state TEXT NOT NULL, found_at INTEGER NOT NULL,
  PRIMARY KEY (repo, number));
CREATE TABLE IF NOT EXISTS baseline (repo TEXT NOT NULL, label TEXT NOT NULL, PRIMARY KEY (repo, label));
CREATE TABLE IF NOT EXISTS etags (url TEXT PRIMARY KEY, etag TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS repos (name TEXT PRIMARY KEY COLLATE NOCASE, priority INTEGER NOT NULL, labels TEXT NOT NULL);`)
	if err != nil {
		db.Close()
		return nil, err
	}
	return &Store{db}, nil
}

func (s *Store) Close() error { return s.db.Close() }

func (s *Store) Baselined(repo, label string) (bool, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM baseline WHERE repo=? AND label=?`, repo, label).Scan(&n)
	return n > 0, err
}

func (s *Store) ETag(url string) string {
	var e string
	_ = s.db.QueryRow(`SELECT etag FROM etags WHERE url=?`, url).Scan(&e)
	return e
}

// Save records one poll result atomically: the issues, the ETag and, on the
// first run, the baseline marker. Already known issues are left untouched.
func (s *Store) Save(repo, label, url, etag string, issues []Issue, first bool) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	state := statePending
	if first {
		state = stateBaseline
	}
	for _, i := range issues {
		if _, err := tx.Exec(`INSERT OR IGNORE INTO seen VALUES (?,?,?,?,?,?,?,?)`,
			repo, i.Number, i.Title, i.HTMLURL, i.labelNames(), i.Comments, state, time.Now().Unix()); err != nil {
			return err
		}
	}
	if first {
		if _, err := tx.Exec(`INSERT OR IGNORE INTO baseline VALUES (?,?)`, repo, label); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`INSERT OR REPLACE INTO etags VALUES (?,?)`, url, etag); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) Pending() ([]Pending, error) {
	rows, err := s.db.Query(`SELECT repo, number, title, url, labels, comments, found_at FROM seen
WHERE state=? ORDER BY found_at, number`, statePending)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Pending
	for rows.Next() {
		var p Pending
		var at int64
		if err := rows.Scan(&p.Repo, &p.Number, &p.Title, &p.URL, &p.Labels, &p.Comment, &at); err != nil {
			return nil, err
		}
		p.FoundAt = time.Unix(at, 0)
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Store) Mark(repo string, number int, state string) error {
	_, err := s.db.Exec(`UPDATE seen SET state=? WHERE repo=? AND number=?`, state, repo, number)
	return err
}

// SeedRepos copies the config file's repos into an empty database. After that
// the web page is the place to manage them.
func (s *Store) SeedRepos(repos []Repo) error {
	have, err := s.Repos()
	if err != nil || len(have) > 0 {
		return err
	}
	for _, r := range repos {
		if err := s.PutRepo(r); err != nil {
			return err
		}
	}
	return nil
}

// PutRepo adds or updates a repo. Labels are stored one per line.
func (s *Store) PutRepo(r Repo) error {
	_, err := s.db.Exec(`INSERT INTO repos VALUES (?,?,?)
ON CONFLICT(name) DO UPDATE SET priority=excluded.priority, labels=excluded.labels`,
		r.Name, r.Priority, strings.Join(r.Labels, "\n"))
	return err
}

func (s *Store) Repos() ([]Repo, error) {
	rows, err := s.db.Query(`SELECT name, priority, labels FROM repos ORDER BY priority DESC, name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Repo
	for rows.Next() {
		var r Repo
		var labels string
		if err := rows.Scan(&r.Name, &r.Priority, &labels); err != nil {
			return nil, err
		}
		r.Labels = strings.Split(labels, "\n")
		out = append(out, r)
	}
	return out, rows.Err()
}

// RemoveRepo forgets a repo, so adding it again starts with a silent first run.
func (s *Store) RemoveRepo(name string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, q := range []string{
		`DELETE FROM repos WHERE name=?1`,
		`DELETE FROM baseline WHERE repo=?1 COLLATE NOCASE`,
		`DELETE FROM seen WHERE repo=?1 COLLATE NOCASE`,
		`DELETE FROM etags WHERE instr(lower(url), lower('/repos/' || ?1 || '/')) > 0`,
	} {
		if _, err := tx.Exec(q, name); err != nil {
			return err
		}
	}
	return tx.Commit()
}

type Row struct {
	Pending
	State string
}

// List returns recent issues. Without all, first-run issues are left out.
func (s *Store) List(all bool) ([]Row, error) {
	rows, err := s.db.Query(`SELECT repo, number, title, url, labels, comments, found_at, state FROM seen
WHERE ? OR state != ? ORDER BY found_at DESC, number DESC LIMIT 200`, all, stateBaseline)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Row
	for rows.Next() {
		var r Row
		var at int64
		if err := rows.Scan(&r.Repo, &r.Number, &r.Title, &r.URL, &r.Labels, &r.Comment, &at, &r.State); err != nil {
			return nil, err
		}
		r.FoundAt = time.Unix(at, 0)
		out = append(out, r)
	}
	return out, rows.Err()
}
