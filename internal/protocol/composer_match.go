package protocol

import (
	"slices"
	"strings"
	"unicode"
)

// SplitComposerPath splits a relative workspace path into display name and
// parent directory. Directories keep their trailing "/" on the display name.
func SplitComposerPath(p string) (parent, name string, isDir bool) {
	isDir = strings.HasSuffix(p, "/")
	trimmed := strings.TrimSuffix(p, "/")
	if idx := strings.LastIndexByte(trimmed, '/'); idx >= 0 {
		parent = trimmed[:idx]
		name = trimmed[idx+1:]
	} else {
		name = trimmed
	}
	if isDir && name != "" {
		name += "/"
	}
	return parent, name, isDir
}

// IsComposerSubsequence reports whether every rune of lowerQuery appears in
// order within lowerText (both expected to be lowercased).
func IsComposerSubsequence(lowerText, lowerQuery string) bool {
	if lowerQuery == "" {
		return true
	}
	if isASCII(lowerText) && isASCII(lowerQuery) {
		return isSubsequenceASCII(lowerText, lowerQuery)
	}
	tr := []rune(lowerText)
	qr := []rune(lowerQuery)
	qi := 0
	for _, c := range tr {
		if c == qr[qi] {
			qi++
			if qi == len(qr) {
				return true
			}
		}
	}
	return false
}

func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}

func isSubsequenceASCII(text, query string) bool {
	qi := 0
	qn := len(query)
	for i := 0; i < len(text) && qi < qn; i++ {
		if text[i] == query[qi] {
			qi++
		}
	}
	return qi == qn
}

// ResolveComposerDirScope returns the deepest existing root-anchored directory
// prefix (lowercased, ending in "/") contained in lowerQuery when hasPrefix
// reports that directory (or any entry beneath it) exists. Returns "" when no
// leading slash prefix of lowerQuery corresponds to an existing directory,
// preserving cross-segment abbreviations such as "cli/typ".
func ResolveComposerDirScope(lowerQuery string, hasPrefix func(dirPrefix string) bool) string {
	if lowerQuery == "" || hasPrefix == nil {
		return ""
	}
	for end := len(lowerQuery); end > 0; {
		slash := strings.LastIndexByte(lowerQuery[:end], '/')
		if slash < 0 {
			break
		}
		candidate := lowerQuery[:slash+1]
		if hasPrefix(candidate) {
			return candidate
		}
		end = slash
	}
	return ""
}

// ScoreComposerPath scores path against lowerQuery while strictly limiting
// matches to strict descendants of scopedDir when scopedDir != "". Pass
// lowerPath="" to compute strings.ToLower(path) on demand.
func ScoreComposerPath(path, lowerPath, lowerQuery, scopedDir string) (int, bool) {
	if lowerPath == "" {
		lowerPath = strings.ToLower(path)
	}
	score, ok, _ := matchComposerPathScoped(path, lowerPath, lowerQuery, scopedDir, false)
	return score, ok
}

// MatchComposerPathRunes scores path against query (optionally strictly scoped
// to scopedDir) and returns sorted rune indices within path that matched query,
// for UI highlight rendering.
func MatchComposerPathRunes(path, query, scopedDir string) (int, bool, []int) {
	return matchComposerPathScoped(path, strings.ToLower(path), strings.ToLower(query), scopedDir, true)
}

