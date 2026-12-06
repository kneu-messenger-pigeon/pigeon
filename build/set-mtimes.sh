#!/usr/bin/env bash
# Gives each file git tracks a modification time that its content determines, and each directory
# one fixed time, so that test results `go test` cached in one checkout hold in another checkout
# of the same files.
#
#   build/set-mtimes.sh
#
# `go test` reuses a package's cached test result while the package, the packages it depends on,
# and the environment variables and files its tests read are the same; it compares a file by its
# size and modification time (see `go help test`). A checkout gives each file the time it was
# written, so in CI, which checks out afresh on each run, the tests that read a file of the
# repository would never be cached. Here a file gets 60 bits of its blob hash as its time: some
# time between 1970 and 2004, to the nanosecond, a different one whenever the content differs.
# A directory only gets 1970: the tests that list one see the files in it by their own times.
#
# Needs git and the touch of GNU or uutils coreutils (Linux): it is meant for CI, where each run
# checks out afresh.
set -euo pipefail
cd "$(dirname "$0")/.."

# "<mode> <blob> <stage>\t<path>" of each file
git ls-files --stage -z | while IFS= read -r -d '' entry; do
  read -r mode blob _ <<<"${entry%%$'\t'*}"
  [[ $mode == 160000 ]] && continue # a submodule
  seconds=$((16#${blob:0:8} >> 2))                # 30 bits: before 2004
  nanoseconds=$((16#${blob:8:8} % 1000000000))   # about 30 bits more
  printf -v time '@%d.%09d' "$seconds" "$nanoseconds"
  touch --no-dereference --date "$time" -- "${entry#*$'\t'}"
done

find . -path ./.git -prune -o -type d -print0 | xargs -0 touch --no-dereference --date @0 --
