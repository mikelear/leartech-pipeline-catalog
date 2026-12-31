package main

import (
	"os"
	"path/filepath"
	"testing"
)

// A task whose end2end-run step runs the pack through qa-pack, in the image that carries
// it. This is the shape the real task has: the URL is an ARGUMENT, because a PR preview's
// URL is known only to the thing that created the preview.
const qaPackTask = `apiVersion: tekton.dev/v1beta1
kind: PipelineRun
spec:
  pipelineSpec:
    tasks:
    - name: t
      taskSpec:
        steps:
        - image: us-central1-docker.pkg.dev/product-first/oci/leartech-testing:0.56.16
          name: end2end-run
          script: |
            #!/bin/bash
            set -eo pipefail
            qa-pack run --pack end2end --url "${PREVIEW_URL}" || SCRIPT_EXIT=$?
        - image: ghcr.io/mikelear/leartech-checkers:0.66.78
          name: end2end-report
          script: |
            #!/bin/bash
            echo report
`

func writeTaskFixture(t *testing.T, task string) string {
	t.Helper()
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "tasks/end2end"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "tasks/end2end/pullrequest.yaml"), []byte(task), 0o600); err != nil {
		t.Fatal(err)
	}
	return root
}

// The end2end task runs the pack through qa-pack in leartech-testing, and carries no
// inlined copy of the runner: one execution for preview and staging.
//
// proven-by: TestTaskRunsThePackThroughQAPack
func TestTaskRunsThePackThroughQAPack(t *testing.T) {
	if code := runInlined(writeTaskFixture(t, qaPackTask)); code != 0 {
		t.Fatal("a task that runs qa-pack in leartech-testing was rejected")
	}
}

// An inlined LEARTECH_RUNNER heredoc coming back is a FAILURE — that is the second
// execution this change removed, and the drift it caused.
//
// proven-by: TestInlinedRunnerComingBackIsRejected
func TestInlinedRunnerComingBackIsRejected(t *testing.T) {
	task := qaPackTask + "            cat > /workspace/run.sh <<'LEARTECH_RUNNER'\n            echo\n            LEARTECH_RUNNER\n"
	if code := runInlined(writeTaskFixture(t, task)); code == 0 {
		t.Fatal("an inlined runner passed; the pack would be executed twice again")
	}
}

// A step that runs the pack WITHOUT the URL as an argument is refused: the image may not
// derive a target, and a preview URL is the preview creator's fact.
//
// proven-by: TestQAPackWithoutTheURLIsRejected
func TestQAPackWithoutTheURLIsRejected(t *testing.T) {
	task := replaceText(qaPackTask, `qa-pack run --pack end2end --url "${PREVIEW_URL}"`, `qa-pack run --pack end2end`)
	if code := runInlined(writeTaskFixture(t, task)); code == 0 {
		t.Fatal("qa-pack without --url passed; nothing would tell the pack what to test")
	}
}

// The run step must be in the image that CARRIES qa-pack. A step in some other image
// fails at run time in every consumer's PR — with `qa-pack: not found`, ten minutes in.
//
// proven-by: TestQAPackStepMustUseTheTestingImage
func TestQAPackStepMustUseTheTestingImage(t *testing.T) {
	task := replaceText(qaPackTask, "/leartech-testing:0.56.16", "/leartech-checkers:0.66.78")
	if code := runInlined(writeTaskFixture(t, task)); code == 0 {
		t.Fatal("a qa-pack step in an image without qa-pack passed")
	}
}

// No end2end-run step at all is a failure, not a pass: a check that finds nothing and
// reports ok is the "0 checked, ok" defect.
//
// proven-by: TestNoEnd2EndRunStepIsRejected
func TestNoEnd2EndRunStepIsRejected(t *testing.T) {
	if code := runInlined(writeTaskFixture(t, "spec: {}\n")); code == 0 {
		t.Fatal("a task with no end2end-run step passed")
	}
}

func replaceText(s, old, new string) string {
	out := ""
	for {
		i := indexOf(s, old)
		if i < 0 {
			return out + s
		}
		out += s[:i] + new
		s = s[i+len(old):]
	}
}

func indexOf(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}
