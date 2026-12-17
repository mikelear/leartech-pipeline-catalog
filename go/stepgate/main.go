// stepgate — the cluster build's STEP SET, as a fact: the runner, the scripts, and the
// catalogue features a step is gated on.
//
// WHY IT IS GO AND NOT A PYTHON SCRIPT. The check began as `scripts/check-steps.py` in the
// cluster template. Every rule below was added to it after a real build broke, and a script
// with nine rules and no tests is a script whose own bugs look like findings. The estate's
// other checkers (chartstd, argohooks, triggersync, jobreaping) are Go with fixtures and a
// control per rule; this is the same shape for the build's step list — so a rule is proven
// by making it fail, and the checker itself is tested in the PR that changes it.
//
// WHAT IT READS (local files only; no cluster, no network, no git):
//
//	bootstrap/run-all.sh       the STEPS array: "id:script:feature:why"
//	bootstrap/NOT-STEPS.yaml   the declared non-steps (status manual|should-run)
//	bootstrap/<id>.sh|.py      the scripts themselves
//
// THE FOUR LISTS THAT DESCRIBE ONE PIPELINE, and which half of the contract each gate owns:
//
//	run-all.sh        <-> pipeline.yaml   plan check-runner        (leartech-cluster-api)
//	run-all.sh        <-> phases.ts       npm run check:phases     (leartech-billing-web)
//	bootstrap/*       <-> run-all.sh      THIS TOOL                 (this repo)
//
// Measured: `95-customer-forge-gitops.sh` and `96-register-forge.sh` were added to the
// directory and to none of the lists, so four clusters came up `ready` with a forge that
// could not authenticate.
package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// step is one entry of the runner's STEPS array.
type step struct {
	ID      string
	Script  string
	Feature string // "" for a base step (the `-` field)
	Why     string
}

// notStep is one entry of bootstrap/NOT-STEPS.yaml.
type notStep struct {
	Script      string
	Status      string
	Why         string
	RunBy       string
	Consequence string
}

type finding struct{ Where, Rule, Detail string }

func (f finding) String() string { return f.Rule + " " + f.Where + ": " + f.Detail }

var (
	// A STEP IS A NAMED SCRIPT, not a numbered one: the number never carried the order (the
	// graph does), it could run out, and inserting a step forced a number into a section it
	// did not belong to.
	stepFile = regexp.MustCompile(`^([a-z][a-z0-9-]*)\.(sh|py)$`)
	// "id:script:feature:why". The feature is `-` for a base step, a catalogue code for a
	// gated one — BEFORE the why, because the why is free text and several entries contain
	// a colon.
	entry = regexp.MustCompile(`^\s*"([a-z][a-z0-9-]*):([^:]+):(-|[a-z][a-z0-9-]*):(.*)"\s*$`)
	slug  = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)
)

// notStepNames are the names every runner has and no step is: the runner itself, and the
// database probe helper.
var notStepNames = map[string]bool{"run-all.sh": true, "probe-db.sh": true}

// parseRunner reads the STEPS array out of run-all.sh.
func parseRunner(text string) ([]step, []finding) {
	var fs []finding
	i := strings.Index(text, "STEPS=(")
	if i < 0 {
		return nil, []finding{{"run-all.sh", "R1", "no `STEPS=(` array — the order this tool compares is not there"}}
	}
	rest := text[i+len("STEPS=("):]
	j := strings.Index(rest, "\n)")
	if j < 0 {
		return nil, []finding{{"run-all.sh", "R1", "`STEPS=(` is never closed with `)` at the start of a line"}}
	}
	var out []step
	for _, line := range strings.Split(rest[:j], "\n") {
		s := strings.TrimSpace(line)
		if s == "" || strings.HasPrefix(s, "#") {
			continue
		}
		m := entry.FindStringSubmatch(line)
		if m == nil {
			fs = append(fs, finding{"run-all.sh", "R2", `this line is not "id:script:feature:why": ` + s})
			continue
		}
		feat := m[3]
		if feat == "-" {
			feat = ""
		}
		out = append(out, step{ID: m[1], Script: strings.TrimSpace(m[2]), Feature: feat, Why: strings.TrimSpace(m[4])})
	}
	if len(out) == 0 {
		fs = append(fs, finding{"run-all.sh", "R1", "the STEPS array is empty — the comparison would pass vacuously"})
	}
	return out, fs
}

// parseNotSteps reads bootstrap/NOT-STEPS.yaml. A deliberately small reader — two keys per
// entry and a folded block — so the tool has no YAML dependency of its own.
func parseNotSteps(text string) []notStep {
	var out []notStep
	var cur *notStep
	lines := strings.Split(text, "\n")
	for i, raw := range lines {
		l := strings.TrimSpace(raw)
		if l == "" || strings.HasPrefix(l, "#") {
			continue
		}
		if m := regexp.MustCompile(`^\s*-\s+script:\s*(\S+)\s*$`).FindStringSubmatch(raw); m != nil {
			out = append(out, notStep{Script: m[1]})
			cur = &out[len(out)-1]
			continue
		}
		m := regexp.MustCompile(`^\s+(status|why|run_by|consequence):\s*(.*)$`).FindStringSubmatch(raw)
		if m == nil || cur == nil {
			continue
		}
		val := strings.TrimSpace(m[2])
		if val == ">" || val == ">-" || val == "|" || val == "|-" || val == "" {
			// a folded block: the indented lines that follow, until the next key
			var parts []string
			for k := i + 1; k < len(lines); k++ {
				if strings.TrimSpace(lines[k]) == "" {
					continue
				}
				if regexp.MustCompile(`^\s+\w+:`).MatchString(lines[k]) || strings.HasPrefix(strings.TrimSpace(lines[k]), "- ") {
					break
				}
				parts = append(parts, strings.TrimSpace(lines[k]))
			}
			val = strings.Join(parts, " ")
		}
		switch m[1] {
		case "status":
			cur.Status = val
		case "why":
			cur.Why = val
		case "run_by":
			cur.RunBy = val
		case "consequence":
			cur.Consequence = val
		}
	}
	return out
}

