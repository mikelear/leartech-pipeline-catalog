package main

import (
	"path/filepath"
	"strings"
	"testing"
)

// S16: an audience list defaulted in a released chart is an admission policy a chart cannot know.
//
// Measured on leartech-ship-proven-umbrella 0.0.161 — four subcharts default
// `extraAcceptedAudiences: [https://…mcp-servers-public-ship-proven.jx.leartech.com]`, which is
// correct on the build cluster and admits another cluster's tokens on a customer's. It fails OPEN, so
// nothing reports it.
//
// The three fixtures are the three shapes that matter:
//
//	s16-defaults   the defect: a non-empty list of literal hosts
//	s16-empty      the fix: the list defaulted empty, for the cluster to supply
//	s16-templated  an entry the deploy fills in, which is not a default
//
// proven-by: TestAChartMustNotDefaultAnAudienceList
func TestAChartMustNotDefaultAnAudienceList(t *testing.T) {
	cases := []struct {
		dir  string
		want int
	}{
		{dir: "s16-defaults", want: 2},
		{dir: "s16-empty", want: 0},
		{dir: "s16-templated", want: 0},
		{dir: "clean", want: 0},
	}
	for _, tc := range cases {
		t.Run(tc.dir, func(t *testing.T) {
			got := audienceListFindings(filepath.Join("testdata", tc.dir))
			if len(got) != tc.want {
				t.Fatalf("want %d finding(s), got %d: %v", tc.want, len(got), got)
			}
			for _, f := range got {
				if f.Rule != "S16" {
					t.Errorf("rule = %q, want S16", f.Rule)
				}
			}
		})
	}
}

// THE SCALAR IS NOT THE LIST. `audience: leartech-plan-api` is the service's own name, identical on
// every cluster, and flagging it would make this rule the one that gets switched off.
//
// proven-by: TestTheServicesOwnAudienceIsNotAList
func TestTheServicesOwnAudienceIsNotAList(t *testing.T) {
	if got := audienceListFindings(filepath.Join("testdata", "s16-own-scalar")); len(got) != 0 {
		t.Fatalf("a scalar audience was flagged: %v", got)
	}
}

// The finding must name the KEY and the entries, because the reader is looking at a values file where
// the line looks like an ordinary override.
//
// proven-by: TestTheDefaultedAudienceListIsNamed
func TestTheDefaultedAudienceListIsNamed(t *testing.T) {
	got := audienceListFindings(filepath.Join("testdata", "s16-defaults"))
	if len(got) == 0 {
		t.Fatal("no findings")
	}
	if !strings.Contains(got[0].Where, "values.yaml") {
		t.Errorf("the finding does not name the file: %q", got[0].Where)
	}
	joined := got[0].Detail
	if !strings.Contains(joined, "extraAcceptedAudiences") {
		t.Errorf("the finding does not name the key: %q", joined)
	}
	if !strings.Contains(joined, "mcp-servers-public") {
		t.Errorf("the finding does not show the entries: %q", joined)
	}
}

// A SERVICE NAME IS NOT A HOST. Measured by running the rule over every chart a customer installs:
// leartech-sp-web defaults `config.auth.audiences: [leartech-ai-gateway]`, which is correct — an
// in-estate service name, identical on every cluster, naming what the web app asks a token for. The
// defect is an entry that names a HOST, because a host is the one thing that differs per cluster.
//
// proven-by: TestAServiceNameAudienceIsNotAHost
func TestAServiceNameAudienceIsNotAHost(t *testing.T) {
	if got := audienceListFindings(filepath.Join("testdata", "s16-service-names")); len(got) != 0 {
		t.Fatalf("an in-estate service name was flagged: %v", got)
	}
}
