# The chart standard, and how each rule is proven

A chart in this estate is not "a chart we lint". Every rule below exists because something in this
estate broke in exactly that way, and each one names **what proves it** — because a rule nobody can
test is a rule that holds until the first person who has not read this file.

Three tiers, deliberately separate. A chart can fail tier 1 and pass tier 3; they answer different
questions and the reports must not blur them.

| tier | question | runs where | fails the PR |
|---|---|---|---|
| **1 — neutral** | is this a valid, deployable chart at all? | render only | yes |
| **2 — Ship Proven standard** | does it follow *our* contract? | render + source | yes |
| **3 — the target** | would **this cluster** accept it, in this order? | live API server | no (report), then yes once the estate is clean |

The split matters because tiers 1 and 3 are portable — another cluster, another operator, another
GitOps tool — while tier 2 is ours. Mixing them produces a gate that cannot be reused and a report
nobody can act on.

## Tier 1 — neutral, no Ship Proven knowledge

Nothing below mentions `leartech-secrets`, a namespace we own, or a store of ours.

| check | proves |
|---|---|
| `helm dependency build` + `helm lint` | the chart parses, values satisfy the schema |
| render under **three** value sets: empty, `.Values` defaults, a full example | the chart has no accidental required-ness and no crash on empty |
| `kubeconform -strict` on the render | the manifests are valid against a real API schema, not just YAML |
| no object with an empty `metadata.name` after render | a value was missing and templated to nothing — the most common silent break |
| `tests/go.mod` present and its tests pass | **the chart has executable checks at all** (see "Requiring the proof" below) |

The last row is the one this estate lacks: `jx-build-cluster-gsm` has **35 charts and zero
`tests/`**. The catalog already ships a `chart-tests` step (`tasks/helm/pullrequest.yaml`) that
runs a repo's Go chart tests — but it treats `no tests/go.mod` as a pass with a note, so a repo
with no checks is indistinguishable from a repo whose checks passed.

## Tier 2 — the Ship Proven standard

### S1 — never name a store in a default, and no `| default` either

```yaml
# fails: renders "leartech-secrets" when nobody said so
{{- $store := .Values.clusterStore | default "leartech-secrets" }}
```

The store is a **required value, supplied from `config/secrets.yaml`**. A default hides the fact
that the chart was deployed without the value, and it hides it at exactly the moment the value is
wrong: `leartech-console-api`'s ExternalSecret defaults to `cluster-secret-store`, which does not
exist on this cluster, and the failure surfaces as `could not get secret data from provider` on an
object that reads correctly.

**Proven by a negative render:** `helm template` with the store value **unset** must FAIL. A chart
that renders without it has a default somewhere. This is why the check cannot be a static scan: the
only evidence that a value is required is that its absence breaks the render.

### S2 — `creationPolicy: Owner`

Every `ExternalSecret` sets it. `Merge`/`None` leaves an orphaned Secret behind when the ExternalSecret
is deleted, and an orphan is worse than a missing secret because the pod starts.

**Proven by:** render assert — every `kind: ExternalSecret` has `spec.target.creationPolicy == Owner`.

### S3 — one credential, one ExternalSecret, one namespace

Two objects must never claim the same Secret. This is the rule the estate just paid for: a chart
whose `creationPolicy: Owner` secret name is **a value** can collide with another chart that owns
the same name, and ESO's ownership then flips between reconciles — the secret churns, and whichever
consumer reads it mid-flip gets an empty value.

**Proven by:** render assert over the *whole repo* — collect every `ExternalSecret.spec.target.name`
(with its namespace) across all charts and fail on a duplicate. Also assert that no ExternalSecret
and no plain `Secret` in a chart share a name unless the file says why (`sp-proven.io/owners`
annotation), which is the shape `sp-infra-resources` already uses for the one legitimate
two-owner secret in the estate.

### S4 — a `template:` must enumerate all outputs

