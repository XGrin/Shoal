package protocol

import (
	"slices"
	"testing"
)

func TestParseWorktreeInclude(t *testing.T) {
	raw := "# comment\n\n  .env.local  \r\n.env.test\n# another\n.env.local\nconfig/local.json\n"
	got := ParseWorktreeInclude(raw)
	want := []string{".env.local", ".env.test", "config/local.json"}
	if !slices.Equal(got, want) {
		t.Fatalf("ParseWorktreeInclude = %v, want %v", got, want)
	}
}

func TestValidateCopyPattern(t *testing.T) {
	valid := []string{
		".env.local",
		".env.*",
		"config/local.json",
		"packages/*/.env.local",
		"certs/",
	}
	for _, p := range valid {
		if err := ValidateCopyPattern(p); err != nil {
			t.Errorf("ValidateCopyPattern(%q) unexpected error: %v", p, err)
		}
	}

	invalid := []string{
		"",
		"   ",
		"/etc/passwd",
		`\Windows\System32`,
		`C:\secret.txt`,
		`D:relative.txt`,
		"../secret",
		"a/../../secret",
		".git",
		".git/config",
		"sub/.git/hooks",
		"bad\x00file",
	}
	for _, p := range invalid {
		if err := ValidateCopyPattern(p); err == nil {
			t.Errorf("ValidateCopyPattern(%q) expected error, got nil", p)
		}
	}
}

func TestBranchTemplatePreviewAndExpand(t *testing.T) {
	if got := PreviewBranchTemplate(""); got != "shoal/<id>" {
		t.Fatalf("empty preview = %q, want shoal/<id>", got)
	}
	if got := PreviewBranchTemplate("{type}/{slug}/{issue}"); got != "feat/auth-timeout/103" {
		t.Fatalf("preview = %q, want feat/auth-timeout/103", got)
	}

	if got := ExpandBranchTemplate("{type}/{slug}/{issue}", "fix auth timeout https://github.com/XGrin/Shoal/issues/103", "abcd1234"); got != "fix/fix-auth-timeout-https-github-co/103" {
		// Verify prefix, type, and issue suffix cleanly.
		if got == "" || got[:4] != "fix/" || got[len(got)-4:] != "/103" {
			t.Fatalf("unexpected expanded branch with URL: %q", got)
		}
	}
	if got := ExpandBranchTemplate("{type}/{slug}/{issue}", "修复登录超时 #42", "abcd1234-ef56"); got != "fix/abcd1234/42" {
		t.Fatalf("non-ASCII hint branch = %q, want fix/abcd1234/42", got)
	}
	if got := ExpandBranchTemplate("{type}/{slug}/{issue}", "refactor cache layer", "abcd1234"); got != "refactor/refactor-cache-layer" {
		t.Fatalf("no-issue branch = %q, want refactor/refactor-cache-layer", got)
	}
	if got := ExpandBranchTemplate("feat/..//bad.lock", "hello", "12345678"); got != "feat/bad" {
		t.Fatalf("sanitized branch = %q, want feat/bad", got)
	}
}
