package main

// The gate, gated.
//
// This checker fails other people's builds, so "it seemed to work when I ran it"
// is not good enough. Each rule gets a fixture repo that violates exactly one
// thing and a control that violates nothing, because a rule that fires on
// everything is indistinguishable from a rule that works.
//
// The controls matter more than the violations here. Two of these rules were
// WRONG on first contact with the estate: the disable-flag rule flagged the
// `inertAuthEnv` lists that exist to WARN that those variables are ignored —
// punishing the remedy — and the issuer rule flagged auth-service, which
// legitimately supplies the issuer as HYDRA_PUBLIC_URL because it IS the
// issuer. Both now have controls below.

import (
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// fixture writes a minimal repo and returns its root.
type fixture struct {
	goMod        string
	files        map[string]string // repo-relative path -> contents
	noChart      bool
	chartEnv     string // rendered env block for the deployment template
	valuesAuth   string // the `auth:` block in values.yaml
	authConfFile string

	// authProfile is the .authprofile content. Defaults to the type the default
	// fixture actually is — it constructs auth.NewVerifier and spends no
	// outbound token — so existing tests stay about the rule they were written
	// for rather than becoming profile tests. Set noAuthProfile to omit it.
	authProfile   string
	noAuthProfile bool
}

func (fx fixture) build(t *testing.T) string {
	t.Helper()
	root := t.TempDir()

	goMod := fx.goMod
	if goMod == "" {
		goMod = "module example.com/svc\n\ngo 1.24\n\nrequire github.com/mikelear/leartech-go-common v1.2.0\n"
	}
	write(t, filepath.Join(root, "go.mod"), goMod)

	// Every fixture is an auth consumer, and it reads the two required env vars the way the estate
	// does — an envconfig-tagged struct fed to auth.NewVerifier. A fixture that renders
	// LEARTECH_AUTH_ISSUER and LEARTECH_AUTH_AUDIENCE without reading them is precisely the
	// dead-knob shape `chart-env-is-read` exists to fail, so the default fixture has to be a real
	// service. config.go is written even when a test overrides main.go, because the env reads live
	// there and each such test is about a DIFFERENT rule.
	// ...but only for a fixture that IS a go-common auth consumer: a test asserting that a
	// non-auth chart is SKIPPED must not be turned into a consumer by this file.
	isAuthConsumer := true
	if m, ok := fx.files["main.go"]; ok {
		isAuthConsumer = strings.Contains(m, "leartech-go-common/pkg/auth")
	}
	if _, ok := fx.files["config.go"]; !ok && isAuthConsumer {
		write(t, filepath.Join(root, "config.go"), `package main

import "github.com/mikelear/leartech-go-common/pkg/auth"

type authEnv struct {
	Issuer   string `+"`"+`env:"LEARTECH_AUTH_ISSUER"`+"`"+`
	Audience string `+"`"+`env:"LEARTECH_AUTH_AUDIENCE"`+"`"+`
}

func verifierConfig(e authEnv) auth.VerifierConfig {
	return auth.VerifierConfig{Issuer: e.Issuer, Audience: e.Audience}
}
`)
	}
	if _, ok := fx.files["main.go"]; !ok {
		write(t, filepath.Join(root, "main.go"), `package main

import "github.com/mikelear/leartech-go-common/pkg/auth"

func main() { _, _ = auth.NewVerifier(nil, verifierConfig(authEnv{})) }
`)
	}
	for rel, content := range fx.files {
		write(t, filepath.Join(root, rel), content)
	}

	if !fx.noChart {
		dir := filepath.Join(root, "charts", "svc")
		write(t, filepath.Join(dir, "Chart.yaml"), "apiVersion: v2\nname: svc\nversion: 0.1.0\n")

		env := fx.chartEnv
		if env == "" {
			env = "        - name: LEARTECH_AUTH_ISSUER\n          value: \"x\"\n" +
				"        - name: LEARTECH_AUTH_AUDIENCE\n          value: \"y\"\n"
		}
		write(t, filepath.Join(dir, "templates", "deployment.yaml"),
			"apiVersion: apps/v1\nkind: Deployment\nspec:\n  template:\n    spec:\n      containers:\n      - name: svc\n        env:\n"+env)

		values := "auth:\n"
		if fx.valuesAuth != "" {
			values = fx.valuesAuth
		}
		write(t, filepath.Join(dir, "values.yaml"), values)
	}

	if fx.authConfFile != "" {
		write(t, filepath.Join(root, ".authconformance"), fx.authConfFile)
	}
	if !fx.noAuthProfile {
		ap := fx.authProfile
		if ap == "" {
			ap = "type: inbound-resource-server\n"
		}
		write(t, filepath.Join(root, ".authprofile"), ap)
	}
	return root
}

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", path, err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

// run executes the checks the way main() does and returns the rules that fired.
func run(t *testing.T, root string) []string {
	t.Helper()
	var r report
	var ev evidence
	ex := loadExemption(root, &r)
	checkGoCommonFloor(root, &r)
	hasOutbound := checkGoSource(root, &r, &ev)
	checkChart(root, ex, hasOutbound, &r)
	checkChartEnvIsRead(root, ex, &r)
	checkScopeSets(root, &r)
	prof := loadProfile(root, &r, ev)
	checkProfile(prof, ev, &r)

	var rules []string
	for _, f := range r.findings {
		rules = append(rules, f.rule)
	}
	// Mirror main()'s self-check: a run that examined nothing is a failure, not
	// a pass, and the tests must see that too.
	if r.goFiles == 0 {
		rules = append(rules, "self-check")
	}
	return rules
}

func has(rules []string, rule string) bool {
	for _, r := range rules {
		if r == rule {
			return true
		}
	}
	return false
}

// ── the control: a conforming service must produce nothing ──────────────────

func TestConformingServicePasses(t *testing.T) {
	rules := run(t, fixture{}.build(t))
	if len(rules) != 0 {
		t.Fatalf("a conforming fixture produced findings %v — every other test here is "+
			"meaningless if the baseline fires", rules)
	}
}

// ── go-common floor ─────────────────────────────────────────────────────────

func TestGoCommonBelowFloorFails(t *testing.T) {
	root := fixture{goMod: "module example.com/svc\n\ngo 1.24\n\nrequire github.com/mikelear/leartech-go-common v1.1.0\n"}.build(t)
	if !has(run(t, root), "go-common-floor") {
		t.Fatal("v1.1.0 accepted — below v1.2.0 the audience check is conditional")
	}
}

func TestGoCommonAtFloorPasses(t *testing.T) {
	root := fixture{goMod: "module example.com/svc\n\ngo 1.24\n\nrequire github.com/mikelear/leartech-go-common v1.2.0\n"}.build(t)
	if has(run(t, root), "go-common-floor") {
		t.Fatal("v1.2.0 rejected — the floor is inclusive")
	}
}

// ── Verifier for inbound ────────────────────────────────────────────────────

func TestServiceClientWithoutOutboundLegFails(t *testing.T) {
	root := fixture{files: map[string]string{"main.go": `package main

import "github.com/mikelear/leartech-go-common/pkg/auth"

func main() { _, _ = auth.NewServiceClient(nil, auth.Config{}) }
`}}.build(t)
	if !has(run(t, root), "verifier-for-inbound") {
		t.Fatal("ServiceClient with no outbound call accepted — that is the plan-api shape")
	}
}

// The control that keeps the rule honest: a service that GENUINELY mints
// outbound tokens is entitled to the dual-role client.
func TestServiceClientWithOutboundLegPasses(t *testing.T) {
	root := fixture{files: map[string]string{"main.go": `package main

import (
	"context"

	"github.com/mikelear/leartech-go-common/pkg/auth"
)

func main() {
	c, _ := auth.NewServiceClient(nil, auth.Config{})
	_, _ = c.GetAuthToken(context.Background())
}
`}}.build(t)
	if has(run(t, root), "verifier-for-inbound") {
		t.Fatal("a service that spends an outbound token was flagged — ServiceClient is correct there")
	}
}

// ── disable flags ───────────────────────────────────────────────────────────

func TestDisableFlagInStructTagFails(t *testing.T) {
	root := fixture{files: map[string]string{"config.go": `package main

type Config struct {
	AuthEnabled bool ` + "`envconfig:\"AUTH_ENABLED\" default:\"true\"`" + `
}
`}}.build(t)
	if !has(run(t, root), "no-disable-flag") {
		t.Fatal("AUTH_ENABLED bound via a struct tag accepted")
	}
}

func TestDisableFlagViaGetenvFails(t *testing.T) {
	root := fixture{files: map[string]string{"config.go": `package main

import "os"

func authRequired() string { return os.Getenv("AUTH_REQUIRED") }
`}}.build(t)
	if !has(run(t, root), "no-disable-flag") {
		t.Fatal("AUTH_REQUIRED read via os.Getenv accepted")
	}
}

// THE CONTROL THAT MATTERS. Several repos keep an inert-vars list naming these
// exact strings in order to WARN that they are ignored. Flagging that is
// flagging the fix, and a gate that punishes the remedy gets switched off.
func TestNamingADisableFlagInAnInertListPasses(t *testing.T) {
	root := fixture{files: map[string]string{"config.go": `package main

import "os"

var inertAuthEnv = []string{"AUTH_ENABLED", "AUTH_REQUIRED", "LEARTECH_AUTH_REQUIRED"}

func InertAuthEnvSet() []string {
	var set []string
	for _, k := range inertAuthEnv {
		if os.Getenv(k) != "" {
			set = append(set, k)
		}
	}
	return set
}
`}}.build(t)
	if has(run(t, root), "no-disable-flag") {
		t.Fatal("an inert-vars list was flagged — that list REPORTS the variables as " +
			"ignored, which is the opposite of honouring them")
	}
}

func TestDisableFlagInChartValuesFails(t *testing.T) {
	root := fixture{valuesAuth: "auth:\n  enabled: true\n  audience: x\n"}.build(t)
	if !has(run(t, root), "no-disable-flag") {
		t.Fatal("auth.enabled in values.yaml accepted")
	}
}

// ── chart env contract ──────────────────────────────────────────────────────

func TestChartMissingIssuerFails(t *testing.T) {
	root := fixture{chartEnv: "        - name: LEARTECH_AUTH_AUDIENCE\n          value: \"y\"\n"}.build(t)
	if !has(run(t, root), "chart-env-contract") {
		t.Fatal("chart without LEARTECH_AUTH_ISSUER accepted")
	}
}

func TestChartWithLegacyEnvNameFails(t *testing.T) {
	root := fixture{chartEnv: "        - name: LEARTECH_AUTH_ISSUER\n          value: \"x\"\n" +
		"        - name: LEARTECH_AUTH_AUDIENCE\n          value: \"y\"\n" +
		"        - name: AUTH_SERVERURL\n          value: \"z\"\n"}.build(t)
	if !has(run(t, root), "chart-env-contract") {
		t.Fatal("AUTH_SERVERURL accepted — it is the envconfig-derived name no service uses")
	}
}

func TestChartWithClientCredentialsFails(t *testing.T) {
	root := fixture{valuesAuth: "auth:\n  audience: x\n  clientId: svc\n"}.build(t)
	if !has(run(t, root), "verifier-for-inbound") {
		t.Fatal("auth.clientId accepted — a resource server holds no client identity")
	}
}

// ── exemptions ──────────────────────────────────────────────────────────────

// auth-service's real shape: it IS the issuer, so it supplies the value as
// HYDRA_PUBLIC_URL and declares that with a reason.
func TestDeclaredExemptionWithReasonPasses(t *testing.T) {
	root := fixture{
		chartEnv: "        - name: HYDRA_PUBLIC_URL\n          value: \"https://hydra\"\n" +
			"        - name: LEARTECH_AUTH_AUDIENCE\n          value: \"y\"\n",
		authConfFile: "issuer-env: HYDRA_PUBLIC_URL\nreason: this service IS the issuer\n",
	}.build(t)
	if rules := run(t, root); len(rules) != 0 {
		t.Fatalf("a justified exemption still failed: %v", rules)
	}
}

func TestExemptionWithoutReasonFails(t *testing.T) {
	root := fixture{
		chartEnv:     "        - name: HYDRA_PUBLIC_URL\n          value: \"https://hydra\"\n        - name: LEARTECH_AUTH_AUDIENCE\n          value: \"y\"\n",
		authConfFile: "issuer-env: HYDRA_PUBLIC_URL\n",
	}.build(t)
	if !has(run(t, root), "exemption") {
		t.Fatal("an exemption with no reason was accepted — that is a silent bypass")
	}
}

// An exemption substitutes a NAME. It must not excuse the value being absent.
func TestExemptionNamingAnUnrenderedVarFails(t *testing.T) {
	root := fixture{
		chartEnv:     "        - name: LEARTECH_AUTH_AUDIENCE\n          value: \"y\"\n",
		authConfFile: "issuer-env: NOT_RENDERED_ANYWHERE\nreason: testing\n",
	}.build(t)
	if !has(run(t, root), "chart-env-contract") {
		t.Fatal("an exemption naming a variable the chart never renders was accepted")
	}
}

func TestExemptionReasonKeepsItsWrappedLines(t *testing.T) {
	root := fixture{
		chartEnv: "        - name: HYDRA_PUBLIC_URL\n          value: \"https://hydra\"\n        - name: LEARTECH_AUTH_AUDIENCE\n          value: \"y\"\n",
		authConfFile: "issuer-env: HYDRA_PUBLIC_URL\n" +
			"reason: first line\n  second line\n  third line\n",
	}.build(t)

	var r report
	ex := loadExemption(root, &r)
	for _, want := range []string{"first line", "second line", "third line"} {
		if !strings.Contains(ex.reason, want) {
			t.Errorf("reason lost %q — got %q. A mangled justification is worse than "+
				"none, because it still looks like one.", want, ex.reason)
		}
	}
}

// ── applicability ───────────────────────────────────────────────────────────

func TestRepoWithoutAChartIsSkipped(t *testing.T) {
	root := fixture{noChart: true}.build(t)
	if ok, why := applicable(root); ok {
		t.Fatalf("a chart-less repo was enforced (%s) — libraries and CLIs are not deployed services", why)
	}
}

func TestChartRepoWithoutGoCommonAuthIsSkipped(t *testing.T) {
	root := fixture{files: map[string]string{"main.go": "package main\n\nfunc main() {}\n"}}.build(t)
	if ok, why := applicable(root); ok {
		t.Fatalf("a non-auth service was enforced (%s)", why)
	}
}

func TestServiceWithChartAndGoCommonAuthIsEnforced(t *testing.T) {
	if ok, _ := applicable(fixture{}.build(t)); !ok {
		t.Fatal("a deployed auth consumer was skipped — the gate would enforce nothing")
	}
}

// A service that genuinely MINTS outbound tokens legitimately carries a client
// identity, and the chart rule must not contradict the code rule.
//
// This case was a FALSE POSITIVE before the rule became role-aware:
// leartech-mcp-servers verifies inbound AND builds per-server s2s clients, and
// the gate told it to delete credentials it actually spends.
func TestChartClientCredentialsAllowedWhenAServiceMintsTokens(t *testing.T) {
	root := fixture{
		files: map[string]string{"main.go": `package main

import (
	"context"

	"github.com/mikelear/leartech-go-common/pkg/auth"
)

func main() {
	// Dual-role: validates inbound AND mints for outbound. The verifier is
	// here because the scenario this fixture describes (mcp-servers) does
	// both, and the profile cross-check needs the inbound half to be real
	// rather than implied by the chart.
	_, _ = auth.NewVerifier(nil, auth.VerifierConfig{})
	c, _ := auth.NewServiceClient(nil, auth.Config{})
	_, _ = c.GetAuthToken(context.Background())
}
`},
		authProfile: "type: dual-role\n",
		chartEnv: "        - name: LEARTECH_AUTH_ISSUER\n          value: \"x\"\n" +
			"        - name: LEARTECH_AUTH_AUDIENCE\n          value: \"y\"\n" +
			"        - name: LEARTECH_AUTH_CLIENT_ID\n          value: \"svc\"\n",
		valuesAuth: "auth:\n  audience: x\n  clientId: svc\n",
	}.build(t)

	if rules := run(t, root); len(rules) != 0 {
		t.Fatalf("a service with a real outbound leg was flagged for holding a client identity: %v", rules)
	}
}

// The same chart WITHOUT an outbound leg must still fail — otherwise the
// exemption above would excuse every service.
func TestChartClientCredentialsRefusedWhenNothingMintsTokens(t *testing.T) {
	root := fixture{
		chartEnv: "        - name: LEARTECH_AUTH_ISSUER\n          value: \"x\"\n" +
			"        - name: LEARTECH_AUTH_AUDIENCE\n          value: \"y\"\n" +
			"        - name: LEARTECH_AUTH_CLIENT_ID\n          value: \"svc\"\n",
	}.build(t)

	if !has(run(t, root), "verifier-for-inbound") {
		t.Fatal("a pure resource server declaring LEARTECH_AUTH_CLIENT_ID was accepted")
	}
}

// LEARTECH_AUTH_SERVER_URL is go-common's TOKEN ENDPOINT (Config.ServerURL),
// not the issuer. A minting service needs it; a resource server must not carry
// it, because it reads like the issuer knob and is not one.
func TestServerURLAllowedWhenAServiceMintsTokens(t *testing.T) {
	root := fixture{
		files: map[string]string{"main.go": `package main

import (
	"context"

	"github.com/mikelear/leartech-go-common/pkg/auth"
)

func main() {
	// Dual-role: validates inbound AND mints for outbound. The verifier is
	// here because the scenario this fixture describes (mcp-servers) does
	// both, and the profile cross-check needs the inbound half to be real
	// rather than implied by the chart.
	_, _ = auth.NewVerifier(nil, auth.VerifierConfig{})
	c, _ := auth.NewServiceClient(nil, auth.Config{})
	_, _ = c.GetAuthToken(context.Background())
}
`},
		authProfile: "type: dual-role\n",
		chartEnv: "        - name: LEARTECH_AUTH_ISSUER\n          value: \"x\"\n" +
			"        - name: LEARTECH_AUTH_AUDIENCE\n          value: \"y\"\n" +
			"        - name: LEARTECH_AUTH_SERVER_URL\n          value: \"https://hydra\"\n",
	}.build(t)
	if rules := run(t, root); len(rules) != 0 {
		t.Fatalf("a minting service was flagged for declaring its token endpoint: %v", rules)
	}
}

func TestServerURLRefusedForAPureResourceServer(t *testing.T) {
	root := fixture{
		chartEnv: "        - name: LEARTECH_AUTH_ISSUER\n          value: \"x\"\n" +
			"        - name: LEARTECH_AUTH_AUDIENCE\n          value: \"y\"\n" +
			"        - name: LEARTECH_AUTH_SERVER_URL\n          value: \"https://hydra\"\n",
	}.build(t)
	if !has(run(t, root), "verifier-for-inbound") {
		t.Fatal("a resource server declaring LEARTECH_AUTH_SERVER_URL was accepted — it is a decoy that reads like the issuer")
	}
}

// A DUAL-ROLE service satisfies the issuer requirement with
// LEARTECH_AUTH_SERVER_URL, because auth.Config has no separate Issuer field —
// ServerURL is both the token endpoint and the JWKS base.
//
// This was a FALSE POSITIVE before: leartech-maestro-service mints tokens for
// its notification client and was told to add a variable go-common does not
// read in that role.
func TestServerURLSatisfiesTheIssuerForAMintingService(t *testing.T) {
	root := fixture{
		files: map[string]string{"main.go": `package main

import (
	"context"

	"github.com/mikelear/leartech-go-common/pkg/auth"
)

func main() {
	// Dual-role: validates inbound AND mints for outbound. The verifier is
	// here because the scenario this fixture describes (mcp-servers) does
	// both, and the profile cross-check needs the inbound half to be real
	// rather than implied by the chart.
	_, _ = auth.NewVerifier(nil, auth.VerifierConfig{})
	c, _ := auth.NewServiceClient(nil, auth.Config{})
	_, _ = c.GetAuthToken(context.Background())
}
`},
		authProfile: "type: dual-role\n",
		chartEnv: "        - name: LEARTECH_AUTH_SERVER_URL\n          value: \"https://hydra\"\n" +
			"        - name: LEARTECH_AUTH_AUDIENCE\n          value: \"y\"\n",
	}.build(t)
	if rules := run(t, root); len(rules) != 0 {
		t.Fatalf("a minting service was told to add LEARTECH_AUTH_ISSUER: %v", rules)
	}
}

// And a pure resource server still may NOT substitute it — there SERVER_URL is
// the token endpoint it never posts to, and the issuer must be named.
func TestServerURLDoesNotSatisfyTheIssuerForAResourceServer(t *testing.T) {
	root := fixture{
		chartEnv: "        - name: LEARTECH_AUTH_SERVER_URL\n          value: \"https://hydra\"\n" +
			"        - name: LEARTECH_AUTH_AUDIENCE\n          value: \"y\"\n",
	}.build(t)
	if !has(run(t, root), "chart-env-contract") {
		t.Fatal("a resource server substituted SERVER_URL for the issuer and was accepted")
	}
}

// ── no-optional-credential ───────────────────────────────────────────────────

const (
	optionalCredEnv = `        - name: LEARTECH_AUTH_ISSUER
          value: "x"
        - name: LEARTECH_AUTH_AUDIENCE
          value: "y"
        - name: LEARTECH_AUTH_CLIENT_ID
          valueFrom:
            secretKeyRef:
              name: svc-oauth
              key: CLIENT_ID
              optional: true
`
	requiredCredEnv = `        - name: LEARTECH_AUTH_ISSUER
          value: "x"
        - name: LEARTECH_AUTH_AUDIENCE
          value: "y"
        - name: LEARTECH_AUTH_CLIENT_ID
          valueFrom:
            secretKeyRef:
              name: svc-oauth
              key: CLIENT_ID
        - name: LEARTECH_AUTH_CLIENT_SECRET
          valueFrom:
            secretKeyRef:
              name: svc-oauth
              key: CLIENT_SECRET
`
	optionalNonCredEnv = `        - name: LEARTECH_AUTH_ISSUER
          value: "x"
        - name: LEARTECH_AUTH_AUDIENCE
          value: "y"
        - name: REDIS_PASSWORD
          valueFrom:
            secretKeyRef:
              name: svc-redis
              key: password
              optional: true
`
)

func TestOptionalCredentialIsRefused(t *testing.T) {
	rules := run(t, fixture{chartEnv: optionalCredEnv}.build(t))
	if !has(rules, "no-optional-credential") {
		t.Fatalf("optional:true on a credential was allowed.\n\n"+
			"It is the same trade as an AUTH_ENABLED flag, which this tool already "+
			"refuses: the pod starts with an empty credential and fails later at token "+
			"mint, as a 401 attributed to the wrong layer. 19 live mounts carried it "+
			"across 14 services on 2026-09-12, concealing an entire missing identity.\n\n"+
			"rules fired: %v", rules)
	}
}

// The control. Without it the refusal above would pass equally on a rule that
// rejected every credential mount.
func TestRequiredCredentialIsAccepted(t *testing.T) {
	rules := run(t, fixture{chartEnv: requiredCredEnv}.build(t))
	if has(rules, "no-optional-credential") {
		t.Fatalf("a correctly-required credential mount was refused: %v", rules)
	}
}

// optional:true is legitimate on things that genuinely are optional. Scope
// creep here gets the whole rule exempted wholesale.
func TestOptionalIsStillAllowedOnNonCredentials(t *testing.T) {
	rules := run(t, fixture{chartEnv: optionalNonCredEnv}.build(t))
	if has(rules, "no-optional-credential") {
		t.Fatalf("the rule fired on a non-auth secret; it is scoped to auth "+
			"credentials on purpose: %v", rules)
	}
}

// The comment a chart author writes when REMOVING the flag must not re-trip it,
// or every chart documenting the decision fails.
func TestCommentMentioningTheFlagDoesNotTrip(t *testing.T) {
	env := `        - name: LEARTECH_AUTH_ISSUER
          value: "x"
        - name: LEARTECH_AUTH_AUDIENCE
          value: "y"
        # NO optional: true here, deliberately — a missing secret must fail the
        # pod at start rather than at first token mint.
        - name: LEARTECH_AUTH_CLIENT_SECRET
          valueFrom:
            secretKeyRef:
              name: svc-oauth
              key: CLIENT_SECRET
`
	rules := run(t, fixture{chartEnv: env}.build(t))
	if has(rules, "no-optional-credential") {
		t.Fatalf("a comment describing the removed flag tripped the rule: %v", rules)
	}
}

// ── the checker must survive its own delivery mechanism ─────────────────────
//
// leartech-go.mk does NOT vendor this tool. It curls ONE file:
//
//	curl -fsSL -o "$work/main.go" "$(AUTHCONF_URL)"
//	printf 'module authconformance\n\ngo 1.24\n' > "$work/go.mod"
//	( cd "$work" && go build -o "$work/authconformance" . )
//
// So the package being a single file is not a style preference — it is a
// property the delivery requires.
//
// On 2026-09-12 the profile checks were added in a second file, profile.go.
// Everything built and every test passed here, and every repo's lint broke:
//
//	./main.go:275:10: undefined: loadProfile
//	./main.go:276:2: undefined: checkProfile
//	make: *** [auth-conformance] Error 1
//
// A green package-level test suite said nothing about it, because the suite
// compiles the package as a package. These two tests close that gap.

func TestCheckerIsASingleFile(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("read package dir: %v", err)
	}
	var sources []string
	for _, e := range entries {
		n := e.Name()
		if e.IsDir() || !strings.HasSuffix(n, ".go") || strings.HasSuffix(n, "_test.go") {
			continue
		}
		sources = append(sources, n)
	}
	if len(sources) == 0 {
		t.Fatal("found no non-test .go files — wrong directory, and the check below " +
			"would pass vacuously")
	}
	if len(sources) != 1 || sources[0] != "main.go" {
		sort.Strings(sources)
		t.Fatalf("the checker is spread across %v.\n\n"+
			"leartech-go.mk curls ONE file to $work/main.go and compiles it standalone, "+
			"so anything defined elsewhere is undefined at every repo's lint — which is "+
			"exactly what happened on 2026-09-12 when the profile checks landed in "+
			"profile.go. Keep it in main.go, or teach the mk to fetch a manifest first.",
			sources)
	}
}

