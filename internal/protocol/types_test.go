package protocol

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"hash/crc32"
	"image"
	"image/png"
	"slices"
	"strings"
	"testing"
)

func TestPermissionModeRankAllowsChildAndNormalization(t *testing.T) {
	if !PermAuto.Valid() {
		t.Fatal("PermAuto should be valid")
	}
	order := []PermissionMode{PermReadOnly, PermAsk, PermWorkspaceWrite, PermAuto, PermFullAccess}
	for i := 0; i < len(order)-1; i++ {
		if order[i].Rank() >= order[i+1].Rank() {
			t.Fatalf("expected %s.Rank() < %s.Rank(), got %d >= %d", order[i], order[i+1], order[i].Rank(), order[i+1].Rank())
		}
	}

	if !PermAuto.AllowsChild(PermWorkspaceWrite) || !PermAuto.AllowsChild(PermAsk) || !PermAuto.AllowsChild(PermReadOnly) || !PermAuto.AllowsChild(PermAuto) {
		t.Fatal("PermAuto should allow same or narrower child modes")
	}
	if PermAuto.AllowsChild(PermFullAccess) {
		t.Fatal("PermAuto must not allow PermFullAccess child")
	}
	if PermWorkspaceWrite.AllowsChild(PermAuto) {
		t.Fatal("PermWorkspaceWrite must not allow PermAuto child")
	}

	piModes := []PermissionMode{PermAsk, PermWorkspaceWrite, PermFullAccess}
	if got, ok := DowngradePermissionMode(PermAuto, piModes); !ok || got != PermWorkspaceWrite {
		t.Fatalf("DowngradePermissionMode(auto, pi) = (%q, %v), want (%q, true)", got, ok, PermWorkspaceWrite)
	}
	if got, ok := DowngradePermissionMode(PermFullAccess, []PermissionMode{PermAsk}); !ok || got != PermAsk {
		t.Fatalf("DowngradePermissionMode(full-access, [ask]) = (%q, %v), want (%q, true)", got, ok, PermAsk)
	}
	if got, ok := DowngradePermissionMode(PermReadOnly, piModes); ok || got != "" {
		t.Fatalf("DowngradePermissionMode(read-only, pi) must not escalate, got (%q, %v)", got, ok)
	}

	// NormalizePermissionMode falls back to the lowest-rank valid mode, never blindly supported[0].
	unsorted := []PermissionMode{PermFullAccess, PermAuto, PermAsk}
	if got := NormalizePermissionMode(PermReadOnly, unsorted); got != PermAsk {
		t.Fatalf("NormalizePermissionMode(read-only, unsorted) = %q, want %q", got, PermAsk)
	}
	if got := NormalizePermissionMode("", unsorted); got != PermAsk {
		t.Fatalf("NormalizePermissionMode(\"\", unsorted) = %q, want %q", got, PermAsk)
	}
	if got := NormalizePermissionMode(PermFullAccess, piModes); got != PermFullAccess {
		t.Fatalf("NormalizePermissionMode(full-access, pi) = %q, want %q", got, PermFullAccess)
	}

	codexCaps := Capabilities{
		Provider:        ProviderCodex,
		FullAccess:      true,
		PermissionModes: []PermissionMode{PermAsk, PermWorkspaceWrite, PermAuto, PermFullAccess},
	}
	if codexCaps.SupportsPermissionMode("") {
		t.Fatal("empty permission mode must not be reported as supported")
	}
	for _, m := range []PermissionMode{PermReadOnly, PermAsk, PermWorkspaceWrite, PermAuto, PermFullAccess} {
		if !codexCaps.SupportsPermissionMode(m) {
			t.Fatalf("codex should support %q", m)
		}
	}

	piCaps := Capabilities{
		Provider:        ProviderPi,
		FullAccess:      true,
		PermissionModes: piModes,
	}
	if piCaps.SupportsPermissionMode(PermAuto) {
		t.Fatal("pi must not support PermAuto")
	}
	if !piCaps.SupportsPermissionMode(PermReadOnly) || !piCaps.SupportsPermissionMode(PermFullAccess) {
		t.Fatal("pi should support read-only and full-access")
	}

	acpCaps := Capabilities{
		Provider:        ProviderClaude,
		PermissionModes: []PermissionMode{PermAsk},
	}
	if acpCaps.SupportsPermissionMode(PermWorkspaceWrite) || acpCaps.SupportsPermissionMode(PermAuto) || acpCaps.SupportsPermissionMode(PermFullAccess) || acpCaps.SupportsPermissionMode(PermReadOnly) {
		t.Fatal("claude acp should only support PermAsk")
	}

	legacyCodex := Capabilities{Provider: ProviderCodex, FullAccess: true}
	if !slices.Equal(legacyCodex.EffectivePermissionModes(), []PermissionMode{PermAsk, PermWorkspaceWrite, PermFullAccess}) {
		t.Fatalf("unexpected legacy codex fallback modes: %v", legacyCodex.EffectivePermissionModes())
	}
	legacyClaude := Capabilities{Provider: ProviderClaude}
	if !slices.Equal(legacyClaude.EffectivePermissionModes(), []PermissionMode{PermAsk}) {
		t.Fatalf("unexpected legacy claude fallback modes: %v", legacyClaude.EffectivePermissionModes())
	}
}

