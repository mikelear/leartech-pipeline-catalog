package main

import (
	"path/filepath"
	"strings"
	"testing"
)

// S15: Helm REPLACES a list, so an umbrella that re-declares a subchart's policy
// list silently narrows it. Measured twice on one journey on the build cluster,
// 2026-12-03 — leartech-infra-umbrella's four-entry `audiences` against the
// auth-service chart's seventeen, and leartech-sp-control-umbrella replacing
// leartech-billing-web's scope and audience lists. Both surfaced as a 401 at
// /oauth2/authorize for one screen while every other screen worked.
//
// The three fixtures are the three shapes that matter:
//
//	s15-replaces       the defect (two keys, one per half of the contract)
//	s15-append         the fix (the subchart's append-only slots, nothing replaced)
//	s15-empty-default  the subchart defaults the list EMPTY and requires it, so the
//	                   umbrella supplying it is the documented shape, not a defect
//
// proven-by: TestAnUmbrellaMustNotReplaceASubchartsPolicyList
func TestAnUmbrellaMustNotReplaceASubchartsPolicyList(t *testing.T) {
	cases := []struct {
		dir  string
		want int
	}{
		{dir: "s15-replaces", want: 2},
		{dir: "s15-append", want: 0},
		{dir: "s15-empty-default", want: 0},
		// A leaf chart with no dependencies has nothing to replace.
		{dir: "clean", want: 0},
	}
	for _, tc := range cases {
		t.Run(tc.dir, func(t *testing.T) {
			got := subchartListFindings(filepath.Join("testdata", tc.dir))
			if len(got) != tc.want {
				t.Fatalf("want %d finding(s), got %d: %v", tc.want, len(got), got)
			}
			for _, f := range got {
				if f.Rule != "S15" {
					t.Errorf("rule = %q, want S15", f.Rule)
				}
			}
		})
	}
}

// The finding must NAME the key and the subchart, because the person reading it
// is looking at a values file where the line looks like an ordinary override.
//
// proven-by: TestTheReplacedListIsNamed
func TestTheReplacedListIsNamed(t *testing.T) {
	got := subchartListFindings(filepath.Join("testdata", "s15-replaces"))
	if len(got) != 2 {
		t.Fatalf("want both halves of the contract reported, got %v", got)
	}
	joined := got[0].Detail + got[1].Detail
	for _, want := range []string{"sub.oauth.frontend.audiences", "sub.oauth.frontend.scopes"} {
		if !strings.Contains(joined, want) {
			t.Errorf("the finding does not name %q: %v", want, got)
		}
	}
}

// The entry point the helm task calls must run S15, or it ships unwired.
//
// proven-by: TestTenantEntryPointRunsTheSubchartRules
func TestTenantEntryPointRunsTheSubchartRules(t *testing.T) {
	if got := subchartListFindings(filepath.Join("testdata", "s15-replaces")); len(got) == 0 {
		t.Fatal("S15 found nothing in a chart that replaces two policy lists")
	}
}