ESO **drops `spec.data` entirely** once `template.data` exists. So a `template` that names two of
three keys silently drops the third — no error, no empty field, the key is simply absent and the
consumer's own `required`/`?` catches it somewhere else.

**Proven by:** render assert — an ExternalSecret with `spec.template.data` must have a `spec.template`
whose keys cover the union of what its `data`/`dataFrom` produce, or must not carry `data` at all.
The simple, honest form: **never both `spec.data` and `spec.template.data` in one object** (no chart
in this estate needs both), and if `template.data` exists, assert its keys are non-empty.

### S5 — no secret material in values, including `todo` placeholders

`password: todo` is not a placeholder, it is a credential that will be deployed. The autogenerated
`jx-values.yaml` files carry `todo` for JX's own secrets; a chart of ours must not.

**Proven by:** source scan of `values.yaml`, `configs/`, and any `*.gotmpl` next to them, for a
`password|secret|token|clientSecret|apiKey` key with a literal value, plus a deny-list containing
`todo`, `changeme`, `xxx`.

### S6 — never set the Workload Identity annotation

```yaml
iam.gke.io/gcp-service-account: {{ .Values.serviceAccount.gcpServiceAccount }}
```

That annotation is set by **`terraform output`**, after the KSA exists, per cluster. A chart that
templates it puts a value in git that is only right for one cluster and one project, and the failure
is a permission error at runtime that reads like a code bug. Four charts in this repo do it today
(`blockchain-spike`, `ai-training-resources`, `ai-inference-resources`, `forge-keeper`).

**Proven by:** render assert — no rendered object carries `iam.gke.io/gcp-service-account`.

### S7 — fail loudly at start

A pod that starts without its credential and 401s every request is worse than one that crash-loops:
the rollout succeeds and the incident lands on whoever calls it. `leartech-auth-service`'s readiness
gate is the model.

