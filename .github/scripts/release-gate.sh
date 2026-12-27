#!/usr/bin/env bash
# release-gate.sh REPO SHA: refuses a release (exit 1, with a GitHub ::error:: line) unless the checks that don't run
# inside release.yml are green for the commit it's about to release:
#   - zizmor and CodeQL: their own run on master (push or Run workflow) for that exact commit; both run on every push
#     to master, with no path filters.
#   - CodeQL has no open alert on master either: its run passes whatever it finds.
#   - Integration (AWS): its newest finished run on master (push or Run workflow) for that commit, or for an earlier
#     master commit from which only *.md files changed (docs can't change its result). A newer run of the same code
#     that's still queued or running is passed over, so a docs-only merge doesn't hold up a release of code that has
#     passed. One that finished any other way than success is never passed over, whatever passed before it: the same
#     code has failed since, so re-run it. Nor is an unfinished re-run, whose earlier attempt's result it hides.
# Otherwise a run still queued or running fails the gate too: release once it passes.
# release.yml runs it in its version job with the job's token; it only reads, so it can also be run by hand with a
# gh login that can read the repository and its code scanning alerts: .github/scripts/release-gate.sh sethkor/connect-backup "$(git rev-parse HEAD)"
set -euo pipefail

repo=${1:?usage: release-gate.sh OWNER/REPO SHA}
sha=${2:?usage: release-gate.sh OWNER/REPO SHA}
[[ $sha =~ ^[0-9a-f]{40}$ ]] || { echo "::error::'$sha' isn't a full commit SHA"; exit 1; }
failed=0
fail() { echo "::error::$*"; failed=1; }

# runs WORKFLOW_FILE [QUERY]: the workflow's runs on master from a push or Run workflow, newest first, one per line:
# head_sha status conclusion html_url run_attempt
runs() {
  gh api "repos/$repo/actions/workflows/$1/runs?branch=master&per_page=30${2:+&$2}" --jq '.workflow_runs[]
    | select(.event == "push" or .event == "workflow_dispatch")
    | [.head_sha, .status, (.conclusion // "none"), .html_url, .run_attempt] | @tsv'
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
  IFS=$'\t' read -r _ status conclusion url _ <<<"$run"
  verdict "$name" "$status" "$conclusion" "$url" "$sha"
done

# CodeQL's open alerts on master. The run above has finished, so they're this commit's or a newer one's.
if ! alerts=$(gh api "repos/$repo/code-scanning/alerts?ref=refs/heads/master&state=open&tool_name=CodeQL&per_page=100" \
  --jq '.[] | [.rule.id, .html_url] | @tsv'); then
  fail "couldn't list CodeQL's open alerts"
elif [ -n "$alerts" ]; then
  while IFS=$'\t' read -r rule url; do
    fail "CodeQL's alert $rule is open on master ($url); fix it, or dismiss it saying why, then release"
  done <<<"$alerts"
else
  echo "CodeQL: no open alerts on master"
fi

# Integration (AWS): the newest finished run whose commit is this one, or an ancestor with only *.md changed since.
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
unfinished="" # the newest run of this code, when it's passed over
if ! list=$(runs integration-aws.yml); then
  fail "couldn't list the Integration (AWS) runs"
  exit 1
fi
while IFS=$'\t' read -r head status conclusion url attempt; do
  [ -n "$head" ] || continue
  seen+="${seen:+, }${head:0:12} $status/$conclusion"
  rc=0
  docs_only_since "$head" || rc=$?
  if [ "$rc" = 2 ]; then
    fail "couldn't compare ${head:0:12}...$sha on GitHub (the error is above); release again once it answers"
    exit 1
  fi
  if [ "$rc" = 0 ]; then
    note=$sha
    [ "$head" = "$sha" ] || note="$head (only *.md changed from it to $sha)"
    if [ "$status" != completed ] && [ "$attempt" = 1 ]; then
      echo "Integration (AWS): the run for $note hasn't finished ($status, $url); looking for an earlier one of the same code"
      unfinished=${unfinished:-"$status, $url"}
      continue
    fi
    found=1
    verdict "Integration (AWS)" "$status" "$conclusion" "$url" "$note"
    break
  fi
done <<<"$list"
if [ -z "$found" ] && [ -n "$unfinished" ]; then
  fail "the Integration (AWS) run for $sha or a docs-only ancestor of it is still running ($unfinished), and no earlier" \
    "run of the same code has finished; release once it passes"
elif [ -z "$found" ]; then
  fail "no Integration (AWS) run on master for $sha or a docs-only ancestor of it (newest runs: ${seen:-none});" \
    "run it with Run workflow on master, then release"
fi

exit "$failed"