// The real proof: compile main.go ALONE, the way the mk does. The single-file
// assertion above is a proxy; this is the thing itself, and it would also catch
// a main.go that compiles only because of something in the repo it will not
// have at runtime.
func TestCheckerCompilesStandalone(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("no go toolchain")
	}

	work := t.TempDir()
	src, err := os.ReadFile("main.go")
	if err != nil {
		t.Fatalf("read main.go: %v", err)
	}
	if err := os.WriteFile(filepath.Join(work, "main.go"), src, 0o600); err != nil {
		t.Fatalf("write main.go: %v", err)
	}
	// Byte-for-byte the go.mod the mk writes.
	if err := os.WriteFile(filepath.Join(work, "go.mod"),
		[]byte("module authconformance\n\ngo 1.24\n"), 0o600); err != nil {
		t.Fatalf("write go.mod: %v", err)
	}

	cmd := exec.Command("go", "build", "-o", filepath.Join(work, "authconformance"), ".")
	cmd.Dir = work
	cmd.Env = append(os.Environ(), "GOFLAGS=-mod=mod")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("main.go does not compile on its own, so `make auth-conformance` is "+
			"broken in every repo that curls it:\n\n%s", out)
	}
}

// ── rule 7: cluster neutrality ───────────────────────────────────────────────

