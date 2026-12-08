#!/usr/bin/env bash
# SPDX-License-Identifier: GPL-2.0-or-later
#
# Refuses to let private data reach a commit. Checks every file git would
# commit (staged + untracked-but-not-ignored) for:
#   - the patterns in .private-patterns.local (one grep -E regex per line,
#     kept out of git: the patterns themselves are private),
#   - private keys, real-looking secrets in env files, files that must stay local.
#
#   bash scripts/check-private.sh       # before `git add` / `git commit`
#   printf '#!/bin/sh\nexec bash scripts/check-private.sh\n' > .git/hooks/pre-commit
#   chmod +x .git/hooks/pre-commit      # optional hook
set -euo pipefail
cd "$(git rev-parse --show-toplevel)"

patterns=.private-patterns.local
fail=0

# what would be committed: tracked + staged + untracked not ignored
mapfile -t files < <( { git ls-files; git ls-files --others --exclude-standard; } | sort -u )

if [[ -f $patterns ]]; then
  mapfile -t pats < <(grep -vE '^\s*(#|$)' "$patterns")
  for p in "${pats[@]}"; do
    hits=$(printf '%s\0' "${files[@]}" | xargs -0 -r grep -IinE -- "$p" 2>/dev/null || true)
    names=$(printf '%s\n' "${files[@]}" | grep -iE -- "$p" || true)
    if [[ -n $hits || -n $names ]]; then
      echo "private pattern '$p' found:"
      [[ -n $hits ]] && echo "$hits" | head -20 | sed 's/^/  /'
      [[ -n $names ]] && echo "$names" | sed 's/^/  file name: /'
      fail=1
    fi
  done
else
  echo "note: $patterns missing — only the generic checks run"
fi

# generic checks
keys=$(printf '%s\0' "${files[@]}" | xargs -0 -r grep -IlE -- '-----BEGIN ([A-Z]+ )?PRIVATE KEY-----' 2>/dev/null || true)
[[ -n $keys ]] && { echo "private key material in:"; echo "$keys" | sed 's/^/  /'; fail=1; }

for f in "${files[@]}"; do
  case "$f" in
    .env|*/.env|CLAUDE.local.md|.private-patterns.local|*wdspWisdom*)
      echo "must stay local: $f"; fail=1 ;;
  esac
done

# a password in an example env must stay a placeholder
bad=$(git ls-files --others --exclude-standard --cached -- '*.env.example' | xargs -r grep -HnE '^ADMIN_PASSWORD=.+' | grep -v '=change-me$' || true)
[[ -n $bad ]] && { echo "non-placeholder password:"; echo "$bad" | sed 's/^/  /'; fail=1; }

if (( fail )); then
  echo "check-private: FAILED"
  exit 1
fi
echo "check-private: OK (${#files[@]} files)"
