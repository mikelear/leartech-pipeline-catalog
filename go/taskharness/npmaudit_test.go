package taskharness

// PRODUCTION DEPENDENCIES GATE; DEVELOPMENT ONES ARE REPORTED.
//
// `npm audit` reads the whole tree, so a CRITICAL in a build tool reddened PRs whose
// shipped bundle contained nothing of the kind. Measured on leartech-sp-web: origin/main
// itself fails `npm audit --audit-level=critical` on cross-spawn (dev, via @angular/cli)
// and tar (dev), while `npm audit --omit=dev` on the same commit reports ZERO
// vulnerabilities. A gate that is red on main teaches people to skip it, and it says
// nothing about what a customer receives.
//
// These tests run the task's own scripts, so the split cannot be undone by a later edit
// that looks harmless.

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const npmAuditTask = "../../tasks/npm-audit/pullrequest.yaml"

// npmFake answers `npm audit` according to which tree is being audited, and appends its
// argv to $NPM_FAKE_LOG so the test asserts on the FLAGS rather than on the wording.
//
// The log path travels through an env var rather than through the harness's PATH: the
// harness prepends its own bin directory, and an env entry named PATH would replace it
// and run the developer's real npm — which is how the first version of this test read an
// empty argv.
func npmFake(prodCode, fullCode int) Fake {
	body := `#!/bin/sh
echo "$*" >> "$NPM_FAKE_LOG"
case " $* " in
  *" --omit=dev "*) exit ` + code(prodCode) + ` ;;
esac
exit ` + code(fullCode) + `
`
	return Fake{Name: "npm", Body: body}
}

// prpostFake records the argv of the single posting site.
func prpostFake() Fake {
	return Fake{Name: "prpost", Body: `#!/bin/sh
echo "$*" >> "$PRPOST_FAKE_LOG"
exit 0
`}
}

func code(n int) string {
	if n == 0 {
		return "0"
	}
	return "1"
}

// THE GATE READS THE PRODUCTION TREE. A production finding must fail the step, and the
// audit it failed on must have been `--omit=dev`.
//
// proven-by: TestAProductionFindingFailsTheStep
func TestAProductionFindingFailsTheStep(t *testing.T) {
	step := LoadStep(t, npmAuditTask, "npm-audit")
	rcDir := t.TempDir()
	log := filepath.Join(t.TempDir(), "argv.log")

	res := step.Run(t, map[string]string{
		"NPM_AUDIT_RC_DIR": rcDir,
		"NPM_FAKE_LOG":     log,
	}, npmFake(1, 0))

	if res.ExitCode == 0 {
		t.Fatalf("a production finding passed the step. Log:\n%s", res.Combined())
	}
	argv, _ := os.ReadFile(log)
	if !strings.Contains(string(argv), "--omit=dev") {
		t.Fatalf("the step never ran `npm audit --omit=dev`, so what it gates is the "+
			"whole tree including build tools. argv: %q", string(argv))
	}
	rc, err := os.ReadFile(filepath.Join(rcDir, ".npm-audit.rc"))
	if err != nil {
		t.Fatalf("the step did not record its verdict for the report step: %v", err)
	}
	if strings.TrimSpace(string(rc)) != "1" {
		t.Fatalf("recorded verdict %q, want 1", strings.TrimSpace(string(rc)))
	}
}

// THE POINT OF THE CHANGE: a dev-only finding must NOT fail the step, and must still be
// recorded so the report step can name it.
//
// proven-by: TestADevOnlyFindingDoesNotFailTheStep
func TestADevOnlyFindingDoesNotFailTheStep(t *testing.T) {
	step := LoadStep(t, npmAuditTask, "npm-audit")
	rcDir := t.TempDir()

	res := step.Run(t, map[string]string{
		"NPM_AUDIT_RC_DIR": rcDir,
		"NPM_FAKE_LOG":     filepath.Join(t.TempDir(), "argv.log"),
	}, npmFake(0, 1))

	if res.ExitCode != 0 {
		t.Fatalf("a DEV-only finding failed the step, which is the defect this split "+
			"removes: the shipped tree is clean. Log:\n%s", res.Combined())
	}
	dev, err := os.ReadFile(filepath.Join(rcDir, ".npm-audit.dev.rc"))
	if err != nil {
		t.Fatalf("the step did not record the development verdict, so the finding is "+
			"silently dropped: %v", err)
	}
	if strings.TrimSpace(string(dev)) != "1" {
		t.Fatalf("development verdict %q, want 1 — a finding nobody records is a finding "+
			"nobody fixes", strings.TrimSpace(string(dev)))
	}
}

