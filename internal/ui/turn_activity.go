package ui

import (
	"fmt"
	"slices"
	"strings"

	"github.com/XGrin/Shoal/internal/client"
	s "github.com/egoist/mygo/style"
	myui "github.com/egoist/mygo/ui"
)

// fileEdit is a file the edit-class calls of a turn touched: its path relative to the
// workspace checkout once the Files tab can name it that way, else the path as the tool
// reported it; whether the Files tab can open it; and the lines its calls added when
// any of them reported a count.
type fileEdit struct {
	path     string
	open     bool
	added    int
	hasAdded bool
}

// turnStats summarizes the activity rows of one turn for the activity header and the
// edits card. calls counts every tool call by class and failed the ones that failed.
// readFiles and edits list the files the calls that succeeded touched, each once in the
// order first seen, and the pathless counts are the succeeded calls that named no file,
// as a patch or a change whose details had not arrived yet.
type turnStats struct {
	calls             [toolClassCount]int
	failed            int
	thinking          int
	thinkMS           int64
	resolvedApprovals int
	readFiles         []string
	pathlessReads     int
	edits             []fileEdit
	pathlessEdits     int
}

// turnToolStats gathers turnStats from the activity rows; turnID "" takes the rows of
// every turn. Files are named against ws, the conversation's panel target: the same
// file reached by an absolute and by a relative path counts once, and only a file of a
// workspace the panel can list opens.
func turnToolStats(rows []*transcriptRow, turnID string, ws panelTarget) turnStats {
	var st turnStats
	if len(rows) == 0 {
		return st
	}
	var readSeen map[string]bool
	var editAt map[string]int
	for _, r := range rows {
		if r == nil || (turnID != "" && r.turnID != turnID) || !r.isActivity() {
			continue
		}
		if r.kind == client.ItemThinking {
			st.thinking++
			st.thinkMS += r.durationMS.Get()
			continue
		}
		if r.kind == client.ItemApproval {
			if r.decision != nil && r.decision.Get() != client.ApprovalPending {
				st.resolvedApprovals++
			}
			continue
		}
		tc := r.tool.Get()
		class := classifyTool(tc)
		st.calls[class]++
		if toolEffectiveStatus(tc) == client.ToolFailed {
			st.failed++
			continue
		}
		if tc.FilePath == "" {
			if class == toolClassRead {
				st.pathlessReads++
			} else if class == toolClassEdit {
				st.pathlessEdits++
			}
			continue
		}
		file, open := tc.FilePath, false
		if ws.hasCheckout() {
			if rel := workspaceLinkTarget(file, ws.dir).rel; rel != "" {
				file, open = rel, true
			}
		}
		switch class {
		case toolClassRead:
			if readSeen == nil {
				readSeen = map[string]bool{}
			}
			if readSeen[file] {
				continue
			}
			readSeen[file] = true
			st.readFiles = append(st.readFiles, toolFileName(file))
		case toolClassEdit:
			if editAt == nil {
				editAt = map[string]int{}
			}
			edit := fileEdit{path: file, open: open}
			if tc.AddedLines != nil {
				edit.added, edit.hasAdded = *tc.AddedLines, true
			}
			if i, seen := editAt[file]; seen {
				st.edits[i].added += edit.added
				st.edits[i].hasAdded = st.edits[i].hasAdded || edit.hasAdded
				continue
			}
			editAt[file] = len(st.edits)
			st.edits = append(st.edits, edit)
		}
	}
	return st
}

// filesRead is how many files the reads touched: the ones named and one for each
// read that named none.
func (st turnStats) filesRead() int {
	return len(st.readFiles) + st.pathlessReads
}

// filesEdited is how many files the edits touched, the ones named and one for each
// edit that named none.
func (st turnStats) filesEdited() int {
	return len(st.edits) + st.pathlessEdits
}

// activityPhrase is a counted phrase: in Chinese, and in English for one and for more.
type activityPhrase struct{ zh, one, many string }

func (p activityPhrase) format(n int, lang Lang) string {
	format := p.zh
	if lang == LangEN {
		format = p.one
		if n > 1 && p.many != "" {
			format = p.many
		}
	}
	if strings.ContainsRune(format, '%') {
		return fmt.Sprintf(format, n)
	}
	return format
}

// activitySummaryMaxPhrases is how many classes the activity header names before it
// folds the rest into a count.
const activitySummaryMaxPhrases = 3

type activityClassEntry struct {
	class  toolClass
	phrase activityPhrase
}

