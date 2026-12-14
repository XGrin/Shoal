package ui

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/XGrin/Shoal/internal/protocol"
	s "github.com/egoist/mygo/style"
	myui "github.com/egoist/mygo/ui"
)

var pullTitle = regexp.MustCompile(`(?:Merge pull request #|\(#)([1-9][0-9]*)(?:\)| |$)`)

func pullNumber(title string) string {
	if m := pullTitle.FindStringSubmatch(title); m != nil {
		return m[1]
	}
	return ""
}

func isHeadCommit(refs []string) bool {
	for _, ref := range refs {
		if ref == "HEAD" || strings.HasPrefix(ref, "HEAD -> ") {
			return true
		}
	}
	return false
}

// Each occupied lane awaits one parent. Reuse empty lanes without moving
// unrelated lines, and join a parent already pending in another lane.
type graphRow struct {
	lane     int
	edges    [][2]int
	incoming bool
}

func historyGraph(commits []protocol.Revision) ([]graphRow, int) {
	var lanes []string
	allocate := func(id string) int {
		if i := slices.Index(lanes, id); i >= 0 {
			return i
		}
		if i := slices.Index(lanes, ""); i >= 0 {
			lanes[i] = id
			return i
		}
		lanes = append(lanes, id)
		return len(lanes) - 1
	}
	rows := make([]graphRow, len(commits))
	for i, c := range commits {
		r := &rows[i]
		r.incoming = slices.Contains(lanes, c.ID)
		r.lane = allocate(c.ID)
		for j, id := range lanes {
			if id != "" && j != r.lane {
				r.edges = append(r.edges, [2]int{j, j})
			}
		}
		lanes[r.lane] = ""
		for j, id := range c.Parents {
			if j == 0 && !slices.Contains(lanes, id) {
				lanes[r.lane] = id
			}
			r.edges = append(r.edges, [2]int{r.lane, allocate(id)})
		}
	}
	return rows, len(lanes)
}

func (r graphRow) draw(count int, head bool) {
	colors := []string{"#8358d9", "#159887", "#d58a16", "#4284db", "#c05283"}
	width := max(32, min(count, 8)*12+8)
	x := func(lane int) int { return 9 + lane*min(12*max(count-1, 1), width-16)/max(count-1, 1) }
	var b strings.Builder
	fmt.Fprintf(&b, `<svg xmlns="http://www.w3.org/2000/svg" width="%d" height="30" viewBox="0 0 %d 30">`, width, width)
	line := func(a, y, to int) {
		fmt.Fprintf(&b, `<path d="M%d %d C%d 23 %d 22 %d 30" stroke="%s" stroke-width="1.5" fill="none"/>`, x(a), y, x(a), x(to), x(to), colors[to%len(colors)])
	}
	for _, edge := range r.edges {
		y := 0
		if edge[0] == r.lane {
			y = 15
		}
		line(edge[0], y, edge[1])
	}
	color := colors[r.lane%len(colors)]
	if r.incoming {
		fmt.Fprintf(&b, `<path d="M%d 0v15" stroke="%s" stroke-width="1.5"/>`, x(r.lane), color)
	}
	if head {
		fmt.Fprintf(&b, `<circle cx="%d" cy="15" r="5" stroke="%s" fill="none"/>`, x(r.lane), color)
	}
	fmt.Fprintf(&b, `<circle cx="%d" cy="15" r="3" fill="%s"/></svg>`, x(r.lane), color)
	myui.Image(myui.MustParseSVG([]byte(b.String()))).Style(s.Width(float32(width)), s.Height(30), s.NoShrink(true))
}
