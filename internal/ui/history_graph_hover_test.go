package ui

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/protocol"
	s "github.com/egoist/mygo/style"
	myui "github.com/egoist/mygo/ui"
)

func TestHistoryGraphHoverTracks(t *testing.T) {
	rows, n := historyGraph([]protocol.Revision{
		{ID: "merge-one", Parents: []string{"merge-two", "side-one"}},
		{ID: "side-one", Parents: []string{"merge-two"}},
		{ID: "merge-two", Parents: []string{"base", "side-two"}},
		{ID: "side-two", Parents: []string{"base"}},
		{ID: "base"},
	})
	first, second := rows[1].track, rows[3].track
	if rows[1].lane != rows[3].lane || first == second {
		t.Fatal("reused lanes must have distinct tracks", rows)
	}
	for _, i := range []int{0, 1, 2} {
		if rows[i].opacity(true, first) != 1 {
			t.Fatalf("first track lost endpoint %d", i)
		}
	}
	if rows[3].opacity(true, first) == 1 || rows[1].opacity(true, second) == 1 {
		t.Fatal("unrelated reused lane was highlighted")
	}
	if rows[4].opacity(true, second) != 1 {
		t.Fatal("common ancestor endpoint dimmed")
	}
	for _, i := range []int{0, 2} {
		for _, stroke := range rows[i].strokes(n) {
			if stroke.track != first {
				continue
			}
			p := stroke.at(.5)
			if got := rows[i].hit(n, float32(p.x), float32(p.y)); got != first {
				t.Fatalf("row %d curve hit %d, want %d", i, got, first)
			}
		}
	}
	if got := rows[1].hit(n, float32(graphWidth(n)-1), 15); got != -1 {
		t.Fatalf("blank area hit track %d", got)
	}
}

// A branch head has no child awaiting it, yet its ring must still be drawn.
func TestHistoryGraphHeadRing(t *testing.T) {
	rows, n := historyGraph([]protocol.Revision{{ID: "tip", Parents: []string{"base"}}, {ID: "base"}})
	if rows[0].incoming {
		t.Fatal("fixture: nothing may await the tip")
	}
	for name, svg := range map[string]string{"plain": rows[0].svg(n, true, -1), "focused": rows[0].svg(n, true, rows[0].track)} {
		if got := strings.Count(svg, `r="5"`); got != 1 {
			t.Fatalf("%s picture of the head has %d rings, want 1", name, got)
		}
	}
	if got := strings.Count(rows[1].svg(n, false, rows[0].track), `r="5"`); got != 0 {
		t.Fatalf("a row below the head drew %d rings", got)
	}
}

// A line that only crosses the row (no endpoint at its commit) must stay
// hoverable, but it does not enlarge the commit's node.
func TestHistoryGraphCrossingHover(t *testing.T) {
	rows, n := historyGraph([]protocol.Revision{{ID: "merge", Parents: []string{"main", "branch"}}, {ID: "branch", Parents: []string{"base"}}, {ID: "main", Parents: []string{"base"}}, {ID: "base"}})
	crossing := rows[0].track
	if slices.Contains(rows[1].members, crossing) || !slices.Contains(rows[1].edgeTracks, crossing) {
		t.Fatalf("fixture: row 1 must carry the merge line as a crossing edge: %+v", rows[1])
	}
	if !rows[1].hoverTrack(crossing) {
		t.Fatal("crossing line is not hoverable")
	}
	svg := rows[1].svg(n, false, crossing)
	if !strings.Contains(svg, `stroke-width="2.25"`) {
		t.Fatal("crossing line lost its emphasis")
	}
	if !strings.Contains(svg, `r="3.00"`) || strings.Contains(svg, `r="3.75"`) {
		t.Fatal("a crossing line must not enlarge the commit node")
	}
	if _, err := myui.ParseSVG([]byte(svg)); err != nil {
		t.Fatal(err)
	}
}

