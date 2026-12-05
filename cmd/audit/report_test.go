package main

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestRunChecks_CollectsFindingsAndTurnsErrorsIntoFindings(t *testing.T) {
	t.Parallel()

	// Arrange
	checks := []Check{
		{Name: "ok", Run: func(context.Context) ([]Finding, error) { return nil, nil }},
		{Name: "bad", Run: func(context.Context) ([]Finding, error) {
			return []Finding{{Check: "bad", Detail: "問題 1"}, {Check: "bad", Detail: "問題 2"}}, nil
		}},
		{Name: "broken", Run: func(context.Context) ([]Finding, error) {
			return []Finding{{Check: "broken", Detail: "途中まで"}}, errors.New("AccessDenied")
		}},
	}

	// Act
	got := runChecks(context.Background(), checks)

	// Assert
	want := []Finding{
		{Check: "bad", Detail: "問題 1"},
		{Check: "bad", Detail: "問題 2"},
		{Check: "broken", Detail: "途中まで"},
		{Check: "broken", Detail: "チェックを最後まで実行できませんでした: AccessDenied"},
	}
	assertFindings(t, got, want)
}

func TestRenderDetail(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		findings []Finding
		contains []string
	}{
		{
			name:     "no findings",
			findings: nil,
			contains: []string{"問題は見つかりませんでした"},
		},
		{
			name:     "escapes pipes and newlines in table cells",
			findings: []Finding{{Check: "a|b", Detail: "x\ny|z"}},
			contains: []string{"問題が 1 件見つかりました", "| a\\|b | x y\\|z |"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got := renderDetail(tt.findings)

			for _, s := range tt.contains {
				if !strings.Contains(got, s) {
					t.Errorf("renderDetail() = %q, want it to contain %q", got, s)
				}
			}
		})
	}
}

func TestRenderSummary_DoesNotLeakDetails(t *testing.T) {
	t.Parallel()

	// Arrange
	findings := []Finding{
		{Check: "ルートユーザー", Detail: "arn:aws:iam::123456789012:root"},
		{Check: "CloudTrail", Detail: "secret-trail-name"},
	}

	// Act
	got := renderSummary(findings)

	// Assert
	if !strings.Contains(got, "2 件") {
		t.Errorf("renderSummary() = %q, want the count", got)
	}
	for _, leak := range []string{"ルートユーザー", "CloudTrail", "123456789012", "secret-trail-name"} {
		if strings.Contains(got, leak) {
			t.Errorf("renderSummary() leaks %q: %q", leak, got)
		}
	}
}

func assertFindings(t *testing.T, got, want []Finding) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("got %d findings %+v, want %d %+v", len(got), got, len(want), want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("finding[%d] = %+v, want %+v", i, got[i], want[i])
		}
	}
}

func assertDetailsContain(t *testing.T, got []Finding, substrings ...string) {
	t.Helper()
	if len(got) != len(substrings) {
		t.Fatalf("got %d findings %+v, want %d", len(got), got, len(substrings))
	}
	for i, s := range substrings {
		if !strings.Contains(got[i].Detail, s) {
			t.Errorf("finding[%d].Detail = %q, want it to contain %q", i, got[i].Detail, s)
		}
	}
}
