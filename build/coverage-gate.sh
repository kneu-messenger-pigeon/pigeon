#!/usr/bin/env bash
# Checks the test coverage of each unit, a directory under pkg/, services/ or testing/,
# against its threshold: 100% (0 under testing/, where the tests drive real systems).
# As the per-repository CI did with `go test .`, only the statements of the unit's own
# package count, not those of its subpackages.
#
#   go test -tags test -coverprofile coverage.out -covermode atomic ./...
#   build/coverage-gate.sh coverage.out
set -euo pipefail

profile=${1:?usage: $0 <coverage profile>}
module=$(cd "$(dirname "$0")/.." && go list -m)

awk -v prefix="$module/" '
  FNR == 1 { next } # mode: atomic
  { # <file>:<block> <statements> <count>
    split($1, at, ":"); file = at[1]
    if (index(file, prefix) != 1) next
    dir = substr(file, length(prefix) + 1); sub(/\/[^\/]*$/, "", dir)
    if (dir !~ /^(pkg|services|testing)\/[^\/]+$/) next
    # a block may come from several test binaries: covered if any covered it
    statements[$1] = $2; unit[$1] = dir
    if ($3 > 0) covered[$1] = 1
  }
  END {
    for (block in statements) {
      total[unit[block]] += statements[block]
      if (block in covered) hit[unit[block]] += statements[block]
    }
    for (dir in total) {
      threshold = dir ~ /^testing\// ? 0 : 100
      # rounded as `go tool cover -func` prints it, as the old gate compared it
      coverage = sprintf("%.1f", 100 * hit[dir] / total[dir])
      ok = coverage + 0 >= threshold
      printf "%-55s %6s%% %5d%%  %s\n", dir, coverage, threshold, ok ? "ok" : "FAIL" | "sort"
      if (!ok) failed++
    }
    close("sort")
    if (failed) {
      printf "\n%d unit(s) below their coverage threshold: add tests.\n", failed
      exit 1
    }
  }' "$profile"
