package engine

import (
	"strconv"
	"strings"

	"github.com/XGrin/Shoal/internal/protocol"
)

func parseStashList(raw string) []protocol.StashEntry {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	records := strings.Split(raw, "\x1e")
	entries := make([]protocol.StashEntry, 0, len(records))
	for _, rec := range records {
		rec = strings.TrimLeft(rec, "\r\n")
		if rec == "" {
			continue
		}
		fields := strings.Split(rec, "\x00")
		if len(fields) < 5 {
			continue
		}
		oid := strings.TrimSpace(fields[0])
		ref := strings.TrimSpace(fields[1])
		subject := strings.TrimSpace(fields[2])
		date := strings.TrimSpace(fields[3])
		ts, _ := strconv.ParseInt(strings.TrimSpace(fields[4]), 10, 64)
		if oid == "" || ref == "" {
			continue
		}
		branch, msg := parseStashSubject(subject)
		entries = append(entries, protocol.StashEntry{
			Index:     len(entries),
			Ref:       ref,
			OID:       oid,
			Message:   msg,
			Branch:    branch,
			Date:      date,
			Timestamp: ts,
		})
	}
	return entries
}

func parseStashSubject(subject string) (branch, message string) {
	subject = strings.TrimSpace(subject)
	for _, prefix := range []string{"WIP on ", "On "} {
		if rest, ok := strings.CutPrefix(subject, prefix); ok {
			if br, msg, found := strings.Cut(rest, ": "); found {
				br = strings.TrimSpace(br)
				msg = strings.TrimSpace(msg)
				if msg == "" {
					msg = subject
				}
				return br, msg
			}
		}
	}
	return "", subject
}

func listStashes(git func(...string) (string, error)) ([]protocol.StashEntry, error) {
	out, err := git("stash", "list", "--format=%H%x00%gd%x00%gs%x00%as%x00%at%x1e")
	if err != nil {
		return nil, err
	}
	return parseStashList(out), nil
}

// resolveStashTarget matches a requested stash OID against the live stash list
// so concurrent stash pushes/drops cannot shift indices onto the wrong entry.
func resolveStashTarget(oid string, git func(...string) (string, error)) (protocol.StashEntry, error) {
	oid = strings.TrimSpace(oid)
	if oid == "" {
		return protocol.StashEntry{}, panelError("请指定目标 Stash 条目")
	}
	entries, err := listStashes(git)
	if err != nil {
		return protocol.StashEntry{}, err
	}
	for _, entry := range entries {
		if entry.OID == oid {
			return entry, nil
		}
	}
	return protocol.StashEntry{}, panelError("指定的 Stash 已变更或不存在，请刷新后重试")
}

func (e *Engine) handleStashList(git func(...string) (string, error)) (protocol.RepositoryResult, error) {
	var r protocol.RepositoryResult
	entries, err := listStashes(git)
	if err != nil {
		return r, err
	}
	r.Stashes = entries
	r.StashCount = len(entries)
	return r, nil
}

func (e *Engine) handleStashPush(p protocol.RepositoryRequest, git func(...string) (string, error), hasHead func() bool) (protocol.RepositoryResult, error) {
	var r protocol.RepositoryResult
	if !hasHead() {
		return r, panelError("尚无初始提交，无法创建 Stash")
	}
	msg := strings.TrimSpace(strings.NewReplacer("\r\n", " ", "\n", " ", "\r", " ").Replace(p.Message))
	if len(msg) > 1024 {
		return r, panelError("Stash 备注过长")
	}
	args := []string{"stash", "push"}
	if p.IncludeUntracked {
		args = append(args, "--include-untracked")
	}
	if msg != "" {
		args = append(args, "-m", msg)
	}
	out, err := git(args...)
	if err != nil {
		return r, err
	}
	if strings.Contains(out, "No local changes to save") {
		return r, panelError("当前没有可暂存的本地更改")
	}
	entries, err := listStashes(git)
	if err != nil {
		return r, err
	}
	r.Stashes = entries
	r.StashCount = len(entries)
	return r, nil
}

func (e *Engine) handleStashApply(p protocol.RepositoryRequest, git func(...string) (string, error)) (protocol.RepositoryResult, error) {
	var r protocol.RepositoryResult
	target, err := resolveStashTarget(p.Revision, git)
	if err != nil {
		return r, err
	}
	if _, err := git("stash", "apply", target.Ref); err != nil {
		return r, err
	}
	entries, err := listStashes(git)
	if err != nil {
		return r, err
	}
	r.Stashes = entries
	r.StashCount = len(entries)
	return r, nil
}

func (e *Engine) handleStashPop(p protocol.RepositoryRequest, git func(...string) (string, error)) (protocol.RepositoryResult, error) {
	var r protocol.RepositoryResult
	target, err := resolveStashTarget(p.Revision, git)
	if err != nil {
		return r, err
	}
	if _, err := git("stash", "pop", target.Ref); err != nil {
		return r, err
	}
	entries, err := listStashes(git)
	if err != nil {
		return r, err
	}
	r.Stashes = entries
	r.StashCount = len(entries)
	return r, nil
}

func (e *Engine) handleStashDrop(p protocol.RepositoryRequest, git func(...string) (string, error)) (protocol.RepositoryResult, error) {
	var r protocol.RepositoryResult
	target, err := resolveStashTarget(p.Revision, git)
	if err != nil {
		return r, err
	}
	if _, err := git("stash", "drop", target.Ref); err != nil {
		return r, err
	}
	entries, err := listStashes(git)
	if err != nil {
		return r, err
	}
	r.Stashes = entries
	r.StashCount = len(entries)
	return r, nil
}