func matchComposerPathScoped(origPath, lowerPath, lowerQuery, scopedDir string, wantPos bool) (int, bool, []int) {
	if scopedDir == "" {
		return matchComposerPath(origPath, lowerPath, lowerQuery, wantPos)
	}
	// Strictly restrict to descendants of the existing directory prefix.
	if lowerPath == scopedDir || !strings.HasPrefix(lowerPath, scopedDir) {
		return 0, false, nil
	}
	relLower := lowerPath[len(scopedDir):]
	if relLower == "" {
		return 0, false, nil
	}
	relOrig, prefixRunes := stripLowerPrefix(origPath, scopedDir)
	relQuery := ""
	if strings.HasPrefix(lowerQuery, scopedDir) {
		relQuery = lowerQuery[len(scopedDir):]
	}
	if relQuery == "" {
		rem := strings.TrimSuffix(relLower, "/")
		remDepth := strings.Count(rem, "/")
		if remDepth == 0 {
			return 95000 - len(rem)*2 - len(origPath), true, nil
		}
		return 75000 - remDepth*200 - len(rem)*2 - len(origPath), true, nil
	}
	score, ok, relPos := matchComposerPath(relOrig, relLower, relQuery, wantPos)
	if !ok {
		return 0, false, nil
	}
	if wantPos && len(relPos) > 0 {
		for i := range relPos {
			relPos[i] += prefixRunes
		}
	}
	return score, true, relPos
}

// stripLowerPrefix removes the prefix of origPath whose lowercased form matches
// lowerPrefix, returning the remaining original substring and the number of
// runes stripped. Safe even when case-folding changes UTF-8 byte or rune length.
func stripLowerPrefix(origPath, lowerPrefix string) (string, int) {
	if isASCII(origPath) && isASCII(lowerPrefix) && len(origPath) >= len(lowerPrefix) {
		return origPath[len(lowerPrefix):], len(lowerPrefix)
	}
	targetRunes := len([]rune(lowerPrefix))
	if targetRunes == 0 {
		return origPath, 0
	}
	origRunes, _, origIdx := foldWithOrigMap(origPath)
	if targetRunes >= len(origIdx) {
		return "", len(origRunes)
	}
	cutRune := origIdx[targetRunes-1] + 1
	if cutRune > len(origRunes) {
		cutRune = len(origRunes)
	}
	return string(origRunes[cutRune:]), cutRune
}

// foldWithOrigMap lowercases orig rune-by-rune using strings.ToLower so the
// lowered rune stream matches strings.ToLower(orig) while preserving an exact
// mapping from every lowered rune index back to its rune index in orig.
func foldWithOrigMap(orig string) (origRunes, lowerRunes []rune, origIdx []int) {
	origRunes = []rune(orig)
	lowerRunes = make([]rune, 0, len(origRunes))
	origIdx = make([]int, 0, len(origRunes))
	for i, r := range origRunes {
		if r < 0x80 {
			if r >= 'A' && r <= 'Z' {
				r += 'a' - 'A'
			}
			lowerRunes = append(lowerRunes, r)
			origIdx = append(origIdx, i)
			continue
		}
		folded := strings.ToLower(string(r))
		for _, fr := range folded {
			lowerRunes = append(lowerRunes, fr)
			origIdx = append(origIdx, i)
		}
	}
	return origRunes, lowerRunes, origIdx
}

func mapLowerPositionsToOrig(lowerPos []int, origIdx []int) []int {
	if len(lowerPos) == 0 {
		return nil
	}
	out := make([]int, 0, len(lowerPos))
	last := -1
	for _, p := range lowerPos {
		if p < 0 || p >= len(origIdx) {
			continue
		}
		oi := origIdx[p]
		if oi != last {
			out = append(out, oi)
			last = oi
		}
	}
	return out
}

func mapLowerSpanToOrig(startLower, countLower int, origIdx []int) []int {
	if countLower <= 0 || startLower < 0 || startLower >= len(origIdx) {
		return nil
	}
	end := min(startLower+countLower, len(origIdx))
	out := make([]int, 0, end-startLower)
	last := -1
	for i := startLower; i < end; i++ {
		oi := origIdx[i]
		if oi != last {
			out = append(out, oi)
			last = oi
		}
	}
	return out
}

