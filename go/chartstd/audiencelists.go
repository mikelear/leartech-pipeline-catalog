package main

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// S16 — a released chart must not DEFAULT a non-empty AUDIENCE list.
//
// WHY THIS IS NOT S10 OR S12. S10 deliberately passes hostnames ("estate furniture, shared by every
// customer's install"), and S12 only reads keys whose name says `origin`. An audience list is a third
// kind of value, and it sits exactly between them: a LIST OF HOSTNAMES THAT IS AN ADMISSION POLICY.
//
// Measured on leartech-ship-proven-umbrella 0.0.161, which every customer installs. Four subcharts
// default one:
//
//	leartech-artifact-api.auth.extraAcceptedAudiences      [https://leartech-mcp-servers-public-ship-proven.jx.leartech.com]
//	gateway-management-api.auth.extraAcceptedAudiences     [same]
//	leartech-sp-web.config.auth.extraAudiences             [same]
//	leartech-mobile-api.auth.extraAcceptedAudiences        [same]
//
// On the build cluster that is correct and necessary — the MCP host forwards the caller's bearer to
// auth-service, so auth-service must accept a token minted for the MCP's public host. On a CUSTOMER
// cluster the same default admits a token minted for ANOTHER cluster's host: it does not fail, it
// widens. That is the direction that matters, because a wrong audience list which fails closed is a
// visible outage, and one which fails OPEN is silent.
//
// A chart cannot know the hosts in front of the deploy that inherits it. The correct form is the one
// console-api and artifact-api already use for origins (see origin.go, S12): DEFAULT THE LIST EMPTY
// and let the cluster supply it. The evidence that this is the estate's own standard is that the
// origin lists are already shaped that way, with fixtures pinning it.
//
// WHY ONLY LISTS, AND ONLY ENTRIES THAT NAME A HOST. A single-string `audience:` is the service's OWN
// name (`audience: leartech-plan-api`) — the same string on every cluster, a fact about the service
// rather than about the deploy.
//
// A LIST is not automatically a defect either. Running this rule over every chart a customer installs
// found exactly one beside the four above, and it is correct as written:
//
//	leartech-sp-web   config.auth.audiences: [leartech-ai-gateway]
//
// That names an in-estate SERVICE: the same on every cluster, and what the web app asks a token for.
// The defect is narrower than "an audience list" — it is an entry that names a HOST (a URL, or a dotted
// hostname), because a host is the one thing that differs per cluster and therefore the one thing a
// chart cannot know. So an entry fires only when it carries a scheme or a dot. Being narrow here is
// deliberate: a rule that fires on every occurrence of the word "audience" is the rule that gets
// switched off, and it would have made leartech-sp-web change a correct default.
//
// proven-by: TestAChartMustNotDefaultAnAudienceList
func audienceListFindings(chartDir string) []Finding {
	path := filepath.Join(chartDir, "values.yaml")
	b, err := os.ReadFile(path) // #nosec G304 -- the operator names the chart
	if err != nil {
		// S10 already refuses a chart whose values cannot be read; two rules on one
		// unreadable file is noise.
		return nil
	}
	var vals map[string]any
	if err := yaml.Unmarshal(b, &vals); err != nil {
		return nil
	}

	var out []Finding
	var walk func(prefix string, m map[string]any)
	walk = func(prefix string, m map[string]any) {
		keys := make([]string, 0, len(m))
		for k := range m {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			v := m[k]
			p := k
			if prefix != "" {
				p = prefix + "." + k
			}
			switch val := v.(type) {
			case map[string]any:
				walk(p, val)
			case []any:
				if !audienceKey.MatchString(k) {
					continue
				}
				if detail, ok := defaultedAudienceList(val); ok {
					out = append(out, Finding{"S16", path, fmt.Sprintf(
						"%s defaults %s. An audience list is an ADMISSION POLICY, not a pointer: a chart "+
							"cannot know which hosts sit in front of the deploy that inherits it, so a list "+
							"that is right for one cluster admits another cluster's tokens — and it fails "+
							"OPEN, silently. Default it empty and let the cluster supply it (the same shape "+
							"the origin lists already use).", p, detail)})
				}
			}
		}
	}
	walk("", vals)
	return out
}

// defaultedAudienceList reports the entries when the list is a non-empty set of literals.
//
// An entry that is templated or empty is not this rule's business: a chart that leaves the value for
// the deploy has done the right thing, and an empty string in a list is inert.
func defaultedAudienceList(vals []any) (string, bool) {
	entries := make([]string, 0, len(vals))
	for _, item := range vals {
		s, ok := item.(string)
		if !ok {
			continue
		}
		s = strings.TrimSpace(s)
		if s == "" || strings.Contains(s, "{{") || !namesAHost(s) {
			continue
		}
		entries = append(entries, s)
	}
	if len(entries) == 0 {
		return "", false
	}
	shown := entries
	if len(shown) > 2 {
		shown = shown[:2]
	}
	return "[" + strings.Join(shown, ", ") + "]", true
}

// namesAHost reports whether an audience entry is a HOST rather than an in-estate service name.
//
//	A URL        https://mcp.example.com          -> a host: differs per cluster
//	a dotted host  mcp.customer17.shipproven.com   -> a host
//	a bare name    leartech-ai-gateway             -> not: the same on every cluster
func namesAHost(s string) bool {
	if strings.Contains(s, "://") {
		return true
	}
	host := s
	if i := strings.IndexByte(host, '/'); i >= 0 {
		host = host[:i]
	}
	return strings.Contains(host, ".")
}

// audienceKey is the key names that hold an audience list. `audience` covers
// `audiences`, `extraAudiences`, `extraAcceptedAudiences`, `allowedAudiences`,
// `acceptedAudiences` — the spellings in this estate.
var audienceKey = regexp.MustCompile(`(?i)audience`)