// A chart that bakes a Hydra issuer host must fail. This is the customer2 bug:
// iss=<build cluster> minted while every service verifies its own domain.
func TestChartWithLiteralIssuerHostFails(t *testing.T) {
	root := fixture{files: map[string]string{
		"charts/svc/templates/oauth.yaml": "apiVersion: hydra.ory.sh/v1alpha1\nkind: OAuth2Client\nspec:\n  audience:\n  - https://hydra-sp-infra.jx.leartech.com\n  secretName: svc-oauth\n",
	}}.build(t)
	if !has(run(t, root), "no-cluster-literal-in-chart") {
		t.Fatal("a chart with a literal hydra issuer host was accepted")
	}
}

// The derived form (no host literal) passes.
func TestChartWithDerivedIssuerPasses(t *testing.T) {
	root := fixture{files: map[string]string{
		"charts/svc/templates/oauth.yaml": "apiVersion: hydra.ory.sh/v1alpha1\nkind: OAuth2Client\nspec:\n  audience:\n  - {{ include \"leartech.hydraIssuer\" . }}\n  secretName: svc-oauth\nstringData:\n  CLIENT_ID: svc\n",
	}}.build(t)
	if has(run(t, root), "no-cluster-literal-in-chart") {
		t.Fatal("a chart deriving its issuer was wrongly flagged")
	}
}

