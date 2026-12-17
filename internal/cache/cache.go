// Package cache keeps a local SQLite copy of the ledger for fast search.
//
// The Markdown files and events.jsonl stay the only source of truth. The
// cache lives in .git/markline/cache.db, so it is never committed and every
// clone builds its own. It refreshes itself from the files before each
// query, only re-reading files that changed, and can be deleted at any time.
package cache

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/EoUReDIt/markline/internal/ledger"
	_ "modernc.org/sqlite" // pure Go, so no C compiler is needed on Windows
)

// schemaVersion changes whenever the tables change; an older cache is
// thrown away and rebuilt, which is safe because it only holds copies.
const schemaVersion = 1 // bump when the tables or what goes into them change

const schema = `
CREATE TABLE meta(key TEXT PRIMARY KEY, value TEXT);
CREATE TABLE sources(file TEXT PRIMARY KEY, size INTEGER, mtime INTEGER, id TEXT, error TEXT);
CREATE TABLE entries(
  file TEXT PRIMARY KEY, id TEXT, title TEXT, status TEXT, actor TEXT,
  branch TEXT, base_branch TEXT, worktree TEXT, profile TEXT,
  created TEXT, updated TEXT, landed_sha TEXT,
  insertions INTEGER, deletions INTEGER, files_count INTEGER, intent TEXT);
CREATE INDEX entries_id ON entries(id);
CREATE INDEX entries_status ON entries(status);
CREATE TABLE files(file TEXT, id TEXT, path TEXT);
CREATE INDEX files_path ON files(path);
CREATE INDEX files_file ON files(file);
CREATE TABLE checks(file TEXT, id TEXT, name TEXT, passed INTEGER, exit_code INTEGER, ran_at TEXT);
CREATE INDEX checks_file ON checks(file);
CREATE TABLE events(line INTEGER PRIMARY KEY, ts TEXT, id TEXT, event TEXT, actor TEXT, detail TEXT);
CREATE INDEX events_id ON events(id);
CREATE VIRTUAL TABLE entries_fts USING fts5(file UNINDEXED, id UNINDEXED, title, body);
`

// Cache is an open cache database for one repo.
type Cache struct {
	db   *sql.DB
	l    *ledger.Ledger
	Path string
}

// Path returns where the cache file for a repo lives.
func Path(l *ledger.Ledger) (string, error) {
	dir, err := ledger.LocalDir(l.Root)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "cache.db"), nil
}

// Open opens the cache, creating or rebuilding it when needed, and brings
// it up to date with the ledger files.
func Open(l *ledger.Ledger) (*Cache, error) {
	path, err := Path(l)
	if err != nil {
		return nil, err
	}
	c, err := open(l, path)
	if err != nil {
		// The cache only holds copies, so a damaged one is simply replaced.
		removeFiles(path)
		if c, err = open(l, path); err != nil {
			return nil, fmt.Errorf("couldn't open the search cache %s: %w", path, err)
		}
	}
	if err := c.Refresh(); err != nil {
		c.Close()
		return nil, err
	}
	return c, nil
}

func removeFiles(path string) {
	for _, p := range []string{path, path + "-journal", path + "-wal", path + "-shm"} {
		os.Remove(p)
	}
}

func open(l *ledger.Ledger, path string) (*Cache, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(path)+"?_pragma=busy_timeout(10000)&_txlock=immediate")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	var v int
	if err := db.QueryRow("PRAGMA user_version").Scan(&v); err != nil {
		db.Close()
		return nil, err
	}
	if v != schemaVersion {
		db.Close()
		removeFiles(path)
		if db, err = sql.Open("sqlite", "file:"+filepath.ToSlash(path)+"?_pragma=busy_timeout(10000)&_txlock=immediate"); err != nil {
			return nil, err
		}
		db.SetMaxOpenConns(1)
		if _, err := db.Exec(schema + fmt.Sprintf("PRAGMA user_version = %d;", schemaVersion)); err != nil {
			db.Close()
			return nil, err
		}
	}
	return &Cache{db: db, l: l, Path: path}, nil
}

// Close closes the database.
func (c *Cache) Close() error { return c.db.Close() }

// Clear deletes the cache file. The next search builds a new one.
func Clear(l *ledger.Ledger) (string, error) {
	path, err := Path(l)
	if err != nil {
		return "", err
	}
	removeFiles(path)
	return path, nil
}

