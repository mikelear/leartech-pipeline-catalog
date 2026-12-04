package main

import (
	"archive/tar"
	"compress/gzip"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// S15 — an umbrella must not RE-DECLARE a subchart's policy list.
//
// Helm REPLACES a list. So `audiences:` under a dependency's alias in an umbrella
// does not add four audiences — it discards every audience the subchart declares
// by default, and the deploy inherits a client that allows four where the chart
// named seventeen.
//
// Measured on the build cluster, 2026-12-03, twice on one journey:
//
//	leartech-infra-umbrella        oauth.frontend.audiences      (4 entries, chart: 17)
//	leartech-sp-control-umbrella   config.auth.audiences/.scope  (replaced billing-web's)
//
// Each time the symptom was a browser 401 on ONE screen while every other screen
// worked, with nothing in any log — the client refused the audience at
// /oauth2/authorize, which is BEFORE any service is called.
//
// WHY ONLY POLICY LISTS, AND ONLY THESE NAMES. An umbrella legitimately replaces
// plenty of lists: tolerations, nodeSelector, imagePullSecrets, env. Those are
// deployment choices where "the overlay wins" is the intent. The lists below are
// different in kind — they are admission policies, the class S11/S12 guards inside
// a single chart: who may call, and what a caller may ask for. Replacing one does
// not conflict, it silently narrows.
//
// The correct shape is an append-only slot on the subchart (auth-service's
// extraAudiences / extraScopes), or a subchart default complete enough that the
// umbrella need not name the key at all.
//
// proven-by: TestAnUmbrellaMustNotReplaceASubchartsPolicyList
func subchartListFindings(chartDir string) []Finding {
	b, err := os.ReadFile(filepath.Join(chartDir, "values.yaml")) // #nosec G304 -- the operator names the chart
	if err != nil {
		return nil
	}
	var vals map[string]any
	if err := yaml.Unmarshal(b, &vals); err != nil {
		return nil
	}

	deps := chartDependencies(chartDir)
	where := filepath.Join(chartDir, "values.yaml")
	var out []Finding

	aliases := make([]string, 0, len(vals))
	for k := range vals {
		aliases = append(aliases, k)
	}
	sort.Strings(aliases)

	for _, alias := range aliases {
		sub, ok := vals[alias].(map[string]any)
		if !ok {
			continue
		}
		chartName, known := deps[alias]
		if !known {
			// Not a dependency: this is some other values block, and judging it
			// against nothing would be invention.
			continue
		}
		defaults := subchartValues(chartDir, chartName)
		if defaults == nil {
			// The subchart is not vendored here, so its defaults are unknown. Saying
			// nothing is the honest answer; S10/helm will complain about the build.
			continue
		}

		umbrella := map[string]any{}
		flatten("", sub, umbrella)
		base := map[string]any{}
		flatten("", defaults, base)

		paths := make([]string, 0, len(umbrella))
		for p := range umbrella {
			paths = append(paths, p)
		}
		sort.Strings(paths)

		for _, p := range paths {
			leaf := p
			if i := strings.LastIndex(p, "."); i >= 0 {
				leaf = p[i+1:]
			}
			if !isPolicyListKey(leaf) {
				continue
			}
			mine, mineIsList := umbrella[p].([]any)
			theirs, theirsIsList := base[p].([]any)
			if !mineIsList || !theirsIsList || len(mine) == 0 || len(theirs) == 0 {
				continue
			}
			out = append(out, Finding{"S15", where, fmt.Sprintf(
				"%s.%s sets a list the %s subchart also declares, and Helm REPLACES a "+
					"list: this deploy gets the %d named here and none of the %d the "+
					"subchart declares, and stays that way through every future release "+
					"— so a default added later never arrives. A missing entry is then "+
					"refused at /oauth2/authorize, on one screen, with nothing logged. "+
					"Use the subchart's append-only slot, or let it own the list in full.",
				alias, p, chartName, len(mine), len(theirs))})
		}
	}
	return out
}

// isPolicyListKey: a list whose meaning is "who is admitted / what may be asked
// for". A closed set, so the rule cannot drift into judging deployment preferences
// an overlay is entitled to replace.
func isPolicyListKey(leaf string) bool {
	switch strings.ToLower(leaf) {
	case "audience", "audiences",
		"scopes",
		"allowedorigins", "alloworigins", "corsallowedorigins",
		"wsoriginpatterns",
		"extraacceptedaudiences",
		"allowednamespaces", "allowedscopes", "allowedaudiences",
		"allowedredirecturis":
		return true
	}
	return false
}

// chartDependencies maps every top-level values key that IS a dependency (its
// alias, or its chart name when no alias is given) to the chart's real name.
func chartDependencies(chartDir string) map[string]string {
	out := map[string]string{}
	b, err := os.ReadFile(filepath.Join(chartDir, "Chart.yaml")) // #nosec G304
	if err != nil {
		return out
	}
	var c struct {
		Name         string `yaml:"name"`
		Dependencies []struct {
			Name  string `yaml:"name"`
			Alias string `yaml:"alias"`
		} `yaml:"dependencies"`
	}
	if yaml.Unmarshal(b, &c) != nil {
		return out
	}
	for _, d := range c.Dependencies {
		if d.Alias != "" {
			out[d.Alias] = d.Name
		}
		out[d.Name] = d.Name
	}
	return out
}

// subchartValues returns a vendored subchart's values.yaml — unpacked, or from the
// archive a dependency build produces (which is the normal case in CI).
func subchartValues(chartDir, chartName string) map[string]any {
	if b, err := os.ReadFile(filepath.Join(chartDir, "charts", chartName, "values.yaml")); err == nil { // #nosec G304
		var v map[string]any
		if yaml.Unmarshal(b, &v) == nil {
			return v
		}
	}
	matches, _ := filepath.Glob(filepath.Join(chartDir, "charts", chartName+"-*.tgz"))
	sort.Strings(matches)
	for _, m := range matches {
		if v := readChartArchive(m, chartName); v != nil {
			return v
		}
	}
	return nil
}

func readChartArchive(path, want string) map[string]any {
	f, err := os.Open(path) // #nosec G304 -- a file inside the chart under test
	if err != nil {
		return nil
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return nil
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if err != nil {
			return nil
		}
		parts := strings.Split(h.Name, "/")
		if len(parts) != 2 || parts[1] != "values.yaml" || parts[0] != want {
			continue
		}
		b, err := io.ReadAll(tr)
		if err != nil {
			return nil
		}
		var v map[string]any
		if yaml.Unmarshal(b, &v) != nil {
			return nil
		}
		return v
	}
}

// flatten turns nested maps into dotted paths, keeping lists as lists.
func flatten(prefix string, m map[string]any, out map[string]any) {
	for k, v := range m {
		p := k
		if prefix != "" {
			p = prefix + "." + k
		}
		if child, ok := v.(map[string]any); ok {
			flatten(p, child, out)
			continue
		}
		out[p] = v
	}
}
