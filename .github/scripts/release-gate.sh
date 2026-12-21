#!/usr/bin/env bash
# release-gate.sh REPO SHA: refuses a release (exit 1, with a GitHub ::error:: line) unless the checks that don't run
# inside release.yml are green for the commit it's about to release:
#   - zizmor and CodeQL: their own run on master (push or Run workflow) for that exact commit; both run on every push
#     to master, with no path filters.
#   - Integration (AWS): its newest run on master (push or Run workflow) for that commit, or for an earlier master
#     commit from which only *.md files changed (a docs-only push skips the workflow: paths-ignore "**.md").
# A run still queued or running fails the gate too: release once it passes.
# release.yml runs it in its version job with the job's token; it only reads, so it can also be run by hand with any
# gh login that can read the repository: .github/scripts/release-gate.sh sethkor/connect-backup "$(git rev-parse HEAD)"
set -euo pipefail

repo=${1:?usage: release-gate.sh OWNER/REPO SHA}
sha=${2:?usage: release-gate.sh OWNER/REPO SHA}
[[ $sha =~ ^[0-9a-f]{40}$ ]] || { echo "::error::'$sha' isn't a full commit SHA"; exit 1; }
failed=0
fail() { echo "::error::$*"; failed=1; }

# runs WORKFLOW_FILE [QUERY]: the workflow's runs on master from a push or Run workflow, newest first, one per line:
# head_sha status conclusion html_url
runs() {
  gh api "repos/$repo/actions/workflows/$1/runs?branch=master&per_page=30${2:+&$2}" --jq '.workflow_runs[]
    | select(.event == "push" or .event == "workflow_dispatch")
    | [.head_sha, .status, (.conclusion // "none"), .html_url] | @tsv'
}

# verdict NAME STATUS CONCLUSION URL SHA: fails unless the run completed successfully.
verdict() {
  if [ "$2" != completed ]; then
    fail "the $1 run for $5 is still running ($2, $4); release once it passes"
  elif [ "$3" != success ]; then
    fail "the $1 run for $5 ended $3 ($4); fix or re-run it, then release"
  else
    echo "$1: success for $5 ($4)"
  fi
}

# zizmor and CodeQL: the run for this exact commit.
for wf in zizmor.yml:zizmor codeql.yml:CodeQL; do
  file=${wf%%:*} name=${wf#*:}
  if ! list=$(runs "$file" "head_sha=$sha"); then
    fail "couldn't list the $name runs for $sha"
    continue
  fi
  run=${list%%$'\n'*}
  if [ -z "$run" ]; then
    fail "no $name run on master for $sha (.github/workflows/$file); run it with Run workflow on master, then release"
    continue
  fi
  IFS=$'\t' read -r _ status conclusion url <<<"$run"
  verdict "$name" "$status" "$conclusion" "$url" "$sha"
done

# Integration (AWS): the newest run whose commit is this one, or an ancestor with only *.md changed since.
# docs_only_since BASE: 0 if BASE is SHA or an ancestor of it with only *.md files changed between them (a rename
# counts by both names), 1 if not, 2 if GitHub couldn't be asked (an error, never read as "not docs-only").
docs_only_since() {
  [ "$1" = "$sha" ] && return 0
  local out cmp nfiles code
  # status "ahead": SHA descends from BASE. GitHub lists at most 300 files: that many is never called docs-only.
  out=$(gh api "repos/$repo/compare/$1...$sha" --jq '[.status, (.files // [] | length),
    ([(.files // [])[] | .filename, (.previous_filename // empty) | select(endswith(".md") | not)] | length)]
    | @tsv') || return 2
  IFS=$'\t' read -r cmp nfiles code <<<"$out"
  [ "$cmp" = ahead ] && [ "$nfiles" -lt 300 ] && [ "$code" = 0 ]
}
found=""
seen=""
if ! list=$(runs integration-aws.yml); then
  fail "couldn't list the Integration (AWS) runs"
  exit 1
fi
while IFS=$'\t' read -r head status conclusion url; do
  [ -n "$head" ] || continue
  seen+="${seen:+, }${head:0:12} $status/$conclusion"
  rc=0
  docs_only_since "$head" || rc=$?
  if [ "$rc" = 2 ]; then
    fail "couldn't compare ${head:0:12}...$sha on GitHub (the error is above); release again once it answers"
    exit 1
  fi
  if [ "$rc" = 0 ]; then
    found=1
    note=$sha
    [ "$head" = "$sha" ] || note="$head (only *.md changed from it to $sha)"
    verdict "Integration (AWS)" "$status" "$conclusion" "$url" "$note"
    break
  fi
done <<<"$list"
if [ -z "$found" ]; then
  fail "no Integration (AWS) run on master for $sha or a docs-only ancestor of it (newest runs: ${seen:-none});" \
    "run it with Run workflow on master, then release"
fi

exit "$failed"
