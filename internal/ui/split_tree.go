package ui

import (
	"strconv"
	"strings"

	"github.com/XGrin/Shoal/internal/client"
)

const (
	maxSplitPanes              = client.MaxSplitPanes
	splitPaneMinWidth  float32 = 320
	splitPaneMinHeight float32 = 220
	splitDividerSize   float32 = 6
	splitDefaultRatio  float32 = 0.5
)

func isSplitBranch(n *client.SplitNode) bool {
	return n != nil && (n.Axis == client.SplitRow || n.Axis == client.SplitCol)
}

func newSingleSplitRoot(id string, key client.SessionKey) *client.SplitNode {
	var sess *client.SessionKey
	if key.HostID != "" && key.SessionID != "" {
		k := key
		sess = &k
	}
	return &client.SplitNode{
		ID:      id,
		Session: sess,
	}
}

func splitLeafCount(n *client.SplitNode) int {
	if n == nil {
		return 0
	}
	if isSplitBranch(n) {
		return splitLeafCount(n.First) + splitLeafCount(n.Second)
	}
	return 1
}

// splitLeaves returns all leaf nodes in deterministic left-to-right, top-to-bottom DFS order.
func splitLeaves(n *client.SplitNode) []*client.SplitNode {
	if n == nil {
		return nil
	}
	var out []*client.SplitNode
	var walk func(*client.SplitNode)
	walk = func(cur *client.SplitNode) {
		if cur == nil {
			return
		}
		if isSplitBranch(cur) {
			walk(cur.First)
			walk(cur.Second)
			return
		}
		out = append(out, cur)
	}
	walk(n)
	return out
}

func splitFindLeaf(n *client.SplitNode, paneID string) *client.SplitNode {
	if n == nil || paneID == "" {
		return nil
	}
	if isSplitBranch(n) {
		if found := splitFindLeaf(n.First, paneID); found != nil {
			return found
		}
		return splitFindLeaf(n.Second, paneID)
	}
	if n.ID == paneID {
		return n
	}
	return nil
}

// splitSplitLeaf splits targetID along axis, placing the new leaf in First
// when insertFirst is true (left/top drop) or in Second otherwise (right/bottom drop).
// Returns (nextRoot, true) on success, or (root, false) if the 9-pane cap is reached or targetID is missing.
func splitSplitLeaf(root *client.SplitNode, targetID string, axis client.SplitAxis, insertFirst bool, newPaneID, newBranchID string, session client.SessionKey) (*client.SplitNode, bool) {
	if root == nil || targetID == "" || (axis != client.SplitRow && axis != client.SplitCol) {
		return root, false
	}
	if splitLeafCount(root) >= maxSplitPanes {
		return root, false
	}
	var didSplit bool
	var replace func(*client.SplitNode) *client.SplitNode
	replace = func(cur *client.SplitNode) *client.SplitNode {
		if cur == nil {
			return nil
		}
		if isSplitBranch(cur) {
			cp := *cur
			cp.First = replace(cur.First)
			cp.Second = replace(cur.Second)
			return &cp
		}
		if cur.ID != targetID {
			return cur.Clone()
		}
		didSplit = true
		existing := cur.Clone()
		created := newSingleSplitRoot(newPaneID, session)
		first, second := existing, created
		if insertFirst {
			first, second = created, existing
		}
		return &client.SplitNode{
			ID:     newBranchID,
			Axis:   axis,
			Ratio:  splitDefaultRatio,
			First:  first,
			Second: second,
		}
	}
	next := replace(root)
	if !didSplit {
		return root, false
	}
	return next, true
}

// splitSwapLeaves swaps the positions of two distinct leaf panes in the split tree
// while preserving all branch IDs, axes, and ratios.
func splitSwapLeaves(root *client.SplitNode, paneA, paneB string) (*client.SplitNode, bool) {
	if root == nil || paneA == "" || paneB == "" || paneA == paneB {
		return root, false
	}
	leafA := splitFindLeaf(root, paneA)
	leafB := splitFindLeaf(root, paneB)
	if leafA == nil || leafB == nil {
		return root, false
	}
	cloneA := leafA.Clone()
	cloneB := leafB.Clone()
	var walk func(*client.SplitNode) *client.SplitNode
	walk = func(cur *client.SplitNode) *client.SplitNode {
		if cur == nil {
			return nil
		}
		if isSplitBranch(cur) {
			cp := *cur
			cp.First = walk(cur.First)
			cp.Second = walk(cur.Second)
			return &cp
		}
		switch cur.ID {
		case paneA:
			return cloneB.Clone()
		case paneB:
			return cloneA.Clone()
		default:
			return cur.Clone()
		}
	}
	return walk(root), true
}

