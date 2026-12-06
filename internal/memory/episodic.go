package memory

import (
	"database/sql"
	"encoding/json"
	"errors"
	"sync"
	"time"

	_ "github.com/mattn/go-sqlite3"
	"github.com/user/mai/pkg/interfaces"
)

const (
	episodicQueueSize = 64

	// defaultEpisodicRetention bounds how long verbatim events are kept. Ninety
	// days is enough to recall recent conversations without letting the SQLite
	// file grow forever. It is a package default rather than a config key so
	// retention works out of the box.
	defaultEpisodicRetention = 90 * 24 * time.Hour

	// episodicPruneInterval is how often the background loop applies the
	// retention policy. Pruning once per day is cheap and keeps the one-shot
	// startup pass from being the only cleanup.
	episodicPruneInterval = 24 * time.Hour
)

var errEpisodicClosed = errors.New("episodic store closed")

type writeJob struct {
	entry *interfaces.MemoryEntry // nil marks a flush barrier
	done  chan struct{}
}

// EpisodicStore implements interfaces.EpisodicStore using SQLite.
// Writes go to one background writer; a full queue falls back to a synchronous
// write so events are never dropped.
type EpisodicStore struct {
	db *sql.DB

	mu       sync.Mutex // serializes queue sends with Close and guards closed
	jobs     chan writeJob
	done     chan struct{}
	closed   bool
	errMu    sync.Mutex
	writeErr error

	// retention is fixed before the prune goroutine starts, so it needs no
	// lock. A non-positive value disables automatic pruning (useful in tests).
	retention time.Duration
	stopPrune chan struct{}
	pruneDone chan struct{}

	closeOnce sync.Once
	closeErr  error
}

func NewEpisodicStore(dbPath string) (*EpisodicStore, error) {
	return newEpisodicStore(dbPath, defaultEpisodicRetention)
}

// newEpisodicStore allows tests to disable or tune retention without adding a
// config key. It is unexported so the default stays authoritative for callers.
func newEpisodicStore(dbPath string, retention time.Duration) (*EpisodicStore, error) {
	db, err := sql.Open("sqlite3", dbPath)
	if err != nil {
		return nil, err
	}

	// Create table if not exists
	query := `
	CREATE TABLE IF NOT EXISTS events (
		id TEXT PRIMARY KEY,
		type TEXT,
		content TEXT,
		metadata TEXT,
		timestamp INTEGER
	);
	CREATE INDEX IF NOT EXISTS idx_timestamp ON events(timestamp);
	`
	_, err = db.Exec(query)
	if err != nil {
		_ = db.Close()
		return nil, err
	}

	s := &EpisodicStore{
		db:        db,
		jobs:      make(chan writeJob, episodicQueueSize),
		done:      make(chan struct{}),
		retention: retention,
		stopPrune: make(chan struct{}),
		pruneDone: make(chan struct{}),
	}
	go s.writeLoop()
	go s.pruneLoop()

	return s, nil
}

func (s *EpisodicStore) StoreEvent(entry interfaces.MemoryEntry) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return errEpisodicClosed
	}
	select {
	case s.jobs <- writeJob{entry: &entry}:
		return s.lastWriteErr()
	default:
		// Bounded queue is full: write inline while holding mu so Close
		// cannot tear down the DB underneath the write.
		return s.storeEventSync(entry)
	}
}

func (s *EpisodicStore) writeLoop() {
	defer close(s.done)
	for job := range s.jobs {
		if job.entry == nil {
			close(job.done)
			continue
		}
		if err := s.storeEventSync(*job.entry); err != nil {
			s.errMu.Lock()
			if s.writeErr == nil {
				s.writeErr = err
			}
			s.errMu.Unlock()
		}
	}
}

func (s *EpisodicStore) lastWriteErr() error {
	s.errMu.Lock()
	defer s.errMu.Unlock()
	return s.writeErr
}

// Flush waits for all writes queued before the call to reach SQLite.
func (s *EpisodicStore) Flush() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return s.lastWriteErr()
	}
	done := make(chan struct{})
	// Hold mu across the send so Close cannot close jobs underneath it.
	s.jobs <- writeJob{done: done}
	s.mu.Unlock()
	<-done
	return s.lastWriteErr()
}

