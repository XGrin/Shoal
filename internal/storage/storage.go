package storage

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/XGrin/Shoal/internal/protocol"
	"github.com/google/uuid"
	_ "modernc.org/sqlite"
)

var (
	ErrNotFound             = errors.New("not found")
	ErrWorkspaceRemoved     = errors.New("project has been removed")
	ErrInvalidInput         = errors.New("invalid input")
	ErrSessionBusy          = errors.New("session already has an active turn")
	ErrSessionTreeChanged   = errors.New("session tree changed since it was read")
	ErrIdempotencyConflict  = errors.New("request_id reused with different payload")
	ErrApprovalConflict     = errors.New("approval is no longer pending")
	ErrCursorExpired        = errors.New("event cursor expired; reload snapshot")
	ErrDelegationPermission = errors.New("a delegated conversation cannot increase its permissions")
)

// Store owns the Engine's SQLite database and provides transactional state/event updates.
type Store struct {
	switching        map[string]bool
	db               *sql.DB
	mu               sync.Mutex
	stmtBumpSeqTouch *sql.Stmt
	stmtBumpSeqBatch *sql.Stmt
	stmtInsertEvent  *sql.Stmt
}

// Open opens (or creates) the Engine SQLite database in WAL mode with the current schema.
func Open(dbPath string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o700); err != nil {
		return nil, fmt.Errorf("create db dir: %w", err)
	}
	// Pass connection-level PRAGMAs in DSN so they remain enforced even if database/sql
	// opens a fresh underlying connection after driver.ErrBadConn.
	dsn := fmt.Sprintf("file:%s?_pragma=synchronous(NORMAL)&_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)", filepath.ToSlash(dbPath))
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}
	// Serialize SQLite writes through one connection to avoid SQLITE_BUSY under concurrent goroutines.
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)

	if err := db.Ping(); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("ping sqlite: %w", err)
	}
	if err := prepareSchema(db); err != nil {
		_ = db.Close()
		return nil, err
	}
	s := &Store{db: db}
	if err := s.prepareHotStatements(); err != nil {
		_ = s.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) prepareHotStatements() error {
	var err error
	s.stmtBumpSeqTouch, err = s.db.Prepare(`UPDATE sessions SET last_seq = last_seq + 1, updated_at = ? WHERE id = ? RETURNING last_seq`)
	if err != nil {
		return fmt.Errorf("prepare bump seq touch: %w", err)
	}
	s.stmtBumpSeqBatch, err = s.db.Prepare(`UPDATE sessions SET last_seq = last_seq + ?, updated_at = ? WHERE id = ? RETURNING last_seq`)
	if err != nil {
		return fmt.Errorf("prepare bump seq batch: %w", err)
	}
	s.stmtInsertEvent, err = s.db.Prepare(`INSERT INTO events(session_id, seq, turn_id, item_id, kind, payload, schema_version, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return fmt.Errorf("prepare insert event: %w", err)
	}
	return nil
}

// Close closes the underlying SQLite connection.
func (s *Store) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	if s.stmtBumpSeqTouch != nil {
		_ = s.stmtBumpSeqTouch.Close()
	}
	if s.stmtBumpSeqBatch != nil {
		_ = s.stmtBumpSeqBatch.Close()
	}
	if s.stmtInsertEvent != nil {
		_ = s.stmtInsertEvent.Close()
	}
	return s.db.Close()
}

// EnsureEngineUUID returns the persistent Engine UUID, generating and storing one on first run.
func (s *Store) EnsureEngineUUID() (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	var id string
	err := s.db.QueryRow(`SELECT value FROM host_meta WHERE key = 'engine_uuid'`).Scan(&id)
	if err == nil && id != "" {
		return id, nil
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	id = uuid.NewString()
	if _, err := s.db.Exec(
		`INSERT OR REPLACE INTO host_meta(key, value) VALUES ('engine_uuid', ?)`, id,
	); err != nil {
		return "", err
	}
	return id, nil
}

// GetHostMeta reads a persisted key-value entry from host_meta (empty string when missing).
func (s *Store) GetHostMeta(key string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var val string
	err := s.db.QueryRow(`SELECT value FROM host_meta WHERE key = ?`, key).Scan(&val)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return val, err
}

// SetHostMeta writes or clears a persisted key-value entry in host_meta.
func (s *Store) SetHostMeta(key, value string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if strings.TrimSpace(value) == "" {
		_, err := s.db.Exec(`DELETE FROM host_meta WHERE key = ?`, key)
		return err
	}
	_, err := s.db.Exec(`INSERT OR REPLACE INTO host_meta(key, value) VALUES (?, ?)`, key, value)
	return err
}

// RecoverInterruptedOnStartup marks any active turns and pending approvals left over from
// an unclean shutdown as interrupted/expired in a single transaction per session.
func (s *Store) RecoverInterruptedOnStartup() (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()

	rows, err := tx.Query(`
SELECT id, session_id, state
FROM turns
WHERE state IN (?, ?, ?)`,
		string(protocol.TurnAccepted),
		string(protocol.TurnRunning),
		string(protocol.TurnAwaitingUser),
	)
	if err != nil {
		return 0, err
	}
	type staleTurn struct {
		id        string
		sessionID string
		state     string
	}
	var stale []staleTurn
	for rows.Next() {
		var st staleTurn
		if err := rows.Scan(&st.id, &st.sessionID, &st.state); err != nil {
			rows.Close()
			return 0, err
		}
		stale = append(stale, st)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}

	now := time.Now().UTC()
	nowMS := now.UnixMilli()

	for _, st := range stale {
		if _, err := expireTurnApprovalsTx(tx, st.sessionID, st.id, "", now); err != nil {
			return 0, err
		}
		if err := cancelRunningCompactionsTx(tx, st.sessionID, st.id, now); err != nil {
			return 0, err
		}

		if _, err := tx.Exec(
			`UPDATE turns SET state = ?, error = ?, updated_at = ?, completed_at = ? WHERE id = ?`,
			string(protocol.TurnInterrupted), "engine restarted while turn was active", nowMS, nowMS, st.id,
		); err != nil {
			return 0, err
		}

		noticePayload, _ := json.Marshal(protocol.NoticePayload{
			Title:       "Turn interrupted",
			Detail:      "Engine restarted while this turn was active.",
			IsError:     true,
			Interrupted: true,
		})
		itemID := "item-" + uuid.NewString()[:8]
		if _, err := insertItemTx(tx, protocol.Item{
			ID:        itemID,
			SessionID: st.sessionID,
			TurnID:    st.id,
			Kind:      protocol.ItemStatusNotice,
			Status:    "interrupted",
			Payload:   noticePayload,
			CreatedAt: now,
			UpdatedAt: now,
		}); err != nil {
			return 0, err
		}

		evPayloadMap := map[string]any{
			"turn_id": st.id,
			"state":   protocol.TurnInterrupted,
			"reason":  "engine restarted while turn was active",
		}
		if turn, err := getTurnTx(tx, st.id); err == nil {
			evPayloadMap["turn"] = turn
		}
		evPayload, _ := json.Marshal(evPayloadMap)
		if _, err := appendEventTx(tx, st.sessionID, st.id, itemID, protocol.EventTurnInterrupted, evPayload, now); err != nil {
			return 0, err
		}
		if st.state == string(protocol.TurnAccepted) {
			if _, err := tx.Exec(`UPDATE subagent_tasks SET delivered_turn_id = NULL WHERE delivered_turn_id = ?`, st.id); err != nil {
				return 0, err
			}
		}
		_, managed, err := updateSubagentTx(tx, st.id, protocol.TurnInterrupted, now)
		if err != nil {
			return 0, err
		}
		if !managed {
			if _, err := delegationResultTx(tx, st.sessionID, st.id, protocol.TurnInterrupted, now); err != nil {
				return 0, err
			}
		}
	}

	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return len(stale), nil
}

func isInterruptedNoticePayload(np protocol.NoticePayload) bool {
	return np.Interrupted || np.Title == "Turn interrupted"
}

// DismissInterruptedNotice marks an interrupted-turn status notice (or all open ones
// in the session when itemID is empty) as dismissed in SQLite and appends item-scoped
// EventSessionUpdated journal entries so connected clients hide the recovery bar.
func (s *Store) DismissInterruptedNotice(sessionID, itemID string) ([]protocol.SessionEvent, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	if _, err := getSessionTx(tx, sessionID); err != nil {
		return nil, err
	}

	events, err := dismissInterruptedNoticesTx(tx, sessionID, itemID, time.Now().UTC())
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return events, nil
}

func dismissInterruptedNoticesTx(tx *sql.Tx, sessionID, itemID string, now time.Time) ([]protocol.SessionEvent, error) {
	query := `SELECT id, session_id, turn_id, status, payload, created_at FROM items WHERE session_id = ? AND kind = ?`
	args := []any{sessionID, string(protocol.ItemStatusNotice)}
	if itemID != "" {
		query += ` AND id = ?`
		args = append(args, itemID)
	}
	query += ` ORDER BY seq_order ASC`

	rows, err := tx.Query(query, args...)
	if err != nil {
		return nil, err
	}
	type noticeRow struct {
		item      protocol.Item
		notice    protocol.NoticePayload
		createdMS int64
	}
	var targets []noticeRow
	for rows.Next() {
		var r noticeRow
		var rawPayload string
		if err := rows.Scan(&r.item.ID, &r.item.SessionID, &r.item.TurnID, &r.item.Status, &rawPayload, &r.createdMS); err != nil {
			rows.Close()
			return nil, err
		}
		if json.Unmarshal([]byte(rawPayload), &r.notice) != nil {
			continue
		}
		if !isInterruptedNoticePayload(r.notice) || r.notice.Dismissed {
			continue
		}
		targets = append(targets, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	var events []protocol.SessionEvent
	for _, r := range targets {
		r.notice.Interrupted = true
		r.notice.Dismissed = true
		r.item.Kind = protocol.ItemStatusNotice
		r.item.CreatedAt = time.UnixMilli(r.createdMS).UTC()
		r.item.UpdatedAt = now
		r.item.Payload, _ = json.Marshal(r.notice)
		if _, err := tx.Exec(`UPDATE items SET payload = ?, updated_at = ? WHERE id = ?`, string(r.item.Payload), now.UnixMilli(), r.item.ID); err != nil {
			return nil, err
		}
		ev, err := appendEventTx(tx, r.item.SessionID, r.item.TurnID, r.item.ID, protocol.EventSessionUpdated, marshalItem(r.item), now)
		if err != nil {
			return nil, err
		}
		events = append(events, ev)
	}
	return events, nil
}

func insertItemTx(tx *sql.Tx, it protocol.Item) (int64, error) {
	var maxOrder int64
	_ = tx.QueryRow(`SELECT COALESCE(MAX(seq_order), 0) FROM items WHERE session_id = ?`, it.SessionID).Scan(&maxOrder)
	nextOrder := maxOrder + 1
	_, err := tx.Exec(`
INSERT INTO items(id, session_id, turn_id, kind, status, payload, seq_order, created_at, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		it.ID, it.SessionID, it.TurnID, string(it.Kind), it.Status, string(it.Payload),
		nextOrder, it.CreatedAt.UnixMilli(), it.UpdatedAt.UnixMilli(),
	)
	return nextOrder, err
}

func appendEventTx(tx *sql.Tx, sessionID, turnID, itemID string, kind protocol.EventKind, payload json.RawMessage, now time.Time) (protocol.SessionEvent, error) {
	return appendEventWithTouchTx(tx, sessionID, turnID, itemID, kind, payload, now, true)
}

func appendEventWithTouchTx(tx *sql.Tx, sessionID, turnID, itemID string, kind protocol.EventKind, payload json.RawMessage, now time.Time, touchUpdatedAt bool) (protocol.SessionEvent, error) {
	var nextSeq int64
	var err error
	if touchUpdatedAt {
		err = tx.QueryRow(
			`UPDATE sessions SET last_seq = last_seq + 1, updated_at = ? WHERE id = ? RETURNING last_seq`,
			now.UnixMilli(), sessionID,
		).Scan(&nextSeq)
	} else {
		err = tx.QueryRow(
			`UPDATE sessions SET last_seq = last_seq + 1 WHERE id = ? RETURNING last_seq`,
			sessionID,
		).Scan(&nextSeq)
	}
	if err != nil {
		return protocol.SessionEvent{}, err
	}
	if len(payload) == 0 {
		payload = json.RawMessage(`{}`)
	}
	if _, err := tx.Exec(
		`INSERT INTO events(session_id, seq, turn_id, item_id, kind, payload, schema_version, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		sessionID, nextSeq, turnID, itemID, string(kind), string(payload), protocol.EventSchemaV1, now.UnixMilli(),
	); err != nil {
		return protocol.SessionEvent{}, err
	}
	return protocol.SessionEvent{
		SessionID:     sessionID,
		Seq:           nextSeq,
		TurnID:        turnID,
		ItemID:        itemID,
		Kind:          kind,
		Payload:       payload,
		SchemaVersion: protocol.EventSchemaV1,
		Timestamp:     now,
	}, nil
}

func (s *Store) appendEventPreparedTx(tx *sql.Tx, sessionID, turnID, itemID string, kind protocol.EventKind, payload json.RawMessage, now time.Time) (protocol.SessionEvent, error) {
	var nextSeq int64
	stmt := tx.Stmt(s.stmtBumpSeqTouch)
	err := stmt.QueryRow(now.UnixMilli(), sessionID).Scan(&nextSeq)
	_ = stmt.Close()
	if err != nil {
		return protocol.SessionEvent{}, err
	}
	if len(payload) == 0 {
		payload = json.RawMessage(`{}`)
	}
	ins := tx.Stmt(s.stmtInsertEvent)
	_, err = ins.Exec(sessionID, nextSeq, turnID, itemID, string(kind), string(payload), protocol.EventSchemaV1, now.UnixMilli())
	_ = ins.Close()
	if err != nil {
		return protocol.SessionEvent{}, err
	}
	return protocol.SessionEvent{
		SessionID:     sessionID,
		Seq:           nextSeq,
		TurnID:        turnID,
		ItemID:        itemID,
		Kind:          kind,
		Payload:       payload,
		SchemaVersion: protocol.EventSchemaV1,
		Timestamp:     now,
	}, nil
}

func cancelRunningCompactionsTx(tx *sql.Tx, sessionID, turnID string, now time.Time) error {
	rows, err := tx.Query(
		`SELECT id, payload FROM items WHERE session_id = ? AND turn_id = ? AND kind = ? AND status = ?`,
		sessionID, turnID, string(protocol.ItemCompaction), string(protocol.CompactionRunning),
	)
	if err != nil {
		return err
	}
	type pending struct {
		id      string
		payload string
	}
	var list []pending
	for rows.Next() {
		var p pending
		if err := rows.Scan(&p.id, &p.payload); err != nil {
			rows.Close()
			return err
		}
		list = append(list, p)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	nowMS := now.UnixMilli()
	for _, p := range list {
		var cp protocol.CompactionPayload
		_ = json.Unmarshal([]byte(p.payload), &cp)
		cp.Status = protocol.CompactionCancelled
		if cp.Error == "" {
			cp.Error = "Engine restarted while compacting context."
		}
		raw, _ := json.Marshal(cp)
		if _, err := tx.Exec(
			`UPDATE items SET status = ?, payload = ?, updated_at = ? WHERE id = ?`,
			string(protocol.CompactionCancelled), string(raw), nowMS, p.id,
		); err != nil {
			return err
		}
	}
	return nil
}

func marshalItem(it protocol.Item) json.RawMessage {
	b, _ := json.Marshal(it)
	return b
}

func hashRequest(v any) string {
	b, _ := json.Marshal(v)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}