func splitAreDirectSiblingsInOrder(n *client.SplitNode, sourceID, targetID string, axis client.SplitAxis, insertFirst bool) bool {
	if n == nil || !isSplitBranch(n) {
		return false
	}
	if n.Axis == axis && n.First != nil && !isSplitBranch(n.First) && n.Second != nil && !isSplitBranch(n.Second) {
		if insertFirst && n.First.ID == sourceID && n.Second.ID == targetID {
			return true
		}
		if !insertFirst && n.First.ID == targetID && n.Second.ID == sourceID {
			return true
		}
	}
	return splitAreDirectSiblingsInOrder(n.First, sourceID, targetID, axis, insertFirst) ||
		splitAreDirectSiblingsInOrder(n.Second, sourceID, targetID, axis, insertFirst)
}

// splitMoveLeaf moves an existing leaf (sourceID) out of its current branch and
// splits targetID along axis, placing sourceID in First when insertFirst is true
// (left/top drop) or in Second otherwise (right/bottom drop). Preserves sourceID's
// node ID, session binding, and total leaf count (works even at maxSplitPanes).
func splitMoveLeaf(root *client.SplitNode, sourceID, targetID string, axis client.SplitAxis, insertFirst bool, newBranchID string) (*client.SplitNode, bool) {
	if root == nil || sourceID == "" || targetID == "" || sourceID == targetID {
		return root, false
	}
	if axis != client.SplitRow && axis != client.SplitCol {
		return root, false
	}
	sourceLeaf := splitFindLeaf(root, sourceID)
	targetLeaf := splitFindLeaf(root, targetID)
	if sourceLeaf == nil || targetLeaf == nil {
		return root, false
	}
	if splitAreDirectSiblingsInOrder(root, sourceID, targetID, axis, insertFirst) {
		return root, false
	}
	moved := sourceLeaf.Clone()
	pruned, _, removed := splitCloseLeaf(root, sourceID)
	if !removed || pruned == nil {
		return root, false
	}
	var didInsert bool
	var replace func(*client.SplitNode) *client.SplitNode
	replace = func(cur *client.SplitNode) *client.SplitNode {
		if cur == nil {
			return nil
		}
		if isSplitBranch(cur) {
			cp := *cur
			cp.First = replace(cur.First)
			cp.Second = replace(cur.Second)
			return &cp
		}
		if cur.ID != targetID {
			return cur.Clone()
		}
		didInsert = true
		existing := cur.Clone()
		first, second := existing, moved.Clone()
		if insertFirst {
			first, second = moved.Clone(), existing
		}
		return &client.SplitNode{
			ID:     newBranchID,
			Axis:   axis,
			Ratio:  splitDefaultRatio,
			First:  first,
			Second: second,
		}
	}
	next := replace(pruned)
	if !didInsert {
		return root, false
	}
	return next, true
}

func firstLeafIDOf(n *client.SplitNode) string {
	if n == nil {
		return ""
	}
	if isSplitBranch(n) {
		if id := firstLeafIDOf(n.First); id != "" {
			return id
		}
		return firstLeafIDOf(n.Second)
	}
	return n.ID
}

// splitCloseLeaf removes targetID and promotes its sibling to replace the parent branch.
// Returns (nextRoot, fallbackFocusID, closed). Cannot close the last remaining leaf.
func splitCloseLeaf(root *client.SplitNode, targetID string) (*client.SplitNode, string, bool) {
	if root == nil || targetID == "" || splitLeafCount(root) <= 1 {
		return root, "", false
	}
	var closed bool
	var fallback string
	var prune func(*client.SplitNode) *client.SplitNode
	prune = func(cur *client.SplitNode) *client.SplitNode {
		if cur == nil {
			return nil
		}
		if !isSplitBranch(cur) {
			if cur.ID == targetID {
				closed = true
				return nil
			}
			return cur.Clone()
		}
		if !isSplitBranch(cur.First) && cur.First != nil && cur.First.ID == targetID {
			closed = true
			promoted := cur.Second.Clone()
			fallback = firstLeafIDOf(promoted)
			return promoted
		}
		if !isSplitBranch(cur.Second) && cur.Second != nil && cur.Second.ID == targetID {
			closed = true
			promoted := cur.First.Clone()
			fallback = firstLeafIDOf(promoted)
			return promoted
		}
		cp := *cur
		cp.First = prune(cur.First)
		cp.Second = prune(cur.Second)
		return &cp
	}
	next := prune(root)
	if !closed || next == nil {
		return root, "", false
	}
	if fallback == "" {
		fallback = firstLeafIDOf(next)
	}
	return next, fallback, true
}

func splitSetLeafSession(root *client.SplitNode, paneID string, key client.SessionKey) *client.SplitNode {
	if root == nil || paneID == "" {
		return root
	}
	var walk func(*client.SplitNode) *client.SplitNode
	walk = func(cur *client.SplitNode) *client.SplitNode {
		if cur == nil {
			return nil
		}
		if isSplitBranch(cur) {
			cp := *cur
			cp.First = walk(cur.First)
			cp.Second = walk(cur.Second)
			return &cp
		}
		cp := cur.Clone()
		if cp.ID == paneID {
			if key.HostID != "" && key.SessionID != "" {
				k := key
				cp.Session = &k
			} else {
				cp.Session = nil
			}
		}
		return cp
	}
	return walk(root)
}

