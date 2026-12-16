package ui

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/XGrin/Shoal/internal/protocol"
	s "github.com/egoist/mygo/style"
	myui "github.com/egoist/mygo/ui"
)

func isHeadCommit(refs []string) bool {
	for _, ref := range refs {
		if ref == "HEAD" || strings.HasPrefix(ref, "HEAD -> ") {
			return true
		}
	}
	return false
}

// Each occupied lane awaits one parent. A commit is drawn on the first lane
// awaiting it and every other lane awaiting it joins that point, so a
// first-parent chain never leaves its lane. The first parent keeps the lane;
// further parents reuse the first empty lane or open a new one.
type graphRow struct {
	lane       int
	edges      [][2]int
	incoming   bool
	track      int
	edgeTracks []int
	members    []int
}

func historyGraph(commits []protocol.Revision) ([]graphRow, int) {
	var lanes []string
	var tracks []int
	nextTrack := 0
	allocate := func(id string) int {
		if i := slices.Index(lanes, id); i >= 0 {
			return i
		}
		if i := slices.Index(lanes, ""); i >= 0 {
			lanes[i] = id
			tracks[i] = nextTrack
			nextTrack++
			return i
		}
		lanes = append(lanes, id)
		tracks = append(tracks, nextTrack)
		nextTrack++
		return len(lanes) - 1
	}
	rows := make([]graphRow, len(commits))
	for i, c := range commits {
		r := &rows[i]
		r.incoming = slices.Contains(lanes, c.ID)
		r.lane = allocate(c.ID)
		r.track = tracks[r.lane]
		r.members = append(r.members, r.track)
		addEdge := func(from, to, track int) {
			r.edges = append(r.edges, [2]int{from, to})
			r.edgeTracks = append(r.edgeTracks, track)
			if (from == r.lane || to == r.lane) && !slices.Contains(r.members, track) {
				r.members = append(r.members, track)
			}
		}
		for j, id := range lanes {
			switch {
			case j == r.lane || id == "":
			case id == c.ID:
				lanes[j] = ""
				addEdge(j, r.lane, tracks[j])
			default:
				addEdge(j, j, tracks[j])
			}
		}
		lanes[r.lane] = ""
		for j, id := range c.Parents {
			if j == 0 {
				// Keep the first parent connected to this lane even if another
				// lane is already waiting for the same commit. Both lines join
				// when that parent is rendered.
				lanes[r.lane] = id
				addEdge(r.lane, r.lane, r.track)
				continue
			}
			to := allocate(id)
			addEdge(r.lane, to, tracks[to])
		}
	}
	return rows, len(lanes)
}

func graphWidth(count int) int { return max(32, min(count, 8)*12+8) }

func graphX(count, lane int) float64 {
	return float64(9 + lane*min(12*max(count-1, 1), graphWidth(count)-16)/max(count-1, 1))
}

type graphPoint struct{ x, y float64 }
type graphStroke struct {
	points [4]graphPoint
	track  int
}

// Painting and picking use the same curves, including the upper half of joins.
func (r graphRow) strokes(count int) []graphStroke {
	var strokes []graphStroke
	for i, edge := range r.edges {
		from, to := edge[0], edge[1]
		a, b := graphX(count, from), graphX(count, to)
		p := [4]graphPoint{{a, 0}, {a, 10}, {b, 20}, {b, 30}}
		switch {
		case from == r.lane:
			p = [4]graphPoint{{a, 15}, {a, 23}, {b, 22}, {b, 30}}
		case to == r.lane:
			p = [4]graphPoint{{a, 0}, {a, 8}, {b, 7}, {b, 15}}
		}
		strokes = append(strokes, graphStroke{p, r.edgeTracks[i]})
	}
	if r.incoming {
		x := graphX(count, r.lane)
		strokes = append(strokes, graphStroke{[4]graphPoint{{x, 0}, {x, 5}, {x, 10}, {x, 15}}, r.track})
	}
	return strokes
}