// Refresh re-reads entry files that changed since the last refresh, drops
// ones that were deleted, and adds new lines from events.jsonl.
func (c *Cache) Refresh() error {
	tx, err := c.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	known := map[string][2]int64{}
	rows, err := tx.Query("SELECT file, size, mtime FROM sources")
	if err != nil {
		return err
	}
	for rows.Next() {
		var f string
		var size, mtime int64
		if err := rows.Scan(&f, &size, &mtime); err != nil {
			rows.Close()
			return err
		}
		known[f] = [2]int64{size, mtime}
	}
	rows.Close()

	dir := filepath.Join(c.l.Root, ledger.LedgerDir, "entries")
	files, err := filepath.Glob(filepath.Join(dir, "*.md"))
	if err != nil {
		return err
	}
	seen := map[string]bool{}
	changed := 0
	for _, full := range files {
		name := filepath.Base(full)
		seen[name] = true
		info, err := os.Stat(full)
		if err != nil {
			continue
		}
		sig := [2]int64{info.Size(), info.ModTime().UnixNano()}
		if old, ok := known[name]; ok && old == sig {
			continue
		}
		changed++
		if err := c.loadEntry(tx, full, name, sig); err != nil {
			return err
		}
	}
	for name := range known {
		if !seen[name] {
			changed++
			if err := deleteEntry(tx, name); err != nil {
				return err
			}
			if _, err := tx.Exec("DELETE FROM sources WHERE file = ?", name); err != nil {
				return err
			}
		}
	}
	if err := c.loadEvents(tx); err != nil {
		return err
	}
	if _, err := tx.Exec("INSERT OR REPLACE INTO meta(key, value) VALUES('refreshed', ?)", time.Now().UTC().Format(time.RFC3339)); err != nil {
		return err
	}
	return tx.Commit()
}

func deleteEntry(tx *sql.Tx, name string) error {
	for _, q := range []string{
		"DELETE FROM entries WHERE file = ?", "DELETE FROM files WHERE file = ?",
		"DELETE FROM checks WHERE file = ?", "DELETE FROM entries_fts WHERE file = ?",
	} {
		if _, err := tx.Exec(q, name); err != nil {
			return err
		}
	}
	return nil
}

