package main

import (
	"database/sql"
	"sort"
	"strconv"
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

const inboxMaxAge = 48 * time.Hour

type Store struct{ db *sql.DB }

type Pending struct {
	Repo      string
	Number    int
	Title     string
	URL       string
	Labels    string
	Comment   int
	FoundAt   time.Time
	CreatedAt time.Time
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
  created_at INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY (repo, number));
CREATE TABLE IF NOT EXISTS baseline (repo TEXT NOT NULL, label TEXT NOT NULL, PRIMARY KEY (repo, label));
CREATE TABLE IF NOT EXISTS etags (url TEXT PRIMARY KEY, etag TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS repos (name TEXT PRIMARY KEY COLLATE NOCASE, priority INTEGER NOT NULL, labels TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS repo_stars (repo TEXT PRIMARY KEY COLLATE NOCASE, stars INTEGER NOT NULL, checked_at INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS starter_state (k TEXT PRIMARY KEY, v TEXT);`)
	if err != nil {
		db.Close()
		return nil, err
	}
	if err := migrateStore(db); err != nil {
		db.Close()
		return nil, err
	}
	return &Store{db}, nil
}

func hasColumn(db *sql.DB, table, column string) (bool, error) {
	rows, err := db.Query(`PRAGMA table_info(` + table + `)`)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var cid int
		var name, colType string
		var notNull int
		var dflt sql.NullString
		var pk int
		if err := rows.Scan(&cid, &name, &colType, &notNull, &dflt, &pk); err != nil {
			return false, err
		}
		if name == column {
			return true, nil
		}
	}
	return false, rows.Err()
}

// migrateStore safely upgrades an existing database without losing seen or baseline rows.
func migrateStore(db *sql.DB) error {
	hasCreatedAt, err := hasColumn(db, "seen", "created_at")
	if err != nil || hasCreatedAt {
		return err
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`ALTER TABLE seen ADD COLUMN created_at INTEGER NOT NULL DEFAULT 0`); err != nil {
		return err
	}
	// Clear ETags once so the next poll re-fetches lists and backfills created_at.
	if _, err := tx.Exec(`DELETE FROM etags`); err != nil {
		return err
	}
	return tx.Commit()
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
// first run, the baseline marker. Already known issues are left untouched,
// except backfilling created_at if it was previously missing.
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
	now := time.Now().Unix()
	for _, i := range issues {
		var createdAt int64
		if !i.CreatedAt.IsZero() {
			createdAt = i.CreatedAt.Unix()
		}
		if _, err := tx.Exec(`INSERT INTO seen (repo, number, title, url, labels, comments, state, found_at, created_at)
VALUES (?,?,?,?,?,?,?,?,?)
ON CONFLICT(repo, number) DO UPDATE SET created_at=excluded.created_at
WHERE seen.created_at=0 AND excluded.created_at>0`,
			repo, i.Number, i.Title, i.HTMLURL, i.labelNames(), i.Comments, state, now, createdAt); err != nil {
			return err
		}
	}
	if first {
		if _, err := tx.Exec(`INSERT OR IGNORE INTO baseline (repo, label) VALUES (?,?)`, repo, label); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`INSERT OR REPLACE INTO etags (url, etag) VALUES (?,?)`, url, etag); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) Pending() ([]Pending, error) {
	rows, err := s.db.Query(`SELECT repo, number, title, url, labels, comments, found_at, created_at FROM seen
WHERE state=? ORDER BY found_at, number`, statePending)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Pending
	for rows.Next() {
		var p Pending
		var at, created int64
		if err := rows.Scan(&p.Repo, &p.Number, &p.Title, &p.URL, &p.Labels, &p.Comment, &at, &created); err != nil {
			return nil, err
		}
		p.FoundAt = time.Unix(at, 0)
		if created > 0 {
			p.CreatedAt = time.Unix(created, 0)
		}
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
	_, err := s.db.Exec(`INSERT INTO repos (name, priority, labels) VALUES (?,?,?)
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
		if labels != "" {
			r.Labels = strings.Split(labels, "\n")
		}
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
	Mark  string
}

type ListOptions struct {
	All  bool
	Sort string // "created" (default) or "found"
	Repo string
}

// List returns issues created within the last 48 hours. Without All,
// baseline issues are left out.
func (s *Store) List(opts ListOptions) ([]Row, error) {
	if err := s.ensureMarks(); err != nil {
		return nil, err
	}
	cutoff := time.Now().Add(-inboxMaxAge).Unix()
	orderBy := "created_at DESC, found_at DESC, s.number DESC"
	if opts.Sort == "found" {
		orderBy = "found_at DESC, created_at DESC, s.number DESC"
	}
	where := "created_at >= ?"
	args := []any{cutoff}
	if !opts.All {
		where += " AND state != ?"
		args = append(args, stateBaseline)
	}
	if opts.Repo != "" {
		where += " AND s.repo = ? COLLATE NOCASE"
		args = append(args, opts.Repo)
	}
	q := `SELECT s.repo, s.number, s.title, s.url, s.labels, s.comments, s.found_at, s.created_at, s.state, COALESCE(m.status, '')
FROM seen s LEFT JOIN marks m ON m.repo = s.repo AND m.number = s.number
WHERE ` + where + ` ORDER BY ` + orderBy + ` LIMIT 200`
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Row
	for rows.Next() {
		var r Row
		var at, created int64
		if err := rows.Scan(&r.Repo, &r.Number, &r.Title, &r.URL, &r.Labels, &r.Comment, &at, &created, &r.State, &r.Mark); err != nil {
			return nil, err
		}
		r.FoundAt = time.Unix(at, 0)
		if created > 0 {
			r.CreatedAt = time.Unix(created, 0)
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// DayCounts returns issues created per rolling 24 h window, oldest first.
func (s *Store) DayCounts(days int) ([]int, error) {
	now := time.Now().Unix()
	rows, err := s.db.Query(`SELECT (? - created_at) / 86400, COUNT(*) FROM seen
WHERE created_at > ? GROUP BY 1`, now, now-int64(days)*86400)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]int, days)
	for rows.Next() {
		var d, n int
		if err := rows.Scan(&d, &n); err != nil {
			return nil, err
		}
		if d >= 0 && d < days {
			out[days-1-d] = n
		}
	}
	return out, rows.Err()
}

func (s *Store) ensureMarks() error {
	_, err := s.db.Exec(`CREATE TABLE IF NOT EXISTS marks (
repo TEXT NOT NULL COLLATE NOCASE, number INTEGER NOT NULL, status TEXT NOT NULL,
updated_at INTEGER NOT NULL, PRIMARY KEY (repo, number))`)
	return err
}

// SetMark stores one status per issue; an empty status removes the mark.
func (s *Store) SetMark(repo string, n int, status string) error {
	if err := s.ensureMarks(); err != nil {
		return err
	}
	if status == "" {
		_, err := s.db.Exec(`DELETE FROM marks WHERE repo = ? AND number = ?`, repo, n)
		return err
	}
	_, err := s.db.Exec(`INSERT OR REPLACE INTO marks (repo, number, status, updated_at) VALUES (?, ?, ?, ?)`,
		repo, n, status, time.Now().Unix())
	return err
}

// ListMarked returns issues you marked, newest mark first. An empty status means all.
func (s *Store) ListMarked(status string) ([]Row, error) {
	if err := s.ensureMarks(); err != nil {
		return nil, err
	}
	rows, err := s.db.Query(`SELECT s.repo, s.number, s.title, s.url, s.labels, s.comments, s.found_at, s.created_at, s.state, m.status
FROM marks m JOIN seen s ON m.repo = s.repo AND m.number = s.number
WHERE (? = '' OR m.status = ?) ORDER BY m.updated_at DESC LIMIT 200`, status, status)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Row
	for rows.Next() {
		var r Row
		var at, created int64
		if err := rows.Scan(&r.Repo, &r.Number, &r.Title, &r.URL, &r.Labels, &r.Comment, &at, &created, &r.State, &r.Mark); err != nil {
			return nil, err
		}
		r.FoundAt = time.Unix(at, 0)
		if created > 0 {
			r.CreatedAt = time.Unix(created, 0)
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// RepoNames returns distinct repository names from watched repos and seen issues.
func (s *Store) RepoNames() ([]string, error) {
	repos, err := s.Repos()
	if err != nil {
		return nil, err
	}
	have := map[string]bool{}
	var out []string
	for _, r := range repos {
		have[strings.ToLower(r.Name)] = true
		out = append(out, r.Name)
	}
	rows, err := s.db.Query(`SELECT DISTINCT repo FROM seen`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		if !have[strings.ToLower(name)] {
			have[strings.ToLower(name)] = true
			out = append(out, name)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	sort.Slice(out, func(i, j int) bool {
		return strings.ToLower(out[i]) < strings.ToLower(out[j])
	})
	return out, nil
}

// Stars returns the cached star count for repo if it is newer than maxAge.
func (s *Store) Stars(repo string, maxAge time.Duration) (int, bool) {
	var stars int
	var checkedAt int64
	err := s.db.QueryRow(`SELECT stars, checked_at FROM repo_stars WHERE repo = ?`, repo).Scan(&stars, &checkedAt)
	if err != nil {
		return 0, false
	}
	if time.Since(time.Unix(checkedAt, 0)) > maxAge {
		return 0, false
	}
	return stars, true
}

// PutStars stores a repository's star count in the cache.
func (s *Store) PutStars(repo string, stars int) error {
	_, err := s.db.Exec(`INSERT OR REPLACE INTO repo_stars (repo, stars, checked_at) VALUES (?, ?, ?)`,
		repo, stars, time.Now().Unix())
	return err
}

func (s *Store) StarterBaselined() (bool, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM starter_state WHERE k = 'baselined'`).Scan(&n)
	return n > 0, err
}

func (s *Store) SetStarterBaselined() error {
	_, err := s.db.Exec(`INSERT OR REPLACE INTO starter_state (k, v) VALUES ('baselined', ?)`,
		strconv.FormatInt(time.Now().Unix(), 10))
	return err
}

func (s *Store) SeenExists(repo string, number int) (bool, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM seen WHERE repo = ? COLLATE NOCASE AND number = ?`, repo, number).Scan(&n)
	return n > 0, err
}

func (s *Store) InsertStarterIssue(repo string, i Issue, state string) error {
	var createdAt int64
	if !i.CreatedAt.IsZero() {
		createdAt = i.CreatedAt.Unix()
	}
	_, err := s.db.Exec(`INSERT OR IGNORE INTO seen (repo, number, title, url, labels, comments, state, found_at, created_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		repo, i.Number, i.Title, i.HTMLURL, i.labelNames(), i.Comments, state, time.Now().Unix(), createdAt)
	return err
}

type StarterRow struct {
	Row
	Stars int
}

// ListStarter returns issues from repos with at least minStars stars created in the last N days.
func (s *Store) ListStarter(days, minStars int) ([]StarterRow, error) {
	if err := s.ensureMarks(); err != nil {
		return nil, err
	}
	cutoff := time.Now().Add(-time.Duration(days) * 24 * time.Hour).Unix()
	rows, err := s.db.Query(`SELECT s.repo, s.number, s.title, s.url, s.labels, s.comments, s.found_at, s.created_at, s.state, COALESCE(m.status, ''), rs.stars
FROM seen s
JOIN repo_stars rs ON rs.repo = s.repo
LEFT JOIN marks m ON m.repo = s.repo AND m.number = s.number
WHERE s.created_at >= ? AND rs.stars >= ?
ORDER BY s.created_at DESC, s.found_at DESC, s.number DESC
LIMIT 200`, cutoff, minStars)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []StarterRow
	for rows.Next() {
		var r StarterRow
		var at, created int64
		if err := rows.Scan(&r.Repo, &r.Number, &r.Title, &r.URL, &r.Labels, &r.Comment, &at, &created, &r.State, &r.Mark, &r.Stars); err != nil {
			return nil, err
		}
		r.FoundAt = time.Unix(at, 0)
		if created > 0 {
			r.CreatedAt = time.Unix(created, 0)
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