func (p graphStroke) at(t float64) graphPoint {
	u := 1 - t
	a, b, c, d := p.points[0], p.points[1], p.points[2], p.points[3]
	return graphPoint{u*u*u*a.x + 3*u*u*t*b.x + 3*u*t*t*c.x + t*t*t*d.x, u*u*u*a.y + 3*u*u*t*b.y + 3*u*t*t*c.y + t*t*t*d.y}
}

func graphDistance(p, a, b graphPoint) float64 {
	dx, dy := b.x-a.x, b.y-a.y
	t := 0.0
	if d := dx*dx + dy*dy; d > 0 {
		t = max(0, min(1, ((p.x-a.x)*dx+(p.y-a.y)*dy)/d))
	}
	return math.Hypot(p.x-a.x-t*dx, p.y-a.y-t*dy)
}

func (r graphRow) hit(count int, x, y float32) int {
	const nodeHit, lineHit = 8.5, 5.5
	p := graphPoint{float64(x), float64(y)}
	if math.Hypot(p.x-graphX(count, r.lane), p.y-15) <= nodeHit {
		return r.track
	}
	best, track := lineHit, -1
	for _, stroke := range r.strokes(count) {
		a := stroke.points[0]
		for i := 1; i <= 16; i++ {
			b := stroke.at(float64(i) / 16)
			if d := graphDistance(p, a, b); d < best {
				best, track = d, stroke.track
			}
			a = b
		}
	}
	return track
}

// graphColors cycles per track, so a reused lane never keeps the earlier branch's color.
func graphColors(track int) string {
	palette := []string{"#8358d9", "#159887", "#d58a16", "#4284db", "#c05283"}
	return palette[track%len(palette)]
}

func graphMotion() s.Attr {
	return myui.Animate(&myui.Transition{Opacity: true, Animation: myui.Animation{Duration: 150 * time.Millisecond, Ease: myui.EaseOut}})
}

// focusTrack is -1 for the plain picture, else the track drawn emphasized.
func (r graphRow) svg(count int, head bool, focusTrack int) string {
	var b strings.Builder
	fmt.Fprintf(&b, `<svg xmlns="http://www.w3.org/2000/svg" width="%d" height="30" viewBox="0 0 %d 30">`, graphWidth(count), graphWidth(count))
	for _, stroke := range r.strokes(count) {
		if focusTrack >= 0 && stroke.track != focusTrack {
			continue
		}
		width := 1.5
		if focusTrack >= 0 {
			width = 2.25
		}
		p := stroke.points
		fmt.Fprintf(&b, `<path d="M%.3f %.3f C%.3f %.3f %.3f %.3f %.3f %.3f" stroke="%s" stroke-width="%.2f" fill="none"/>`, p[0].x, p[0].y, p[1].x, p[1].y, p[2].x, p[2].y, p[3].x, p[3].y, graphColors(stroke.track), width)
	}
	// The node and its HEAD ring belong to the commit, so they show whether or
	// not a line continues below it. A line that only crosses the row does not
	// own the node, so it keeps the node unemphasized.
	x, color := graphX(count, r.lane), graphColors(r.track)
	member := slices.Contains(r.members, focusTrack)
	if head {
		if member {
			fmt.Fprintf(&b, `<circle cx="%.3f" cy="15" r="5" fill="%s"/>`, x, color)
		} else {
			fmt.Fprintf(&b, `<circle cx="%.3f" cy="15" r="5" stroke="%s" fill="none"/>`, x, color)
		}
	}
	dot := 3.0
	if member {
		dot = 3.75
	}
	fmt.Fprintf(&b, `<circle cx="%.3f" cy="15" r="%.2f" fill="%s"/></svg>`, x, dot, color)
	return b.String()
}

// hoverTrack reports whether track has a line in this row: one the commit ends
// or begins, or one that merely crosses it.
func (r graphRow) hoverTrack(track int) bool {
	return slices.Contains(r.members, track) || slices.Contains(r.edgeTracks, track)
}

