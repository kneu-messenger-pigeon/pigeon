#!/usr/bin/env bash
# The Docker images of build/images: which ones a change affects, and how to build them.
#
#   build/images.sh list               names of all the images
#   build/images.sh changed [<base>]   names of the images whose build inputs differ between the
#                                      commit <base> and the working tree; all of them when <base>
#                                      is empty, all zeros (a new branch) or not in the repository
#   build/images.sh matrix <name>...   the images as a JSON array for a GitHub Actions matrix:
#                                      name, dir, user, and the build's context and dockerfile
#   build/images.sh dockerfile <name>  the Dockerfile of a Go service: build/Dockerfile with the
#                                      service's Append.dockerfile appended, the binary named after it
#
# The build inputs of an image are its line in build/images, and those of a Go service the
# non-test Go files and the embedded files of the packages of this module it is built from, the
# versions of the modules it uses and the go directive in go.mod, build/Dockerfile, .dockerignore
# and its Append.dockerfile. Those of an image with a Dockerfile of its own are the files in its
# directory, except README.md and Go tests.
#
# Needs git, go and jq.
set -euo pipefail
cd "$(dirname "$0")/.."

# "name dir user" of each image of build/images, or of the given copy of it; nobody by default
images() {
  grep -vE '^[[:space:]]*(#|$)' "${1:-build/images}" |
    awk '{ print $1, $2, ($3 == "" ? "nobody" : $3) }'
}

image() { # name -> "name dir user", or an error
  images | awk -v n="$1" '$1 == n { print; found = 1 } END { exit !found }' ||
    { echo "unknown image: $1 (see build/images)" >&2; return 1; }
}

own_dockerfile() { [[ -f $1/Dockerfile ]]; }

list() { images | awk '{ print $1 }'; }

# "<path> <version>" of each module required or replaced in a go.mod, and "go <version>"
modules() {
  go mod edit -json "$1" | jq -r '
    "go \(.Go)",
    (.Require[]? | "\(.Path) \(.Version)"),
    (.Replace[]? | "\(.Old.Path) => \(.New.Path) \(.New.Version // "")")'
}

changed() {
  local base=${1:-}
  if [[ -z $base || $base =~ ^0+$ ]] || ! git cat-file -e "$base^{commit}" 2>/dev/null; then
    list
    return
  fi

  tmp=$(mktemp -d)
  trap 'rm -rf "$tmp"' EXIT
  local files=$tmp/files
  git diff --name-only --no-renames "$base" -- >"$files"
  [[ -s $files ]] || return 0

  # the images as build/images listed them at <base>
  git show "$base:build/images" >"$tmp/images" 2>/dev/null || : >"$tmp/images"
  images "$tmp/images" >"$tmp/images.base" || true

  # modules whose version changed, and "go" if the go directive did
  if git show "$base:go.mod" >"$tmp/go.mod.base" 2>/dev/null; then
    { diff <(modules "$tmp/go.mod.base" | sort) <(modules go.mod | sort) || true; } |
      awk '/^[<>]/ { print $2 }' | sort -u >"$tmp/modules"
  else
    echo go >"$tmp/modules"
  fi

  local name dir user
  while read -r name dir user; do
    # a new image, or one whose directory or user changed
    if ! grep -qxF "$name $dir $user" "$tmp/images.base"; then
      echo "$name"
      continue
    fi

    if own_dockerfile "$dir"; then
      if awk -v dir="$dir/" '
        index($0, dir) == 1 && $0 !~ /(\/README\.md|_test\.go)$/ { found = 1; exit }
        END { exit !found }' "$files"; then
        echo "$name"
      fi
      continue
    fi

    if grep -qxF -e build/Dockerfile -e .dockerignore -e "$dir/Append.dockerfile" "$files" ||
      grep -qx go "$tmp/modules"; then
      echo "$name"
      continue
    fi

    # Packages of this module the service is built from, with their embedded files,
    # and the other modules it uses; listed for the build of build/Dockerfile.
    CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go list -tags nomsgpack -deps -f '
      {{- with .Module -}}
        {{- if .Main -}}
          pkg {{ $.Dir }}{{ "\n" }}
          {{- range $.EmbedFiles }}file {{ $.Dir }}/{{ . }}{{ "\n" }}{{ end -}}
        {{- else -}}
          mod {{ .Path }}{{ "\n" }}
        {{- end -}}
      {{- end -}}' "./$dir" | sed "s|$PWD/||" >"$tmp/deps"
    awk '$1 == "mod" { print $2 }' "$tmp/deps" >"$tmp/used-modules"

    if awk '
      FNR == NR { dep[$1 " " $2] = 1; next }
      {
        dir = $0; sub(/\/[^\/]*$/, "", dir)
        if (dep["file " $0] || ($0 ~ /\.go$/ && $0 !~ /_test\.go$/ && dep["pkg " dir])) { found = 1; exit }
      }
      END { exit !found }' "$tmp/deps" "$files" ||
      grep -qxFf "$tmp/used-modules" "$tmp/modules"; then
      echo "$name"
    fi
  done < <(images)
}

matrix() {
  local name dir user
  for name in "$@"; do
    read -r name dir user < <(image "$name")
    # context and dockerfile of the build; a Go service's Dockerfile is made by `dockerfile`
    if own_dockerfile "$dir"; then
      jq -nc --arg name "$name" --arg dir "$dir" --arg user "$user" \
        '{ name: $name, dir: $dir, user: $user, context: $dir, dockerfile: "\($dir)/Dockerfile" }'
    else
      jq -nc --arg name "$name" --arg dir "$dir" --arg user "$user" \
        '{ name: $name, dir: $dir, user: $user, context: ".", dockerfile: "" }'
    fi
  done | jq -sc .
}

dockerfile() {
  local name dir user
  read -r name dir user < <(image "$1")
  if own_dockerfile "$dir"; then
    echo "$name has a Dockerfile of its own: $dir/Dockerfile" >&2
    return 1
  fi

  # The image runs as its user of build/images: the build-arg USER, which the one USER line of
  # build/Dockerfile sets. Without that line it would run as root.
  local user_re='^[[:space:]]*USER[[:space:]]' user_line
  user_line=$(grep -iE "$user_re" build/Dockerfile || true)
  if [[ -z $user_line || $user_line == *$'\n'* ]]; then
    echo "build/Dockerfile needs one USER line, the user of build/images; it has:" >&2
    echo "${user_line:-none}" >&2
    return 1
  fi
  if [[ -f $dir/Append.dockerfile ]] && grep -qiE "$user_re" "$dir/Append.dockerfile"; then
    echo "$dir/Append.dockerfile has a USER line: give the user of $name in build/images" >&2
    return 1
  fi

  {
    if [[ -f $dir/Append.dockerfile ]]; then
      # The instructions of the Append.dockerfile run as root, so that they can make the
      # directories the service writes; the USER line of build/Dockerfile goes after them.
      grep -viE "$user_re" build/Dockerfile
      echo
      awk 1 "$dir/Append.dockerfile" # ends its last line, which some do not
      echo
      echo "$user_line"
    else
      cat build/Dockerfile
    fi
  } | sed "s|\"/app\"|\"/$name\"|g" # the process is named after the service in `ps`
}

cmd=${1:-}
shift || true
case $cmd in
  list | changed | matrix | dockerfile) "$cmd" "$@" ;;
  *)
    sed -n '2,/^$/s/^# \{0,1\}//p' "$0" >&2
    exit 2
    ;;
esac
