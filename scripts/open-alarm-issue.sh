#!/usr/bin/env bash
# Ties a red run that nobody is watching to a person (TD-0017): opens an issue for it, or adds a comment to the one that is
# already open under the same title, so a run that keeps failing is one issue and not one per run.
#
#   scripts/open-alarm-issue.sh <title> <label> <body line>...
#
# Needs the gh command, GH_TOKEN with `issues: write`, and GITHUB_REPOSITORY (GitHub Actions sets both of the last two).
set -euo pipefail

if [ "$#" -lt 3 ]; then
  echo "usage: $0 <title> <label> <body line>..." >&2
  exit 2
fi
title="$1"
label="$2"
shift 2
body="$(printf '%s\n' "$@")"

gh label create "$label" --color D93F0B --description "A run nobody watches failed" >/dev/null 2>&1 || true

number="$(gh issue list --state open --label "$label" --search "\"$title\" in:title" --json number,title \
  --jq "map(select(.title == \"$title\")) | .[0].number // empty")"

if [ -n "$number" ]; then
  gh issue comment "$number" --body "$body" >/dev/null
  echo "commented on issue #$number"
else
  gh issue create --title "$title" --label "$label" --body "$body" >/dev/null
  echo "opened an issue: $title"
fi
