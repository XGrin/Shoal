package ui

import (
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	myui "github.com/egoist/mygo/ui"
)

// tallTranscriptRows makes n assistant replies that each stand taller than the
// viewport a phone leaves above its keyboard, numbered from first.
func tallTranscriptRows(first, n int) []*transcriptRow {
	rows := make([]*transcriptRow, 0, n)
	for i := range n {
		rows = append(rows, newTranscriptRow(client.Item{
			ID:       fmt.Sprintf("msg-%02d", first+i),
			TurnID:   "turn-keyboard",
			Kind:     client.ItemAssistantMessage,
			Markdown: fmt.Sprintf("Block %02d start\n\n", first+i) + strings.Repeat("line of text\n\n", 30) + fmt.Sprintf("Block %02d end", first+i),
		}))
	}
	return rows
}

// phoneKeyboardTranscript shows the phone transcript with the keyboard up: the
// keyboard is the bottom inset, as MyGo's mobile surface reports it.
func phoneKeyboardTranscript(t *testing.T, rows []*transcriptRow) (*App, *myui.Tester, myui.Point) {
	t.Helper()
	a := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangZH})
	// The jump pill names the session's state; an idle session keeps it saying "回到底部",
	// which these tests read as the sign of being away from the end.
	sess := a.activeSess.Peek()
	sess.State = client.SessionIdle
	sess.ActiveTurnID = ""
	a.setActiveSession(sess)
	a.setTranscriptRows(rows)
	tt := newUITester(t, func() { a.transcriptPane(layoutMobile) }, 390, 844)
	t.Cleanup(tt.Close)
	tt.SetInsets(59, 0, 336, 0)
	settleFrames(tt)
	if !a.listEl.AtEnd() || tt.HasText(a.strPeek().JumpToLatest) {
		t.Fatalf("transcript did not start at its end: %v", tt.Texts())
	}
	assertTextAboveComposer(t, tt, fmt.Sprintf("Block %02d end", len(rows)-1))
	return a, tt, myui.Point{X: 195, Y: 200}
}

// assertTextAboveComposer checks that text at the end of the transcript shows
// whole above the composer, where the list's end leaves it.
func assertTextAboveComposer(t *testing.T, tt *myui.Tester, label string) {
	t.Helper()
	text, ok := tt.Find(label)
	if !ok {
		t.Fatalf("%q is not in view: %v", label, tt.Texts())
	}
	composer, ok := tt.Find("Message composer")
	if !ok {
		t.Fatal("missing composer")
	}
	if text.Y+text.H > composer.Y {
		t.Fatalf("%q ends at %.1f behind the composer at %.1f", label, text.Y+text.H, composer.Y)
	}
}

// fingerSwipe drags a finger by dy a frame per step and pauses before it
// lifts, so the list pans without a fling.
func fingerSwipe(tt *myui.Tester, p myui.Point, dy float32) {
	tt.FingerDown(p)
	y, step := p.Y, float32(10)
	if dy < 0 {
		step = -10
	}
	for remain := dy; remain != 0; remain -= step {
		tt.Advance(16 * time.Millisecond)
		y += step
		tt.FingerMove(myui.Point{X: p.X, Y: y})
	}
	for range 12 {
		tt.Advance(16 * time.Millisecond)
	}
	tt.FingerUp(myui.Point{X: p.X, Y: y})
	settleFrames(tt)
}

// With the keyboard up, a scroll away from the end moves the content by the
// scroll itself, and back at the end the content stands where the list leaves
// it: the list's view keeps its height under the inset, so the content follows
// the input and the end is where it shows.
func TestPhoneTranscriptScrollsUnderKeyboardWithoutJumping(t *testing.T) {
	a, tt, p := phoneKeyboardTranscript(t, tallTranscriptRows(0, 12))
	assertAtEnd := func(towards func()) {
		t.Helper()
		before, _ := tt.Find("Block 11 start")
		towards()
		if after, _ := tt.Find("Block 11 start"); math.Abs(float64(after.Y-before.Y)) > 1 {
			t.Fatalf("a scroll at the end moved the reply by %.1f", after.Y-before.Y)
		}
		if !a.listEl.AtEnd() || tt.HasText(a.strPeek().JumpToLatest) {
			t.Fatalf("the end did not stay reached: %v", tt.Texts())
		}
		assertTextAboveComposer(t, tt, "Block 11 end")
	}

	for _, dy := range []float32{-120, -120, -120, 120, 120} {
		before, _ := tt.Find("Block 11 start")
		tt.Scroll(p, 0, dy)
		settleFrames(tt)
		after, ok := tt.Find("Block 11 start")
		if !ok {
			t.Fatalf("reply 11 left the view: %v", tt.Texts())
		}
		if moved := after.Y - before.Y; math.Abs(float64(moved+dy)) > 1 {
			t.Fatalf("scroll %+v moved the reply by %.1f", dy, moved)
		}
		if a.listEl.AtEnd() || !tt.HasText(a.strPeek().JumpToLatest) {
			t.Fatalf("scroll %+v still shows the end: %v", dy, tt.Texts())
		}
	}
	tt.Scroll(p, 0, 120)
	settleFrames(tt)
	assertAtEnd(func() { tt.Scroll(p, 0, 120); settleFrames(tt) })

	// A finger carries the content as far on the first swipe away from the end
	// as on every swipe after it, less the touch slop.
	var carried float32
	for i, dy := range []float32{120, 120, 120, -120, -120, -120} {
		before, _ := tt.Find("Block 11 start")
		fingerSwipe(tt, p, dy)
		after, _ := tt.Find("Block 11 start")
		moved := after.Y - before.Y
		if i == 0 {
			carried = moved
		}
		if moved*dy <= 0 || math.Abs(float64(moved)) > 120 || math.Abs(float64(moved-carried*(dy/120))) > 1 {
			t.Fatalf("swipe %+v moved the reply by %.1f, the first swipe by %.1f", dy, moved, carried)
		}
	}
	assertAtEnd(func() { fingerSwipe(tt, p, -120) })
}

// Output that arrives after the user scrolled away stays reachable: scrolling
// down goes on until the last reply shows whole above the composer, and the
// list follows its end again from there.
func TestPhoneTranscriptReachesNewOutputUnderKeyboard(t *testing.T) {
	a, tt, p := phoneKeyboardTranscript(t, tallTranscriptRows(0, 12))
	tt.Scroll(p, 0, -300)
	settleFrames(tt)
	if a.listEl.AtEnd() {
		t.Fatalf("scroll did not leave the end: %v", tt.Texts())
	}
	// The streaming reply grows and the turn goes on with more replies.
	rows := append(a.rows.Peek(), tallTranscriptRows(12, 3)...)
	last := rows[len(rows)-1]
	last.text.Set(last.text.Peek() + "\n\n" + strings.Repeat("streamed line\n\n", 10) + "Streamed end")
	a.setTranscriptRows(rows)
	settleFrames(tt)
	for range 20 {
		if a.listEl.AtEnd() {
			break
		}
		tt.Scroll(p, 0, 400)
		settleFrames(tt)
	}
	if !a.listEl.AtEnd() || tt.HasText(a.strPeek().JumpToLatest) {
		t.Fatalf("new output stayed under the keyboard: %v", tt.Texts())
	}
	assertTextAboveComposer(t, tt, "Streamed end")
}