**Proven by:** not renderable. It is a **chart test** (tier 1's `tests/go.mod`) asserting the
deployment mounts the secret with `optional: false`, or a live check that the pod is not Ready with
the secret removed. Design rules like this one are why tier 1 requires *executable* checks.

### S11/S12 — an origin allow-list is an admission policy, not a pointer

```yaml
# S11: fails OPEN — every origin admitted, and invalid with credentials
cors: { allowedOrigins: ["*"] }

# S12: fails CLOSED — matches neither a preview nor a customer's host
leartech-console-api:
  wsOriginPatterns: ["https://leartech-sp-web-ship-proven.jx.leartech.com"]
```

**Why this is not S10, which deliberately ignores hostnames.** Our own FQDNs under
`mcp.host`, `previewBaseUrl` and in ingress defaults are estate furniture: they name a
backend, and a customer's override replaces them without changing behaviour. An origin
allow-list decides **which browser pages may talk to an authenticated API**, so a wrong
entry does not quietly point elsewhere — it admits someone or blocks the real UI.

| | failure | what a person sees |
|---|---|---|
| **S11** wildcard (`*`, `https://*`, `*.x.y`) | fails OPEN | nothing, until someone notices `Access-Control-Allow-Origin: *` is invalid with credentials, or that another site can open an authenticated WebSocket |
| **S12** literal origin | fails CLOSED | the pod is healthy, `/health/ready` is 200, and every browser request is blocked |

**The correct shape, and both reactive services already use it:** default the list
empty, and `required` it in the template so a deploy that forgets it fails at render
rather than at runtime.

```yaml
wsOriginPatterns: []                       # values.yaml
---
value: {{ required "wsOriginPatterns is required" (join "," .Values.wsOriginPatterns) | quote }}
```

An empty list is a deploy's job, exactly as S10 treats an empty project. A templated
value (`{{ .Values.jxRequirements.ingress.domain }}`) is also silent, because a chart
that DERIVES its own origin is doing the right thing.

**Where it runs:** the same entry point as S10 — `chartstd -tenant <chartDir>` in
`tasks/helm`, which every umbrella's PR pipeline uses. A rule with no caller is how four
tools in this repo sat unrun for weeks (`#351`).

**Measured when it landed** (74 charts swept): 3 hits, one of them the exact defect
S10 could not see — `leartech-ship-proven-umbrella` shipping
`leartech-console-api.wsOriginPatterns: [https://leartech-sp-web-ship-proven.jx.leartech.com]`
to every customer.

### S13 — one signing posture, and the deploy chooses it

```yaml
# fires: BOTH, so the key silently wins and `signerEmail` is dead code
gcs: { bucket: artifacts, secretName: gcs-key, signerEmail: writer@proj.iam.gserviceaccount.com }

# fires: a bucket this chart can never sign, so every deployment crash-loops
gcs: { bucket: artifacts, secretName: "", signerEmail: "" }
```

**Where it came from.** `artifact-api#46` made keyless V4 signing possible (`iam.signBlob`
as a GSA) next to the historical key-file path. Both are legitimate; **a chart that
accepts both at once is not.** The SDK signs off the mounted key whenever there is one, so
`signerEmail` is inert in every deployment that inherits the default — and removing the
mount is the moment the keyless path first runs, in production. That is precisely the
failure the artifact-api work removed, and a released default is how it comes back.

The other half fails the opposite way: a bucket with no signing posture cannot serve a URL,
so the store's fail-fast turns every pod into a crash-loop. The fail-fast is correct; a
chart shipping a configuration that can *only* crash is not.

**The correct default for a released chart is empty** — bucket, posture, and project — and
the deploy supplies them, exactly as S10 treats a project. Our own overlay supplies one
posture:

```yaml
# jx-build-cluster-gsm/helmfiles/ship-proven/configs/umbrella.yaml.gotmpl
leartech-artifact-api:
  gcs: { bucket: artifacts-product-first, project: product-first }
  #   signerEmail: …   OR   secretName: …      one, never both
```

**Scope, and it was narrowed by measurement.** The rule only judges a stanza that
*declares* a signing mechanism (`secretName` or `signerEmail` present, even if empty). An
estate sweep found S13 firing on three SOAR charts whose credential is spelled
`credentialSecretRef` — a different thing on a different path — and the fix was to require
the declaration rather than to teach the rule every spelling it might meet. After that:
**0 of 74 estate charts**.

**Runs in** the same entry point as S10–S12 (`chartstd -tenant <chartDir>` in
`tasks/helm`), so the rule exists *before* step 4 of `artifact-api#46` flips the chart's
default — the order that issue asked for.

### S14 — a service the browser is pointed at must also be a service its token is for

```yaml
# fires: `clusterApi` points the console at cluster-api …
config:
  api: ""
  clusterApi: ""
  auth:
    audiences: [leartech-billing-service]        # … and no token will ever carry
    scope: "openid profile email leartechapi"    #     aud=leartech-cluster-service
```

**Why this is not S12.** S12 is a chart that blocks the browser with a wrong *origin*; S14
is a chart that points the browser at a service whose token it never asks for. Both fail
only in the browser, both leave a healthy pod, and both are fixed by the deploy — but S14
spans three files in two repos (the SPA's config, the auth-service client's allow-list, the
API's own audience), and a person adding a screen to a console touches exactly one of them.

**The contract, declared once per service:**

```yaml
config:
  api: ""
  clusterApi: ""
  auth:
    audiences: [leartech-billing-service, leartech-cluster-service]
    scope: "openid profile email leartechapi leartechapi:billing:write leartechapi:cluster:write"
  services:
    billing:
      baseUrl: api
      audience: leartech-billing-service
      scopes: [leartechapi:billing:write]
    cluster:
      baseUrl: clusterApi
      audience: leartech-cluster-service
      scopes: [leartechapi:cluster:write]
```

The rule then checks the three ways it drifts apart: a `*Api`/`*Url` config key with no
`config.services` entry (the browser is pointed somewhere nothing describes), an audience
absent from `config.auth.audiences` (the token never carries it), and a scope absent from
`config.auth.scope` (the API refuses the capability).

`baseUrl` may be empty — that deploy does not use the service. The audience and scopes are
still required: they are the contract, not the address, and the empty default is exactly
where the next override sets a URL.

**Where it came from.** The control cluster, 2026-12-02. `billing-web`'s SPA was pointed at
`cluster-api` while requesting `aud=leartech-billing-service` only, so the console's cluster
screens could not authenticate however correct `cluster-api` was — and the same afternoon's
CORS defect sat on top of it, one layer out: the chart rendered
`LEARTECH_CORS_ALLOWED_ORIGINS` for hours while no Go file read it. Both are one shape,
*value set on one side, nothing reads it on the other*, and both are now checked.

**Known gap, stated rather than implied.** This rule reads the chart's `values.yaml`. What
the *render* carries is checked by the chart's own tests, and what the cluster's Hydra
client actually allows is checked by `leartech-auth-service`'s audience-intersection tests.
Three rules, three halves of one contract — the seam is where the estate keeps losing
tokens.

### S15 — an umbrella appends to a subchart's policy list; it never re-declares it

```yaml
# fires: four audiences REPLACE the seventeen the subchart declares
leartech-auth-service:
  oauth:
    frontend:
      audiences:
      - leartech-auth-service
      - leartech-billing-service
      - leartech-ai-gateway
      - https://leartech-mcp-servers-public-ship-proven.jx.leartech.com
```

**Why this is not "an overlay overriding a default".** Helm replaces a list, so the four
entries above are not four additions — they are the *whole* list, and the thirteen the
subchart names are gone. It stays that way through every future release: a default added
later never arrives. On the build cluster, 2026-12-03, that is precisely how the console
lost `aud=leartech-cluster-service` — the subchart declared seventeen and the client held
five, and the browser's one broken screen was refused at `/oauth2/authorize`, before any
service was called.

**Why only policy lists, and only these names.** An overlay legitimately replaces plenty of
lists: `tolerations`, `nodeSelector`, `imagePullSecrets`, `env`. "The overlay wins" is the
intent there. The lists S15 judges are admission policies — the same class S11/S12 guards
inside a single chart: who may call, and what a caller may ask for. Replacing one does not
conflict, it silently narrows. The set is closed on purpose: `audience(s)`, `scopes`,
`allowedOrigins`, `extraAcceptedAudiences`, `wsOriginPatterns`, `allowedNamespaces`,
`allowedScopes`, `allowedAudiences`, `allowedRedirectUris`.

**The correct shape** is an append-only slot on the subchart, or a subchart default complete
enough that the umbrella need not name the key at all:

```yaml
# the subchart offers the slot …
leartech-auth-service:
  oauth:
    frontend:
      extraAudiences: [...]     # unioned with its defaults, de-duplicated
      extraScopes: [...]
```

**A subchart that defaults the list EMPTY and requires it in its template is not this
defect** — that is the documented contract from S12, and the rule stays silent on it.

**Measured when it landed** (the umbrellas, with their subcharts vendored): 2 repositories
fired — `leartech-infra-umbrella` (4 audiences replacing 17, and a 15-scope list replacing 5)
and `leartech-ship-proven-umbrella` (`leartech-sp-web.config.auth.audiences`). Both then
fixed by switching to the append-only slots. `leartech-ai-gateway-umbrella` and
`leartech-forge-umbrella` were clean.

**Where it runs:** the same `chartstd -tenant <chartDir>` entry point as S10–S14. It reads
the subchart's own `values.yaml` out of `charts/`, so a vendored dependency is compared
against the defaults that dependency actually ships — not against a copy in this file.

## Tier 3 — the target

Everything above is true of a chart sitting on a laptop. None of it answers "would **this** cluster
accept it, in this order". Two faults in `leartech-preview-infrastructure` were invisible to every
static tool: a migration Helm hook that deadlocked before its own PostgreSQL existed, and an http
issuer Hydra refuses at startup. Both rendered cleanly.

Tier 3 needs an engine that renders, orders and applies — `argocd-tools` (jx-build-cluster-gsm
#3174). Two checks, and they are the same command at different depths:

```
argocd app diff        --local <chart> --server ...   # rendered vs live: what would change
argocd app sync --dry-run --local <chart>             # would the API server ACCEPT it, in order
```

`--server-side --dry-run` also runs the admission chain, so **Kyverno decides** — which is how
`audit-run-as-nonroot` and the KES-denial policy become part of the PR rather than a surprise at
boot.

Two rules for this tier:

1. **It is opt-in by what the repo actually has.** If `preview/helmfile.yaml.gotmpl` exists, the repo
   deploys in CI, so run the dry-run against the preview namespace. If it does not, run against a
   scratch namespace or skip — and say which. A chart that never deploys is not proven by a
   dry-run into nowhere, and a check that quietly does nothing is the failure mode this estate
   keeps re-learning.
2. **Report first, gate later.** Run it on every PR and post the result; make it blocking only once
   the estate is clean, or the first PR it blocks is one nobody can fix in that PR.

## The console-api case, as the canonical fixture

`leartech-console-api` renders

```yaml
name: {{ .Values.database.externalSecret.storeRef | default "cluster-secret-store" }}   # S1
name: {{ .Values.database.secretName }}                                                # S3
creationPolicy: Owner                                                                  # S2 is honoured
```

Three rules in one file: the store falls back to a name that does not exist on this cluster, and the
secret name is a value, so an override can make it claim a Secret another chart already owns. It is
the first **tier-2 fixture** (`go/chartstd/testdata/console-api-default-store`) and the first
**tier-3 case**: a dry-run sync would have shown the collision at PR time, because the cluster
already holds the object.

## Requiring the proof

The catalog's `chart-tests` step already exists and runs a repo's Go chart tests. Two changes make it
a gate rather than a note:

- **no `tests/go.mod` fails** for a repo whose PR touches `charts/`, with the exemption written in
  the chart itself (`# chart-standard: no-tests <reason>`) rather than a global allow-list. The
  estate has 35 charts and 0 test suites; that number is the finding.
- the standard expects a **fixture per rule**: a chart that fails one rule for one reason. A rule
  whose failure has never been observed is a rule nobody has tested.


## Sibling gate: the status context a consumer declares

The chart standard judges a chart. This one judges the **chain from a status a PR
shows to the comment that explains it**, which lives across two repos:

```
consumer .lighthouse/jenkins-x/triggers.yaml  context: "audit"
  -> source audit.yaml --uses--> tasks/dotnet-audit/pullrequest.yaml
    -> that task posts nothing
```

Measured on `leartech-dotnet-service-template` (2026-11-18): **`pr`, `lint` and
`audit` are served by tasks that post no comment at all**, so a red one shows only
Lighthouse's generic "the following test failed" — the `console-api#31` shape,
generalised to three checks on every PR in that repo.

`go/triggersync` walks the three hops and reports:

| finding | means |
|---|---|
| context served by a task that posts under another `-check` | the comment exists and its marker names something no status carries |
| context served by a task that posts nothing | a red check with no explanation |
| duplicate context | two checks share one status; whichever finishes last decides the colour |
| source file missing | the status never runs, and reads as a failed check |
| `NOTE` (not a failure) | the task posts **inside its image** (`security-tools`, `ai-review`); unverified rather than absent |

Run it where the triggers file is: `triggersync -repo . -catalog <checkout>`. A
`NOTE` is deliberately not a failure — a checker that cries wolf is switched off
within a week, which is the lesson of every rule that had to be narrowed here.

### S8 — a boolean gate must not be written through sprig's `default`

```yaml
{{- if and .Values.database.enabled (.Values.database.externalSecret.enabled | default true) }}
```

`sprig`'s `default` returns the fallback when the value is **empty**, and `false` is
empty. So `database.externalSecret.enabled: false` evaluates to **true** and the object
renders anyway: the option is inexpressible. Measured on a three-line chart:

```
a: {{ if (.Values.enabled | default true) }}RENDERS{{ else }}SKIPPED{{ end }}   -> RENDERS
b: {{ if .Values.enabled }}RENDERS{{ else }}SKIPPED{{ end }}                    -> SKIPPED
c: {{ if ne (toString .Values.enabled) "false" }}RENDERS{{ else }}SKIPPED{{ end }} -> SKIPPED
```

Found in `leartech-console-api` (`mikelear/leartech-console-api#32`), where it cost
**three days of a whole world not syncing**: three places set `enabled: false` in the
belief it worked, and nothing could override the value from outside — `helm template -f`
with the value, a helmfile `set:`, and a dedicated values file all rendered unchanged.
The visible symptom was `secret "leartech-console-api-db" not found`, which reads as a
GSM problem.

**Proven by a source rule** (`-templates`), because the bug is invisible in the render the
author looked at: they set the value they believed in and the object agreed with the
default either way.

### S9 — a workload's `serviceAccountName` must be an account the render creates

```yaml
serviceAccountName: lighthouse-keeper   # exists in the BUILD cluster's forgejo namespace, nowhere else
```

`leartech-forge-umbrella` shipped this in a subchart. On a customer cluster the ReplicaSet
could not create a pod **at all**:

```
Error creating: pods "forge-webhooks-79496874bb-" is forbidden:
  error looking up service account forgejo/lighthouse-keeper:
  serviceaccount "lighthouse-keeper" not found
```

and the Deployment sat at `0/1` for 35 minutes until `ProgressDeadlineExceeded` — a
**packaging** error reported as a **rollout** failure, which is why it took a deploy to
find.

`serviceAccountName` is the strongest case for this rule and the reason it is not just a
warning: it has no legitimate runtime-minted form. A chart naming an account it does not
ship is a chart that works on exactly one cluster.

### S10 — `envFrom` and volume sources are REPORTED, not failed

The same defect one layer down, and worse to diagnose: the pod **starts** and then cannot
read what it mounts.

| reference | must be created by the render |
|---|---|
| `containers[]/initContainers[].envFrom[].secretRef.name` | a `Secret` |
| `containers[]/initContainers[].envFrom[].configMapRef.name` | a `ConfigMap` |
| `volumes[].secret.secretName` | a `Secret` |
| `volumes[].configMap.name` | a `ConfigMap` |

A source marked `optional: true` is **not** a hard reference and is not checked — the
control fixture in `testdata/uncreated-envfrom` carries one, because a rule that ignored
`optional` would fail a correct chart.

**Severity: a note, not a finding, and the reason is measured.** One chart's render cannot
tell *"a sibling release in this same namespace ships it"* from *"nobody ships it"*.
`leartech-infra-umbrella`, rendered with its components ON, mounts Secret `auth-postgresql`
and Secret `auth-mongodb` — both provisioned by an `ExternalSecret` owned by a **different
chart** in that namespace (`auth-resources`). As a failure, S10 reported two findings on a
chart that is right; a checker that cries wolf is switched off within a week.

So **S9 fails and S10 reports**, and the asymmetry is the point: `serviceAccountName` has no
runtime-minted form and no cross-release owner — an account the chart does not ship is an
account only one cluster has. A Secret can legitimately belong to the namespace.

### The escape hatch, and why it needs a reason

Some references *are* runtime-minted: cert-manager's webhook CA, envoy-gateway's
self-signed material. Those declare it on the referencing object:

```yaml
metadata:
  annotations:
    chart-standard/allow-uncreated: "ServiceAccount/cert-manager-webhook — minted by cert-manager's ca-injector at first reconcile"
```

The annotation names the object **and** the reason, and `chartstd` prints it as a `note`
with the reason attached, so the exemption is auditable rather than absent. An entry
without a reason does not exempt anything — the same posture `.authprofile`,
`orphan_tools.txt` and `.authconformance` take everywhere else in this estate.

`sp-cluster-gitops/scripts/check-secret-mounts.py` enforces the same property across
**worlds**, with an allow-list and a reason per entry. S9/S10 are that rule at the
**chart** layer, where it prevents the chart being published at all.

### A chart that renders nothing is not a clean chart

`helm template` on an umbrella whose every component is gated `enabled: false` emits **one
newline**. `chartstd` already refuses that render outright —

```
chartstd: … rendered no objects. This tool cannot pass vacuously — a render that produces
nothing means the render command is wrong, not that the chart is clean
```

— so the remaining gap is not a rule, it is **coverage**: `leartech-forge-umbrella` did not
run the chart-standard task at all (`.lighthouse/jenkins-x/` held the helm task, whose steps
are `helm lint` plus the repo's own Go tests; `helm template` was not part of it). A rule
cannot fire in a pipeline that never starts. That is checked at the estate level instead,
where a repo can be seen from outside itself.

### T1/T2 — an off-switch must be proven by rendering it off

S8 catches the *spelling* of the bug in #32. It cannot catch the class: any chart
whose off-switch does nothing, whatever the reason. The only evidence that survives
an author believing the switch works is **rendering both ways and comparing**.

So a chart declares its switches next to itself:

```yaml
# charts/<chart>/chart-standard-toggles.yaml
toggles:
  - path: database.externalSecret.enabled
    off: "false"
    removes: ExternalSecret/leartech-console-api-db
    why: console-api#32 — the switch must actually remove it
```

the task renders `--set-string <path>=<off>` per toggle, and `chartstd` asserts:

| rule | finding |
|---|---|
| **T1** | the declared object is not in the DEFAULT render — the declaration is stale, or the default already has it off and nothing is proven |
| **T2** | the object is **still there** with the switch off — the value cannot express the off state (`console-api#32` verbatim) |
| **T3** (note) | an `*.enabled` key in `values.yaml` that no declaration covers: an off-switch nobody has flipped in a test |

T3 is deliberately a note. Every chart in this estate has undeclared switches, and
the useful first step is to make them **countable** rather than to red everything.

### S17 — a subPath mount must carry a checksum, or the config never reaches the pod

```yaml
volumeMounts:
  - name: runtime-config
    mountPath: /usr/share/nginx/html/api.conf.json
    subPath: api.conf.json          # kubelet NEVER refreshes this
```

kubelet refreshes a mounted ConfigMap's files on its sync TTL — **except** a `subPath`
mount, which is a bind of the file as it stood when the container started. So the object
the chart renders and the bytes the pod serves can differ indefinitely, and the pod is
Ready the whole time.

Measured on customer17, 2026-12-14. `leartech-sp-web`'s ConfigMap was synced and correct
(`authority: https://hydra-sp-infra.customer17.shipproven.com`), the pod served the
previous one (`…jx.leartech.com`), and the browser reported a **CORS error on
`/.well-known/openid-configuration`** — the SPA was calling the build cluster's Hydra,
which does not answer for that origin. A `rollout restart` fixed it and nothing in the
chart would have.

The fix is the standard Helm checksum annotation on the pod template:

```yaml
spec:
  template:
    metadata:
      annotations:
        checksum/config: {{ include (print $.Template.BasePath "/config-configmap.yaml") . | sha256sum }}
```

which changes the template hash and so replaces the pods.

**Proven by a render rule**: a workload whose container mounts a ConfigMap or Secret
volume with `subPath`, on a pod template with no `checksum/` annotation.

Eight charts in the estate had the mount and none had the annotation:
`leartech-sp-web`, `leartech-auth-ui`, `leartech-auth-admin-ui`,
`leartech-ship-proven-website`, `leartech-mortgagesourcing-web` (all five cut from
`leartech-angular-service-template`), and `leartech-maestro-service`,
`leartech-mcp-connector`, `leartech-sc-event-listener(s)`.
