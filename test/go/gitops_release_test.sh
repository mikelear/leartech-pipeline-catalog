#!/bin/sh
# gitops-release: the CUSTOMER's release task must take every cluster fact from the cluster.
#
# The other release tasks here are the build cluster's JX release, and they carry the build
# cluster's registry, its Hydra host and its `platform-promote` worlds. A task copied from them
# for a customer would pass on the build cluster and fail on every customer with an error that
# names neither the ConfigMap nor the key — which is exactly how customer17's first release went
# red (kaniko destination `//demo-rates:...` -> docker.io UNAUTHORIZED; prpost 401).
#
# The ratchet: a new task whose values are literals passes review and then fails on the second
# cluster. Each check below is one of those literals.
set -eu
cd "$(dirname "$0")/../.."

task=tasks/gitops-release/release.yaml
fail=0
bad() { echo "FAIL: $*"; fail=1; }
ok() { echo "  ok   $*"; }

if [ ! -f "$task" ]; then
  echo "FAIL: $task does not exist"
  exit 1
fi

# 1. the cluster's facts come from the profile ConfigMap, not from literals.
if grep -q 'name: sp-cluster-profile' "$task"; then ok "reads sp-cluster-profile"; else bad "$task does not read sp-cluster-profile"; fi
for key in GITOPS_REPOS PUSH_CONTAINER_REGISTRY DOCKER_REGISTRY_ORG DOMAIN CLUSTER_ID AUTH_SERVER_URL FORGE_API_URL; do
  if grep -q "key: $key" "$task"; then ok "profile key $key"; else bad "profile key $key is not read"; fi
done

# 2. no build-cluster fact may appear as a value.
# image and uses: references name our own public artefacts and are not cluster facts.
for lit in 'hydra-sp-infra.jx.leartech.com' 'product-first' 'us-central1-docker.pkg.dev' 'jx.leartech.com'; do
  if grep -v -e 'image:' -e 'ghcr.io' -e 'uses:' "$task" | grep -q "$lit"; then
    bad "$task carries the build cluster's fact: $lit"
  else
    ok "no literal $lit"
  fi
done

# 3. the image destination is composed from the profile's two keys.
if grep -q 'PUSH_CONTAINER_REGISTRY/\$DOCKER_REGISTRY_ORG/\$APP_NAME:\$VERSION' "$task"; then
  ok "kaniko destination is composed from the profile"
else
  bad "kaniko destination is not \$PUSH_CONTAINER_REGISTRY/\$DOCKER_REGISTRY_ORG/\$APP_NAME:\$VERSION"
fi

# 4. the docker-config copy is conditional: on a customer the push credential is the pod's own
#    workload identity and /tekton/creds does not exist (measured: `cp: can't stat`).
if grep -q 'if \[ -f /tekton/creds/.docker/config.json \]' "$task"; then
  ok "the docker-config copy is conditional"
else
  bad "the docker-config copy is unconditional: a pod with no /tekton/creds fails before kaniko starts"
fi

# 5. the pull request and the comment go through forge-api, with the forge host header: a
#    Forgejo repo answers 404 to forge-api without it.
if grep -q '/pulls' "$task" && grep -q 'X-Forge-Host' "$task"; then
  ok "the promote pull request goes through forge-api with X-Forge-Host"
else
  bad "the promote does not open its pull request through forge-api (or omits X-Forge-Host)"
fi
if grep -q 'issues/\${num}/comments' "$task"; then ok "the announce comments on the promote PR"; else bad "no announce comment"; fi

# 6. the version is read from the gitops pin, and the first release is 0.1.0 — the pin of a
#    service that has never released is the chart default, which is not a release version.
if grep -q 'helmfiles/\${env}/\${svc}.yaml' "$task"; then ok "the pin is read from the gitops helmfile"; else bad "the version is not read from the gitops pin"; fi
if grep -q 'new=0.1.0' "$task"; then ok "a non-release pin yields 0.1.0"; else bad "no 0.1.0 floor"; fi

