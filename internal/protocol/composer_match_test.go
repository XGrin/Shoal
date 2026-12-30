package protocol

import (
	"slices"
	"strings"
	"testing"
)

func TestParseGitHubRepo(t *testing.T) {
	valid := []struct {
		in          string
		owner, name string
	}{
		{"XGrin/Shoal", "XGrin", "Shoal"},
		{"egoist/mygo", "egoist", "mygo"},
		{"org-1/repo_name.go-2", "org-1", "repo_name.go-2"},
		{"  a/b  ", "a", "b"},
	}
	for _, tc := range valid {
		owner, name, ok := ParseGitHubRepo(tc.in)
		if !ok || owner != tc.owner || name != tc.name {
			t.Fatalf("ParseGitHubRepo(%q) = (%q, %q, %v), want (%q, %q, true)", tc.in, owner, name, ok, tc.owner, tc.name)
		}
	}

	invalid := []string{
		"",
		"Shoal",
		"a/b/c",
		"-owner/repo",
		"owner/-repo",
		"owner/.",
		"owner/..",
		"owner/repo;rm",
		"owner/repo$(id)",
		"https://github.com/XGrin/Shoal",
		"owner/repo with space",
		strings.Repeat("a", 40) + "/repo",
		"owner/" + strings.Repeat("b", 101),
	}
	for _, raw := range invalid {
		if owner, name, ok := ParseGitHubRepo(raw); ok {
			t.Fatalf("ParseGitHubRepo(%q) unexpectedly succeeded: %s/%s", raw, owner, name)
		}
	}
}

func rankPathsForTest(t *testing.T, paths []string, query string) []string {
	t.Helper()
	qLower := strings.ToLower(query)
	scopedDir := ResolveComposerDirScope(qLower, func(dirPrefix string) bool {
		for _, p := range paths {
			if strings.HasPrefix(strings.ToLower(p), dirPrefix) {
				return true
			}
		}
		return false
	})
	type item struct {
		path  string
		score int
	}
	var out []item
	for _, p := range paths {
		sc, ok := ScoreComposerPath(p, strings.ToLower(p), qLower, scopedDir)
		scPos, okPos, pos := MatchComposerPathRunes(p, query, scopedDir)
		if sc != scPos || ok != okPos {
			t.Fatalf("ScoreComposerPath vs MatchComposerPathRunes mismatch for (%q, %q, scope=%q): (%d,%v) vs (%d,%v)", p, query, scopedDir, sc, ok, scPos, okPos)
		}
		origRunes := []rune(p)
		for _, idx := range pos {
			if idx < 0 || idx >= len(origRunes) {
				t.Fatalf("highlight rune index %d out of range [0,%d) for %q (query=%q)", idx, len(origRunes), p, query)
			}
		}
		if ok {
			out = append(out, item{p, sc})
		}
	}
	slices.SortFunc(out, func(a, b item) int {
		if a.score != b.score {
			if a.score > b.score {
				return -1
			}
			return 1
		}
		if len(a.path) != len(b.path) {
			if len(a.path) < len(b.path) {
				return -1
			}
			return 1
		}
		return strings.Compare(a.path, b.path)
	})
	res := make([]string, len(out))
	for i, it := range out {
		res[i] = it.path
	}
	return res
}

