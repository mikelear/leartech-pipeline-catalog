// Command previewscope enforces that a preview is SELF-CONTAINED.
//
// A preview namespace is created by a pull request and deleted with it. Anything it reaches for outside
// itself is either shared mutable state or something that will not exist in ten minutes. Measured on
// this estate before the gate existed:
//
//	previews registered an EventRegistration with the SHARED, PRODUCTION Maestro (the informer watches
//	all namespaces, so a preview's chart silently enrolled it): 540 dispatches failed 401 inside one log
//	window, 15 more failed with "connection refused" for a namespace already deleted, and the digest
//	that should have reported them posted to an mqube host that does not resolve on this estate — so
//	nothing reported anything.
//
//	an end2end script defaulted its namespace to `jx-staging` when it could not find the object it
//	wanted, so a check that could not see its own preview read STAGING instead and passed. The rule the
//	script's own header states — "a preview has its own issuer and no Maestro" — was true of the intent
//	and false of the code.
//
// THE STANDARD, and each rule names the defect it exists for:
//
//	P1  every object renders into the preview's own namespace
//	    an object in another namespace outlives the preview and is edited by it.
//	P2  no ExternalName Service
//	    it is a pointer at another namespace's Service wearing a local name, so every consumer believes
//	    it is local. The same shape as the mqube-era preview that pointed auth at STAGING's Hydra.
//	P3  no in-cluster URL naming another namespace
//	    `http://x.staging.svc` from a preview is a read of staging, and a write if it is a POST.
//	P4  no cluster-scoped RBAC
//	    a ClusterRoleBinding in a preview's chart grants a namespace's worth of trust to the whole
//	    cluster, and revoking it is deleting a preview that someone else owns.
//	P5  no env that turns on all-namespace watching
//	    the measured 540. A preview's Maestro, auth or controller must see its own namespace only.
//	P6  no EventRegistration
//	    a preview that registers is a preview enrolled in whatever Maestro watches the cluster, which is
//	    how the 540 happened. If a preview needs to test dispatch, it gets its own Maestro (or a mock),
//	    not the production one.
//	S1  no end2end script lists across namespaces (--all-namespaces, -A)
//	    the check then reads staging's pods and asserts about them.
//	S2  no end2end script uses --context
//	    a preview check has no business on another cluster.
//	S3  no end2end script defaults a namespace to a named one (`${NS:-jx-staging}`)
//	    a fallback to a real namespace is how "I could not see my preview" becomes "staging says OK".
//
// WHAT THIS IS NOT. It does not forbid a preview from having dependencies — it forbids reaching for
// them ACROSS a namespace boundary. A preview's own Hydra, its own datastores and its own peers are
// what leartech-preview-infrastructure exists to provide; if something cannot be tested with those, the
// answer is the umbrella or a mock, not staging.
package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// Finding is one rule's objection.
type Finding struct {
	Rule   string
	Where  string
	Detail string
}

func (f Finding) String() string { return f.Rule + " " + f.Where + ": " + f.Detail }

// obj is one rendered Kubernetes object, as loosely as the rules need it.
type obj struct {
	Kind string
	Name string
	NS   string
	Raw  map[string]any
}

