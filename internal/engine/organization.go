package engine

import (
	"encoding/json"
	"errors"
	"log"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/XGrin/Shoal/internal/protocol"
	"github.com/XGrin/Shoal/internal/storage"
)

var ErrOrganizationConflict = errors.New("organization changed")

const organizationKey = "session.organization"

func (e *Engine) Organization() (protocol.Organization, error) {
	var o protocol.Organization
	raw, err := e.store.GetHostMeta(organizationKey)
	if err == nil && raw != "" {
		err = json.Unmarshal([]byte(raw), &o)
	}
	return o, err
}

func (e *Engine) SetOrganization(next protocol.Organization) (protocol.Organization, error) {
	e.organizationMu.Lock()
	defer e.organizationMu.Unlock()
	old, err := e.Organization()
	if err != nil {
		return old, err
	}
	if next.Revision < old.LastEdit || next.Revision > old.Revision {
		return old, ErrOrganizationConflict
	}
	return e.commitOrganization(old, next)
}

func (e *Engine) commitOrganization(old, o protocol.Organization) (protocol.Organization, error) {
	if o.ArchiveAfterDays < 0 || o.ArchiveAfterDays > 3650 || len(o.Groups) > 1000 {
		return old, storage.ErrInvalidInput
	}
	seen, names := map[string]bool{}, map[string]bool{}
	check := func(ids []string) bool {
		for _, id := range ids {
			if id == "" || seen[id] {
				return false
			}
			seen[id] = true
		}
		return true
	}
	if !check(o.Pinned) || !check(o.Archived) {
		return old, storage.ErrInvalidInput
	}
	for _, g := range o.Groups {
		if strings.TrimSpace(g.Name) == "" || len(g.Name) > 512 || names[g.Name] || !check(g.Sessions) {
			return old, storage.ErrInvalidInput
		}
		names[g.Name] = true
	}
	for id, until := range o.Snoozed {
		seen[id] = true
		if until.IsZero() || id == "" {
			return old, storage.ErrInvalidInput
		}
	}
	for id := range o.Unarchived {
		seen[id] = true
	}
	for id, seq := range old.ReadThrough {
		if o.ReadThrough[id] < seq {
			if o.ReadThrough == nil {
				o.ReadThrough = map[string]int64{}
			}
			o.ReadThrough[id] = seq
		}
	}
	for id := range o.ReadThrough {
		seen[id] = true
	}
	if err := e.store.ValidateOrganization(seen, o.ReadThrough); err != nil {
		return old, err
	}
	for provider, models := range o.Agents.CustomModels {
		if strings.TrimSpace(provider) == "" || len(provider) > 128 {
			return old, storage.ErrInvalidInput
		}
		for _, model := range models {
			if strings.TrimSpace(model) == "" || len(model) > 512 {
				return old, storage.ErrInvalidInput
			}
		}
	}
	if tm := o.Agents.TitleModel; tm != nil {
		prov := strings.TrimSpace(tm.Provider)
		mdl := strings.TrimSpace(tm.Model)
		if prov == "" || len(prov) > 128 || mdl == "" || len(mdl) > 512 {
			return old, storage.ErrInvalidInput
		}
	}
	o.Revision = old.Revision + 1
	o.LastEdit = o.Revision
	return e.persistOrganization(old, o, nil)
}

// Read receipts advance the event revision without invalidating concurrent sidebar edits.
func (e *Engine) MarkRead(p protocol.ReadReceipt) (protocol.Organization, error) {
	e.organizationMu.Lock()
	defer e.organizationMu.Unlock()
	old, err := e.Organization()
	if err != nil {
		return old, err
	}
	if p.SessionID == "" || p.Seq <= 0 {
		return old, storage.ErrInvalidInput
	}
	if old.ReadThrough[p.SessionID] >= p.Seq {
		return old, nil
	}
	sess, err := e.store.GetSession(p.SessionID)
	if err != nil {
		return old, err
	}
	if p.Seq > sess.LastSeq {
		return old, storage.ErrInvalidInput
	}
	next := old
	next.Revision++
	next.ReadThrough = maps.Clone(old.ReadThrough)
	if next.ReadThrough == nil {
		next.ReadThrough = map[string]int64{}
	}
	next.ReadThrough[p.SessionID] = p.Seq
	return e.persistOrganization(old, next, &p)
}