// A CLEAN TREE STILL PASSES, with both verdicts zero. Guards against a split that gates
// on the dev tree by accident when nothing is wrong.
//
// proven-by: TestACleanTreePasses
func TestACleanTreePasses(t *testing.T) {
	step := LoadStep(t, npmAuditTask, "npm-audit")
	rcDir := t.TempDir()

	res := step.Run(t, map[string]string{
		"NPM_AUDIT_RC_DIR": rcDir,
		"NPM_FAKE_LOG":     filepath.Join(t.TempDir(), "argv.log"),
	}, npmFake(0, 0))

	if res.ExitCode != 0 {
		t.Fatalf("a clean tree failed the step:\n%s", res.Combined())
	}
	for _, f := range []string{".npm-audit.rc", ".npm-audit.dev.rc"} {
		b, err := os.ReadFile(filepath.Join(rcDir, f))
		if err != nil || strings.TrimSpace(string(b)) != "0" {
			t.Fatalf("%s = %q (%v), want 0", f, strings.TrimSpace(string(b)), err)
		}
	}
}

// END TO END THROUGH BOTH STEPS: the audit's verdict becomes the posted outcome, and the
// comment names which tree was judging. This is the pairing that failed twice on the
// estate — a verdict in one step that the reporting step did not read.
//
// proven-by: TestThePostedOutcomeFollowsTheProductionVerdict
func TestThePostedOutcomeFollowsTheProductionVerdict(t *testing.T) {
	cases := []struct {
		name    string
		prod    int
		full    int
		outcome string
		body    string
	}{
		{"production clean, development dirty", 0, 1, "success", "production **clean**, development **dirty**"},
		{"production dirty", 1, 0, "failure", "production **dirty**"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rcDir := t.TempDir()
			argvLog := filepath.Join(t.TempDir(), "prpost.log")
			env := map[string]string{
				"NPM_AUDIT_RC_DIR": rcDir,
				"NPM_FAKE_LOG":     filepath.Join(t.TempDir(), "npm.log"),
				"PRPOST_FAKE_LOG":  argvLog,
			}

			audit := LoadStep(t, npmAuditTask, "npm-audit")
			audit.Run(t, env, npmFake(c.prod, c.full))

			report := LoadStep(t, npmAuditTask, "report")
			res := report.Run(t, env, prpostFake())
			if c.outcome == "success" && res.ExitCode != 0 {
				t.Fatalf("the report failed a clean production tree:\n%s", res.Combined())
			}

			argv, err := os.ReadFile(argvLog)
			if err != nil {
				t.Fatalf("the report posted nothing: %v", err)
			}
			got := string(argv)
			if !strings.Contains(got, "-outcome "+c.outcome) {
				t.Fatalf("posted outcome is not %q; argv: %s", c.outcome, got)
			}
			body, err := os.ReadFile("/tmp/body.md")
			if err != nil {
				t.Fatalf("no body was composed: %v", err)
			}
			if !strings.Contains(string(body), c.body) {
				t.Fatalf("the body does not say %q — the reader cannot tell which tree was "+
					"judged. body:\n%s", c.body, string(body))
			}
		})
	}
}

// ONE POSTING SITE, and it must carry a body. prpost's sticky key is tool+cluster, so a
// second call under the same -tool overwrites the first; the catalog's dual-payload check
// fails a post with no -body-file, because the comment then looks complete and is not.
//
// proven-by: TestTheReportPostsOnceWithAFullPayload
func TestTheReportPostsOnceWithAFullPayload(t *testing.T) {
	report := LoadStep(t, npmAuditTask, "report").Script

	if n := strings.Count(report, "prpost "); n != 1 {
		t.Fatalf("the report step posts %d times; the sticky key is tool+cluster, so the "+
			"last one wins and the comment reports one tree's verdict for both", n)
	}
	for _, want := range []string{"-body-file /tmp/body.md", "-failures-file", "-outcome \"$outcome\""} {
		if !strings.Contains(report, want) {
			t.Fatalf("the single post is missing %q", want)
		}
	}
	if strings.Contains(report, "printf '### :warning:") {
		t.Fatal("a second prose body is back; that is the shell-composed message the " +
			"ratchet counts")
	}
}
