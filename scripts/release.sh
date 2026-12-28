#!/usr/bin/env bash
# Release helper. It only reads git history and writes local files: it never tags or pushes.
#
#   scripts/release.sh version [auto|patch|minor|major]   print the next version, such as 1.5.0
#   scripts/release.sh notes                              print release notes since the last release
#   scripts/release.sh chart <version> <outdir>           package the Helm chart for <version>
#
# See RELEASING.md for the rules.
set -euo pipefail
cd "$(git rev-parse --show-toplevel)"

die() { echo "error: $*" >&2; exit 1; }

last_tag() {
  git describe --tags --abbrev=0 --match 'v[0-9]*.[0-9]*.[0-9]*' --exclude '*-*' 2>/dev/null ||
    die "no vX.Y.Z tag is reachable from HEAD (shallow clone? run: git fetch --tags --unshallow)"
}

# Prints "<kind>\t<title>" for each change merged to this branch since tag $1. A squash-merged pull
# request is one commit. For a merge commit, GitHub puts the pull request's title in the body.
changes() {
  local subject body kind breaking='(^|'$'\n'')BREAKING[ -]CHANGE: '
  while IFS=$'\x1f' read -r -d '' subject body; do
    if [[ $subject =~ ^Merge\ pull\ request\ (#[0-9]+) && -n $body ]]; then
      subject="${body%%$'\n'*} (${BASH_REMATCH[1]})"
    fi
    if [[ $subject =~ ^[a-z]+(\([^\)]*\))?!:\  || $body =~ $breaking ]]; then kind=breaking
    elif [[ $subject =~ ^feat(\([^\)]*\))?:\  ]]; then kind=feat
    elif [[ $subject =~ ^fix(\([^\)]*\))?:\  ]]; then kind=fix
    elif [[ $subject =~ ^[a-z]+\(deps(-dev)?\):\  ]]; then kind=deps
    elif [[ $subject =~ ^[a-z]+(\([^\)]*\))?:\  ]]; then kind=other
    else kind=untyped; fi
    printf '%s\t%s\n' "$kind" "$subject"
  done < <(git log --first-parent -z --format='%s%x1f%b' "$1..HEAD")
}

next_version() {
  local bump=$1 last list auto major minor patch next
  last=$(last_tag)
  list=$(changes "$last")
  [[ -n $list ]] || die "nothing to release: HEAD has no changes since $last"
  case $'\n'$list in
    *$'\nbreaking\t'*) auto=major ;;
    *$'\nfeat\t'*) auto=minor ;;
    *) auto="patch" ;;
  esac
  [[ $bump != auto ]] || bump=$auto
  IFS=. read -r major minor patch <<<"${last#v}"
  case $bump in
    major) next=$((major + 1)).0.0 ;;
    minor) next=$major.$((minor + 1)).0 ;;
    patch) next=$major.$minor.$((patch + 1)) ;;
    *) die "unknown bump '$bump' (use auto, patch, minor or major)" ;;
  esac
  ! git rev-parse -q --verify "refs/tags/v$next" >/dev/null || die "tag v$next already exists"
  echo "$last -> v$next ($bump; commit titles suggest $auto)" >&2
  grep -P '^untyped\t' <<<"$list" | sed $'s/^untyped\t/  no type in title, check it by hand: /' >&2 || true
  echo "$next"
}

notes() {
  local last list
  last=$(last_tag)
  list=$(changes "$last")
  section() { # title, kinds as a regular expression
    local items
    items=$(grep -P "^($2)\t" <<<"$list" | cut -f2- | sed 's/^/- /') || return 0
    printf '## %s\n\n%s\n\n' "$1" "$items"
  }
  section 'Breaking changes' breaking
  section 'Features' feat
  section 'Fixes' fix
  section 'Other changes' 'other|untyped'
  section 'Dependencies' deps
  printf '**Contributors:** %s\n\n' "$(git log --no-merges --format=%an "$last..HEAD" |
    grep -vE '\[bot\]$|^(Claude|Copilot)$' | sort -u | paste -sd, | sed 's/,/, /g')"
  printf '**Full changelog:** https://github.com/Gthulhu/Gthulhu/compare/%s...v%s\n' "$last" "${VERSION:-$(next_version auto 2>/dev/null)}"
}

chart() {
  local version=$1 out=$2 tmp images
  [[ $version =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]] || die "'$version' is not X.Y.Z"
  mkdir -p "$out"
  tmp=$(mktemp -d)
  # shellcheck disable=SC2064
  trap "rm -rf '$tmp'" EXIT
  cp -R chart/gthulhu "$tmp/gthulhu"
  # In the repository the Gthulhu images follow "develop" or "latest". A release pins its own images.
  sed -i -E '/repository: ghcr\.io\/gthulhu\//,/tag:/ s/^( *tag:).*/\1 "'"$version"'"/' "$tmp"/gthulhu/values*.yaml
  helm package "$tmp/gthulhu" --version "$version" --app-version "$version" --destination "$out"
  # Fail if any Gthulhu image in the package is not this version.
  for values in values.yaml values-production.yaml; do
    images=$(helm template gthulhu "$out/gthulhu-$version.tgz" -f "$tmp/gthulhu/$values" | grep -oE 'ghcr\.io/gthulhu/[^"]+' | sort -u)
    [[ -n $images ]] || die "$values renders no Gthulhu image"
    ! grep -vE ":${version//./\\.}\$" <<<"$images" || die "$values has images that are not $version"
  done
}

case ${1:-} in
  version) next_version "${2:-auto}" ;;
  notes) notes ;;
  chart) [[ $# -eq 3 ]] || die "usage: release.sh chart <version> <outdir>"; chart "$2" "$3" ;;
  *) sed -n '2,8s/^# \{0,1\}//p' "$0"; exit 2 ;;
esac
