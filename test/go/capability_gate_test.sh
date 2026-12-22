#!/bin/sh
# capability_gate_test.sh — a step whose capability the cluster does not have must SAY SO.
#
# The catalog's tasks assume the build cluster's estate: a JX preview world, an ai-review
# gateway key, a preview URL for the dynamic scan, an environment for end2end. A customer
# cluster has none of them (config/features.yaml: previews: false), so on customer17's first
# real catalog PR (demo-rates#1) those steps FAILED for a reason that was not the code's:
# `preview 1`, `clear-stuck-release 1`, `ai-review CreateContainerConfigError`, `end2end
# -strict findings` — four red checks that told the agent nothing about its change.
#
# The gate: the cluster states what it can run in `CAPABILITIES` (sp-cluster-profile), and a
# step whose capability is absent reports `skipped: <what> — <why>` and exits 0. It does NOT
# report success: a green tick for a check that did not run is worse than a missing one
# (ADDING-A-CHECK.md: a check that cannot fail is a check that should not exist).
#
# The ratchet, both ways: a gated step that loses its gate fails here, and a gate that reads
# a key the profile does not carry fails too.
set -eu
cd "$(dirname "$0")/../.."

fail=0
bad() { echo "FAIL: $*"; fail=1; }
ok()  { echo "  ok   $*"; }

# 1. every gated step declares CAPABILITIES from sp-cluster-profile (optional: true — a
#    cluster without the ConfigMap has no capabilities, it must not fail to START).
for f in tasks/go/pullrequest.yaml tasks/angular/pullrequest.yaml \
         tasks/preview/clear-stuck-release.yaml tasks/ai-review/pullrequest.yaml \
         tasks/end2end/pullrequest.yaml tasks/security-scan/dynamic/pullrequest.yaml; do
  if grep -q 'name: sp-cluster-profile' "$f" && grep -q 'key: CAPABILITIES' "$f"; then
    ok "$f declares CAPABILITIES"
  else
    bad "$f has no CAPABILITIES keyRef: its gates would read an unset variable"
  fi
done

# 2. every gated step actually branches on it, and says `skipped:` when it does not apply.
for f in tasks/go/pullrequest.yaml tasks/angular/pullrequest.yaml \
         tasks/preview/clear-stuck-release.yaml tasks/ai-review/pullrequest.yaml \
         tasks/end2end/pullrequest.yaml tasks/security-scan/dynamic/pullrequest.yaml; do
  n=$(grep -c 'CAPABILITIES' "$f" || true)
  if [ "$n" -lt 2 ]; then
    bad "$f declares CAPABILITIES but never reads it"
    continue
  fi
  if grep -q 'skipped: ' "$f"; then ok "$f reports skipped"; else bad "$f never says skipped"; fi
  # an absent capability must EXIT 0, not fail: the check did not run, the code is not wrong
  if grep -A3 "\*) echo 'skipped:" "$f" | grep -q 'exit 0'; then
    ok "$f exits 0 when skipped"
  else
    bad "$f does not exit 0 on the skipped path"
  fi
done

# 3. the docker-config copy is conditional in the PR build steps: a customer's push credential
#    is the pod's own workload identity and /tekton/creds does not exist there (measured:
#    `cp: can't stat '/tekton/creds/.docker/config.json'`).
for f in tasks/go/pullrequest.yaml tasks/angular/pullrequest.yaml; do
  if grep -q 'if \[ -f /tekton/creds/.docker/config.json \]' "$f"; then
    ok "$f copies the docker config only when it exists"
  else
    bad "$f copies /tekton/creds/.docker/config.json unconditionally"
  fi
done

# 4. ai-review must not fail to START: every secretKeyRef it mounts is optional, and an empty
#    gateway key is a skipped check rather than a reviewer calling the gateway with no key.
if grep -A3 'name: ai-review-api-keys' tasks/ai-review/pullrequest.yaml | grep -q 'optional: true'; then
  ok "ai-review's key secret is optional"
else
  bad "ai-review mounts ai-review-api-keys without optional: true: the pod never starts"
fi
if grep -q 'skipped: ai-review — the gateway key is empty' tasks/ai-review/pullrequest.yaml; then
  ok "ai-review skips when its key is absent"
else
  bad "ai-review does not check AI_GATEWAY_API_KEY"
fi

# 5. every embedded script still parses, gate or no gate.
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
for f in tasks/go/pullrequest.yaml tasks/angular/pullrequest.yaml \
         tasks/preview/clear-stuck-release.yaml tasks/ai-review/pullrequest.yaml \
         tasks/end2end/pullrequest.yaml; do
  n=0
  awk -v dir="$tmp" -v tag="$(basename $(dirname $f))" '
    BEGIN { indent = -1; inblk = 0 }
    /^[[:space:]]*script: \|[[:space:]]*$/ {
      inblk = 1; n++; file = dir "/" tag "_" n ".sh"
      match($0, /^[[:space:]]*/); indent = RLENGTH + 2; next
    }
    inblk {
      line = $0
      match(line, /^[[:space:]]*/)
      if (line !~ /^[[:space:]]*$/ && RLENGTH < indent) { inblk = 0; next }
      print substr(line, indent + 1) > file
    }
  ' "$f"
  for s in "$tmp/${HOSTNAME:-x}"*; do :; done
  for s in "$tmp"/"$(basename $(dirname $f))"_*.sh; do
    [ -f "$s" ] || continue
    [ "$(wc -l < "$s" | tr -d ' ')" -ge 2 ] || continue
    if bash -n "$s" 2>"$tmp/err"; then :; else bad "$f script does not parse: $(head -1 "$tmp/err")"; fi
  done
done
ok "every embedded script parses"

if [ "$fail" -ne 0 ]; then
  echo "FAIL: the capability gates are not in place"
  exit 1
fi
echo "==> capability gates: a step without its capability reports skipped, and never green"