// One plain picture and one overlay per row: the overlay follows the focused
// track, so a hover rebinds two images per row rather than one per track.
func (r graphRow) drawHover(count int, head bool, focus *historyGraphFocus) {
	width := float32(graphWidth(count))
	myui.Box().Style(s.Position(s.Relative), s.Width(width), s.Height(30), s.NoShrink(true)).Children(func() {
		myui.Image(myui.MustParseSVG([]byte(r.svg(count, head, -1)))).Style(s.Width(width), s.Height(30), s.NoShrink(true), s.Opacity(func() float32 {
			if focus.active.Get() {
				return .24
			}
			return 1
		}), graphMotion())
		myui.Image(func() myui.ImageSource {
			track := focus.path.Get()
			if !focus.active.Get() || !r.hoverTrack(track) {
				return nil
			}
			return myui.MustParseSVG([]byte(r.svg(count, head, track)))
		}).Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Width(width), s.Height(30), s.NoShrink(true), s.Opacity(func() float32 {
			if focus.active.Get() {
				return 1
			}
			return 0
		}), graphMotion())
	})
}

// historyRowPad is the commit row's horizontal padding; the graph starts after it.
const historyRowPad = 8

const historyFocusClearDelay = 150 * time.Millisecond

type historyGraphFocus struct {
	path                 *myui.Signal[int]
	active               *myui.Signal[bool]
	graphOwner, rowOwner string
	graphTrack, rowTrack int
	graphOn, rowOn       bool
	cancel               func()
}

func newHistoryGraphFocus() *historyGraphFocus {
	return &historyGraphFocus{path: myui.NewSignal(-1), active: myui.NewSignal(false), graphTrack: -1, rowTrack: -1}
}
func (f *historyGraphFocus) stop() {
	if f.cancel != nil {
		f.cancel()
		f.cancel = nil
	}
}
func (f *historyGraphFocus) reset() {
	f.stop()
	f.graphOwner = ""
	f.rowOwner = ""
	f.graphOn = false
	f.rowOn = false
	f.active.Set(false)
	f.path.Set(-1)
}
func (f *historyGraphFocus) settle(ctx *myui.Context) {
	track := -1
	if f.graphOn && f.graphTrack >= 0 {
		track = f.graphTrack
	} else if f.rowOn && f.rowTrack >= 0 {
		track = f.rowTrack
	}
	if track >= 0 {
		f.stop()
		if f.path.Peek() != track {
			f.path.Set(track)
		}
		f.active.Set(true)
		return
	}
	f.active.Set(false)
	was := f.path.Peek()
	f.stop()
	f.cancel = ctx.After(historyFocusClearDelay, func() {
		f.cancel = nil
		if !f.active.Peek() && f.path.Peek() == was {
			f.path.Set(-1)
		}
	})
}
func (f *historyGraphFocus) graph(ctx *myui.Context, owner string, track int, inside bool) {
	if !inside && f.graphOwner != owner {
		return
	}
	if f.graphOn == inside && (!inside || f.graphOwner == owner && f.graphTrack == track) {
		return
	}
	f.graphOwner, f.graphTrack, f.graphOn = owner, track, inside
	f.settle(ctx)
}
func (f *historyGraphFocus) row(ctx *myui.Context, owner string, track int, inside bool) {
	if !inside && f.rowOwner != owner {
		return
	}
	if f.rowOn == inside && (!inside || f.rowOwner == owner && f.rowTrack == track) {
		return
	}
	f.rowOwner, f.rowTrack, f.rowOn = owner, track, inside
	f.settle(ctx)
}

// Pointer handling for one commit row. The panel and its tests share it so
// the graph area and the commit content are routed the same way.
func historyRowPointer(focus *historyGraphFocus, row graphRow, lanes int, owner string) (move func(x, y float32), leave func()) {
	return func(x, y float32) {
			ctx := myui.Current()
			if x < historyRowPad+float32(graphWidth(lanes)) {
				track := row.hit(lanes, x-historyRowPad, y)
				focus.row(ctx, owner, -1, false)
				focus.graph(ctx, owner, track, track >= 0)
				return
			}
			focus.graph(ctx, owner, -1, false)
			focus.row(ctx, owner, row.track, true)
		}, func() {
			ctx := myui.Current()
			focus.graph(ctx, owner, -1, false)
			focus.row(ctx, owner, -1, false)
		}
}

func (r graphRow) opacity(active bool, path int) float32 {
	if !active || slices.Contains(r.members, path) {
		return 1
	}
	return .6
}
