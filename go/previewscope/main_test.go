package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func render(t *testing.T, body string) []obj {
	t.Helper()
	objs, err := load("test", strings.NewReader(body))
	if err != nil {
		t.Fatalf("loading the fixture render: %v", err)
	}
	return objs
}

func ruleOf(findings []Finding, rule string) []Finding {
	var out []Finding
	for _, f := range findings {
		if f.Rule == rule {
			out = append(out, f)
		}
	}
	return out
}

const previewNS = "jx-mikelear-app-pr-7"

// a self-contained preview — the control every rule below is a single change from.
const cleanPreview = `apiVersion: apps/v1
kind: Deployment
metadata:
  name: preview-app
  namespace: jx-mikelear-app-pr-7
spec:
  template:
    spec:
      containers:
      - name: app
        env:
        - name: LEARTECH_AUTH_ISSUER
          value: http://preview-hydra.jx-mikelear-app-pr-7.svc.cluster.local:4444
        - name: LEARTECH_AUTH_AUDIENCE
          value: leartech-app-service
---
apiVersion: v1
kind: Service
metadata:
  name: preview-app
  namespace: jx-mikelear-app-pr-7
`

// A preview that renders cleanly must produce no findings, or none of the rules below can be trusted.
func TestSelfContainedPreviewHasNoFindings(t *testing.T) {
	if got := checkRender(render(t, cleanPreview), previewNS); len(got) != 0 {
		t.Fatalf("a self-contained preview produced %d finding(s): %v", len(got), got)
	}
}

// An object in another namespace outlives the preview and is edited by it.
//
// proven-by: TestP1_ObjectInAnotherNamespace
func TestP1_ObjectInAnotherNamespace(t *testing.T) {
	body := strings.Replace(cleanPreview,
		"  name: preview-app\n  namespace: jx-mikelear-app-pr-7\nspec:\n  template:",
		"  name: preview-app\n  namespace: jx-staging\nspec:\n  template:", 1)

	got := ruleOf(checkRender(render(t, body), previewNS), "P1")
	if len(got) != 1 || !strings.Contains(got[0].Detail, "jx-staging") {
		t.Fatalf("want one P1 finding naming jx-staging, got %v", got)
	}
}

// ExternalName is a cross-namespace pointer wearing a local name — the mqube-era shape that pointed a
// preview's auth at STAGING's Hydra, which made foreign-issuer refusals untestable.
//
// proven-by: TestP2_ExternalNameService
func TestP2_ExternalNameService(t *testing.T) {
	body := cleanPreview + `---
apiVersion: v1
kind: Service
metadata:
  name: staging-auth
  namespace: jx-mikelear-app-pr-7
spec:
  type: ExternalName
  externalName: auth-service.sp-infra.svc.cluster.local
`
	got := ruleOf(checkRender(render(t, body), previewNS), "P2")
	if len(got) != 1 || !strings.Contains(got[0].Detail, "auth-service.sp-infra") {
		t.Fatalf("want one P2 finding, got %v", got)
	}
}

// A preview reading another namespace is reading shared mutable state, and a POST writes it.
//
// proven-by: TestP3_InClusterURLNamingAnotherNamespace
func TestP3_InClusterURLNamingAnotherNamespace(t *testing.T) {
	body := strings.Replace(cleanPreview,
		"value: http://preview-hydra.jx-mikelear-app-pr-7.svc.cluster.local:4444",
		"value: http://hydra.sp-infra.svc.cluster.local:4444", 1)

	got := ruleOf(checkRender(render(t, body), previewNS), "P3")
	if len(got) != 1 || !strings.Contains(got[0].Detail, "sp-infra") {
		t.Fatalf("want one P3 finding naming sp-infra, got %v", got)
	}
}

// The control: an in-cluster name in the preview's OWN namespace is what a preview is supposed to do.
func TestP3_OwnNamespaceIsFine(t *testing.T) {
	if got := ruleOf(checkRender(render(t, cleanPreview), previewNS), "P3"); len(got) != 0 {
		t.Fatalf("the preview's own Hydra was flagged: %v", got)
	}
}

// A ClusterRoleBinding in a preview's chart hands a namespace's worth of trust to the whole cluster.
//
// proven-by: TestP4_ClusterScopedRBAC
func TestP4_ClusterScopedRBAC(t *testing.T) {
	body := cleanPreview + `---
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRoleBinding
metadata:
  name: app-admin
subjects:
- kind: ServiceAccount
  name: app
  namespace: jx-mikelear-app-pr-7
roleRef:
  kind: ClusterRole
  name: cluster-admin
`
	got := ruleOf(checkRender(render(t, body), previewNS), "P4")
	if len(got) != 1 {
		t.Fatalf("want one P4 finding, got %v", got)
	}
}

// THE MEASURED DEFECT: MAESTRO_WATCH_ALL_NAMESPACES=true in a preview is how six previews enrolled
// themselves with production Maestro and produced 540 failed dispatches.
//
// proven-by: TestP5_AllNamespacesWatchEnv
func TestP5_AllNamespacesWatchEnv(t *testing.T) {
	for _, name := range []string{"MAESTRO_WATCH_ALL_NAMESPACES", "WATCH_ALL_NAMESPACES", "ALL_NAMESPACES"} {
		body := strings.Replace(cleanPreview,
			"        - name: LEARTECH_AUTH_AUDIENCE\n          value: leartech-app-service",
			"        - name: LEARTECH_AUTH_AUDIENCE\n          value: leartech-app-service\n        - name: "+name+"\n          value: \"true\"", 1)
		if got := ruleOf(checkRender(render(t, body), previewNS), "P5"); len(got) != 1 {
			t.Errorf("%s: want one P5 finding, got %v", name, got)
		}
	}
}