// A literal cluster domain anywhere in a chart is a finding.
func TestChartWithClusterDomainLiteralFails(t *testing.T) {
	root := fixture{files: map[string]string{
		"charts/svc/templates/route.yaml": "kind: HTTPRoute\nspec:\n  hostnames:\n  - svc.customer2.shipproven.com\n",
	}}.build(t)
	if !has(run(t, root), "no-cluster-literal-in-chart") {
		t.Fatal("a literal cluster domain was accepted")
	}
}

// The auth service IS the issuer: with an issuer-env exemption it may hold its
// own host.
func TestIssuerServiceMayHoldItsOwnHost(t *testing.T) {
	root := fixture{
		authConfFile: "issuer-env: HYDRA_PUBLIC_URL\nreason: this service IS the issuer; the same URL is its Hydra public endpoint.\n",
		chartEnv:     "        - name: LEARTECH_AUTH_AUDIENCE\n          value: \"y\"\n        - name: HYDRA_PUBLIC_URL\n          value: \"https://hydra-sp-infra.jx.leartech.com\"\n",
	}.build(t)
	if has(run(t, root), "no-cluster-literal-in-chart") {
		t.Fatal("the issuer service was flagged for holding its own host")
	}
}

// ── rule 7: foreign identity ─────────────────────────────────────────────────

