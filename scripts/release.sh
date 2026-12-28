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

# Prints the newest vX.Y.Z tag on this branch itself. Like changes(), it follows first parents only, so
# a tag that came in with a merged maintenance branch doesn't count.
last_tag() {
  local refs tag
  while read -r refs; do
    tag=$(tr ',' '\n' <<<"$refs" | sed -nE 's#^ *tag: refs/tags/(v[0-9]+\.[0-9]+\.[0-9]+)$#\1#p' |
      sort -t. -k1.2,1n -k2,2n -k3,3n | tail -n 1)
    [[ -z $tag ]] || { echo "$tag"; return; }
  done < <(git log --first-parent --decorate=full --decorate-refs='refs/tags/v*' --format=%D)
  die "no vX.Y.Z tag on this branch (shallow clone? run: git fetch --tags --unshallow)"
}

# Reads changes() output and prints the titles whose kind matches the regular expression $1, each after
# the prefix $2. awk instead of grep -P, which macOS doesn't have.
titles() {
  awk -F '\t' -v kinds="^($1)\$" -v prefix="$2" '$1 ~ kinds { print prefix substr($0, length($1) + 2) }'
}

# Prints the change type that .github/release-overrides gives pull request $1, if any.
override() {
  [[ -f .github/release-overrides ]] || return 0
  awk -v pr="#$1" '$1 == pr { print $2 }' .github/release-overrides
}

# Prints the UPGRADING.md section for version $1, without its heading.
upgrade_steps() {
  [[ -f UPGRADING.md ]] || return 0
  awk -v h="## v$1" '/^## / { on = ($0 == h); next } on' UPGRADING.md
}

# Prints "<kind>\t<title>" for each change merged to this branch since tag $1. A squash-merged pull
# request is one commit. For a merge commit, GitHub puts the pull request's title in the body.
changes() {
  local subject body kind forced breaking='(^|'$'\n'')BREAKING[ -]CHANGE: '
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
    if [[ $subject =~ \(#([0-9]+)\)$ ]]; then
      forced=$(override "${BASH_REMATCH[1]}")
      case $forced in
        '') ;;
        breaking | feat | fix | deps | other) kind=$forced ;;
        *) die "unknown type '$forced' for #${BASH_REMATCH[1]} in .github/release-overrides" ;;
      esac
    fi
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
  echo "$last -> v$next ($bump; merged changes suggest $auto)" >&2
  titles breaking '  breaking: ' <<<"$list" >&2
  if [[ $auto == major && -z $(upgrade_steps "$next") ]]; then
    echo "  warning: breaking changes, but UPGRADING.md has no \"## v$next\" section" >&2
  fi
  titles untyped '  no type in title, check it by hand: ' <<<"$list" >&2
  echo "$next"
}

notes() {
  local last list version steps
  last=$(last_tag)
  list=$(changes "$last")
  version=${VERSION:-$(next_version auto 2>/dev/null)}
  section() { # title, kinds as a regular expression
    local items
    items=$(titles "$2" '- ' <<<"$list")
    [[ -z $items ]] || printf '## %s\n\n%s\n\n' "$1" "$items"
  }
  steps=$(upgrade_steps "$version")
  [[ -z $steps ]] || printf '## Before you upgrade\n\n%s\n\n' "$(sed '/./,$!d' <<<"$steps")"
  section 'Breaking changes' breaking
  section 'Features' feat
  section 'Fixes' fix
  section 'Other changes' 'other|untyped'
  section 'Dependencies' deps
  printf '**Contributors:** %s\n\n' "$(git log --no-merges --format=%an "$last..HEAD" |
    awk '!/\[bot\]$|^(Claude|Copilot)$/' | sort -u | paste -sd, - | sed 's/,/, /g')"
  printf '**Full changelog:** https://github.com/Gthulhu/Gthulhu/compare/%s...v%s\n' "$last" "$version"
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
  # -i.bak works with both GNU and BSD sed.
  sed -i.bak -E '/repository: ghcr\.io\/gthulhu\//,/tag:/ s/^( *tag:).*/\1 "'"$version"'"/' "$tmp"/gthulhu/values*.yaml
  rm "$tmp"/gthulhu/values*.yaml.bak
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