func TestScoreComposerPathRanking(t *testing.T) {
	// 1. Cross-segment abbreviation "@uicomp"
	got := rankPathsForTest(t, []string{
		"internal/engine/composer.go",
		"internal/ui/composer_tokens.go",
		"internal/ui/composer_completion.go",
		"internal/ui/composer.go",
		"build/ui/composer.go",
	}, "uicomp")
	if len(got) == 0 || (got[0] != "internal/ui/composer.go" && got[0] != "build/ui/composer.go") {
		t.Fatalf("uicomp top result = %v", got)
	}
	if slices.Contains(got, "internal/engine/composer.go") {
		t.Fatalf("uicomp should not match internal/engine/composer.go: %v", got)
	}
	idxComp := slices.Index(got, "internal/ui/composer.go")
	idxCompletion := slices.Index(got, "internal/ui/composer_completion.go")
	if idxComp < 0 || idxCompletion < 0 || idxComp >= idxCompletion {
		t.Fatalf("expected composer.go before composer_completion.go, got %v", got)
	}

	// 2. Cross-segment slash query "@cli/typ"
	got = rankPathsForTest(t, []string{
		"internal/client/types.go",
		"internal/client/prefs.go",
		"internal/protocol/types.go",
	}, "cli/typ")
	if len(got) != 1 || got[0] != "internal/client/types.go" {
		t.Fatalf("cli/typ = %v, want [internal/client/types.go]", got)
	}

	// 3. Quality tiers: exact > stem > prefix > word boundary > substring > subsequence
	got = rankPathsForTest(t, []string{
		"c/o/m/p/o/s/e/r.txt",
		"internal/ui/myxcomposer.go",
		"internal/ui/my_composer.go",
		"internal/ui/composer_completion.go",
		"internal/ui/composer.go",
		"internal/ui/composer",
	}, "composer")
	wantOrder := []string{
		"internal/ui/composer",
		"internal/ui/composer.go",
		"internal/ui/composer_completion.go",
		"internal/ui/my_composer.go",
		"internal/ui/myxcomposer.go",
		"c/o/m/p/o/s/e/r.txt",
	}
	if !slices.Equal(got, wantOrder) {
		t.Fatalf("composer tier order =\n%v\nwant\n%v", got, wantOrder)
	}

	// 4. Unicode / CJK paths
	if _, ok := ScoreComposerPath("src/中文.go", "", "src/中文", ""); !ok {
		t.Fatal("expected Unicode path to match")
	}
}

func TestStrictDirectorySubtreeScoping(t *testing.T) {
	paths := []string{
		"internal/",
		"internal/ui/",
		"internal/ui/composer.go",
		"internal/ui/sub/",
		"internal/ui/sub/nested.go",
		"internal/build/config.go",
		"internal/uikit/colors.go",
		"vendor/internal/ui/c.go",
		"internal/client/types.go",
	}

	// Trailing slash on an existing directory strictly excludes outside-subtree paths and self.
	got := rankPathsForTest(t, paths, "internal/ui/")
	for _, forbidden := range []string{"internal/ui/", "internal/build/config.go", "internal/uikit/colors.go", "vendor/internal/ui/c.go", "internal/client/types.go"} {
		if slices.Contains(got, forbidden) {
			t.Fatalf("internal/ui/ leaked %q: %v", forbidden, got)
		}
	}
	if idxDirect, idxNested := slices.Index(got, "internal/ui/composer.go"), slices.Index(got, "internal/ui/sub/nested.go"); idxDirect < 0 || idxNested < 0 || idxDirect >= idxNested {
		t.Fatalf("expected direct child before nested child: %v", got)
	}

	// Continuing to type a filename after the directory prefix stays strictly inside that subtree.
	got = rankPathsForTest(t, paths, "internal/ui/c")
	if !slices.Equal(got, []string{"internal/ui/composer.go"}) {
		t.Fatalf("internal/ui/c = %v, want [internal/ui/composer.go]", got)
	}

	// Non-existent root prefix still falls back to cross-segment abbreviation matching.
	got = rankPathsForTest(t, paths, "cli/typ")
	if !slices.Equal(got, []string{"internal/client/types.go"}) {
		t.Fatalf("cli/typ = %v, want [internal/client/types.go]", got)
	}
}