// activityClassPhrases lists the call-counted tool classes shown after reads,
// commands, and edits, in display order before thinking and other tools.
var activityClassPhrases = []activityClassEntry{
	{toolClassSearch, activityPhrase{"搜索了 %d 次", "Searched once", "Searched %d times"}},
	{toolClassWebSearch, activityPhrase{"搜索了 %d 次网页", "Searched the web once", "Searched the web %d times"}},
	{toolClassWebFetch, activityPhrase{"获取了 %d 个网页", "Fetched %d page", "Fetched %d pages"}},
	{toolClassPlan, activityPhrase{"更新了计划", "Updated the plan", "Updated the plan"}},
}

// activitySummary says in one line what the rows did, by tool class in the order a
// reader looks for it: the files read by name, the commands, the edits, the searches
// and web/plan calls, the thinking and the other tools.
func activitySummary(rows []*transcriptRow, ws panelTarget, lang Lang) string {
	st := turnToolStats(rows, "", ws)
	phrases := make([]string, 0, toolClassCount+1)
	if st.filesRead() > 0 {
		phrases = append(phrases, readActivityPhrase(st.readFiles, st.pathlessReads, lang))
	}
	phrases = appendActivityPhrase(phrases, st.calls[toolClassCommand], activityPhrase{"运行了 %d 条命令", "Ran %d command", "Ran %d commands"}, lang)
	phrases = appendActivityPhrase(phrases, st.filesEdited(), activityPhrase{"编辑了 %d 个文件", "Edited %d file", "Edited %d files"}, lang)
	for _, entry := range activityClassPhrases {
		phrases = appendActivityPhrase(phrases, st.calls[entry.class], entry.phrase, lang)
	}
	if st.thinking > 0 {
		phrases = append(phrases, st.thinkingPhrase(lang))
	}
	phrases = appendActivityPhrase(phrases, st.calls[toolClassOther], activityPhrase{"使用了 %d 个工具", "Used %d tool", "Used %d tools"}, lang)

	var parts []string
	if len(phrases) > activitySummaryMaxPhrases {
		parts = slices.Clone(phrases[:activitySummaryMaxPhrases])
		parts = append(parts, activityPhrase{"等 %d 项", "%d more", "%d more"}.format(len(phrases)-activitySummaryMaxPhrases, lang))
	} else {
		parts = phrases
	}
	if st.resolvedApprovals > 0 {
		parts = append(parts, activityPhrase{"%d 条已处理审批", "%d resolved approval", "%d resolved approvals"}.format(st.resolvedApprovals, lang))
	}
	if st.failed > 0 {
		parts = append(parts, activityPhrase{"%d 个失败", "%d failed", "%d failed"}.format(st.failed, lang))
	}
	return strings.Join(parts, " · ")
}

func appendActivityPhrase(parts []string, n int, p activityPhrase, lang Lang) []string {
	if n > 0 {
		return append(parts, p.format(n, lang))
	}
	return parts
}

// thinkingPhrase gives the thinking time once the thoughts completed; a thought still
// streaming has none yet, so it counts the thoughts instead.
func (st turnStats) thinkingPhrase(lang Lang) string {
	if st.thinkMS > 0 {
		return [2]string{"思考了 ", "Thought for "}[lang] + workingElapsed(max(1, int(st.thinkMS/1000)), lang)
	}
	return activityPhrase{"思考了 %d 次", "Thought %d time", "Thought %d times"}.format(st.thinking, lang)
}

// readActivityPhrase names the first two files read and counts the rest, the reads
// that named no file included.
func readActivityPhrase(files []string, pathless int, lang Lang) string {
	listed := files[:min(2, len(files))]
	more := len(files) + pathless - len(listed)
	if len(listed) == 0 {
		return activityPhrase{"读取了 %d 个文件", "Read %d file", "Read %d files"}.format(pathless, lang)
	}
	if lang == LangZH {
		phrase := "读取了 " + strings.Join(listed, "、")
		if more > 0 {
			phrase += fmt.Sprintf(" 及另外 %d 个文件", more)
		}
		return phrase
	}
	switch {
	case more == 1:
		return "Read " + strings.Join(listed, ", ") + " and 1 more file"
	case more > 1:
		return fmt.Sprintf("Read %s and %d more files", strings.Join(listed, ", "), more)
	case len(listed) == 2:
		return "Read " + listed[0] + " and " + listed[1]
	default:
		return "Read " + listed[0]
	}
}