func matchComposerPath(origPath, lowerPath, lowerQuery string, wantPos bool) (int, bool, []int) {
	if lowerPath == "" {
		return 0, false, nil
	}
	depth := strings.Count(strings.TrimSuffix(lowerPath, "/"), "/")
	if lowerQuery == "" {
		return 10000 - depth*100 - len(origPath), true, nil
	}

	dirQuery := strings.HasSuffix(lowerQuery, "/")
	if dirQuery {
		if lowerPath == lowerQuery {
			return 0, false, nil
		}
		if strings.HasPrefix(lowerPath, lowerQuery) {
			rem := strings.TrimSuffix(lowerPath[len(lowerQuery):], "/")
			remDepth := strings.Count(rem, "/")
			var pos []int
			if wantPos {
				pos = matchLowerRangePositions(origPath, lowerPath, 0, len(lowerQuery))
			}
			if remDepth == 0 {
				return 95000 - len(rem)*2 - len(origPath), true, pos
			}
			return 75000 - remDepth*200 - len(rem)*2 - len(origPath), true, pos
		}
		if idx := strings.Index(lowerPath, "/"+lowerQuery); idx >= 0 {
			after := idx + 1 + len(lowerQuery)
			if after < len(lowerPath) {
				rem := strings.TrimSuffix(lowerPath[after:], "/")
				remDepth := strings.Count(rem, "/")
				var pos []int
				if wantPos {
					pos = matchLowerRangePositions(origPath, lowerPath, idx+1, len(lowerQuery))
				}
				return 65000 - remDepth*200 - len(origPath)*2, true, pos
			}
			return 0, false, nil
		}
	}

	// Fast rejection before any alignment work.
	if !IsComposerSubsequence(lowerPath, lowerQuery) {
		return 0, false, nil
	}

	isDir := strings.HasSuffix(lowerPath, "/")
	trimmedLower := strings.TrimSuffix(lowerPath, "/")
	lowerBaseStart := 0
	if slashByte := strings.LastIndexByte(trimmedLower, '/'); slashByte >= 0 {
		lowerBaseStart = slashByte + 1
	}
	baseLower := trimmedLower[lowerBaseStart:]

	// Compute the filename start on origPath independently so case-folding UTF-8
	// byte length changes can never cause out-of-bounds slicing on origPath.
	trimmedOrig := strings.TrimSuffix(origPath, "/")
	origBaseStart := 0
	if slashByte := strings.LastIndexByte(trimmedOrig, '/'); slashByte >= 0 {
		origBaseStart = slashByte + 1
	}
	origBase := trimmedOrig[origBaseStart:]

	if dirQuery {
		score, ok, pos := alignComposerPath(origPath, lowerPath, lowerQuery, origBaseStart, lowerBaseStart, wantPos, true)
		if !ok {
			return 0, false, nil
		}
		return 40000 + score - depth*25 - len(origPath)*2, true, pos
	}

	// Tier 1-3: Direct filename / directory-name hits (when query has no "/").
	if !strings.Contains(lowerQuery, "/") && baseLower != "" {
		if baseLower == lowerQuery {
			var pos []int
			if wantPos {
				pos = matchLowerRangePositions(origPath, lowerPath, lowerBaseStart, len(lowerQuery))
			}
			bonus := 0
			if !isDir {
				bonus = 50
			}
			return 120000 + bonus - depth*40 - len(origPath)*2, true, pos
		}
		if dot := strings.LastIndexByte(baseLower, '.'); dot > 0 && baseLower[:dot] == lowerQuery {
			var pos []int
			if wantPos {
				pos = matchLowerRangePositions(origPath, lowerPath, lowerBaseStart, len(lowerQuery))
			}
			return 112000 - depth*40 - len(origPath)*2, true, pos
		}
		if strings.HasPrefix(baseLower, lowerQuery) {
			var pos []int
			if wantPos {
				pos = matchLowerRangePositions(origPath, lowerPath, lowerBaseStart, len(lowerQuery))
			}
			return 102000 - len(baseLower)*8 - depth*35 - len(origPath)*2, true, pos
		}
		if idx, wordBound := bestSubstringInSegment(origBase, baseLower, lowerQuery); idx >= 0 {
			var pos []int
			if wantPos {
				pos = matchLowerRangePositions(origPath, lowerPath, lowerBaseStart+idx, len(lowerQuery))
			}
			tier := 84000
			if wordBound {
				tier = 92000
			}
			return tier - idx*4 - len(baseLower)*6 - depth*30 - len(origPath)*2, true, pos
		}
	}

	// Exact path prefix match (e.g. "internal/ui/comp" -> "internal/ui/composer.go")
	if strings.HasPrefix(lowerPath, lowerQuery) {
		var pos []int
		if wantPos {
			pos = matchLowerRangePositions(origPath, lowerPath, 0, len(lowerQuery))
		}
		tier := 98000
		if strings.Contains(lowerQuery, "/") {
			tier = 108000
		}
		return tier - depth*30 - len(origPath)*2, true, pos
	}

	// Contiguous path substring at a segment boundary (e.g. "ui/comp" -> "internal/ui/composer.go")
	if idx := strings.Index(lowerPath, "/"+lowerQuery); idx >= 0 {
		var pos []int
		if wantPos {
			pos = matchLowerRangePositions(origPath, lowerPath, idx+1, len(lowerQuery))
		}
		return 94000 - depth*30 - len(origPath)*2, true, pos
	}

	// Optimal-alignment fuzzy match across filename or full path.
	score, ok, pos := alignComposerPath(origPath, lowerPath, lowerQuery, origBaseStart, lowerBaseStart, wantPos, false)
	if !ok {
		return 0, false, nil
	}

	if !strings.Contains(lowerQuery, "/") && IsComposerSubsequence(baseLower, lowerQuery) {
		baseScore, baseOK, basePos := alignComposerPath(origBase, baseLower, lowerQuery, 0, 0, wantPos, false)
		if baseOK {
			candBase := 76000 + baseScore - len(baseLower)*4 - depth*25 - len(origPath)*2
			candFull := 52000 + score - depth*25 - len(origPath)*2
			if candBase >= candFull {
				if wantPos {
					baseRuneStart := len([]rune(origPath[:origBaseStart]))
					for i := range basePos {
						basePos[i] += baseRuneStart
					}
				}
				return candBase, true, basePos
			}
			return candFull, true, pos
		}
	}

	baseTier := 52000
	if strings.Contains(lowerPath, lowerQuery) {
		baseTier = 68000
	}
	return baseTier + score - depth*25 - len(origPath)*2, true, pos
}