func TestScoreComposerPathUnicodeCaseFoldingSafety(t *testing.T) {
	// Characters whose UTF-8 byte or rune length changes under strings.ToLower:
	// - 'Ⱥ' (U+023A, 2 bytes) -> 'ⱥ' (U+2C65, 3 bytes)
	// - 'İ' (U+0130, 2 bytes / 1 rune) -> "i\u0307" (3 bytes / 2 runes)
	// - 'K' (U+212A, 3 bytes) -> 'k' (1 byte)
	cases := []struct {
		path      string
		query     string
		scopedDir string
		wantMatch bool
		wantPos   []int
	}{
		{"ȺȺ/a", "Ⱥ", "", true, []int{0}},
		{"ȺȺ/a", "Ⱥ/a", "", true, []int{0, 2, 3}},
		{"xȺ/a", "Ⱥ/a", "", true, []int{1, 2, 3}},
		{"ȺȺ/a", "a", "", true, []int{3}},
		{"a/ȺȺ", "Ⱥ", "", true, []int{2}},
		{"a/xȺy", "Ⱥ", "", true, []int{3}},
		{"ȺȺ/alpha.go", "ȺȺ/al", strings.ToLower("ȺȺ/"), true, []int{3, 4}},
		{"İ/a", "İ", "", true, []int{0}},
		{"İİ/İfile.go", "İf", "", true, []int{3, 4}},
		{"İ/sub/file.go", "İ/fi", strings.ToLower("İ/"), true, []int{6, 7}},
		{"KK/Key.go", "k", "", true, []int{3}},
		{"KK/Key.go", "Key", "", true, []int{3, 4, 5}},
		{"KK/sub.go", "KK/su", strings.ToLower("KK/"), true, []int{3, 4}},
	}
	for _, tc := range cases {
		sc, ok := ScoreComposerPath(tc.path, strings.ToLower(tc.path), strings.ToLower(tc.query), tc.scopedDir)
		scPos, okPos, pos := MatchComposerPathRunes(tc.path, tc.query, tc.scopedDir)
		if ok != tc.wantMatch || okPos != tc.wantMatch || sc != scPos {
			t.Fatalf("(%q, %q, %q): score=(%d,%v) posScore=(%d,%v) wantMatch=%v", tc.path, tc.query, tc.scopedDir, sc, ok, scPos, okPos, tc.wantMatch)
		}
		origRunes := []rune(tc.path)
		for _, idx := range pos {
			if idx < 0 || idx >= len(origRunes) {
				t.Fatalf("(%q, %q): rune index %d out of bounds [0,%d)", tc.path, tc.query, idx, len(origRunes))
			}
		}
		if len(tc.wantPos) > 0 && !slices.Equal(pos, tc.wantPos) {
			t.Fatalf("(%q, %q): positions = %v, want %v", tc.path, tc.query, pos, tc.wantPos)
		}
	}

	// Ensure ranking across mixed expanding/shrinking Unicode paths never panics.
	got := rankPathsForTest(t, []string{"ȺȺ/a", "İİ/a", "KK/a", "a/Ⱥ"}, "Ⱥ")
	if len(got) != 2 || got[0] != "a/Ⱥ" || got[1] != "ȺȺ/a" {
		t.Fatalf("Unicode ranking for Ⱥ = %v, want [a/Ⱥ ȺȺ/a]", got)
	}
}

func TestSplitComposerPath(t *testing.T) {
	cases := []struct {
		in           string
		parent, name string
		isDir        bool
	}{
		{"internal/ui/composer.go", "internal/ui", "composer.go", false},
		{"internal/ui/", "internal", "ui/", true},
		{"README.md", "", "README.md", false},
		{"docs/", "", "docs/", true},
	}
	for _, tc := range cases {
		parent, name, isDir := SplitComposerPath(tc.in)
		if parent != tc.parent || name != tc.name || isDir != tc.isDir {
			t.Fatalf("SplitComposerPath(%q) = (%q, %q, %v), want (%q, %q, %v)", tc.in, parent, name, isDir, tc.parent, tc.name, tc.isDir)
		}
	}
}