// PruneOlderThan deletes events whose timestamp is strictly before cutoff and
// returns how many rows were removed. It flushes queued writes first so the
// cutoff covers everything stored before the call. The store lock is held
// across the delete, which keeps Close from closing the database underneath
// the statement.
func (s *EpisodicStore) PruneOlderThan(cutoff time.Time) (int64, error) {
	// Report "closed" explicitly instead of surfacing a stale write error.
	s.mu.Lock()
	closed := s.closed
	s.mu.Unlock()
	if closed {
		return 0, errEpisodicClosed
	}

	// Drain the async queue so rows already handed to StoreEvent are visible.
	if err := s.Flush(); err != nil {
		return 0, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return 0, errEpisodicClosed
	}

	res, err := s.db.Exec(`DELETE FROM events WHERE timestamp < ?`, cutoff.Unix())
	if err != nil {
		return 0, err
	}
	deleted, err := res.RowsAffected()
	if err != nil {
		return 0, err
	}
	if deleted == 0 {
		return 0, nil
	}

	// Reclaim space only when something was actually removed. incremental_vacuum
	// is deliberately chosen over VACUUM: it is a no-op unless the database was
	// created with incremental auto-vacuum, but it never takes the long
	// exclusive lock a full VACUUM would (writes may run concurrently on the
	// background writer). It is best-effort, so a lock conflict must not make a
	// successful delete look like a failed prune.
	_, _ = s.db.Exec(`PRAGMA incremental_vacuum`)
	return deleted, nil
}

func (s *EpisodicStore) pruneLoop() {
	defer close(s.pruneDone)

	if s.retention <= 0 {
		<-s.stopPrune
		return
	}

	// One-shot pass on startup so a store that was offline for a while is
	// trimmed immediately instead of waiting for the first tick.
	s.pruneOnce()

	ticker := time.NewTicker(episodicPruneInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			s.pruneOnce()
		case <-s.stopPrune:
			return
		}
	}
}

// pruneOnce applies the configured retention. Background failures are ignored:
// the next tick retries, and a persistent error is already surfaced by the
// write path.
func (s *EpisodicStore) pruneOnce() {
	_, _ = s.PruneOlderThan(time.Now().Add(-s.retention))
}

func (s *EpisodicStore) storeEventSync(entry interfaces.MemoryEntry) error {
	metadataJSON, err := json.Marshal(entry.Metadata)
	if err != nil {
		return err
	}

	if entry.Timestamp == 0 {
		entry.Timestamp = time.Now().Unix()
	}

	query := `INSERT INTO events (id, type, content, metadata, timestamp) VALUES (?, ?, ?, ?, ?)`
	_, err = s.db.Exec(query, entry.ID, entry.Type, entry.Content, string(metadataJSON), entry.Timestamp)
	return err
}

func (s *EpisodicStore) QueryEvents(queryStr string, limit int) ([]interfaces.MemoryEntry, error) {
	// Queries must see writes the caller has already made (read-your-writes).
	if err := s.Flush(); err != nil {
		return nil, err
	}

	var rows *sql.Rows
	var err error

	if queryStr != "" {
		// Use FTS5 if available, fall back to LIKE on content
		rows, err = s.db.Query(
			`SELECT id, type, content, metadata, timestamp FROM events
			 WHERE content LIKE '%' || ? || '%' AND content != ''
			 ORDER BY timestamp DESC LIMIT ?`, queryStr, limit)
	} else {
		rows, err = s.db.Query(
			`SELECT id, type, content, metadata, timestamp FROM events
			 ORDER BY timestamp DESC LIMIT ?`, limit)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var entries []interfaces.MemoryEntry
	for rows.Next() {
		var entry interfaces.MemoryEntry
		var metadataStr string
		err := rows.Scan(&entry.ID, &entry.Type, &entry.Content, &metadataStr, &entry.Timestamp)
		if err != nil {
			return nil, err
		}

		err = json.Unmarshal([]byte(metadataStr), &entry.Metadata)
		if err != nil {
			return nil, err
		}
		entries = append(entries, entry)
	}
	return entries, nil
}

func (s *EpisodicStore) Close() error {
	s.closeOnce.Do(func() {
		s.mu.Lock()
		s.closed = true
		close(s.jobs)
		s.mu.Unlock()

		// Stop the prune loop before closing the database. Taking mu above
		// already waited for any in-flight DELETE, and the loop checks closed
		// before touching the DB again.
		close(s.stopPrune)
		<-s.pruneDone

		<-s.done
		s.closeErr = errors.Join(s.lastWriteErr(), s.db.Close())
	})
	return s.closeErr
}
