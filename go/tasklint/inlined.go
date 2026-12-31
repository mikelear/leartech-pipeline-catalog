package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// THE end2end TASK RUNS THE PACK THROUGH leartech-testing, NOT A COPY OF THE RUNNER.
//
// This check used to assert that a heredoc inlined into tasks/end2end/pullrequest.yaml
// equalled end2end-runner/run.sh. Both halves of that are gone: the pack is executed by
// `qa-pack` in the leartech-testing image (leartech-dockerfiles), and the observer's
// dispatched Job calls the same entrypoint — one execution for preview and staging
// instead of two copies kept equal by a test.
//
// What still has to be true, and is what this checks now:
//
//  1. the end2end-run step runs `qa-pack run --pack end2end --url <url>` — the target URL
//     is an ARGUMENT because a PR preview's URL is known only to the thing that created
//     the preview, never derived by the image;
//  2. its image is leartech-testing, the image that carries qa-pack (a step pointed at an
//     image without the binary would fail at run time in every consumer's PR);
//  3. the inlined LEARTECH_RUNNER heredoc is GONE. If it comes back, the pack is being
//     executed twice again and the drift this check existed for returns.
//
// proven-by: TestTaskRunsThePackThroughQAPack
func runInlined(dir string) int {
	fmt.Println("=== the end2end task runs the pack through qa-pack (no inlined runner) ===")

	taskPath := filepath.Join(dir, "tasks/end2end/pullrequest.yaml")
	raw, err := os.ReadFile(taskPath) // #nosec G304 -- the operator names the tree
	if err != nil {
		note("%s: %v", taskPath, err)
		return 1
	}
	body := string(raw)

	if strings.Contains(body, "<<'LEARTECH_RUNNER'") {
		note("the LEARTECH_RUNNER heredoc is back in %s: the end2end pack is being executed "+
			"by an inlined copy of the runner again, when qa-pack in leartech-testing is "+
			"the one execution for preview and staging", taskPath)
		return 1
	}

	step, ok := stepNamed(body, "end2end-run")
	if !ok {
		note("no step named end2end-run in %s: this check would pass on nothing", taskPath)
		return 1
	}

	if !strings.Contains(step, "qa-pack run --pack end2end --url") {
		note("the end2end-run step does not run `qa-pack run --pack end2end --url <url>`.\n" +
			"       The pack is executed by qa-pack in leartech-testing; the URL is passed in\n" +
			"       because only the thing that created the preview knows it.")
		return 1
	}

	if !strings.Contains(step, "/leartech-testing:") {
		note("the end2end-run step does not run in the leartech-testing image — the image that\n" +
			"       carries qa-pack, e2erun and Playwright.")
		return 1
	}

	fmt.Println("  ok   end2end-run runs qa-pack in leartech-testing, and there is no inlined runner")
	return 0
}

// stepNamed returns the YAML text of one step of the task (from `- image:` down to the
// next step's `- image:`), or ok=false when no step carries that name.
func stepNamed(task, name string) (string, bool) {
	marker := "name: " + name + "\n"
	i := strings.Index(task, marker)
	if i < 0 {
		return "", false
	}
	// back to the beginning of the step (the "- image:" line above the name)
	start := strings.LastIndex(task[:i], "- image:")
	if start < 0 {
		start = i
	}
	// forward to the next step
	rest := task[i:]
	next := strings.Index(rest, "\n        - image:")
	if next < 0 {
		return task[start:], true
	}
	return task[start : i+next], true
}