// A preview that registers enrols itself with whatever Maestro watches the cluster.
//
// proven-by: TestP6_EventRegistrationInAPreview
func TestP6_EventRegistrationInAPreview(t *testing.T) {
	body := cleanPreview + `---
apiVersion: maestro.leartech.com/v1alpha1
kind: EventRegistration
metadata:
  name: preview-app
  namespace: jx-mikelear-app-pr-7
spec:
  baseURL: http://preview-app.jx-mikelear-app-pr-7.svc.cluster.local:8080
  consumes:
  - name: user.onboarded
    endpoint: /consume
`
	got := ruleOf(checkRender(render(t, body), previewNS), "P6")
	if len(got) != 1 {
		t.Fatalf("want one P6 finding, got %v", got)
	}
}

// The end2end half: a check that lists across namespaces reads whatever else is on the cluster.
//
// proven-by: TestS1S3_EndToEndThatLeavesItsNamespace
func TestS1S3_EndToEndThatLeavesItsNamespace(t *testing.T) {
	cases := map[string]string{
		"S1":   "kubectl get pods --all-namespaces\n",
		"S1-A": "kubectl get pods -A\n",
		"S2":   "kubectl --context=gke_other -n x get pods\n",
		"S3":   `NS=${NS:-jx-staging}` + "\n",
	}
	for name, body := range cases {
		rule := name
		if strings.HasPrefix(name, "S1") {
			rule = "S1"
		}
		findings, _, _ := checkEnd2end("12-maestro-dispatch.sh", body)
		if got := ruleOf(findings, rule); len(got) != 1 {
			t.Errorf("%s: want one %s finding, got %v", name, rule, findings)
		}
	}
}

// The control, and the measured shape: ba-service's own script defaults its namespace and used to jump
// to staging when it could not see its preview. Each of those lines must be a finding, and a script
// that stays inside its own namespace must produce none.
func TestS1S3_CleanScriptProducesNothing(t *testing.T) {
	clean := `#!/bin/sh
NS=${PREVIEW_NAMESPACE}
kubectl -n "$NS" get deploy
curl -fsS "http://preview-app.${NS}.svc.cluster.local:8080/healthz"
`
	findings, _, _ := checkEnd2end("01-smoke.sh", clean)
	if len(findings) != 0 {
		t.Fatalf("a self-contained script produced %v", findings)
	}
}

// A skip is legitimate and is REPORTED, never failed. What must not happen is a skip nobody sees.
func TestSkipsAreReportedNotFailed(t *testing.T) {
	body := `#!/bin/sh
if [ "$MODE" != cluster ]; then
  echo "SKIP: a preview has its own issuer and no Maestro" >&2
  exit 77
fi
`
	findings, _, skips := checkEnd2end("12-maestro-dispatch.sh", body)
	if len(findings) != 0 {
		t.Fatalf("a legitimate skip produced findings: %v", findings)
	}
	if len(skips) != 1 {
		t.Fatalf("want the skip inventoried, got %v", skips)
	}
}

// A comment explaining a rule must not violate it: the estate's scripts quote kubectl commands in prose.
func TestCommentsAreNotFindings(t *testing.T) {
	body := "#!/bin/sh\n# NOT jx-staging: that is the BUILD cluster's namespace\n# kubectl get pods -A is forbidden\n"
	if findings, _, _ := checkEnd2end("12.sh", body); len(findings) != 0 {
		t.Fatalf("a comment produced findings: %v", findings)
	}
}

// A render with no objects means the render command is wrong, and reporting "self-contained" over
// nothing is the vacuous pass this family of tools exists to refuse.
func TestEmptyRenderIsAnError(t *testing.T) {
	if _, err := load("test", strings.NewReader("\n---\n")); err == nil {
		t.Fatal("load accepted a render with no objects")
	}
}

// The svc-name parser must not flag an external public URL: only in-cluster names have a namespace.
func TestPublicURLsAreNotInClusterRefs(t *testing.T) {
	body := strings.Replace(cleanPreview,
		"        - name: LEARTECH_AUTH_AUDIENCE",
		"        - name: SOME_PUBLIC_URL\n          value: https://hydra-sp-infra.jx.leartech.com\n        - name: LEARTECH_AUTH_AUDIENCE", 1)
	if got := ruleOf(checkRender(render(t, body), previewNS), "P3"); len(got) != 0 {
		t.Fatalf("a public URL was treated as an in-cluster reference: %v", got)
	}
}

func TestMain(m *testing.M) { os.Exit(m.Run()) }

var _ = filepath.Join

// A script that declares itself cluster-only reports its namespace-crossing calls as NOTES, not
// findings: they are unreachable in a preview, and the skip is inventoried so the declaration is
// visible. Without this split every cluster-only script is red on day one and nobody turns the rule on.
//
// proven-by: TestS1S3_ASkippingScriptReportsNotesInstead
func TestS1S3_ASkippingScriptReportsNotesInstead(t *testing.T) {
	body := "#!/bin/sh\nif [ \"$MODE\" != cluster ]; then\n" +
		"  echo \"SKIP: a preview has no Maestro\" >&2\n  exit 77\nfi\n" +
		"NS=${BA_NS:-jx-staging}\nkubectl get pods -A\n"

	findings, notes, skips := checkEnd2end("12-maestro-dispatch.sh", body)
	if len(findings) != 0 {
		t.Fatalf("a cluster-only script was failed: %v", findings)
	}
	if len(notes) == 0 {
		t.Fatal("a cluster-only script's cluster calls were not reported at all")
	}
	if len(skips) != 1 {
		t.Fatalf("want the skip inventoried, got %v", skips)
	}
}