// renderTurnEdits renders the edits card under the last assistant reply of a turn: the
// files the turn's edit-class calls named, each once with the lines added, opening in
// the Files tab on click. It belongs to the reply rather than to the activity group, so
// folding the intermediate steps leaves it in place.
func (a *App) renderTurnEdits(r *transcriptRow) {
	edits := myui.NewMemoFunc(func() []fileEdit {
		if r == nil || r.turnID == "" {
			return nil
		}
		a.rows.Get()
		entry := a.transcriptIndex.turns[r.turnID]
		if entry == nil || entry.lastAssistant != r || len(entry.activityRows) == 0 {
			return nil
		}
		return turnToolStats(entry.activityRows, r.turnID, a.shellApp().currentPanelTarget()).edits
	}, slices.Equal[[]fileEdit])
	myui.Show(func() bool { return len(edits.Get()) > 0 }, func() {
		open := r.editsExpanded
		title := func() string {
			return activityPhrase{"%d 个文件有改动", "%d file changed", "%d files changed"}.format(len(edits.Get()), a.lang.Get())
		}
		var listH float32
		toggleOpen := a.revealToggle(open, &listH)
		myui.Column().Style(
			s.Width(s.Fill), s.Margin(0, 0, 8, 0), s.Radius(rheaRadiusField), s.Overflow(s.Clip),
			s.Background(colCanvasSubtle), s.BorderWidth(1), s.BorderColor(colHairline),
		).Children(func() {
			undone := func() bool {
				a.rows.Get()
				if entry := a.transcriptIndex.turns[r.turnID]; entry != nil {
					for _, row := range entry.activityRows {
						if row.tool != nil && row.tool.Get().Undone {
							return true
						}
					}
				}
				return false
			}
			headerRow := myui.Row().Style(
				s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8), s.Width(s.Fill), s.Height(pickerDimension(36, 46)),
				s.Padding(0, 10),
				s.Hover(s.Background(colRowHover)), s.Pressed(s.Background(colBarPressed)),
			)
			rowClickArea(headerRow, toggleOpen).Children(func() {
				myui.Row().Style(
					s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(7), s.Grow(1), s.MinWidth(0), s.Height(s.Fill),
					s.Cursor(s.CursorPointer),
				).Focusable().Role(myui.RoleButton).Expanded(open.Get).Label(title).OnClick(toggleOpen).Children(func() {
					glyph(icPencil, 13, colTranscriptMeta)
					myui.Text(title).Style(s.FontSize(12.5), s.FontWeight(s.Regular), s.TextColor(colTextSecondary), s.MaxLines(1), s.MinWidth(0), s.Shrink(1))
				})
				myui.Show(undone, func() { undoBadge(a) }, func() { a.undoEntry(r.turnID) })
				myui.Show(func() bool {
					return !undone() && a.canOpenCommitPR()
				}, func() {
					prLabel := func() string {
						if a.lang.Get() == LangZH {
							return "提交并创建 PR"
						}
						return "Commit & PR"
					}
					prBtn, _ := buttonBase(buttonSecondary, prLabel, pickerDimension(compactControl, 44), func() {
						a.openCommitPRFromTurnEdits(edits.Peek())
					})
					prBtn.Style(s.Gap(5), s.Padding(0, 9)).Children(func() {
						glyph(icPull, 12, colTextSecondary)
						myui.Text(prLabel).Style(buttonTextAttr(buttonSecondary, 11.5))
					})
				})
				myui.Row().Style(s.Padding(0, 0, 0, 2), s.Align(s.Center), s.NoShrink(true)).Children(func() {
					foldChevron(open.Get, 12, colTranscriptMeta)
				})
			})
			animatedReveal(open.Get, true, func() {
				panel := myui.Column().Style(s.Width(s.Fill), s.Padding(4, 6), s.BorderWidth(1, 0, 0, 0), s.BorderColor(colHairline))
				trackElementHeight(panel, &listH)
				panel.Children(func() {
					myui.For(edits.Get, func(e fileEdit) string { return e.path }, a.renderTurnEditRow)
				})
			}, nil)
		})
	})
}

// renderTurnEditRow is one file of the edits card; a file the Files tab cannot open,
// outside the workspace or in a conversation without one, is listed as reported and
// stays plain text.
func (a *App) renderTurnEditRow(e fileEdit) {
	style := s.Of(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(7), s.Width(s.Fill), s.Height(28), s.Padding(0, 8, 0, 9), s.NoShrink(true))
	var row myui.Element
	if e.open {
		row = myui.Row().Style(style, s.Radius(rheaRadiusControl), s.Cursor(s.CursorPointer),
			s.Hover(s.Background(colRowHover)), s.Pressed(s.Background(colBarPressed)),
		).Focusable().Role(myui.RoleButton).Label(e.path).OnClick(func() { a.openWorkspaceFile(e.path) })
	} else {
		row = myui.Row().Style(style)
	}
	row.Children(func() {
		glyph(icFile, 13, colTextTertiary)
		myui.Text(e.path).Style(s.Font("monospace"), s.FontSize(12), s.TextColor(colTextSecondary), s.MaxLines(1), s.MinWidth(0), s.Shrink(1))
		if e.hasAdded {
			myui.Text(fmt.Sprintf("+%d", e.added)).Style(s.Font("monospace"), s.FontSize(12), s.TextColor(s.Palette.Success), s.NoShrink(true))
		}
	})
}