func TestChartWithGSAEmailFails(t *testing.T) {
	root := fixture{files: map[string]string{
		"charts/svc/templates/sa.yaml": "kind: ServiceAccount\nmetadata:\n  annotations:\n    iam.gke.io/gcp-service-account: console-api-gsm-writer@product-first.iam.gserviceaccount.com\n",
	}}.build(t)
	if !has(run(t, root), "no-foreign-identity") {
		t.Fatal("a GSA email belonging to one cluster was accepted")
	}
}

func TestChartWithBareClientUUIDFails(t *testing.T) {
	root := fixture{files: map[string]string{
		"charts/svc/templates/ui-cm.yaml": "kind: ConfigMap\ndata:\n  clientId: 5f0ae1ca-cb7f-49f9-b02c-1d8e444400a2\n",
	}}.build(t)
	if !has(run(t, root), "no-foreign-identity") {
		t.Fatal("a bare client UUID was accepted")
	}
}

func TestChartWithoutForeignIdentityPasses(t *testing.T) {
	root := fixture{}.build(t)
	if has(run(t, root), "no-foreign-identity") {
		t.Fatal("a clean chart was flagged for foreign identity")
	}
}

// ── rule 9: maester scope ────────────────────────────────────────────────────

func TestMaesterUnscopedFails(t *testing.T) {
	root := fixture{files: map[string]string{
		"charts/svc/templates/maester.yaml": "# hydra-maester\nsingleNamespaceMode: false\n",
	}}.build(t)
	if !has(run(t, root), "maester-namespace-scoped") {
		t.Fatal("an unscoped per-world maester was accepted")
	}
}

