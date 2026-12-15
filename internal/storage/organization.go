package storage

import (
	"encoding/json"
	"time"

	"github.com/XGrin/Shoal/internal/protocol"
)

// ValidateOrganization checks all referenced sessions in one SQLite snapshot.
// A read marker must never acknowledge an event that has not happened yet.
func (s *Store) ValidateOrganization(ids map[string]bool, read map[string]int64) error {
	if len(ids) == 0 {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	raw, err := json.Marshal(ids)
	if err != nil {
		return err
	}
	rows, err := s.db.Query("SELECT id,last_seq FROM sessions WHERE id IN (SELECT key FROM json_each(?))", string(raw))
	if err != nil {
		return err
	}
	defer rows.Close()
	matched := 0
	for rows.Next() {
		var id string
		var last int64
		if err := rows.Scan(&id, &last); err != nil {
			return err
		}
		if ids[id] {
			matched++
			if read[id] < 0 || read[id] > last {
				return ErrInvalidInput
			}
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if matched != len(ids) {
		return ErrNotFound
	}
	return nil
}

func (s *Store) MissingSessions(ids []string) ([]string, error) {
	raw, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	return s.organizationIDs(`SELECT value FROM json_each(?) j WHERE NOT EXISTS(SELECT 1 FROM sessions WHERE id=j.value)`, string(raw))
}

func (s *Store) ArchiveCandidates(cutoff time.Time) ([]string, error) {
	return s.organizationIDs(`SELECT s.id FROM sessions s
 WHERE s.updated_at < ? AND s.side_parent_session_id IS NULL AND s.parent_session_id IS NULL
 AND NOT EXISTS(SELECT 1 FROM sessions c WHERE (c.id=s.id OR c.parent_session_id=s.id)
 AND c.side_parent_session_id IS NULL AND (
 EXISTS(SELECT 1 FROM turns t WHERE t.session_id=c.id AND t.state IN (?,?,?))
 OR EXISTS(SELECT 1 FROM subagent_tasks d WHERE d.parent_session_id=c.id AND d.dismissed=0 AND d.delivered_turn_id IS NULL)))
 ORDER BY s.updated_at DESC,s.id DESC`, cutoff.UnixMilli(), protocol.TurnAccepted, protocol.TurnRunning, protocol.TurnAwaitingUser)
}

func (s *Store) organizationIDs(query string, args ...any) ([]string, error) {
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}
