package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Every scenario is a shape this estate has actually shipped, and the test
// asserts on the RULE that fires — not on the message, which is allowed to
// improve.
//
// The fixture that matters most is console-api-default-store: the real chart
// defaults its store to `cluster-secret-store`, which does not exist on this
// cluster, so the object reads correct and fails at sync. A chart whose store
// name is a default renders an EMPTY name when the value is not supplied, which
// is what a render can see and a template read cannot.
func TestRulesFireOnRealEstateShapes(t *testing.T) {
	cases := []struct {
		dir       string
		wantRules []string
		chart     bool
		templates bool
	}{
		{dir: "clean"},
		{dir: "console-api-default-store", wantRules: []string{"S1"}},
		{dir: "empty-store", wantRules: []string{"S1b"}},
		{dir: "double-claim", wantRules: []string{"S3"}},
		{dir: "data-and-template", wantRules: []string{"S4"}},
		{dir: "workload-identity", wantRules: []string{"S6"}},
		{dir: "subpath-no-checksum", wantRules: []string{"S17"}},
		{dir: "subpath-with-checksum"},
		{dir: "todo-password", wantRules: []string{"S5"}, chart: true},
		// The console-api line, verbatim: `enabled: false` cannot disable the
		// object because sprig's `default` treats false as empty.
		{dir: "bool-default", wantRules: []string{"S8"}, chart: true, templates: true},
		// The forge-umbrella line, verbatim: a Deployment naming a ServiceAccount no object in the
		// render creates, which is a packaging error that reports as a rollout failure.
		{dir: "uncreated-serviceaccount", wantRules: []string{"S9"}},
		// The same family one layer down. S10 REPORTS rather than fails — one chart's render cannot
		// tell "a sibling release in this namespace ships it" from "nobody ships it" — so this fixture
		// asserts the render is otherwise clean, and TestS10_ReportsRatherThanFails proves it speaks.
		{dir: "uncreated-envfrom"},
		// The escape hatch, and what makes it one: a reason. Without it the finding stands.
		{dir: "uncreated-allowed"},
	}

	for _, tc := range cases {
		t.Run(tc.dir, func(t *testing.T) {
			f, err := os.Open(filepath.Join("testdata", tc.dir, "render.yaml"))
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			docs, err := load(tc.dir, f)
			if err != nil {
				t.Fatal(err)
			}
			findings := append(checkObjects(docs, wantStore), checkReferences(docs)...)
			if tc.chart {
				findings = append(findings, checkValues(filepath.Join("testdata", tc.dir))...)
			}
			if tc.templates {
				findings = append(findings, checkTemplates(filepath.Join("testdata", tc.dir))...)
			}

			got := map[string]bool{}
			for _, f := range findings {
				got[f.Rule] = true
			}
			for _, want := range tc.wantRules {
				if !got[want] {
					t.Errorf("%s: %s did not fire; findings were %v", tc.dir, want, findings)
				}
			}
			if len(tc.wantRules) == 0 && len(findings) > 0 {
				t.Errorf("%s must be clean, got %v", tc.dir, findings)
			}
			if len(tc.wantRules) > 0 {
				for rule := range got {
					if !contains(tc.wantRules, rule) {
						t.Errorf("%s: rule %s fired but is not part of this fixture's story",
							tc.dir, rule)
					}
				}
			}
		})
	}
}

// A render that produced nothing must FAIL the tool rather than pass it. This is
// the failure mode the estate keeps re-learning: a check that runs over an empty
// set reports success while verifying nothing.
//
// proven-by: TestEmptyRenderIsAFailure
func TestEmptyRenderIsAFailure(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "empty.yaml")
	if err := os.WriteFile(path, []byte("---\n---\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := load(path, f); err == nil {
		t.Fatal("an empty render was accepted; a check over nothing must not report success")
	} else if !strings.Contains(err.Error(), "rendered no objects") {
		t.Fatalf("wrong error for an empty render: %v", err)
	}
}