func TestMaesterScopedPasses(t *testing.T) {
	root := fixture{files: map[string]string{
		"charts/svc/templates/maester.yaml": "# hydra-maester\nsingleNamespaceMode: true\n",
	}}.build(t)
	if has(run(t, root), "maester-namespace-scoped") {
		t.Fatal("a correctly-scoped maester was flagged")
	}
}

// ── rule 8: client identity ──────────────────────────────────────────────────

// An OAuth2Client whose secret gets no CLIENT_ID seed -> maester mints a UUID.
func TestClientWithoutClientIdSeedFails(t *testing.T) {
	root := fixture{files: map[string]string{
		"charts/svc/templates/oauth.yaml": "kind: OAuth2Client\nspec:\n  secretName: svc-oauth\n  audience:\n  - {{ include \"leartech.hydraIssuer\" . }}\n",
	}}.build(t)
	if !has(run(t, root), "client-id-reproducible") {
		t.Fatal("an OAuth2Client with no CLIENT_ID seed was accepted")
	}
}

// The correct seed: a plain Secret carrying BOTH CLIENT_ID and CLIENT_SECRET.
func TestClientWithClientIdSeedPasses(t *testing.T) {
	root := fixture{files: map[string]string{
		"charts/svc/templates/oauth.yaml": "kind: OAuth2Client\nspec:\n  secretName: svc-oauth\n  audience:\n  - {{ include \"leartech.hydraIssuer\" . }}\n",
		"charts/svc/templates/seed.yaml":  "kind: Secret\nmetadata:\n  name: svc-oauth\ndata:\n  CLIENT_ID: eA==\n  CLIENT_SECRET: eA==\n",
	}}.build(t)
	if has(run(t, root), "client-id-reproducible") {
		t.Fatal("a client seeding both CLIENT_ID and CLIENT_SECRET was wrongly flagged")
	}
}

// L1-18: a seed carrying CLIENT_ID but NOT CLIENT_SECRET must FAIL — it blocks a
// cold cluster (maester's parseSecret rejects it before registration).
func TestClientIdOnlySeedFailsColdCluster(t *testing.T) {
	root := fixture{files: map[string]string{
		"charts/svc/templates/oauth.yaml": "kind: OAuth2Client\nspec:\n  secretName: svc-oauth\n  audience:\n  - {{ include \"leartech.hydraIssuer\" . }}\n",
		"charts/svc/templates/seed.yaml":  "kind: Secret\nmetadata:\n  name: svc-oauth\ndata:\n  CLIENT_ID: eA==\n",
	}}.build(t)
	if !has(run(t, root), "client-id-reproducible") {
		t.Fatal("a CLIENT_ID-only seed (no CLIENT_SECRET) was accepted — it breaks a cold cluster")
	}
}

// A non-shared client with an ExternalSecret -> drift risk, must fail.
func TestNonSharedClientExternalSecretFails(t *testing.T) {
	root := fixture{files: map[string]string{
		"charts/svc/templates/oauth.yaml": "kind: OAuth2Client\nspec:\n  secretName: svc-oauth\n  audience:\n  - {{ include \"leartech.hydraIssuer\" . }}\n",
		"charts/svc/templates/es.yaml":    "kind: ExternalSecret\nspec:\n  target:\n    name: svc-oauth\n  data:\n  - secretKey: CLIENT_ID\n",
	}}.build(t)
	rules := run(t, root)
	if !has(rules, "secret-origin") {
		t.Fatal("a non-shared client ExternalSecret was accepted")
	}
}

// A Pattern-B shared client (maestro-internal-services) may have an ExternalSecret.
func TestPatternBSharedClientExternalSecretPasses(t *testing.T) {
	root := fixture{files: map[string]string{
		"charts/svc/templates/oauth.yaml": "kind: OAuth2Client\nspec:\n  secretName: maestro-internal-services\n  audience:\n  - {{ include \"leartech.hydraIssuer\" . }}\n",
		"charts/svc/templates/es.yaml":    "kind: ExternalSecret\nspec:\n  target:\n    name: maestro-internal-services\n  data:\n  - secretKey: CLIENT_ID\n  - secretKey: CLIENT_SECRET\n",
	}}.build(t)
	if has(run(t, root), "secret-origin") {
		t.Fatal("a Pattern-B shared client ExternalSecret was flagged")
	}
}

// A commented example host is documentation, not a rendered value — it cannot
// mint a token, so it must NOT be a finding. The live-value case still fails
// (TestChartWithLiteralIssuerHostFails above).
func TestCommentedIssuerHostDoesNotTrip(t *testing.T) {
	root := fixture{files: map[string]string{
		"charts/svc/templates/oauth.yaml": "kind: OAuth2Client\nspec:\n  # e.g. hydra-sp-infra.jx.leartech.com — filled by GitOps\n  audience:\n  - {{ include \"leartech.hydraIssuer\" . }}\n  secretName: svc-oauth\nstringData:\n  CLIENT_ID: svc\n",
	}}.build(t)
	if has(run(t, root), "no-cluster-literal-in-chart") {
		t.Fatal("a commented example host was wrongly flagged as a literal")
	}
}

// A non-client UUID (the shared all-zero default-tenant constant) is the same
// on every cluster — it must NOT be flagged as a per-cluster client id.
func TestSharedTenantUUIDDoesNotTrip(t *testing.T) {
	root := fixture{files: map[string]string{
		"charts/svc/templates/cm.yaml": "kind: ConfigMap\ndata:\n  defaultTenantID: 00000000-0000-0000-0000-000000000001\n  clientId: svc\n",
	}}.build(t)
	if has(run(t, root), "no-foreign-identity") {
		t.Fatal("the shared all-zero default-tenant constant was wrongly flagged")
	}
}

// ── single-client-owner (unified mechanism) ──────────────────────────────────