func (e *Engine) persistOrganization(old, o protocol.Organization, receipt *protocol.ReadReceipt) (protocol.Organization, error) {
	raw, err := json.Marshal(o)
	if err != nil {
		return old, err
	}
	if len(raw) > 1<<20 {
		return old, storage.ErrInvalidInput
	}
	kind := protocol.EventOrganizationUpdated
	payload := raw
	if receipt != nil {
		kind = protocol.EventReadThrough
		payload, err = json.Marshal(protocol.ReadUpdate{Revision: o.Revision, ReadReceipt: *receipt})
		if err != nil {
			return old, err
		}
	}
	if err = e.store.SetHostMeta(organizationKey, string(raw)); err != nil {
		return old, err
	}
	ev := protocol.SessionEvent{Kind: kind, Timestamp: time.Now().UTC(), Payload: payload}
	e.publishHost(ev)
	return o, nil
}

func (e *Engine) runOrganizationLoop() {
	defer e.wg.Done()
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	for {
		if err := e.sweepOrganization(time.Now(), nil); err != nil {
			log.Printf("organization sweep: %v", err)
		}
		select {
		case <-e.baseCtx.Done():
			return
		case <-tick.C:
		}
	}
}

func (e *Engine) sweepOrganization(now time.Time, deleted []string) error {
	e.organizationMu.Lock()
	defer e.organizationMu.Unlock()
	o, err := e.Organization()
	if err != nil || o.Revision == 0 {
		return err
	}
	changed := false
	for id, until := range o.Snoozed {
		if !until.After(now) {
			delete(o.Snoozed, id)
			changed = true
		}
	}
	if deleted == nil {
		refs := append(slices.Clone(o.Pinned), o.Archived...)
		for _, g := range o.Groups {
			refs = append(refs, g.Sessions...)
		}
		refs = slices.AppendSeq(refs, maps.Keys(o.Snoozed))
		refs = slices.AppendSeq(refs, maps.Keys(o.ReadThrough))
		refs = slices.AppendSeq(refs, maps.Keys(o.Unarchived))
		if len(refs) > 0 {
			deleted, err = e.store.MissingSessions(refs)
			if err != nil {
				return err
			}
		}
	}
	if len(deleted) > 0 {
		gone := func(id string) bool { return slices.Contains(deleted, id) }
		o.Pinned = slices.DeleteFunc(o.Pinned, gone)
		o.Archived = slices.DeleteFunc(o.Archived, gone)
		for i, g := range o.Groups {
			o.Groups[i].Sessions = slices.DeleteFunc(g.Sessions, gone)
		}
		for _, id := range deleted {
			delete(o.ReadThrough, id)
			delete(o.Unarchived, id)
			delete(o.Snoozed, id)
		}
		changed = true
	}
	if o.ArchiveAfterDays > 0 {
		cutoff := now.AddDate(0, 0, -o.ArchiveAfterDays)
		ids, err := e.store.ArchiveCandidates(cutoff)
		if err != nil {
			return err
		}
		excluded := map[string]bool{}
		for _, id := range o.Pinned {
			excluded[id] = true
		}
		for _, id := range o.Archived {
			excluded[id] = true
		}
		for _, id := range ids {
			if excluded[id] || !o.Unarchived[id].Before(cutoff) || o.Snoozed[id].After(now) {
				continue
			}
			o.Archived = append(o.Archived, id)
			delete(o.Unarchived, id)
			for i, g := range o.Groups {
				o.Groups[i].Sessions = slices.DeleteFunc(g.Sessions, func(v string) bool { return v == id })
			}
			changed = true
		}
	}
	if changed {
		_, err = e.commitOrganization(o, o)
	}
	return err
}
