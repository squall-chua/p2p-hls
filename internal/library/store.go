package library

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	_ "modernc.org/sqlite"
)

// Store is the SQLite-backed Library index. Complex fields (audio codecs,
// subtitles) are stored as JSON blobs — fine for the read patterns we have.
type Store struct {
	db *sql.DB
}

const schema = `
CREATE TABLE IF NOT EXISTS titles (
	content_id     TEXT PRIMARY KEY,
	path           TEXT NOT NULL,
	display_title  TEXT NOT NULL,
	size           INTEGER NOT NULL,
	mod_unix       INTEGER NOT NULL,
	duration_ms    INTEGER NOT NULL,
	container      TEXT NOT NULL,
	video_codec    TEXT NOT NULL,
	audio_codecs   TEXT NOT NULL,
	width          INTEGER NOT NULL,
	height         INTEGER NOT NULL,
	hls_compatible INTEGER NOT NULL,
	subtitles      TEXT NOT NULL,
	added_unix     INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_titles_path ON titles(path);
CREATE TABLE IF NOT EXISTS hashes (
	path       TEXT PRIMARY KEY,
	size       INTEGER NOT NULL,
	mod_unix   INTEGER NOT NULL,
	content_id TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS approvals (
	node_id TEXT PRIMARY KEY
);
CREATE TABLE IF NOT EXISTS names (
	node_id TEXT PRIMARY KEY,
	name    TEXT NOT NULL
);
`

// OpenStore opens (creating if needed) the SQLite index at path.
func OpenStore(path string) (*Store, error) {
	db, err := sql.Open("sqlite", path+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)")
	if err != nil {
		return nil, err
	}
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, fmt.Errorf("init schema: %w", err)
	}
	if err := dropOldContentIDs(db); err != nil {
		db.Close()
		return nil, fmt.Errorf("upgrade index: %w", err)
	}
	return &Store{db: db}, nil
}

// dropOldContentIDs empties an index from before ADR 0009. Its Content IDs were made
// another way, so the same file would get two of them. The next scan fills it again.
func dropOldContentIDs(db *sql.DB) error {
	var version int
	if err := db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil || version >= 1 {
		return err
	}
	_, err := db.Exec(`BEGIN; DELETE FROM titles; DELETE FROM hashes; PRAGMA user_version = 1; COMMIT`)
	return err
}

// Close closes the database.
func (s *Store) Close() error { return s.db.Close() }

// Upsert inserts or replaces a Title by Content ID. A path holds one file, so any
// other Title recorded at the same path (its previous contents) is dropped.
func (s *Store) Upsert(t Title) error {
	audio, _ := json.Marshal(t.AudioCodecs)
	subs, _ := json.Marshal(t.Subtitles)
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback() // no-op after Commit
	if _, err := tx.Exec(`DELETE FROM titles WHERE path = ? AND content_id <> ?`, t.Path, t.ContentID); err != nil {
		return err
	}
	_, err = tx.Exec(`
		INSERT INTO titles
			(content_id, path, display_title, size, mod_unix, duration_ms,
			 container, video_codec, audio_codecs, width, height, hls_compatible, subtitles, added_unix)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(content_id) DO UPDATE SET
			path=excluded.path, display_title=excluded.display_title, size=excluded.size,
			mod_unix=excluded.mod_unix, duration_ms=excluded.duration_ms, container=excluded.container,
			video_codec=excluded.video_codec, audio_codecs=excluded.audio_codecs, width=excluded.width,
			height=excluded.height, hls_compatible=excluded.hls_compatible, subtitles=excluded.subtitles`,
		t.ContentID, t.Path, t.DisplayTitle, t.Size, t.ModUnix, t.DurationMS,
		t.Container, t.VideoCodec, string(audio), t.Width, t.Height, boolToInt(t.HLSCompatible),
		string(subs), t.AddedAt.Unix())
	if err != nil {
		return err
	}
	return tx.Commit()
}

