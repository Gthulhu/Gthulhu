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
  got=$("$script" version "$bump" 2>/dev/null) || got=error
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
exit $fail
