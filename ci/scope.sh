#!/usr/bin/env bash
# Usage: bash ci/scope.sh /path/to/controller
# Checks real Git output, and that inspection leaves the repository untouched.
set -euo pipefail
tmp=$(mktemp -d)
trap 'rm -rf -- "$tmp"' EXIT
cd "$tmp"
git init -q
mkdir -p views tests
printf 'first\nold\n' >views/form.txt
echo original >tests/check.txt
git add .
printf 'first\nupdated\n' >views/form.txt
git diff --no-ext-diff >change.diff
"$1" inspect -allow views <change.diff | grep -F '1 files · +1 / -1'
echo changed >tests/check.txt
git diff --no-ext-diff >both.diff
code=0
"$1" inspect -allow views <both.diff || code=$?
[[ "$code" == 3 ]]
git diff --no-ext-diff | cmp - both.diff
[[ "$(git show :tests/check.txt)" == original ]]
echo 'Out-of-scope change rejected. Index and working files preserved.'
