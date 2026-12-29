package protocol

import (
	"strings"
	"testing"
	"time"
)

func TestSanitizeRetryError(t *testing.T) {
	cases := []struct {
		name      string
		in        string
		forbidden []string
		wantPart  string
	}{
		{
			name:      "redacts authorization header and bearer token",
			in:        "HTTP 429: Authorization: Bearer eyJhbGciOiJIUzI1NiJ9.secretpayload failed",
			forbidden: []string{"eyJhbGciOiJIUzI1NiJ9", "secretpayload"},
			wantPart:  "Authorization: Bearer [REDACTED]",
		},
		{
			name:      "redacts api keys and prefixed provider tokens",
			in:        "rate limit for sk-ant-api03-abcdefghijklmnop and api_key=supersecretvalue123 ghp_1234567890abcdefghij",
			forbidden: []string{"sk-ant-api03-abcdefghijklmnop", "supersecretvalue123", "ghp_1234567890abcdefghij"},
			wantPart:  "[REDACTED]",
		},
		{
			name:     "caps overly long errors",
			in:       strings.Repeat("a", maxRetryErrorRunes+200),
			wantPart: "…",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := SanitizeRetryError(tc.in)
			for _, bad := range tc.forbidden {
				if strings.Contains(got, bad) {
					t.Fatalf("SanitizeRetryError leaked %q in %q", bad, got)
				}
			}
			if tc.wantPart != "" && !strings.Contains(got, tc.wantPart) {
				t.Fatalf("SanitizeRetryError = %q, want substring %q", got, tc.wantPart)
			}
		})
	}
}

func TestMilestonePayloadClones(t *testing.T) {
	before := int64(100000)
	after := int64(20000)
	c := &CompactionPayload{
		CompactionID: "c1",
		Status:       CompactionCompleted,
		Summary:      "kept summary",
		TokensBefore: &before,
		TokensAfter:  &after,
	}
	cc := c.Clone()
	*cc.TokensBefore = 1
	*cc.TokensAfter = 2
	if *c.TokensBefore != 100000 || *c.TokensAfter != 20000 {
		t.Fatalf("CompactionPayload.Clone aliased token pointers")
	}

	pushN := 3
	g := &GitEventPayload{
		Action:    GitEventPush,
		Remote:    "origin/main",
		PushCount: &pushN,
	}
	gc := g.Clone()
	*gc.PushCount = 99
	if *g.PushCount != 3 {
		t.Fatalf("GitEventPayload.Clone aliased PushCount")
	}

	r := &ModelRetryStatus{
		SessionID:   "s1",
		Active:      true,
		Attempt:     2,
		MaxAttempts: 5,
		NextRetryAt: time.Now().Add(5 * time.Second),
		Revision:    7,
	}
	rc := r.Clone()
	rc.Attempt = 9
	if r.Attempt != 2 {
		t.Fatalf("ModelRetryStatus.Clone aliased struct")
	}
}