// matchLowerRangePositions converts a [lowerByteStart, lowerByteStart+lowerByteLen)
// slice of lowerPath into sorted rune indices within origPath.
func matchLowerRangePositions(origPath, lowerPath string, lowerByteStart, lowerByteLen int) []int {
	if lowerByteLen <= 0 || lowerByteStart < 0 || lowerByteStart+lowerByteLen > len(lowerPath) {
		return nil
	}
	if isASCII(origPath) && isASCII(lowerPath) && len(origPath) == len(lowerPath) {
		out := make([]int, lowerByteLen)
		for i := 0; i < lowerByteLen; i++ {
			out[i] = lowerByteStart + i
		}
		return out
	}
	startRune := len([]rune(lowerPath[:lowerByteStart]))
	countRune := len([]rune(lowerPath[lowerByteStart : lowerByteStart+lowerByteLen]))
	_, _, origIdx := foldWithOrigMap(origPath)
	return mapLowerSpanToOrig(startRune, countRune, origIdx)
}

func bestSubstringInSegment(origSeg, lowerSeg, lowerQuery string) (byteIdx int, wordBoundary bool) {
	if isASCII(origSeg) && isASCII(lowerSeg) && len(origSeg) == len(lowerSeg) {
		first := -1
		for off := 0; off <= len(lowerSeg)-len(lowerQuery); {
			idx := strings.Index(lowerSeg[off:], lowerQuery)
			if idx < 0 {
				break
			}
			abs := off + idx
			if first < 0 {
				first = abs
			}
			if isASCIIWordBoundary(origSeg, abs) {
				return abs, true
			}
			off = abs + 1
		}
		return first, false
	}

	origRunes, _, origIdx := foldWithOrigMap(origSeg)
	first := -1
	for off := 0; off <= len(lowerSeg)-len(lowerQuery); {
		idx := strings.Index(lowerSeg[off:], lowerQuery)
		if idx < 0 {
			break
		}
		abs := off + idx
		if first < 0 {
			first = abs
		}
		lowerRuneIdx := len([]rune(lowerSeg[:abs]))
		if isRuneWordBoundary(origRunes, origIdx, lowerRuneIdx) {
			return abs, true
		}
		off = abs + 1
	}
	return first, false
}