func TestHistoryGraphHoverNative(t *testing.T) {
	rows, n := historyGraph([]protocol.Revision{{ID: "merge", Parents: []string{"main", "branch"}}, {ID: "branch", Parents: []string{"base"}}, {ID: "main", Parents: []string{"base"}}, {ID: "base"}})
	focus := newHistoryGraphFocus()
	clicks := 0
	tt := newUITester(t, func() {
		myui.Column().Style(s.Width(s.Fill)).Children(func() {
			for i, row := range rows {
				id := []string{"merge", "branch", "main", "base"}[i]
				move, leave := historyRowPointer(focus, row, n, id)
				myui.Row().Style(s.Direction(s.Horizontal), s.Height(30), s.Padding(0, historyRowPad), s.Width(s.Fill)).OnPointerMove(move).OnHover(func(inside bool) {
					if !inside {
						leave()
					}
				}).OnClick(func() { clicks++ }).Children(func() {
					row.drawHover(n, false, focus)
					myui.Row().Style(s.Direction(s.Horizontal), s.Grow(1), s.MinWidth(0), s.Gap(6), graphMotion(), s.Opacity(func() float32 { return row.opacity(focus.active.Get(), focus.path.Get()) })).Children(func() {
						myui.Text(id)
						myui.Text("PR").OnClick(func() { clicks += 10 })
						myui.Text("Author  Dec 9")
					})
				})
			}
		})
	}, 480, 180)
	defer tt.Close()
	tt.Frame()
	// Over the commit's words: the row keeps its own track focused.
	row, ok := tt.Find("branch")
	if !ok {
		t.Fatal("missing row")
	}
	tt.MoveTo(row.Center())
	if !focus.active.Peek() || focus.path.Peek() != rows[1].track {
		t.Fatal("commit content hover did not focus its track", focus.path.Peek())
	}
	// Over the graph, on the branch's own line.
	tt.MoveTo(myui.Point{X: historyRowPad + float32(graphX(n, rows[1].lane)), Y: row.Center().Y})
	if !focus.active.Peek() || focus.path.Peek() != rows[1].track {
		t.Fatal("graph hover did not focus its track", focus.path.Peek())
	}
	// Over the graph, beside any line: nothing is focused, and the highlight
	// clears once the pointer has left everything.
	tt.MoveTo(myui.Point{X: historyRowPad + 1, Y: row.Center().Y})
	if focus.active.Peek() {
		t.Fatal("blank graph area kept a focus")
	}
	tt.MoveTo(row.Center())
	if err := tt.Click("branch"); err != nil {
		t.Fatal(err)
	}
	if clicks != 1 {
		t.Fatal("row click lost", clicks)
	}
	if err := tt.Click("PR"); err != nil {
		t.Fatal(err)
	}
	if clicks != 11 {
		t.Fatal("nested PR click changed", clicks)
	}
	// Below the last row: the pointer has left every row.
	last, ok := tt.Find("base")
	if !ok {
		t.Fatal("missing last row")
	}
	tt.MoveTo(myui.Point{X: last.Center().X, Y: last.Y + last.H + 10})
	if focus.active.Peek() {
		t.Fatal("leaving rows did not deactivate focus")
	}
	tt.Advance(historyFocusClearDelay)
	if focus.path.Peek() != -1 {
		t.Fatal("focus did not clear after the pointer left")
	}
	if !slices.Contains(rows[0].members, rows[1].track) {
		t.Fatal("merge endpoint missing")
	}
}

// Search results are a subset of the history, so hovering one must not focus a
// graph track borrowed from a different commit's row.
func TestHistorySearchHoverKeepsRowsUndimmed(t *testing.T) {
	const height = 840
	a := NewApp(historyTester{newPanelTester(client.NewMockClient(client.MockOptions{}))}, Options{Lang: LangZH})
	tt := newUITester(t, a.View, 1400, height)
	defer tt.Close()
	settleFrames(tt)
	for _, label := range []string{"右侧边栏", "历史"} {
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
		settlePanelAnim(tt)
	}
	h := a.panelSessionFor(a.activePanelScopePeek()).history
	waitForUI(t, tt, 3*time.Second, "history commits", func() bool {
		return !h.busy.Peek() && len(h.commits.Peek()) > 0
	})
	settleFrames(tt)
	if !tt.HasText("Third") || !tt.HasText("Second") {
		t.Fatalf("history not loaded; texts=%q", tt.Texts())
	}
	hover := func(label string) {
		t.Helper()
		r, ok := tt.Find(label)
		if !ok {
			t.Fatalf("missing %q", label)
		}
		tt.MoveTo(r.Center())
		tt.Frame()
	}
	// Unfiltered, hovering a commit focuses its track.
	hover("Third")
	if !h.graphFocus.active.Peek() {
		t.Fatal("fixture: hovering a commit should focus its track")
	}
	// Window corner, off the history rows.
	tt.MoveTo(myui.Point{X: 5, Y: height - 5})
	tt.Advance(historyFocusClearDelay)
	tt.Frame()

	h.filter.Set("Third")
	settleFrames(tt)
	if tt.HasText("Second") {
		t.Fatalf("search should hide other commits; texts=%q", tt.Texts())
	}
	hover("Third")
	if h.graphFocus.active.Peek() || h.graphFocus.path.Peek() != -1 {
		t.Fatalf("search result hover focused track %d", h.graphFocus.path.Peek())
	}
}

func TestHistoryGraphFocusTransitions(t *testing.T) {
	rows, n := historyGraph([]protocol.Revision{{ID: "a", Parents: []string{"b", "side"}}, {ID: "side", Parents: []string{"b"}}, {ID: "b"}})
	for i, row := range rows {
		for _, track := range []int{-1, row.track} {
			if _, err := myui.ParseSVG([]byte(row.svg(n, i == 0, track))); err != nil {
				t.Fatal(err)
			}
		}
	}
}
