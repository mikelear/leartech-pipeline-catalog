package main

import (
	"os"
	"path/filepath"
	"testing"
)

// Every rule here is a shape this estate has shipped, and each test asserts the RULE
// that fires — not the message, which is allowed to improve. The control violates nothing
// and must report nothing: a check that fires on everything is indistinguishable from one
// that works.
func write(t *testing.T, dir, name, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// good builds a minimal, correct template: two scripts, both listed, no feature steps.
func good(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	write(t, dir, "bootstrap/crds.sh", "#!/usr/bin/env bash\nexit 0\n")
	write(t, dir, "bootstrap/worlds.sh", "#!/usr/bin/env bash\nexit 0\n")
	write(t, dir, "bootstrap/run-all.sh", `#!/usr/bin/env bash
STEPS=(
  "crds:crds.sh:-:the CRDs Argo cannot apply in one pass"
  "worlds:worlds.sh:-:wait for the worlds derive-secrets read"
)
`)
	return dir
}

func rules(fs []finding) map[string]bool {
	out := map[string]bool{}
	for _, f := range fs {
		out[f.Rule] = true
	}
	return out
}

func run(t *testing.T, dir string) map[string]bool {
	t.Helper()
	runner, err := os.ReadFile(filepath.Join(dir, "bootstrap", "run-all.sh"))
	if err != nil {
		t.Fatal(err)
	}
	ns, nerr := os.ReadFile(filepath.Join(dir, "bootstrap", "NOT-STEPS.yaml"))
	return rules(check(filepath.Join(dir, "bootstrap"), string(runner), string(ns), nerr == nil))
}

// proven-by: TestTheControlPasses
func TestTheControlPasses(t *testing.T) {
	if fs := run(t, good(t)); len(fs) != 0 {
		t.Fatalf("the control reported %v; a check that fires on a correct template is noise", fs)
	}
}

// A feature step is `id:script:feature:why`; the `-` field is a base step. A line in the
// old three-field shape is not read as a step, and the script it named becomes an orphan —
// which is how a template that half-migrated would look.
//
// proven-by: TestThreeFieldEntryIsRefused
func TestThreeFieldEntryIsRefused(t *testing.T) {
	dir := good(t)
	write(t, dir, "bootstrap/run-all.sh", `STEPS=(
  "crds:crds.sh:the CRDs Argo cannot apply in one pass"
  "worlds:worlds.sh:-:wait for the worlds derive-secrets read"
)
`)
	if got := run(t, dir); !got["R2"] && !got["R3"] {
		t.Fatalf("a three-field entry reported %v, want R2 (shape) or R3 (orphan)", got)
	}
}

// proven-by: TestAScriptNobodyRunsIsRefused
func TestAScriptNobodyRunsIsRefused(t *testing.T) {
	dir := good(t)
	write(t, dir, "bootstrap/orphan-step.sh", "#!/usr/bin/env bash\nexit 0\n")
	if got := run(t, dir); !got["R3"] {
		t.Fatalf("an unwired script reported %v, want R3", got)
	}
}

// proven-by: TestAStaleExemptionIsRefused
func TestAStaleExemptionIsRefused(t *testing.T) {
	dir := good(t)
	write(t, dir, "bootstrap/NOT-STEPS.yaml", `- script: gone.sh
  status: manual
  why: x
  run_by: y
  consequence: z
`)
	if got := run(t, dir); !got["R4"] {
		t.Fatalf("a declared non-step that does not exist reported %v, want R4", got)
	}
}

// proven-by: TestAShouldRunGapIsRefused
func TestAShouldRunGapIsRefused(t *testing.T) {
	dir := good(t)
	write(t, dir, "bootstrap/extra.sh", "#!/usr/bin/env bash\nexit 0\n")
	write(t, dir, "bootstrap/NOT-STEPS.yaml", `- script: extra.sh
  status: should-run
  why: it is not wired yet
`)
	if got := run(t, dir); !got["R5"] {
		t.Fatalf("a should-run gap reported %v, want R5", got)
	}
}

// proven-by: TestAManualExemptionNeedsItsWhy
func TestAManualExemptionNeedsItsWhy(t *testing.T) {
	dir := good(t)
	write(t, dir, "bootstrap/extra.sh", "#!/usr/bin/env bash\nexit 0\n")
	write(t, dir, "bootstrap/NOT-STEPS.yaml", `- script: extra.sh
  status: manual
  why: run by hand once
`)
	if got := run(t, dir); !got["R6"] {
		t.Fatalf("a manual exemption without run_by/consequence reported %v, want R6", got)
	}
}

// proven-by: TestADuplicatedStepIsRefused
func TestADuplicatedStepIsRefused(t *testing.T) {
	dir := good(t)
	write(t, dir, "bootstrap/run-all.sh", `STEPS=(
  "crds:crds.sh:-:the CRDs Argo cannot apply in one pass"
  "crds:crds.sh:-:again"
  "worlds:worlds.sh:-:wait for the worlds derive-secrets read"
)
`)
	if got := run(t, dir); !got["R7"] {
		t.Fatalf("a duplicated id reported %v, want R7", got)
	}
}

// proven-by: TestAStepWhoseScriptIsMissingIsRefused
func TestAStepWhoseScriptIsMissingIsRefused(t *testing.T) {
	dir := good(t)
	write(t, dir, "bootstrap/run-all.sh", `STEPS=(
  "crds:crds.sh:-:the CRDs Argo cannot apply in one pass"
  "worlds:worlds.sh:-:wait for the worlds derive-secrets read"
  "ghost:ghost.sh:-:a step with no script"
)
`)
	if got := run(t, dir); !got["R8"] {
		t.Fatalf("a step whose script is missing reported %v, want R8", got)
	}
}

// proven-by: TestAStepWithNoWhyIsRefused
func TestAStepWithNoWhyIsRefused(t *testing.T) {
	dir := good(t)
	write(t, dir, "bootstrap/run-all.sh", `STEPS=(
  "crds:crds.sh:-:"
  "worlds:worlds.sh:-:wait for the worlds derive-secrets read"
)
`)
	if got := run(t, dir); !got["R10"] {
		t.Fatalf("an entry with no why reported %v, want R10", got)
	}
}

// A feature step is read and its code is checked: it is the same catalogue code
// billing-api and subscription-api store.
//
// proven-by: TestAFeatureStepIsAccepted
func TestAFeatureStepIsAccepted(t *testing.T) {
	dir := good(t)
	write(t, dir, "bootstrap/blockchain-pool.sh", "#!/usr/bin/env bash\nexit 0\n")
	write(t, dir, "bootstrap/run-all.sh", `STEPS=(
  "crds:crds.sh:-:the CRDs Argo cannot apply in one pass"
  "blockchain-pool:blockchain-pool.sh:blockchain:the chain node pool the TF created"
  "worlds:worlds.sh:-:wait for the worlds derive-secrets read"
)
`)
	if got := run(t, dir); len(got) != 0 {
		t.Fatalf("a valid feature step reported %v", got)
	}
}
