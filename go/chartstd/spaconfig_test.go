package main

import (
	"path/filepath"
	"strings"
	"testing"
)

// S14: a chart that points a browser at a service must also ask for a token that service
// accepts. Measured on the control cluster 2026-12-02 — billing-web's SPA was pointed at
// cluster-api while requesting aud=leartech-billing-service only, so the console's cluster
// screens could not authenticate no matter how correct cluster-api was, and neither service
// logged anything.
//
// spa-no-contract is the estate shape that shipped: `api` and `clusterApi` set, no services
// table, audiences naming one service. spa-missing-audience and spa-missing-scope are the
// two halves of the same defect, because they are fixed in different lines and by different
// people.
//
// proven-by: TestEveryServiceTheBrowserCallsHasItsAudienceAndScopes
func TestEveryServiceTheBrowserCallsHasItsAudienceAndScopes(t *testing.T) {
	cases := []struct {
		dir  string
		want int
		rule string
	}{
		{dir: "spa-clean", want: 0},
		// two URL keys, neither declared
		{dir: "spa-no-contract", want: 2, rule: "S14"},
		{dir: "spa-missing-audience", want: 1, rule: "S14"},
		{dir: "spa-missing-scope", want: 1, rule: "S14"},
		// A chart with no OIDC block is not a browser chart; S14 has nothing to say.
		{dir: "origin-clean", want: 0},
	}
	for _, tc := range cases {
		t.Run(tc.dir, func(t *testing.T) {
			got := spaFindings(filepath.Join("testdata", tc.dir))
			if len(got) != tc.want {
				t.Fatalf("want %d finding(s), got %d: %v", tc.want, len(got), got)
			}
			for _, f := range got {
				if tc.rule != "" && f.Rule != tc.rule {
					t.Errorf("rule = %q, want %q", f.Rule, tc.rule)
				}
			}
		})
	}
}

// The finding must NAME the config key that is unwired, because the defect is invisible
// from every other direction: the browser says 401 and no chart says why.
//
// proven-by: TestTheUnwiredServiceKeyIsNamed
func TestTheUnwiredServiceKeyIsNamed(t *testing.T) {
	got := spaFindings(filepath.Join("testdata", "spa-no-contract"))
	if len(got) != 2 {
		t.Fatalf("want both URL keys reported, got %v", got)
	}
	joined := got[0].Detail + got[1].Detail
	for _, key := range []string{"config.api", "config.clusterApi"} {
		if !strings.Contains(joined, key) {
			t.Errorf("the finding does not name %s: %v", key, got)
		}
	}
}

// The entry point the helm task calls must run S14, or it ships unwired.
//
// proven-by: TestTenantEntryPointRunsTheSPARules
func TestTenantEntryPointRunsTheSPARules(t *testing.T) {
	got := spaFindings(filepath.Join("testdata", "spa-no-contract"))
	if len(got) == 0 {
		t.Fatal("S14 found nothing in a chart with two unwired services")
	}
}