func isASCIIWordBoundary(origSeg string, byteIdx int) bool {
	if byteIdx <= 0 || byteIdx >= len(origSeg) {
		return byteIdx == 0
	}
	prev := origSeg[byteIdx-1]
	if prev == '_' || prev == '-' || prev == '.' || prev == ' ' {
		return true
	}
	cur := origSeg[byteIdx]
	return prev >= 'a' && prev <= 'z' && cur >= 'A' && cur <= 'Z'
}

func isRuneWordBoundary(origRunes []rune, origIdx []int, lowerRuneIdx int) bool {
	if lowerRuneIdx <= 0 {
		return true
	}
	if lowerRuneIdx >= len(origIdx) {
		return false
	}
	oi := origIdx[lowerRuneIdx]
	if oi <= 0 || oi >= len(origRunes) {
		return oi == 0
	}
	prev := origRunes[oi-1]
	if prev == '_' || prev == '-' || prev == '.' || prev == ' ' || prev == '/' {
		return true
	}
	return unicode.IsLower(prev) && unicode.IsUpper(origRunes[oi])
}

// alignComposerPath finds the highest-scoring subsequence alignment of
// lowerQuery inside lowerPath using dynamic programming (falling back to greedy
// for very long queries/paths). All indices stay strictly inside their own
// rune arrays so Unicode case-folding length changes can never panic.
func alignComposerPath(origPath, lowerPath, lowerQuery string, origBaseStart, lowerBaseStart int, wantPos, requireTrailingContent bool) (int, bool, []int) {
	var origRunes, pathRunes []rune
	var origIdx []int
	asciiFast := isASCII(origPath) && isASCII(lowerPath) && len(origPath) == len(lowerPath)
	if asciiFast {
		origRunes = []rune(origPath)
		pathRunes = []rune(lowerPath)
	} else {
		origRunes, pathRunes, origIdx = foldWithOrigMap(origPath)
		// Guard against any caller passing a custom lowerPath differing from foldWithOrigMap.
		if string(pathRunes) != lowerPath {
			pathRunes = []rune(lowerPath)
			origIdx = nil
		}
	}
	queryRunes := []rune(lowerQuery)
	n := len(pathRunes)
	m := len(queryRunes)
	if m == 0 || m > n {
		return 0, false, nil
	}

	limitN := n
	if requireTrailingContent {
		limitN = n - 1
		if limitN < m {
			return 0, false, nil
		}
	}

	baseRuneStart := lowerBaseStart
	if !asciiFast {
		baseRuneStart = len([]rune(lowerPath[:lowerBaseStart]))
	}
	_ = origBaseStart

	posBonus := make([]int, limitN)
	for i := 0; i < limitN; i++ {
		b := 0
		if i == 0 {
			b += 28
		} else {
			var prev, cur rune
			if asciiFast {
				prev, cur = origRunes[i-1], origRunes[i]
			} else if origIdx != nil && i < len(origIdx) {
				oi := origIdx[i]
				cur = origRunes[oi]
				if oi > 0 {
					prev = origRunes[oi-1]
				}
			} else {
				prev, cur = pathRunes[i-1], pathRunes[i]
			}
			switch {
			case prev == '/':
				b += 30
			case prev == '_' || prev == '-' || prev == '.' || prev == ' ':
				b += 20
			case unicode.IsLower(prev) && unicode.IsUpper(cur):
				b += 18
			}
		}
		if i >= baseRuneStart {
			b += 12
			if i == baseRuneStart {
				b += 14
			}
		}
		posBonus[i] = b
	}

	var bestScore int
	var ok bool
	var lowerPositions []int
	if m > 48 || limitN > 256 {
		bestScore, ok, lowerPositions = greedyAlign(pathRunes[:limitN], queryRunes, posBonus, wantPos)
	} else {
		bestScore, ok, lowerPositions = dpAlign(pathRunes[:limitN], queryRunes, posBonus, wantPos)
	}
	if !ok {
		return 0, false, nil
	}
	if !wantPos {
		return bestScore, true, nil
	}
	if asciiFast || origIdx == nil {
		return bestScore, true, lowerPositions
	}
	return bestScore, true, mapLowerPositionsToOrig(lowerPositions, origIdx)
}