func load(path string, r io.Reader) ([]obj, error) {
	dec := yaml.NewDecoder(r)
	var out []obj
	for {
		var d map[string]any
		if err := dec.Decode(&d); err != nil {
			if err == io.EOF {
				break
			}
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		if len(d) == 0 || d["kind"] == nil {
			continue
		}
		o := obj{Kind: fmt.Sprint(d["kind"]), Raw: d}
		if md, ok := d["metadata"].(map[string]any); ok {
			o.Name = fmt.Sprint(md["name"])
			o.NS = fmt.Sprint(md["namespace"])
		}
		out = append(out, o)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("%s: rendered no objects, so this checked nothing", path)
	}
	return out, nil
}

// clusterHost matches an in-cluster DNS name and captures the namespace it names.
//
//	svc.ns.svc.cluster.local     -> ns
//	svc.ns.svc                    -> ns
//	svc.ns:8080                   -> ns   (a bare two-label name with a port is namespaced too)
var clusterHost = regexp.MustCompile(`(?:^|//|")([a-z0-9][a-z0-9-]*)\.([a-z0-9][a-z0-9-]*)(?:\.[a-z0-9-]+)*(?::[0-9]+)?(?:/|"|$)`)

// inClusterRefs finds hosts in a rendered document's string values that name a namespace.
func inClusterRefs(v any, path string, out *[]struct{ path, host, ns string }) {
	switch t := v.(type) {
	case map[string]any:
		for k, sub := range t {
			inClusterRefs(sub, path+"."+k, out)
		}
	case []any:
		for i, sub := range t {
			inClusterRefs(sub, fmt.Sprintf("%s[%d]", path, i), out)
		}
	case string:
		if !strings.Contains(t, ".svc") {
			return
		}
		for _, m := range clusterHost.FindAllStringSubmatch(t, -1) {
			*out = append(*out, struct{ path, host, ns string }{path, m[1] + "." + m[2], m[2]})
		}
	}
}

// allNamespaceEnv names every variable that makes a process watch or act beyond its own namespace.
//
// Matched by SUFFIX on the variable name, because the estate spells the same switch three ways
// (MAESTRO_WATCH_ALL_NAMESPACES, WATCH_ALL_NAMESPACES, ALL_NAMESPACES) and a rule that listed the
// spellings would miss the fourth.
var allNamespaceEnv = []string{"WATCH_ALL_NAMESPACES", "ALL_NAMESPACES", "WATCH_NAMESPACES"}

// checkRender applies P1-P6 to one preview render.
//
// proven-by: TestP1_ObjectInAnotherNamespace
// proven-by: TestP3_InClusterURLNamingAnotherNamespace
// proven-by: TestP5_AllNamespacesWatchEnv
// proven-by: TestP6_EventRegistrationInAPreview
func checkRender(objs []obj, previewNS string) []Finding {
	var findings []Finding
	for _, o := range objs {
		where := o.Kind + "/" + o.Name

		// P1 — the object must live where the preview lives.
		if o.NS != "" && o.NS != "<nil>" && previewNS != "" && o.NS != previewNS {
			findings = append(findings, Finding{"P1", where,
				fmt.Sprintf("declares namespace %q, but this preview is %q. An object outside it outlives "+
					"the preview and is edited by it", o.NS, previewNS)})
		}

		// P2 — ExternalName is a cross-namespace pointer wearing a local name.
		if o.Kind == "Service" {
			if spec, ok := o.Raw["spec"].(map[string]any); ok {
				if fmt.Sprint(spec["type"]) == "ExternalName" {
					findings = append(findings, Finding{"P2", where,
						fmt.Sprintf("is an ExternalName Service pointing at %q. Every consumer believes "+
							"it is local, so a preview reads another namespace through a name that looks "+
							"like its own", fmt.Sprint(spec["externalName"]))})
				}
			}
		}

		// P4 — cluster-scoped RBAC.
		if o.Kind == "ClusterRole" || o.Kind == "ClusterRoleBinding" {
			findings = append(findings, Finding{"P4", where,
				"is cluster-scoped. A preview granting it hands a namespace's worth of trust to the " +
					"whole cluster, and revoking it means deleting a preview someone else owns"})
		}

		// P6 — registering with whatever Maestro watches the cluster.
		if o.Kind == "EventRegistration" {
			findings = append(findings, Finding{"P6", where,
				"is an EventRegistration, so this preview enrols itself with the Maestro that watches " +
					"the cluster. Measured: 540 dispatches to preview namespaces failed 401 and 15 more " +
					"hit namespaces already deleted. A preview that needs dispatch gets its own Maestro " +
					"or a mock"})
		}

		// P5 — an env that widens the watch.
		for _, path := range envNames(o.Raw) {
			for _, suffix := range allNamespaceEnv {
				if strings.HasSuffix(path, suffix) {
					findings = append(findings, Finding{"P5", where,
						fmt.Sprintf("sets %s. A process in a preview must see its own namespace only; "+
							"this is the switch behind the 540 failed dispatches", path)})
					break
				}
			}
		}

		// P3 — an in-cluster URL naming somewhere else.
		var refs []struct{ path, host, ns string }
		inClusterRefs(o.Raw, where, &refs)
		for _, r := range refs {
			if previewNS == "" || r.ns == previewNS {
				continue
			}
			findings = append(findings, Finding{"P3", r.path,
				fmt.Sprintf("names %q, which is namespace %q — not this preview (%q). A preview reading "+
					"another namespace is reading shared mutable state, and a POST writes it",
					r.host, r.ns, previewNS)})
		}
	}
	return findings
}

// envNames collects every env var name in a workload, whatever shape the template used.
func envNames(d map[string]any) []string {
	var names []string
	var walk func(v any)
	walk = func(v any) {
		switch t := v.(type) {
		case map[string]any:
			for k, sub := range t {
				if k == "env" {
					if list, ok := sub.([]any); ok {
						for _, e := range list {
							if m, ok := e.(map[string]any); ok {
								if n := fmt.Sprint(m["name"]); n != "" && n != "<nil>" {
									names = append(names, n)
								}
							}
						}
					}
				}
				walk(sub)
			}
		case []any:
			for _, sub := range t {
				walk(sub)
			}
		}
	}
	walk(d)
	return names
}

// end2endRules are the source-level rules, each a regexp and the sentence a failure prints.
var end2endRules = []struct {
	Rule string
	Re   *regexp.Regexp
	Why  string
}{
	{"S1", regexp.MustCompile(`--all-namespaces|kubectl[^\n|]*\s-A\b`),
		"lists across every namespace, so the check reads whatever else is on the cluster and asserts " +
			"about it. A preview check must see only its own namespace"},
	{"S2", regexp.MustCompile(`--context[= ][^\s]+`),
		"switches kube context. A preview check has no business on another cluster"},
	{"S3", regexp.MustCompile(`:-\s*(jx-[a-z0-9-]+|sp-[a-z0-9-]+|ship-proven|sp-infra|jx-staging|jx-production)`),
		"defaults a namespace to a REAL one. A fallback to staging is how 'I could not see my preview' " +
			"becomes 'staging says OK'"},
}

// checkEnd2end applies S1-S3 to one script.
//
// THE SKIP DECIDES THE SEVERITY, and that is the whole design. A script that can `exit 77` declares
// itself cluster-only: it does not run in a preview at all, so its cluster calls are honest and are
// REPORTED as notes with the skip line that makes them honest. A script that reaches outside its
// namespace and has NO skip is the defect — it will run in a preview and read whatever it finds, which
// is how `NS=${BA_NS:-jx-staging}` turned "I could not see my preview" into "staging says OK".
//
// Without that split the rule is either gameable (an exit 77 hides everything, so the inventory is what
// holds it) or too strict to adopt (every cluster-only script red on day one, so nobody turns it on).
// Both halves are printed, which is the point.
//
// proven-by: TestS1S3_EndToEndThatLeavesItsNamespace
// proven-by: TestS1S3_ASkippingScriptReportsNotesInstead
func checkEnd2end(path, body string) (findings, notes []Finding, skips []string) {
	lines := strings.Split(body, "\n")
	clusterOnly := false
	for _, line := range lines {
		if strings.Contains(line, "exit 77") {
			clusterOnly = true
		}
	}

	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "#") {
			continue
		}
		if strings.Contains(trimmed, "exit 77") {
			skips = append(skips, fmt.Sprintf("%s:%d", path, i+1))
		}
		for _, r := range end2endRules {
			if !r.Re.MatchString(line) {
				continue
			}
			f := Finding{r.Rule, fmt.Sprintf("%s:%d", path, i+1), r.Why + "  [" + trimmed + "]"}
			if clusterOnly {
				f.Detail += " (cluster-only: this script skips in a preview, so the call is unreachable there)"
				notes = append(notes, f)
			} else {
				findings = append(findings, f)
			}
		}
	}
	return findings, notes, skips
}

