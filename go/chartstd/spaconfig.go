package main

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// S14 — a chart that wires a browser to a service must also ask for a token FOR that service.
//
// A console talks to more than one API. Every call carries the user's token and every API
// decides from that token whether to answer: `aud` must name the service, and the scope
// must carry the capability. Two places in this chart hold the two halves —
//
//	config.<api|clusterApi|...>            where the browser is POINTED
//	config.auth.audiences / config.auth.scope   what the token ASKS FOR
//
// and a third (the auth-service client's allow-list) decides what it MAY ask for. Nothing
// compares them, and every disagreement fails only in the browser, as a 401, with no
// server-side symptom anywhere. Measured on the control cluster 2026-12-02: billing-web's
// SPA was pointed at cluster-api while requesting aud=leartech-billing-service only, so the
// console's cluster screens could not authenticate however correct the service was. Same
// class as S12 — the pod is healthy, the chart is "fine", the browser is locked out.
//
// The contract is therefore declared once per service:
//
//	config:
//	  services:
//	    cluster:
//	      baseUrl: clusterApi
//	      audience: leartech-cluster-service
//	      scopes: [leartechapi:cluster:write]
//	  auth:
//	    audiences: [leartech-cluster-service]
//	    scope: "openid profile leartechapi:cluster:write"
//
// and this rule checks the three things that drift independently: a service URL with no
// declaration, an audience the token never carries, a scope it never requests.
//
// baseUrl may be empty — that deploy does not use the service. The audience and scopes are
// still required: they are the contract, not the address.
//
// proven-by: TestEveryServiceTheBrowserCallsHasItsAudienceAndScopes
func spaFindings(chartDir string) []Finding {
	b, err := os.ReadFile(filepath.Join(chartDir, "values.yaml")) // #nosec G304 -- the operator names the chart
	if err != nil {
		return nil
	}
	var vals map[string]any
	if err := yaml.Unmarshal(b, &vals); err != nil {
		return nil
	}

	cfg, ok := vals["config"].(map[string]any)
	if !ok {
		return nil
	}
	auth, ok := cfg["auth"].(map[string]any)
	if !ok {
		return nil // no OIDC block: not a browser-facing chart
	}
	if strings.TrimSpace(asString(auth["clientId"])) == "" {
		return nil
	}

	where := filepath.Join(chartDir, "values.yaml")
	audiences := stringSet(auth["audiences"])
	scopes := stringSet(strings.Fields(asString(auth["scope"])))
	services, _ := cfg["services"].(map[string]any)

	var out []Finding

	// Which config keys are already accounted for: either services is keyed by that name,
	// or some service names it as its baseUrl.
	covered := map[string]bool{}
	for name, raw := range services {
		covered[name] = true
		if svc, ok := raw.(map[string]any); ok {
			if base := strings.TrimSpace(asString(svc["baseUrl"])); base != "" {
				covered[base] = true
			}
		}
	}

	keys := make([]string, 0, len(cfg))
	for key := range cfg {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		if _, isString := cfg[key].(string); !isString || !looksLikeServiceURL(key) {
			continue
		}
		if covered[key] {
			continue
		}
		out = append(out, Finding{"S14", where, fmt.Sprintf(
			"config.%s points the browser at a service and config.services declares no "+
				"audience or scopes for it, so every call it makes 401s in the browser with "+
				"nothing in any service log. Add a config.services entry naming its audience "+
				"and the scopes its API requires.", key)})
	}

	names := make([]string, 0, len(services))
	for name := range services {
		names = append(names, name)
	}
	sort.Strings(names)

	for _, name := range names {
		svc, _ := services[name].(map[string]any)
		audience := strings.TrimSpace(asString(svc["audience"]))
		svcScopes := stringSet(svc["scopes"])
		switch {
		case audience == "":
			out = append(out, Finding{"S14", where, fmt.Sprintf(
				"config.services.%s names no audience, so no token can be requested for it "+
					"and every call 401s.", name)})
			continue
		case len(svcScopes) == 0:
			out = append(out, Finding{"S14", where, fmt.Sprintf(
				"config.services.%s names no scopes, so the browser asks for no capability "+
					"and the API refuses every call.", name)})
			continue
		}
		if !audiences[audience] {
			out = append(out, Finding{"S14", where, fmt.Sprintf(
				"config.services.%s needs aud=%q and config.auth.audiences does not list it, "+
					"so a login never yields a token that API accepts.", name, audience)})
		}
		var missing []string
		for s := range svcScopes {
			if !scopes[s] {
				missing = append(missing, s)
			}
		}
		sort.Strings(missing)
		if len(missing) > 0 {
			out = append(out, Finding{"S14", where, fmt.Sprintf(
				"config.services.%s needs %s and config.auth.scope does not request it, so "+
					"the token arrives without the capability and the API refuses the call.",
				name, strings.Join(missing, ", "))})
		}
	}
	return out
}

// looksLikeServiceURL is narrow on purpose: a config STRING whose key names a base URL —
// `api`, `clusterApi`, `consoleApi`, or anything ending in `Url`. A value that happens to
// be a URL under another name is not this rule's business.
func looksLikeServiceURL(key string) bool {
	lower := strings.ToLower(key)
	return lower == "api" || strings.HasSuffix(lower, "api") || strings.HasSuffix(lower, "url")
}

func stringSet(v any) map[string]bool {
	out := map[string]bool{}
	add := func(s string) {
		if s = strings.TrimSpace(s); s != "" {
			out[s] = true
		}
	}
	switch t := v.(type) {
	case []any:
		for _, e := range t {
			add(asString(e))
		}
	case []string:
		for _, s := range t {
			add(s)
		}
	}
	return out
}

func asString(v any) string {
	s, _ := v.(string)
	return s
}