func dpAlign(pathRunes, queryRunes []rune, posBonus []int, wantPos bool) (int, bool, []int) {
	limitN := len(pathRunes)
	m := len(queryRunes)
	const negInf = -1 << 29
	dp := make([]int, m*limitN)
	prevIdx := make([]int, m*limitN)
	for i := range dp {
		dp[i] = negInf
		prevIdx[i] = -1
	}

	for i := 0; i < limitN; i++ {
		if pathRunes[i] == queryRunes[0] {
			dp[i] = posBonus[i] - i/4
		}
	}

	for q := 1; q < m; q++ {
		row := q * limitN
		prevRow := (q - 1) * limitN
		bestFarScore := negInf
		bestFarIdx := -1
		for i := q; i < limitN; i++ {
			if farJ := i - 10; farJ >= q-1 {
				if prevScore := dp[prevRow+farJ]; prevScore > bestFarScore {
					bestFarScore = prevScore
					bestFarIdx = farJ
				}
			}
			if pathRunes[i] != queryRunes[q] {
				continue
			}
			best := negInf
			bestP := -1
			if prevScore := dp[prevRow+i-1]; prevScore > negInf/2 {
				c := prevScore + posBonus[i] + 22
				if c > best {
					best = c
					bestP = i - 1
				}
			}
			segBoost := 0
			if i > 0 && pathRunes[i-1] == '/' {
				segBoost = 10
			}
			for j := max(q-1, i-9); j <= i-2; j++ {
				if prevScore := dp[prevRow+j]; prevScore > negInf/2 {
					gap := i - j - 1
					c := prevScore + posBonus[i] - gap*2 + segBoost
					if c > best {
						best = c
						bestP = j
					}
				}
			}
			if bestFarIdx >= 0 && bestFarScore > negInf/2 {
				c := bestFarScore + posBonus[i] - 18 + segBoost
				if c > best {
					best = c
					bestP = bestFarIdx
				}
			}
			dp[row+i] = best
			prevIdx[row+i] = bestP
		}
	}

	lastRow := (m - 1) * limitN
	bestScore := negInf
	bestEnd := -1
	for i := m - 1; i < limitN; i++ {
		if dp[lastRow+i] > bestScore {
			bestScore = dp[lastRow+i]
			bestEnd = i
		}
	}
	if bestEnd < 0 || bestScore <= negInf/2 {
		return 0, false, nil
	}

	var positions []int
	if wantPos {
		positions = make([]int, m)
		cur := bestEnd
		for q := m - 1; q >= 0; q-- {
			positions[q] = cur
			cur = prevIdx[q*limitN+cur]
		}
		slices.Sort(positions)
	}
	return bestScore, true, positions
}

func greedyAlign(pathRunes, queryRunes []rune, posBonus []int, wantPos bool) (int, bool, []int) {
	score := 0
	prev := -2
	qi := 0
	var positions []int
	if wantPos {
		positions = make([]int, 0, len(queryRunes))
	}
	for i, c := range pathRunes {
		if c != queryRunes[qi] {
			continue
		}
		score += posBonus[i]
		if prev == i-1 {
			score += 22
		} else if prev >= 0 {
			score -= min((i-prev-1)*2, 18)
		}
		prev = i
		if wantPos {
			positions = append(positions, i)
		}
		qi++
		if qi == len(queryRunes) {
			return score, true, positions
		}
	}
	return 0, false, nil
}