func (c *Cache) loadEntry(tx *sql.Tx, full, name string, sig [2]int64) error {
	if err := deleteEntry(tx, name); err != nil {
		return err
	}
	data, err := os.ReadFile(full)
	if err != nil {
		return err
	}
	e, perr := ledger.ParseEntry(data)
	if perr != nil {
		// Keep the bad file out of results; `markline doctor` explains it.
		_, err := tx.Exec("INSERT OR REPLACE INTO sources(file, size, mtime, id, error) VALUES(?,?,?,?,?)", name, sig[0], sig[1], "", perr.Error())
		return err
	}
	if _, err := tx.Exec(`INSERT INTO entries(file, id, title, status, actor, branch, base_branch, worktree, profile,
		created, updated, landed_sha, insertions, deletions, files_count, intent) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		name, e.ID, e.Title, e.Status, e.Actor, e.Branch, e.BaseBranch, e.Worktree, e.Profile,
		e.Created, e.Updated, e.LandedSHA, e.Insertions, e.Deletions, len(e.FilesTouched), ledger.Section(e.Body, "Intent")); err != nil {
		return err
	}
	for _, f := range e.FilesTouched {
		if _, err := tx.Exec("INSERT INTO files(file, id, path) VALUES(?,?,?)", name, e.ID, f); err != nil {
			return err
		}
	}
	for _, ch := range e.Checks {
		if _, err := tx.Exec("INSERT INTO checks(file, id, name, passed, exit_code, ran_at) VALUES(?,?,?,?,?,?)",
			name, e.ID, ch.Name, ch.Passed, ch.ExitCode, ch.RanAt); err != nil {
			return err
		}
	}
	if _, err := tx.Exec("INSERT INTO entries_fts(file, id, title, body) VALUES(?,?,?,?)", name, e.ID, e.Title, plainText(e.Body)); err != nil {
		return err
	}
	_, err = tx.Exec("INSERT OR REPLACE INTO sources(file, size, mtime, id, error) VALUES(?,?,?,?,NULL)", name, sig[0], sig[1], e.ID)
	return err
}

// plainText drops headings and Markline's hidden marker lines, so search
// snippets read like the notes and not like the Markdown around them.
func plainText(body string) string {
	var keep []string
	for _, line := range strings.Split(body, "\n") {
		t := strings.TrimSpace(line)
		if strings.HasPrefix(t, "#") || (strings.HasPrefix(t, "<!--") && strings.HasSuffix(t, "-->")) {
			continue
		}
		keep = append(keep, line)
	}
	return strings.Join(keep, "\n")
}

func metaGet(tx *sql.Tx, key string) string {
	var v string
	tx.QueryRow("SELECT value FROM meta WHERE key = ?", key).Scan(&v)
	return v
}

func hashOf(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// loadEvents adds only the new lines when events.jsonl just grew, and
// reloads it all when it was rewritten (for example by a merge).
func (c *Cache) loadEvents(tx *sql.Tx) error {
	data, err := os.ReadFile(filepath.Join(c.l.Root, ledger.LedgerDir, "events.jsonl"))
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	oldSize, _ := strconv.Atoi(metaGet(tx, "events_size"))
	oldHash := metaGet(tx, "events_hash")
	start, line := 0, 0
	if oldSize > 0 && oldSize <= len(data) && hashOf(data[:oldSize]) == oldHash {
		start = oldSize
		line = bytes.Count(data[:oldSize], []byte("\n"))
	} else if _, err := tx.Exec("DELETE FROM events"); err != nil {
		return err
	}
	if start == len(data) && oldHash != "" {
		return nil
	}
	// Only whole lines are read; a half-written last line waits for next time.
	end := bytes.LastIndexByte(data, '\n') + 1
	if end < start {
		end = start
	}
	for _, raw := range bytes.Split(data[start:end], []byte("\n")) {
		line++
		raw = bytes.TrimSpace(raw)
		if len(raw) == 0 {
			continue
		}
		var ev ledger.Event
		if json.Unmarshal(raw, &ev) != nil {
			continue
		}
		detail, _ := json.Marshal(ev.Detail)
		if _, err := tx.Exec("INSERT OR REPLACE INTO events(line, ts, id, event, actor, detail) VALUES(?,?,?,?,?,?)",
			line, ev.Time, ev.ID, ev.Event, ev.Actor, string(detail)); err != nil {
			return err
		}
	}
	for k, v := range map[string]string{"events_size": strconv.Itoa(end), "events_hash": hashOf(data[:end])} {
		if _, err := tx.Exec("INSERT OR REPLACE INTO meta(key, value) VALUES(?,?)", k, v); err != nil {
			return err
		}
	}
	return nil
}

// Query is a search. Every field is optional; empty means "any".
type Query struct {
	Text   string `json:"text,omitempty"`
	Status string `json:"status,omitempty"`
	Actor  string `json:"actor,omitempty"`
	File   string `json:"file,omitempty"`  // a file, or a folder and everything in it
	Since  string `json:"since,omitempty"` // YYYY-MM-DD or an RFC 3339 time; matches the last update
	Limit  int    `json:"limit,omitempty"`
}

// Result is one change that matched.
type Result struct {
	ID         string   `json:"id"`
	Title      string   `json:"title"`
	Status     string   `json:"status"`
	Actor      string   `json:"actor"`
	Updated    string   `json:"updated"`
	Branch     string   `json:"branch"`
	Insertions int      `json:"insertions"`
	Deletions  int      `json:"deletions"`
	FilesCount int      `json:"files_count"`
	Entry      string   `json:"entry"`
	Snippet    string   `json:"snippet,omitempty"`
	Matched    []string `json:"matched_files,omitempty"`
}

// ftsQuery turns what a person typed into a safe FTS5 query: every word
// must appear, and quotes, stars and other FTS5 syntax are taken literally.
func ftsQuery(text string) string {
	var parts []string
	for _, w := range strings.Fields(text) {
		parts = append(parts, `"`+strings.ReplaceAll(w, `"`, `""`)+`"`)
	}
	return strings.Join(parts, " ")
}

func likeEscape(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}