// splitMinSize computes the recursive minimum width and height (in DIP) needed
// so every leaf pane stays at least 320x220 DIP.
func splitMinSize(n *client.SplitNode) (minW, minH float32) {
	if n == nil {
		return 0, 0
	}
	if !isSplitBranch(n) {
		return splitPaneMinWidth, splitPaneMinHeight
	}
	w1, h1 := splitMinSize(n.First)
	w2, h2 := splitMinSize(n.Second)
	if n.Axis == client.SplitRow {
		return w1 + w2 + splitDividerSize, max(h1, h2)
	}
	return max(w1, w2), h1 + h2 + splitDividerSize
}

// clampSplitRatio clamps ratio so neither child shrinks below its recursive minimum size.
func clampSplitRatio(ratio, avail, minFirst, minSecond float32) float32 {
	if ratio < 0.1 {
		ratio = 0.1
	}
	if ratio > 0.9 {
		ratio = 0.9
	}
	usable := avail - splitDividerSize
	if usable <= 0 {
		return ratio
	}
	minR := minFirst / usable
	maxR := 1 - minSecond/usable
	if minR > maxR {
		if minFirst+minSecond > 0 {
			return minFirst / (minFirst + minSecond)
		}
		return splitDefaultRatio
	}
	if ratio < minR {
		return minR
	}
	if ratio > maxR {
		return maxR
	}
	return ratio
}

// pruneMissingSplitSessions drops leaves whose saved sessions no longer exist,
// collapsing any parent branch that loses a child.
func pruneMissingSplitSessions(root *client.SplitNode, exists func(client.SessionKey) bool) *client.SplitNode {
	if root == nil {
		return nil
	}
	if isSplitBranch(root) {
		first := pruneMissingSplitSessions(root.First, exists)
		second := pruneMissingSplitSessions(root.Second, exists)
		if first == nil {
			return second
		}
		if second == nil {
			return first
		}
		cp := *root
		cp.First = first
		cp.Second = second
		return &cp
	}
	if root.Session != nil && root.Session.HostID != "" && root.Session.SessionID != "" {
		if !exists(*root.Session) {
			return nil
		}
	}
	return root.Clone()
}

func ensureSplitNodeIDs(n *client.SplitNode, nextID func(prefix string) string) *client.SplitNode {
	if n == nil {
		return nil
	}
	cp := n.Clone()
	seen := make(map[string]bool)
	var walk func(*client.SplitNode)
	walk = func(cur *client.SplitNode) {
		if cur == nil {
			return
		}
		if isSplitBranch(cur) {
			if cur.ID == "" || seen[cur.ID] {
				cur.ID = nextID("split")
			}
			seen[cur.ID] = true
			walk(cur.First)
			walk(cur.Second)
			return
		}
		if cur.ID == "" || seen[cur.ID] {
			cur.ID = nextID("pane")
		}
		seen[cur.ID] = true
	}
	walk(cp)
	return cp
}

func collectSplitBranchIDs(n *client.SplitNode, out map[string]struct{}) {
	if n == nil || !isSplitBranch(n) {
		return
	}
	out[n.ID] = struct{}{}
	collectSplitBranchIDs(n.First, out)
	collectSplitBranchIDs(n.Second, out)
}

// splitStructureEqual compares split tree topology and node IDs while ignoring
// leaf Session assignments and branch Ratios, so switching sessions does not
// rebuild the workspace or composer subtree.
func splitStructureEqual(a, b *client.SplitNode) bool {
	if a == nil || b == nil {
		return a == b
	}
	if a.ID != b.ID || a.Axis != b.Axis || isSplitBranch(a) != isSplitBranch(b) {
		return false
	}
	if !isSplitBranch(a) {
		return true
	}
	return splitStructureEqual(a.First, b.First) && splitStructureEqual(a.Second, b.Second)
}

func splitHasNodeID(n *client.SplitNode, id string) bool {
	if n == nil || id == "" {
		return false
	}
	if n.ID == id {
		return true
	}
	if !isSplitBranch(n) {
		return false
	}
	return splitHasNodeID(n.First, id) || splitHasNodeID(n.Second, id)
}

func splitMaxSeq(n *client.SplitNode) uint64 {
	if n == nil {
		return 0
	}
	var maxSeq uint64
	if idx := strings.LastIndexByte(n.ID, '-'); idx >= 0 && idx+1 < len(n.ID) {
		if v, err := strconv.ParseUint(n.ID[idx+1:], 10, 64); err == nil && v > maxSeq {
			maxSeq = v
		}
	}
	if isSplitBranch(n) {
		if f := splitMaxSeq(n.First); f > maxSeq {
			maxSeq = f
		}
		if s := splitMaxSeq(n.Second); s > maxSeq {
			maxSeq = s
		}
	}
	return maxSeq
}