// check applies every rule to the three local files and returns the findings.
func check(bootstrapDir, runnerText, notStepsText string, notStepsPresent bool) []finding {
	var fs []finding

	steps, pfs := parseRunner(runnerText)
	fs = append(fs, pfs...)
	notSteps := parseNotSteps(notStepsText)

	excluded := map[string]notStep{}
	for _, n := range notSteps {
		excluded[n.Script] = n
	}

	// ---- scripts on disk, by name -----------------------------------------------------------
	entries, err := os.ReadDir(bootstrapDir)
	if err != nil {
		fs = append(fs, finding{"bootstrap/", "R0", "cannot read the bootstrap directory: " + err.Error()})
		return fs
	}
	var executables []string
	for _, e := range entries {
		if e.IsDir() || !stepFile.MatchString(e.Name()) || notStepNames[e.Name()] {
			continue
		}
		executables = append(executables, e.Name())
	}

	// ---- R3/R4: the bijection between files and declarations ------------------------------
	ran := map[string]bool{}
	for _, s := range steps {
		ran[s.Script] = true
	}
	for _, name := range executables {
		if ran[name] || excluded[name].Script != "" {
			continue
		}
		fs = append(fs, finding{name, "R3", "not run by run-all.sh and not declared in bootstrap/NOT-STEPS.yaml " +
			"— a script nobody runs is work nobody does; declare it (status: manual|should-run) or wire it"})
	}
	for name := range excluded {
		found := false
		for _, e := range executables {
			if e == name {
				found = true
				break
			}
		}
		if !found {
			fs = append(fs, finding{name, "R4", "bootstrap/NOT-STEPS.yaml declares it and it does not exist " +
				"— a stale exemption hides the next script that takes its name"})
		}
	}
	if !notStepsPresent && len(notSteps) == 0 {
		// nothing declared and nothing missing is fine; nothing declared and a script nobody runs is R3.
	}

	// ---- R5: a recorded gap is not allowed to be quiet -------------------------------------
	for _, n := range notSteps {
		switch strings.TrimSpace(n.Status) {
		case "should-run":
			fs = append(fs, finding{n.Script, "R5", "SHOULD be part of the build and is not — wire it (pipeline.yaml, " +
				"the runner, the console's phases, the docs) or say why it is manual"})
		case "manual":
			for _, f := range []struct{ name, v string }{{"why", n.Why}, {"run_by", n.RunBy}, {"consequence", n.Consequence}} {
				if strings.TrimSpace(f.v) == "" {
					fs = append(fs, finding{n.Script, "R6", "a `manual` exemption needs a " + f.name +
						" — without one it is a script nobody can decide about, and its cost is invisible"})
				}
			}
		default:
			fs = append(fs, finding{n.Script, "R5", fmt.Sprintf("status must be `manual` or `should-run`, not %q", n.Status)})
		}
	}

	// ---- R7..R10: the runner's own shape ----------------------------------------------------
	seen := map[string]bool{}
	for _, s := range steps {
		if seen[s.ID] {
			fs = append(fs, finding{s.ID, "R7", "run-all.sh runs step " + s.ID + " twice"})
		}
		seen[s.ID] = true
		if _, err := os.Stat(filepath.Join(bootstrapDir, s.Script)); err != nil {
			fs = append(fs, finding{s.ID, "R8", "run-all.sh runs " + s.Script + ", which does not exist under bootstrap/"})
		}
		if !slug.MatchString(s.ID) {
			fs = append(fs, finding{s.ID, "R9", "step id is not a slug — an id is a NAME, the order is the graph"})
		}
		if s.Why == "" {
			fs = append(fs, finding{s.ID, "R10", "the entry has no why — say why it is at that position"})
		}
		if s.Feature != "" && !slug.MatchString(s.Feature) {
			fs = append(fs, finding{s.ID, "R11", "feature " + s.Feature + " is not a feature code"})
		}
	}

	sort.Slice(fs, func(i, j int) bool { return fs[i].String() < fs[j].String() })
	return fs
}

func main() {
	root := flag.String("root", ".", "the cluster template repo root (contains bootstrap/)")
	quiet := flag.Bool("q", false, "print only findings")
	flag.Parse()

	boot := filepath.Join(*root, "bootstrap")
	runner, rerr := os.ReadFile(filepath.Join(boot, "run-all.sh")) // #nosec G304 -- the operator's own repo
	notStepsRaw, nerr := os.ReadFile(filepath.Join(boot, "NOT-STEPS.yaml"))
	notSteps := ""
	present := nerr == nil
	if present {
		notSteps = string(notStepsRaw)
	}
	if rerr != nil {
		fmt.Printf("stepgate: cannot read %s: %v\n", filepath.Join(boot, "run-all.sh"), rerr)
		os.Exit(1)
	}

	steps, _ := parseRunner(string(runner))
	fs := check(boot, string(runner), notSteps, present)

	if !*quiet {
		fmt.Printf("==> stepgate: %d step(s) in the runner, %d declared not-steps\n", len(steps), len(parseNotSteps(notSteps)))
	}
	if len(fs) == 0 {
		fmt.Println("  PASS  every bootstrap script is a step or a declared non-step, and every step exists")
		return
	}
	for _, f := range fs {
		fmt.Println("  FAIL  " + f.String())
	}
	fmt.Printf("\n%d problem(s): the step set is not a fact yet\n", len(fs))
	os.Exit(1)
}