func TestValidWorkspaceIcon(t *testing.T) {
	var validPNG bytes.Buffer
	if err := png.Encode(&validPNG, image.NewRGBA(image.Rect(0, 0, 8, 8))); err != nil {
		t.Fatal(err)
	}
	validURI := "data:image/png;base64," + base64.StdEncoding.EncodeToString(validPNG.Bytes())

	// Craft a minimal PNG header declaring a 65535x65535 decompression bomb.
	bomb := make([]byte, 33)
	copy(bomb[:8], []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a})
	binary.BigEndian.PutUint32(bomb[8:12], 13)
	copy(bomb[12:16], []byte("IHDR"))
	binary.BigEndian.PutUint32(bomb[16:20], 65535)
	binary.BigEndian.PutUint32(bomb[20:24], 65535)
	bomb[24] = 8 // bit depth
	bomb[25] = 6 // RGBA
	binary.BigEndian.PutUint32(bomb[29:], crc32.ChecksumIEEE(bomb[12:29]))
	bombURI := "data:image/png;base64," + base64.StdEncoding.EncodeToString(bomb)

	truncatedPNG := "data:image/png;base64," + base64.StdEncoding.EncodeToString([]byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a})
	oversized := "data:image/png;base64," + strings.Repeat("A", MaxWorkspaceIconBytes)

	validCases := []string{
		"",
		"color:sky",
		"icon:blue:terminal",
		"emoji:sky:🐟",
		validURI,
	}
	for _, tc := range validCases {
		if !ValidWorkspaceIcon(tc) {
			t.Fatalf("expected ValidWorkspaceIcon(%q) = true", tc)
		}
	}

	invalidCases := []string{
		"color:",
		"color:UPPER",
		"icon:blue:",
		"icon:blue:bad/key",
		"emoji:sky:",
		"emoji:sky: 🐟",
		"emoji:sky:🐟\n",
		"emoji:sky:" + strings.Repeat("a", MaxWorkspaceIconEmojiB+1),
		"javascript:alert(1)",
		truncatedPNG,
		"data:image/png;base64," + base64.StdEncoding.EncodeToString(validPNG.Bytes()[:validPNG.Len()-12]),
		bombURI,
		oversized,
	}
	for _, tc := range invalidCases {
		if ValidWorkspaceIcon(tc) {
			t.Fatalf("expected ValidWorkspaceIcon(%q) = false", tc)
		}
	}
}