func main() {
	var renders multiFlag
	var end2endDirs multiFlag
	flag.Var(&renders, "render", "a sppreview create -render output to judge; repeatable")
	flag.Var(&end2endDirs, "end2end", "a directory of end2end scripts to judge; repeatable")
	previewNS := flag.String("namespace", "", "the preview namespace this render belongs to "+
		"(default $PREVIEW_NAMESPACE)")
	notesOnly := flag.Bool("notes", false, "print findings and exit 0 (report-then-enforce)")
	flag.Parse()

	ns := firstNonEmpty(*previewNS, os.Getenv("PREVIEW_NAMESPACE"))

	if len(renders) == 0 && len(end2endDirs) == 0 {
		fmt.Fprintln(os.Stderr, "previewscope: give -render and/or -end2end; it cannot pass a check "+
			"that was pointed at nothing")
		os.Exit(2)
	}

	var findings, notes []Finding
	var skips []string
	checked := 0

	for _, path := range renders {
		f, err := os.Open(path)
		if err != nil {
			fmt.Fprintf(os.Stderr, "FAIL: %v\n", err)
			os.Exit(2)
		}
		objs, err := load(path, f)
		_ = f.Close()
		if err != nil {
			fmt.Fprintf(os.Stderr, "FAIL: %v\n", err)
			os.Exit(2)
		}
		checked += len(objs)
		findings = append(findings, checkRender(objs, ns)...)
	}

	for _, dir := range end2endDirs {
		scripts, err := filepath.Glob(filepath.Join(dir, "*.sh"))
		if err != nil {
			fmt.Fprintf(os.Stderr, "FAIL: %v\n", err)
			os.Exit(2)
		}
		if len(scripts) == 0 {
			fmt.Printf("  note  %s: no end2end script, so nothing to check there\n", dir)
			continue
		}
		sort.Strings(scripts)
		for _, s := range scripts {
			body, err := os.ReadFile(s)
			if err != nil {
				fmt.Fprintf(os.Stderr, "FAIL: %v\n", err)
				os.Exit(2)
			}
			f, n, sk := checkEnd2end(s, string(body))
			findings = append(findings, f...)
			notes = append(notes, n...)
			skips = append(skips, sk...)
		}
	}

	for _, n := range notes {
		fmt.Printf("  note  %s\n", n)
	}

	if len(findings) == 0 {
		fmt.Printf("previewscope: %d object(s) self-contained", checked)
		if ns != "" {
			fmt.Printf(" in %s", ns)
		}
		fmt.Println(", no findings")
	} else {
		for _, f := range findings {
			fmt.Printf("  %s\n", f)
		}
		fmt.Printf("\npreviewscope: %d finding(s)\n", len(findings))
	}

	// The skip inventory is always printed when there is one, and never fails the run. A green preview
	// check means less than a skipped one that nobody reads, so the skips are named.
	if len(skips) > 0 {
		fmt.Printf("\n  %d script(s) can exit 77 (skip) in a preview: %s\n", len(skips),
			strings.Join(skips, ", "))
		fmt.Println("  A skip is a legitimate answer only when the reason names what a preview cannot " +
			"have; if it can be tested with the preview umbrella or a mock, it should be.")
	}

	if len(findings) > 0 && !*notesOnly {
		os.Exit(1)
	}
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

// multiFlag is a repeatable string flag.
type multiFlag []string

func (m *multiFlag) String() string { return strings.Join(*m, ",") }
func (m *multiFlag) Set(v string) error {
	if v == "" {
		return nil
	}
	*m = append(*m, v)
	return nil
}
