#!/usr/bin/env bash
# Tests the version rules of release.sh in throwaway repositories.
set -euo pipefail
script=$(cd "$(dirname "$0")" && pwd)/release.sh
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
fail=0
n=0

# expect <wanted version, or "error"> <bump> <commit message>...
expect() {
  local want=$1 bump=$2 got
  shift 2
  n=$((n + 1))
  git init -q "$tmp/$n"
  cd "$tmp/$n"
  git config user.name t
  git config user.email t@example.com
  if [[ -n ${OVERRIDES:-} ]]; then
    mkdir .github
    echo "$OVERRIDES" >.github/release-overrides
  fi
  git commit -q --allow-empty -m init
  git tag v1.4.9
  git commit -q --allow-empty -m 'later'
  git tag v1.4.10
  git tag v9.0.0-rc.1
  for m in "$@"; do git commit -q --allow-empty -m "$m"; done
  got=$("$BASH" "$script" version "$bump" 2>/dev/null) || got=error
  if [[ $got == "$want" ]]; then echo "ok   $bump: ${*//$'\n'/ | } -> $got"
  else echo "FAIL $bump: ${*//$'\n'/ | } -> $got, want $want"; fail=1; fi
}

expect 1.4.11 auto 'fix: a'
expect 1.4.11 auto 'docs: a' 'chore(deps): bump b'
expect 1.4.11 auto 'Untyped title'
expect 1.5.0 auto 'fix: a' 'feat(api): b (#1)' 'docs: c'
expect 2.0.0 auto 'feat!: a' 'fix: b'
expect 2.0.0 auto 'refactor(crd)!: a'
expect 2.0.0 auto $'fix: a\n\nBREAKING CHANGE: b'
expect 1.5.0 auto $'Merge pull request #2 from o/b\n\nfeat: a'
expect 2.0.0 auto $'Merge pull request #2 from o/b\n\nfeat(x)!: a'
expect 1.4.11 auto 'featuring: not a feature' 'fix: mention feat: here'
expect 1.4.11 patch 'feat: a'
expect 1.5.0 minor 'fix: a'
expect 2.0.0 major 'fix: a'
# Overrides come from a file in the tested repository; see OVERRIDES in expect.
OVERRIDES='#7 breaking' expect 2.0.0 auto 'refactor: a (#6) (#7)' 'feat: b (#8)'
OVERRIDES='#7 breaking' expect 1.5.0 auto 'feat: a (#7) (#9)' 'fix: b (#77)'
OVERRIDES='#7 breaking' expect 2.0.0 auto $'Merge pull request #7 from o/b\n\nfix: a'
OVERRIDES='#7 other' expect 1.4.11 auto 'feat!: a (#7)'
OVERRIDES='#7 braking' expect error auto 'fix: a (#7)'
expect error auto
expect error huge 'fix: a'

# check <description> <want> <got>
check() {
  if [[ $3 == "$2" ]]; then echo "ok   $1"
  else printf 'FAIL %s\n--- want\n%s\n--- got\n%s\n' "$1" "$2" "$3"; fail=1; fi
}

# A release from a maintenance branch is merged back into main after v2.0.0. The graph is:
#   v1.4.0 ------- v2.0.0 ------- merge -- fix     (main)
#        \-- fix -- fix -- v1.4.1 --/
# v1.4.1 has fewer commits after it than v2.0.0, so "git describe" would pick v1.4.1.
git init -q "$tmp/graph"
cd "$tmp/graph"
git config user.name Alice
git config user.email t@example.com
main=$(git symbolic-ref --short HEAD)
git commit -q --allow-empty -m init
git tag v1.4.0
git checkout -q -b release-1.4
for i in 1 2 3; do git commit -q --allow-empty -m "fix: old $i"; done
git tag v1.4.1
git checkout -q "$main"
git commit -q --allow-empty -m 'feat!: new'
git tag v2.0.0
git merge -q --no-ff -m 'chore: merge release-1.4' release-1.4
git commit -q --allow-empty -m 'fix: a'
check 'ignores a tag that was merged in' 2.0.1 "$("$BASH" "$script" version 2>/dev/null)"
git checkout -q release-1.4
git commit -q --allow-empty -m 'fix: b'
check 'the maintenance branch still uses its own tag' 1.4.2 "$("$BASH" "$script" version 2>/dev/null)"
git tag v1.4.2rc1
git tag v1.4.2+build.1
git tag v1.4.3-rc.1
git tag v1.4.2.1
check 'ignores tags that are not exactly vX.Y.Z' 1.4.2 "$("$BASH" "$script" version 2>/dev/null)"
git tag v1.4.9
git tag v1.4.10
git commit -q --allow-empty -m 'fix: c'
check 'uses the highest of several tags on one commit' 1.4.11 "$("$BASH" "$script" version 2>/dev/null)"

# The complete notes: a tool that fails or differs on macOS would leave sections empty.
git init -q "$tmp/notes"
cd "$tmp/notes"
git config user.name Alice
git config user.email t@example.com
printf '# Upgrading\n\n## v2.0.0\n\nDo this first.\n\n## v1.0.0\n\nOld.\n' >UPGRADING.md
git add .
git commit -q -m init
git tag v1.4.0
git commit -q --allow-empty -m 'feat!: a (#1)'
git commit -q --allow-empty --author 'Bob <b@example.com>' -m 'feat: b (#2)'
git commit -q --allow-empty --author 'dependabot[bot] <d@example.com>' -m 'chore(deps): c (#3)'
git commit -q --allow-empty -m 'fix(x): d (#4)'
git commit -q --allow-empty -m 'docs: e (#5)'
git commit -q --allow-empty -m 'Untyped (#6)'
check 'release notes' '## Before you upgrade

Do this first.

## Breaking changes

- feat!: a (#1)

## Features

- feat: b (#2)

## Fixes

- fix(x): d (#4)

## Other changes

- Untyped (#6)
- docs: e (#5)

## Dependencies

- chore(deps): c (#3)

**Contributors:** Alice, Bob

**Full changelog:** https://github.com/Gthulhu/Gthulhu/compare/v1.4.0...v2.0.0' "$("$BASH" "$script" notes)"
exit $fail