// An s2s client in BOTH the provisioning-Job table and a maester CR has two
// owners — the collision that split-brained mcp-internal-services.
func TestClientInBothJobAndCRFails(t *testing.T) {
	root := fixture{files: map[string]string{
		"charts/svc/files/scripts/setup-internal-clients.sh": "INTERNAL_CLIENTS_DEFAULT=(\n  \"mcp-internal-services|leartechapi.internal_services|leartech-plan-api\"\n)\n",
		"charts/svc/templates/oauth-mcp.yaml":                "apiVersion: hydra.ory.sh/v1alpha1\nkind: OAuth2Client\nmetadata:\n  name: mcp-internal-services\nspec:\n  grantTypes: [client_credentials]\n  secretName: mcp-internal-services-oauth\n",
	}}.build(t)
	if !has(run(t, root), "single-client-owner") {
		t.Fatal("a client owned by both the Job and a maester CR was accepted")
	}
}

// An s2s client in the Job table only (no maester CR) is correctly single-owner.
func TestS2SClientInJobOnlyPasses(t *testing.T) {
	root := fixture{files: map[string]string{
		"charts/svc/files/scripts/setup-internal-clients.sh": "INTERNAL_CLIENTS_DEFAULT=(\n  \"mcp-internal-services|leartechapi.internal_services|leartech-plan-api\"\n)\n",
	}}.build(t)
	if has(run(t, root), "single-client-owner") {
		t.Fatal("a Job-only s2s client was wrongly flagged")
	}
}

// A plain-Secret seed for a client the Job owns is a competing writer.
func TestSeedForJobOwnedClientFails(t *testing.T) {
	root := fixture{files: map[string]string{
		"charts/svc/files/scripts/setup-internal-clients.sh": "INTERNAL_CLIENTS_DEFAULT=(\n  \"mcp-internal-services|leartechapi.internal_services|leartech-plan-api\"\n)\n",
		"charts/svc/templates/seed.yaml":                     "kind: Secret\nmetadata:\n  name: mcp-internal-services-oauth\ndata:\n  CLIENT_ID: eA==\n  CLIENT_SECRET: eA==\n",
	}}.build(t)
	if !has(run(t, root), "single-client-owner") {
		t.Fatal("a seed competing with a Job-owned client was accepted")
	}
}

// A NEW s2s OAuth2Client CR in a repo with NO provisioning-Job table is a
// maester-owned s2s client — forbidden. s2s clients are Job-owned.
func TestNewS2SClientWithoutJobTableFails(t *testing.T) {
	root := fixture{files: map[string]string{
		"charts/svc/templates/oauth.yaml": "apiVersion: hydra.ory.sh/v1alpha1\nkind: OAuth2Client\nmetadata:\n  name: widget-internal-services\nspec:\n  grantTypes: [client_credentials]\n  secretName: widget-internal-services-oauth\n",
	}}.build(t)
	if !has(run(t, root), "single-client-owner") {
		t.Fatal("a new s2s OAuth2Client CR with no Job table was accepted")
	}
}

// The same, but the repo declares s2s-clients-external (its Job is elsewhere) —
// allowed.
func TestNewS2SClientExternalJobExempt(t *testing.T) {
	root := fixture{
		authConfFile: "s2s-clients-external: true\n",
		files: map[string]string{
			"charts/svc/templates/oauth.yaml": "apiVersion: hydra.ory.sh/v1alpha1\nkind: OAuth2Client\nmetadata:\n  name: widget-internal-services\nspec:\n  grantTypes: [client_credentials]\n  secretName: widget-internal-services-oauth\n",
		},
	}.build(t)
	if has(run(t, root), "single-client-owner") {
		t.Fatal("an s2s CR with s2s-clients-external declared was wrongly flagged")
	}
}

// ── the scope vocabulary ───────────────────────────────────────────────────

// A capability scope named in code is invisible to every chart-shaped gate: a chart can grant one
// nothing asks for, or code can name one no chart grants. Measured on leartech-ba-service's compiled
// request list, where the auth chart granted leartechapi:subscriptions:read and the CLI never asked.
//
// proven-by: TestScopeConstantWithoutDeclarationFails
func TestScopeConstantWithoutDeclarationFails(t *testing.T) {
	root := fixture{files: map[string]string{}}.build(t)
	write(t, filepath.Join(root, "internal/clusters/config.go"), `package clusters

const ScopeKeysRead = "leartechapi:gateway:keys_read"

func DefaultScopes() []string { return []string{ScopeKeysRead} }
`)

	if got := rulesOf(run(t, root)); !got["scope-vocabulary-declared"] {
		t.Fatalf("a repo naming a capability scope in code passed; rules=%v", got)
	}
}

// The control: the same repo, with the vocabulary declared and a reason per scope, passes. So the rule
// is a declaration requirement and not a blanket objection to scopes in code.
//
// proven-by: TestDeclaredScopeConstantsPass
func TestDeclaredScopeConstantsPass(t *testing.T) {
	root := fixture{files: map[string]string{}}.build(t)
	write(t, filepath.Join(root, "internal/clusters/config.go"), `package clusters

const ScopeKeysRead = "leartechapi:gateway:keys_read"
`)
	write(t, filepath.Join(root, ".scoperequests"),
		"leartechapi:gateway:keys_read|the CLI's `keys list` calls the gateway's list-keys route\n")

	if got := rulesOf(run(t, root)); got["scope-vocabulary-declared"] {
		t.Fatalf("a declared scope was still a finding; rules=%v", got)
	}
}

// A reasonless declaration is refused: a scope whose reason is absent is a scope nobody thought about,
// which is the state the rule exists to prevent.
//
// proven-by: TestScopeDeclarationNeedsAReason
func TestScopeDeclarationNeedsAReason(t *testing.T) {
	root := fixture{files: map[string]string{}}.build(t)
	write(t, filepath.Join(root, "internal/clusters/config.go"), `package clusters

const ScopeKeysRead = "leartechapi:gateway:keys_read"
`)
	write(t, filepath.Join(root, ".scoperequests"), "leartechapi:gateway:keys_read\n")

	if got := rulesOf(run(t, root)); !got["scope-vocabulary-declared"] {
		t.Fatalf("a reasonless scope declaration passed; rules=%v", got)
	}
}

// rulesOf turns the fired rules into a set, so each test names the rule it is about and cannot pass on
// another rule's objection.
func rulesOf(rules []string) map[string]bool {
	out := map[string]bool{}
	for _, r := range rules {
		out[r] = true
	}
	return out
}

// ── a chart env the code never reads ───────────────────────────────────────