// hashOf returns the Content ID found when the file at path last looked like this, or
// "". Unlike a Title it outlives unsharing the folder, and a second copy of a file has
// one too, so neither means reading everything again.
// ponytail: rows of deleted files are never removed; they are tiny. Sweep them if an
// index ever grows noticeably.
func (s *Store) hashOf(path string, size, modUnix int64) string {
	var id string
	_ = s.db.QueryRow(`SELECT content_id FROM hashes WHERE path = ? AND size = ? AND mod_unix = ?`, path, size, modUnix).Scan(&id)
	return id
}

func (s *Store) saveHash(path string, size, modUnix int64, contentID string) error {
	_, err := s.db.Exec(`INSERT OR REPLACE INTO hashes VALUES (?,?,?,?)`, path, size, modUnix, contentID)
	return err
}

// Approvals lists the Nodes the User granted access to.
func (s *Store) Approvals() ([]string, error) {
	rows, err := s.db.Query(`SELECT node_id FROM approvals ORDER BY node_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// AddApproval remembers that the User granted nodeID access.
func (s *Store) AddApproval(nodeID string) error {
	_, err := s.db.Exec(`INSERT OR IGNORE INTO approvals (node_id) VALUES (?)`, nodeID)
	return err
}

// RemoveApproval forgets a granted approval.
func (s *Store) RemoveApproval(nodeID string) error {
	_, err := s.db.Exec(`DELETE FROM approvals WHERE node_id = ?`, nodeID)
	return err
}

// RememberName keeps a Node's display name for when it is offline.
func (s *Store) RememberName(nodeID, name string) error {
	_, err := s.db.Exec(`INSERT INTO names (node_id, name) VALUES (?, ?)
		ON CONFLICT(node_id) DO UPDATE SET name = excluded.name WHERE name != excluded.name`, nodeID, name)
	return err
}

// Names returns the last known display name of every Node seen so far.
func (s *Store) Names() (map[string]string, error) {
	rows, err := s.db.Query(`SELECT node_id, name FROM names`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var id, name string
		if err := rows.Scan(&id, &name); err != nil {
			return nil, err
		}
		out[id] = name
	}
	return out, rows.Err()
}

// Get returns the Title with the given Content ID.
func (s *Store) Get(contentID string) (Title, bool, error) {
	return s.queryOne(`WHERE content_id = ?`, contentID)
}

// GetByPath returns the Title indexed at path (for the mtime cache).
func (s *Store) GetByPath(path string) (Title, bool, error) {
	return s.queryOne(`WHERE path = ?`, path)
}

// All returns every indexed Title.
func (s *Store) All() ([]Title, error) {
	rows, err := s.db.Query(selectCols + ` FROM titles`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Title
	for rows.Next() {
		t, err := scanTitle(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// Delete removes a Title by Content ID.
func (s *Store) Delete(contentID string) error {
	_, err := s.db.Exec(`DELETE FROM titles WHERE content_id = ?`, contentID)
	return err
}

const selectCols = `SELECT content_id, path, display_title, size, mod_unix, duration_ms,
	container, video_codec, audio_codecs, width, height, hls_compatible, subtitles, added_unix`

func (s *Store) queryOne(where string, arg any) (Title, bool, error) {
	rows, err := s.db.Query(selectCols+` FROM titles `+where, arg)
	if err != nil {
		return Title{}, false, err
	}
	defer rows.Close()
	if !rows.Next() {
		return Title{}, false, rows.Err()
	}
	t, err := scanTitle(rows)
	return t, err == nil, err
}

func scanTitle(rows *sql.Rows) (Title, error) {
	var t Title
	var audioJSON, subsJSON string
	var hls int
	var addedUnix int64
	if err := rows.Scan(&t.ContentID, &t.Path, &t.DisplayTitle, &t.Size, &t.ModUnix, &t.DurationMS,
		&t.Container, &t.VideoCodec, &audioJSON, &t.Width, &t.Height, &hls, &subsJSON, &addedUnix); err != nil {
		return Title{}, err
	}
	t.HLSCompatible = hls != 0
	t.AddedAt = time.Unix(addedUnix, 0)
	_ = json.Unmarshal([]byte(audioJSON), &t.AudioCodecs)
	_ = json.Unmarshal([]byte(subsJSON), &t.Subtitles)
	return t, nil
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
