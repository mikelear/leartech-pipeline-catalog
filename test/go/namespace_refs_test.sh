#!/bin/sh
# namespace_refs_test.sh — a task does not name a cluster's namespace, and the list that
# still does only shrinks.
#
# WHY. A namespace is a fact about ONE cluster. The build cluster's staging world is
# jx-staging, its Tempo is in jx-observability, its classifier in jx-staging, its
# ChromaDB in ai-inference. A customer cluster has none of those names: its world is
# `staging`, its Tempo comes from config, its classifier is wherever its own values put
# it. So a task that hardcodes one is a task that works on the build cluster and breaks
# silently on a customer — the failure mode is a DNS name that does not resolve, inside a
# step whose error says nothing about a namespace.
#
# THE FIX BELONGS IN THE DATA. The cluster's own profile (sp-cluster-profile) is the
# ConfigMap SP renders into every pipeline namespace, and NOTHING in a task should name a
# namespace: a step points at a Service, and the namespace comes from the profile or from
# a value the release sets. Twelve values were measured from that profile already; this
# check is what stops the next hardcoded one being typed into a step.
#
# WHAT IT FLAGS, in a task's YAML on a line that is not a comment:
#   - an in-cluster URL naming the namespace:  http://svc.jx-staging.svc.cluster.local:8080
#   - a value that IS a namespace:             value: jx-staging
#   - a build-cluster paths:                   helmfiles/jx-staging/helmfile.yaml
#
# NOT FLAGGED: a namespace in prose. A comment saying "jx promote writes to jx-staging" is
# documentation, and a checker that flags its own documentation is the "counts mentions"
# defect the python gate records.
#
# THE RATCHET. test/go/namespace_refs.txt lists every task file that still hardcodes one,
# with the reason. A file NOT in the list may not gain one; a listed file that no longer
# does must have its line DELETED in the same PR. Both halves are failures, so the list
# can only shrink.
set -u
cd "$(dirname "$0")/../.." || exit 1

BASELINE=test/go/namespace_refs.txt
SELF=test/go/namespace_refs_test.sh
fail=0
note() { printf '  FAIL %s\n' "$1"; fail=$((fail + 1)); }

echo "=== no task names a cluster's namespace (ratchet) ==="

# The namespaces this estate's clusters actually have, and the shape they appear in.
# `jx` on its own is NOT in the list: it is in `.jx/variables.sh`, `jx promote` and
# `jx-cluster-config`, so matching it would flag the JX tool itself.
namespaces='jx-staging|jx-observability|ai-inference|jx-preproduction|jx-production'

# names_a_namespace <file> — 0 when a non-comment line hardcodes one.
names_a_namespace() {
  awk -v ns="$namespaces" '
    /^[[:space:]]*#/ { next }
    {
      line = $0
      sub(/#.*$/, "", line)
      # an in-cluster URL naming the namespace
      if (line ~ "\\." ns "\\.svc") found = 1
      # a `value:` (or `namespace:`) that IS a namespace
      if (line ~ "^[[:space:]]*(value|namespace):[[:space:]]*\"?(" ns ")\"?[[:space:]]*$") found = 1
      # the build-cluster world helmfile path
      if (line ~ "helmfiles/(" ns ")/") found = 1
    }
    END { exit !found }
  ' "$1"
}

listed() {
  grep -v '^#' "$BASELINE" 2>/dev/null | grep -v '^$' | cut -d'|' -f1
}

# where <file> — the offending lines, for the message.
where() {
  grep -nE "($namespaces)" "$1" | grep -vE '^[0-9]+:[[:space:]]*#' || true
}

# ── P1: nothing outside the baseline gains a namespace ──────────────────────────
scanned=0
for f in tasks/*/*.yaml tasks/*/*/*.yaml; do
  [ -f "$f" ] || continue
  [ "$f" = "$SELF" ] && continue
  scanned=$((scanned + 1))
  names_a_namespace "$f" || continue
  if ! listed | grep -qx "$f"; then
    note "$f names a cluster's namespace and is not in $BASELINE."
    where "$f" | sed 's/^/         /'
    printf '       A namespace is a fact about ONE cluster. Read it from sp-cluster-profile\n'
    printf '       (the values the profile already carries), or make it a chart value the\n'
    printf '       release sets — a customer cluster has `staging`, not `jx-staging`.\n'
    printf '       If it cannot be a value yet, record the file in the baseline with the reason.\n'
  fi
done

# ── P2: a baseline line whose file converted is stale, and must go ───────────────
while read -r f; do
  [ -n "$f" ] || continue
  if [ ! -f "$f" ]; then
    note "$f is listed in $BASELINE but does not exist (delete the line)"
  elif ! names_a_namespace "$f"; then
    note "$f no longer names a namespace but is still listed in $BASELINE"
    printf '       Delete its line: the baseline is a ratchet, and a stale line reads as debt.\n'
  fi
done <<EOF
$(listed)
EOF

# ── P3: the anchored count ───────────────────────────────────────────────────────
#
# A matcher regression reports "0 found, ok". Three files carry a hardcoded namespace
# today; if fewer are SEEN, this check is blind, not the catalog clean.
EXPECTED_MIN=3
seen=$(listed | while read -r f; do [ -f "$f" ] && names_a_namespace "$f" && echo "$f"; done | wc -l | tr -d ' ')
if [ "$seen" -lt "$EXPECTED_MIN" ]; then
  note "only $seen file(s) matched, expected at least $EXPECTED_MIN — the matcher is blind,"
  printf '       not the catalog clean. Fix the matcher, or lower this number in the same PR\n'
  printf '       as converting a file (and delete its baseline line).\n'
fi

if [ "$fail" -eq 0 ]; then
  echo "  ok   $scanned task file(s) scanned; $seen name a namespace, all listed and none new"
fi
exit "$fail"