// THE DEFECT THIS RULE EXISTS FOR. leartech-artifact-api rendered
// LEARTECH_AUTH_EXTRA_ACCEPTED_AUDIENCES, documented it in values.yaml, set it per-cluster in the
// umbrella — and no code read it, and the repo had no multi-audience middleware. Two sessions were
// spent on the wrong layer, because the chart said the audience was accepted and the runtime said 401.
//
// proven-by: TestChartEnvNotReadInCodeFails
func TestChartEnvNotReadInCodeFails(t *testing.T) {
	root := fixture{
		files: map[string]string{},
		chartEnv: "        - name: LEARTECH_AUTH_ISSUER\n          value: \"x\"\n" +
			"        - name: LEARTECH_AUTH_AUDIENCE\n          value: \"y\"\n" +
			"        - name: LEARTECH_AUTH_EXTRA_ACCEPTED_AUDIENCES\n          value: \"z\"\n",
	}.build(t)

	if got := rulesOf(run(t, root)); !got["chart-env-is-read"] {
		t.Fatalf("a chart env nothing reads passed; rules=%v", got)
	}
}

// The control that matters: the SAME chart, with the variable read through the envconfig tag the
// estate actually uses, passes. So the rule is about whether the code consults the value, not about
// the variable's name.
//
// proven-by: TestChartEnvReadByStructTagPasses
func TestChartEnvReadByStructTagPasses(t *testing.T) {
	root := fixture{
		files: map[string]string{
			"internal/config/config.go": `package config

type Auth struct {
	Extra []string ` + "`" + `env:"LEARTECH_AUTH_EXTRA_ACCEPTED_AUDIENCES"` + "`" + `
	Aud   string   ` + "`" + `env:"LEARTECH_AUTH_AUDIENCE"` + "`" + `
	Iss   string   ` + "`" + `env:"LEARTECH_AUTH_ISSUER"` + "`" + `
}
`,
		},
		chartEnv: "        - name: LEARTECH_AUTH_ISSUER\n          value: \"x\"\n" +
			"        - name: LEARTECH_AUTH_AUDIENCE\n          value: \"y\"\n" +
			"        - name: LEARTECH_AUTH_EXTRA_ACCEPTED_AUDIENCES\n          value: \"z\"\n",
	}.build(t)

	if got := rulesOf(run(t, root)); got["chart-env-is-read"] {
		t.Fatalf("a variable read through an env tag was still flagged; rules=%v", got)
	}
}

// The other way the estate reads env: os.Getenv with a literal. Both must count, or the rule punishes
// a style choice rather than a defect.
//
// proven-by: TestChartEnvReadByGetenvPasses
func TestChartEnvReadByGetenvPasses(t *testing.T) {
	root := fixture{
		files: map[string]string{
			"internal/config/config.go": `package config

import "os"

func Issuer() string { return os.Getenv("LEARTECH_AUTH_ISSUER") }
func Aud() string    { return os.Getenv("LEARTECH_AUTH_AUDIENCE") }
func Extra() string  { return os.Getenv("LEARTECH_AUTH_EXTRA_ACCEPTED_AUDIENCES") }
`,
		},
		chartEnv: "        - name: LEARTECH_AUTH_ISSUER\n          value: \"x\"\n" +
			"        - name: LEARTECH_AUTH_AUDIENCE\n          value: \"y\"\n" +
			"        - name: LEARTECH_AUTH_EXTRA_ACCEPTED_AUDIENCES\n          value: \"z\"\n",
	}.build(t)

	if got := rulesOf(run(t, root)); got["chart-env-is-read"] {
		t.Fatalf("a variable read through os.Getenv was still flagged; rules=%v", got)
	}
}

// A test-file "reader" is not a reader: a test asserting the value is honoured proves the variable
// exists, not that the service consults it. That distinction is the whole rule.
func TestChartEnvReadOnlyInATestIsStillDead(t *testing.T) {
	root := fixture{
		files: map[string]string{
			"internal/config/config_test.go": `package config

import "os"

func readExtra() string { return os.Getenv("LEARTECH_AUTH_EXTRA_ACCEPTED_AUDIENCES") }
`,
		},
		chartEnv: "        - name: LEARTECH_AUTH_ISSUER\n          value: \"x\"\n" +
			"        - name: LEARTECH_AUTH_AUDIENCE\n          value: \"y\"\n" +
			"        - name: LEARTECH_AUTH_EXTRA_ACCEPTED_AUDIENCES\n          value: \"z\"\n",
	}.build(t)

	if got := rulesOf(run(t, root)); !got["chart-env-is-read"] {
		t.Fatalf("a test-only reader satisfied the rule; rules=%v", got)
	}
}

// Scoped to the auth prefix on purpose: a blanket "every rendered env must be read" would fire on
// variables a sidecar or the kubelet consumes, and a rule that noisy gets waived everywhere.
//
// proven-by: TestChartEnvOutsideAuthPrefixIsNotChecked
func TestChartEnvOutsideAuthPrefixIsNotChecked(t *testing.T) {
	root := fixture{
		files: map[string]string{},
		chartEnv: "        - name: LEARTECH_AUTH_ISSUER\n          value: \"x\"\n" +
			"        - name: LEARTECH_AUTH_AUDIENCE\n          value: \"y\"\n" +
			"        - name: SOME_SIDECAR_SETTING\n          value: \"z\"\n",
	}.build(t)

	if got := rulesOf(run(t, root)); got["chart-env-is-read"] {
		t.Fatalf("a non-auth variable was checked; rules=%v", got)
	}
}

// An exemption without a reason is a silent bypass, so it is refused — the same posture
// `.authprofile` and every other declaration in this estate takes.
func TestChartEnvReadByNeedsAReason(t *testing.T) {
	root := fixture{
		files: map[string]string{},
		chartEnv: "        - name: LEARTECH_AUTH_ISSUER\n          value: \"x\"\n" +
			"        - name: LEARTECH_AUTH_AUDIENCE\n          value: \"y\"\n" +
			"        - name: LEARTECH_AUTH_EXTRA_ACCEPTED_AUDIENCES\n          value: \"z\"\n",
		authConfFile: "env-read-by: LEARTECH_AUTH_EXTRA_ACCEPTED_AUDIENCES\n",
	}.build(t)

	got := rulesOf(run(t, root))
	if !got["exemption"] {
		t.Fatalf("a reasonless env-read-by was accepted; rules=%v", got)
	}
}