// Search finds changes, newest update first.
func (c *Cache) Search(q Query) ([]Result, error) {
	if q.Limit <= 0 {
		q.Limit = 20
	}
	if q.Status != "" {
		switch q.Status {
		case ledger.StatusActive, ledger.StatusVerified, ledger.StatusSubmitted, ledger.StatusLanded, ledger.StatusAbandoned:
		case "open":
		default:
			return nil, fmt.Errorf("status %q isn't one of active, verified, submitted, landed, abandoned or open", q.Status)
		}
	}
	sel := "SELECT e.file, e.id, e.title, e.status, e.actor, e.updated, e.branch, e.insertions, e.deletions, e.files_count"
	from := " FROM entries e"
	var where []string
	var args []any
	if strings.TrimSpace(q.Text) != "" {
		sel += ", snippet(entries_fts, 3, '[', ']', '...', 12)"
		from += " JOIN entries_fts f ON f.file = e.file"
		where = append(where, "entries_fts MATCH ?")
		args = append(args, ftsQuery(q.Text))
	} else {
		sel += ", ''"
	}
	switch q.Status {
	case "":
	case "open":
		where = append(where, "e.status IN ('active','verified','submitted')")
	default:
		where = append(where, "e.status = ?")
		args = append(args, q.Status)
	}
	if q.Actor != "" {
		where = append(where, "e.actor = ? COLLATE NOCASE")
		args = append(args, q.Actor)
	}
	file := strings.Trim(strings.ReplaceAll(q.File, `\`, "/"), "/")
	file = strings.TrimPrefix(file, "./")
	if file != "" {
		where = append(where, `EXISTS (SELECT 1 FROM files p WHERE p.file = e.file AND (p.path = ? COLLATE NOCASE OR p.path LIKE ? ESCAPE '\'))`)
		args = append(args, file, likeEscape(file)+"/%")
	}
	if q.Since != "" {
		since := q.Since
		if _, err := time.Parse("2006-01-02", since); err == nil {
			since += "T00:00:00Z"
		} else if _, err := time.Parse(time.RFC3339, since); err != nil {
			return nil, fmt.Errorf("since %q should look like 2026-12-01", q.Since)
		}
		where = append(where, "e.updated >= ?")
		args = append(args, since)
	}
	query := sel + from
	if len(where) > 0 {
		query += " WHERE " + strings.Join(where, " AND ")
	}
	query += " ORDER BY e.updated DESC, e.id DESC LIMIT ?"
	args = append(args, q.Limit)

	rows, err := c.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Result
	for rows.Next() {
		var r Result
		var file string
		if err := rows.Scan(&file, &r.ID, &r.Title, &r.Status, &r.Actor, &r.Updated, &r.Branch, &r.Insertions, &r.Deletions, &r.FilesCount, &r.Snippet); err != nil {
			return nil, err
		}
		r.Entry = ledger.LedgerDir + "/entries/" + file
		r.Snippet = strings.Join(strings.Fields(r.Snippet), " ")
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if file != "" {
		for i := range out {
			out[i].Matched, _ = c.matchedFiles(out[i].Entry, file)
		}
	}
	return out, nil
}

func (c *Cache) matchedFiles(entry, file string) ([]string, error) {
	rows, err := c.db.Query(`SELECT path FROM files WHERE file = ? AND (path = ? COLLATE NOCASE OR path LIKE ? ESCAPE '\') ORDER BY path`,
		filepath.Base(entry), file, likeEscape(file)+"/%")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var p string
		rows.Scan(&p)
		out = append(out, p)
	}
	return out, rows.Err()
}

// Stats describes the cache.
type Stats struct {
	Path        string         `json:"path"`
	SizeBytes   int64          `json:"size_bytes"`
	Entries     int            `json:"entries"`
	ByStatus    map[string]int `json:"by_status"`
	Files       int            `json:"files_tracked"`
	Events      int            `json:"events"`
	Unreadable  []string       `json:"unreadable_entries"`
	Refreshed   string         `json:"refreshed"`
	SQLite      string         `json:"sqlite_version"`
	SchemaLevel int            `json:"schema_version"`
}

// Stats counts what is in the cache.
func (c *Cache) Stats() (*Stats, error) {
	s := &Stats{Path: c.Path, ByStatus: map[string]int{}, Unreadable: []string{}, SchemaLevel: schemaVersion}
	if info, err := os.Stat(c.Path); err == nil {
		s.SizeBytes = info.Size()
	}
	q := func(query string, dst any) error { return c.db.QueryRow(query).Scan(dst) }
	if err := errors.Join(
		q("SELECT count(*) FROM entries", &s.Entries),
		q("SELECT count(DISTINCT path) FROM files", &s.Files),
		q("SELECT count(*) FROM events", &s.Events),
		q("SELECT value FROM meta WHERE key = 'refreshed'", &s.Refreshed),
		q("SELECT sqlite_version()", &s.SQLite),
	); err != nil {
		return nil, err
	}
	rows, err := c.db.Query("SELECT status, count(*) FROM entries GROUP BY status")
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var st string
		var n int
		rows.Scan(&st, &n)
		s.ByStatus[st] = n
	}
	rows.Close()
	rows, err = c.db.Query("SELECT file FROM sources WHERE error IS NOT NULL ORDER BY file")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var f string
		rows.Scan(&f)
		s.Unreadable = append(s.Unreadable, f)
	}
	return s, rows.Err()
}