# 6b. the CHART is published: the gitops helmfile entry deploys the chart, so a release that
#     pushes only the image leaves the Deployment on its previous version. Measured on
#     customer17 (demo-rates 0.0.1): the images drained, the promote PR merged, Argo synced, and
#     the namespace still had no Deployment — nothing had ever pushed the chart.
if grep -q 'helm push' "$task" && grep -q 'helm package' "$task"; then
  ok "the release publishes the service's chart"
else
  bad "no chart publish: the gitops entry deploys a chart, so the Deployment would never move"
fi
if grep -q 'CHART_REPOSITORY' "$task" && grep -q 'key: CHART_REPOSITORY' "$task"; then
  ok "the chart destination comes from the profile"
else
  bad "the chart destination is not read from sp-cluster-profile"
fi
if grep -q 'image.tag' "$task" && grep -q 'appVersion' "$task"; then
  ok "the packaged chart is stamped with the version and the image"
else
  bad "the chart is packaged without version/appVersion/image stamping"
fi
# a pin of 0.0.0 is "never released yet" — the first release is 0.1.0, not 0.0.1
if grep -q '0.0.0|"") new=0.1.0' "$task"; then
  ok "a 0.0.0 pin yields 0.1.0"
else
  bad "a 0.0.0 pin would yield 0.0.1 — the placeholder is not a release version"
fi

# 6c. the promote PUSH survives a re-run of the same version: the release branch may already
#     exist on origin (an empty commit, or a second merge before the promote PR was merged), and
#     a plain push is then a non-fast-forward rejection that fails the whole release (measured on
#     customer17's demo-board 0.1.2).
if grep -q 'git push -q --force origin "release/' "$task"; then
  ok "a rejected promote push is retried --force"
else
  bad "the promote push is not retried --force: a re-run of the same version fails the release"
fi

# 6d. the DEFAULT issuer is the customer's SYSTEMS plane. A Plan's SPA signs in against
#     sp-plan-infra's Hydra while the API used to default to the platform plane, so the token
#     was minted by one issuer and verified against another (measured on customer17: demo-board
#     authority hydra-sp-plan-infra vs demo-rates LEARTECH_AUTH_ISSUER hydra-sp-infra).
if grep -q 'SYSTEMS_AUTH_SERVER_URL:-\$AUTH_SERVER_URL' "$task"; then
  ok "the default issuer is SYSTEMS_AUTH_SERVER_URL (falls back to the platform plane)"
else
  bad "auth.issuer defaults to the platform plane: a Plan SPA on the systems Hydra gets 401"
fi

# 7. every embedded script parses. The pipeline cannot tell a broken script from a red build.
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
n=0
awk -v dir="$tmp" '
  /^[[:space:]]*script: \|[[:space:]]*$/ { inblk=1; n++; file=dir "/s" n ".sh"; next }
  inblk {
    if ($0 ~ /^[[:space:]]*$/ || match($0, /^[[:space:]]*/)) {
      if ($0 !~ /^[[:space:]]*$/ && length(substr($0, 1, index($0, substr($0, length($0)+1)) )) == 0) {}
    }
    line=$0
    match(line, /^[[:space:]]*/)
    if (RLENGTH < indent) { inblk=0; next }
    print substr(line, indent+1) > file
  }
  /^[[:space:]]*- image:/ && inblk { inblk=0 }
  BEGIN { indent=-1 }
  /^[[:space:]]*script: \|[[:space:]]*$/ { match($0, /^[[:space:]]*/); indent=RLENGTH+2 }
' "$task"
for f in "$tmp"/s*.sh; do
  [ -f "$f" ] || continue
  n=$(wc -l < "$f" | tr -d ' ')
  if [ "$n" -lt 2 ]; then continue; fi
  if bash -n "$f" 2>"$tmp/err"; then ok "script parses ($n lines)"; else bad "script does not parse: $(head -1 "$tmp/err")"; fi
done

if [ "$fail" -ne 0 ]; then
  echo "FAIL: gitops-release is not cluster-neutral"
  exit 1
fi
echo "==> gitops-release: every cluster fact comes from sp-cluster-profile, and every script parses"