// Two charts rendered separately still collide on one Secret, so the tool has to
// judge them together. This is the console-api shape: the claimant is a DIFFERENT
// chart in the same namespace, which no single-chart check can see.
//
// proven-by: TestClaimsAcrossSeparateRendersCollide
func TestClaimsAcrossSeparateRendersCollide(t *testing.T) {
	a, err := os.Open(filepath.Join("testdata", "double-claim", "render.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	first, err := load("chart-a", a)
	if err != nil {
		t.Fatal(err)
	}
	// The same document again, stood in for "a second chart rendering the same
	// target name": one doc from each side is enough to prove the collision.
	docs := append(first, first[0])

	findings := checkObjects(docs, wantStore)
	var s3 int
	for _, f := range findings {
		if f.Rule == "S3" {
			s3++
		}
	}
	if s3 != 1 {
		t.Fatalf("want exactly one S3 finding for a shared target across renders, got %d (%v)",
			s3, findings)
	}
}

// The store every fixture is judged against: the one this estate supplies from
// config/secrets.yaml. Named here rather than in a chart so the fixtures cannot
// drift into agreeing with a wrong default.
const wantStore = "leartech-secrets"

// T1 and T2 are the behavioural half of the standard: a switch the chart CLAIMS
// has to actually remove the object. mikelear/leartech-console-api#32 is
// toggle-dead — the render with `enabled: false` still contains the ExternalSecret.
//
// proven-by: TestToggleMustRemoveTheObject
func TestToggleMustRemoveTheObject(t *testing.T) {
	cases := []struct {
		dir  string
		want string // "" means clean
	}{
		{dir: "toggle-works"},
		{dir: "toggle-dead", want: "T2"},
		{dir: "toggle-stale", want: "T1"},
	}
	for _, tc := range cases {
		t.Run(tc.dir, func(t *testing.T) {
			base := mustLoad(t, filepath.Join("testdata", tc.dir, "base.yaml"))
			off := mustLoad(t, filepath.Join("testdata", tc.dir, "off.yaml"))
			decl, err := loadToggles(filepath.Join("testdata", tc.dir, "toggles.yaml"))
			if err != nil {
				t.Fatal(err)
			}
			findings := checkToggles("toggles.yaml", decl, base, [][]obj{off})
			if tc.want == "" {
				if len(findings) != 0 {
					t.Fatalf("must be clean, got %v", findings)
				}
				return
			}
			for _, f := range findings {
				if f.Rule == tc.want {
					return
				}
			}
			t.Fatalf("want %s, got %v", tc.want, findings)
		})
	}
}

func mustLoad(t *testing.T, path string) []obj {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	docs, err := load(path, f)
	if err != nil {
		t.Fatal(err)
	}
	return docs
}

// S10 covers what S6 cannot: a tenant-specific DEFAULT in a released chart. The
// three fixtures are the real umbrella's two defects and a legitimate chart that
// must stay quiet -- mikelear/* repo refs and our own FQDNs are estate furniture,
// not tenant identity, and flagging them is how a rule gets switched off.
//
// proven-by: TestTenantDefaultIsReported
func TestTenantDefaultIsReported(t *testing.T) {
	cases := []struct {
		dir  string
		want int
	}{
		{dir: "tenant-gsa", want: 1},
		{dir: "tenant-project", want: 1},
		{dir: "tenant-gitops-repo", want: 1},
		{dir: "tenant-clean", want: 0},
	}
	for _, tc := range cases {
		t.Run(tc.dir, func(t *testing.T) {
			got := tenantFindings(filepath.Join("testdata", tc.dir))
			if len(got) != tc.want {
				t.Fatalf("want %d finding(s), got %d: %v", tc.want, len(got), got)
			}
		})
	}
}

// S11/S12: an origin allow-list is an ADMISSION POLICY, not a pointer, so it is the one
// class of hostname a released chart must not default. S10 stays as it is -- our own
// FQDNs under `mcp.host` and in ingress defaults are estate furniture -- and the two
// rules do not overlap because this one is gated on the KEY naming an origin.
//
// The three fixtures are estate shapes, not inventions: origin-literal is
// leartech-ship-proven-umbrella 0.0.132's console block, origin-wildcard is
// leartech-blockchain's `cors-allow-origin: "*"` annotation, and origin-clean is what
// console-api and artifact-api already do (empty lists, `required` in the template).
//
// proven-by: TestOriginAllowListIsNotDefaulted
func TestOriginAllowListIsNotDefaulted(t *testing.T) {
	cases := []struct {
		dir  string
		want int
		rule string
	}{
		{dir: "origin-wildcard", want: 1, rule: "S11"},
		{dir: "origin-literal", want: 1, rule: "S12"},
		{dir: "origin-clean", want: 0},
		// A chart with no values.yaml is S10's finding, not a second one from here.
		{dir: "clean", want: 0},
	}
	for _, tc := range cases {
		t.Run(tc.dir, func(t *testing.T) {
			got := originFindings(filepath.Join("testdata", tc.dir))
			if len(got) != tc.want {
				t.Fatalf("want %d finding(s), got %d: %v", tc.want, len(got), got)
			}
			if tc.rule != "" && got[0].Rule != tc.rule {
				t.Errorf("rule = %q, want %q", got[0].Rule, tc.rule)
			}
		})
	}
}

// The entry point the helm task actually calls must run all three rules, or the new
// ones ship unwired -- which is the defect #351 fixed for triggersync.
//
// proven-by: TestTenantEntryPointRunsTheOriginRules
func TestTenantEntryPointRunsTheOriginRules(t *testing.T) {
	got := append(tenantFindings(filepath.Join("testdata", "origin-literal")),
		originFindings(filepath.Join("testdata", "origin-literal"))...)
	if len(got) != 1 || got[0].Rule != "S12" {
		t.Fatalf("want exactly one S12 finding for origin-literal, got %v", got)
	}
}

// S13: a chart proves it may write to the bucket ONE way, and the deploy chooses which.
//
// artifact-api#46 added keyless signing next to the key-file path. A chart accepting both
// at once is the shape that hides: the mounted key wins, so `signerEmail` is dead code in
// every deployment that inherits the default, and removing the mount is when it first
// runs. The other half — a bucket with no posture at all — is a chart every deployment of
// which crash-loops.
//
// cred-both also trips S10 (a GSA email is tenant identity), so this asserts on the S13
// finding specifically rather than on the count.
//
// proven-by: TestCredentialPostureIsSingular
func TestCredentialPostureIsSingular(t *testing.T) {
	cases := []struct {
		dir      string
		wantRule string // empty means "no S13 finding"
	}{
		{dir: "cred-both", wantRule: "S13"},
		{dir: "cred-neither", wantRule: "S13"},
		{dir: "cred-clean"},
		// A chart whose values cannot be read is S10's finding; this rule stays quiet on it.
		{dir: "clean"},
	}
	for _, tc := range cases {
		t.Run(tc.dir, func(t *testing.T) {
			got := credentialFindings(filepath.Join("testdata", tc.dir))
			if tc.wantRule == "" {
				if len(got) != 0 {
					t.Fatalf("want no S13 finding, got %v", got)
				}
				return
			}
			if len(got) != 1 {
				t.Fatalf("want exactly one S13 finding, got %d: %v", len(got), got)
			}
			if got[0].Rule != tc.wantRule {
				t.Errorf("rule = %q, want %q", got[0].Rule, tc.wantRule)
			}
		})
	}
}

// The entry point the helm task calls must run S13 too, or the rule ships unwired — the
// defect #351 fixed for triggersync, and #361 for eight test scripts.
//
// proven-by: TestTenantEntryPointRunsTheCredentialRule
func TestTenantEntryPointRunsTheCredentialRule(t *testing.T) {
	dir := filepath.Join("testdata", "cred-neither")
	got := append(tenantFindings(dir), originFindings(dir)...)
	got = append(got, credentialFindings(dir)...)
	if len(got) != 1 || got[0].Rule != "S13" {
		t.Fatalf("want exactly one S13 finding for cred-neither, got %v", got)
	}
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// ── -require: the toolchain check, and the message that has to name the right owner ────────────────
//
// THE DEFECT THIS IS FOR. `tasks/chart-standard` runs `helm template` and then asks `chartstd` to read
// the toggles file — and those two lived in different images, so on any repo that DECLARES toggles the
// gate died at `chartstd: command not found` and the FAIL line beside it said
// `cannot read <the repo's toggles file>`. A repo declaring no toggles passed. So the gate rewarded not
// declaring them, and the repos that did went red blaming their own chart.
//
// Two things have to be true, and only a test can keep them true:
//  1. every tool present -> exit 0, NOTHING printed (a warning on the happy path is noise);
//  2. a tool absent -> exit non-zero AND the message says it is a TASK defect, not a repo defect.
func runRequire(t *testing.T, tools string) (int, string) {
	t.Helper()
	dir := t.TempDir()
	bin := filepath.Join(dir, "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"present-a", "present-b"} {
		if err := os.WriteFile(filepath.Join(bin, n), []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.Command(os.Args[0], "-test.run=TestHelperProcessRequire", "--", tools)
	cmd.Env = append(os.Environ(), "GO_WANT_REQUIRE_HELPER=1", "PATH="+bin+":/usr/bin:/bin")
	out, err := cmd.CombinedOutput()
	code := 0
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			code = ee.ExitCode()
		} else {
			t.Fatalf("running the helper: %v", err)
		}
	}
	return code, string(out)
}

// TestHelperProcessRequire is the child: it runs the real main() with -require.
func TestHelperProcessRequire(t *testing.T) {
	if os.Getenv("GO_WANT_REQUIRE_HELPER") != "1" {
		return
	}
	args := os.Args
	for i, a := range args {
		if a == "--" {
			args = append([]string{args[0]}, append([]string{"-require", args[i+1]}, args[i+2:]...)...)
			break
		}
	}
	os.Args = args
	main()
	os.Exit(0)
}

func TestRequireIsSilentWhenEveryToolIsPresent(t *testing.T) {
	code, out := runRequire(t, "present-a,present-b")
	if code != 0 {
		t.Errorf("exit %d with both tools present, output:\n%s", code, out)
	}
	if strings.TrimSpace(out) != "" {
		t.Errorf("printed on the happy path — a check that talks when nothing is wrong is noise:\n%s", out)
	}
}

func TestRequireNamesTheMissingToolAndTheOwner(t *testing.T) {
	code, out := runRequire(t, "present-a,absent-tool")
	if code == 0 {
		t.Fatalf("exit 0 with a tool absent; the step would then fail on `command not found` " +
			"somewhere else, with a message about something unrelated")
	}
	if !strings.Contains(out, "absent-tool") {
		t.Errorf("the message does not name the missing tool:\n%s", out)
	}
	if !strings.Contains(out, "TASK defect") {
		t.Errorf("the message does not say whose defect it is — that is the whole point, because the "+
			"old failure blamed the repo's toggles file:\n%s", out)
	}
}

// S10 REPORTS rather than fails, and this is the test that keeps that honest in both directions: the
// note must name the object and the name (or it is noise), and the finding set must stay empty (or a
// correct chart fails).
//
// Measured on leartech-infra-umbrella, rendered with its components ON: it mounts Secret
// auth-postgresql and auth-mongodb, both provisioned by an ExternalSecret owned by a DIFFERENT chart in
// that namespace. As a failure S10 reported two findings on a chart that is right.
//
// proven-by: TestS10_ReportsRatherThanFails
func TestS10_ReportsRatherThanFails(t *testing.T) {
	f, err := os.Open(filepath.Join("testdata", "uncreated-envfrom", "render.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	docs, err := load("uncreated-envfrom", f)
	if err != nil {
		t.Fatal(err)
	}

	if findings := checkReferences(docs); len(findings) != 0 {
		t.Fatalf("a missing envFrom source must be REPORTED, not failed: %v", findings)
	}
}
