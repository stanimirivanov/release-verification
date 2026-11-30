#!/usr/bin/env bash
# Trusted publisher. stdin: audience-filtered publications for one provider PR.
set -euo pipefail
shopt -s inherit_errexit
umask 077
repo=${1:?provider owner/repository}
pr=${2:?PR number}
expected_head=${3:-}
[[ $repo =~ ^[[:alnum:]][[:alnum:]_.-]*/[[:alnum:]][[:alnum:]_.-]*$ && $pr =~ ^[1-9][0-9]*$ ]]
position="$(dirname "$0")/assessment-position.jq"
api="repos/$repo"
branch="rv-assessments/pr-$pr"
state="${RV_PUBLISH_STATE_DIR:-${XDG_STATE_HOME:-$HOME/.local/state}/release-verification}/$repo/pr-$pr"
mkdir -p "$state/pages"
tmp=$(mktemp -d "$state/.publish-XXXXXX")
trap 'rm -rf "$tmp"' EXIT

archive() {
  local revision=$1 page="$state/pages/$1" parent tree commit
  if [[ -f $page ]]; then cat "$page"; return; fi
  gh api "$api/git/matching-refs/heads/$branch" > "$tmp/refs"
  parent=$(jq -r --arg ref "refs/heads/$branch" '.[] | select(.ref==$ref) | .object.sha' "$tmp/refs")
  # Recover when the ref update succeeded but its acknowledgment was interrupted.
  if [[ -n $parent && $(gh api "$api/git/commits/$parent" --jq .message) == "Publish consumer assessment $revision" ]]; then
    commit=$parent
  else
    jq '{tree:([{path:"assessment.md",mode:"100644",type:"blob",content:.detail}] +
      (if .replay then [{path:"pagination-replay.json",mode:"100644",type:"blob",content:(.replay|tojson)}] else [] end) +
      (if .replayCase then [{path:"replay-case-reference.json",mode:"100644",type:"blob",content:(.replayCase|tojson)}] else [] end))}' "$tmp/view" > "$tmp/tree"
    tree=$(gh api "$api/git/trees" --input "$tmp/tree" --jq .sha)
    jq -n --arg tree "$tree" --arg parent "$parent" --arg rev "$revision" \
      '{message:("Publish consumer assessment "+$rev),tree:$tree,parents:([$parent]|map(select(length>0)))}' > "$tmp/commit"
    commit=$(gh api "$api/git/commits" --input "$tmp/commit" --jq .sha)
    if [[ -z $parent ]]; then
      gh api "$api/git/refs" -f ref="refs/heads/$branch" -f sha="$commit" --silent
    else
      gh api --method PATCH "$api/git/refs/heads/$branch" -f sha="$commit" -F force=false --silent
    fi
  fi
  printf '%s\n' "$commit" > "$tmp/page"
  mv "$tmp/page" "$page"
  cat "$page"
}

publish() {
  local revision head generation step assessment target commit detail current previous marker comment disposition
  IFS=$'\t' read -r revision head generation step assessment target < <(
    jq -er --arg repo "$repo" --argjson pr "$pr" '
      select(.repository==$repo and .pr==$pr and (.head|test("^([a-f0-9]{40}|[a-f0-9]{64})$"))
        and (.target|test("^[A-Za-z0-9][A-Za-z0-9_.-]*$"))
        and ([.revision,.assessment]|all(test("^[a-f0-9]{64}$")))
        and (.generation|type=="number" and floor==. and .>0) and (.step|type=="number" and floor==. and .>=0)
        and ([.summary,.detail]|all(type=="string"))) |
      [.revision,.head,.generation,.step,.assessment,.target]|@tsv' "$tmp/view")
  [[ -z $expected_head || $expected_head == "$head" ]]
  commit=$(archive "$revision")
  detail="https://github.com/$repo/blob/$commit/assessment.md"
  current="$state/current-$target.json"
  marker="<!-- rv-assessment-summary target=$target -->"
  if [[ -f $current ]]; then
    comment=$(cat "$current")
    gh api "$api/issues/comments/$comment" > "$tmp/prior-comment"
  else
    # Recover our own summary after an interrupted POST or a publisher restart.
    local login=${RV_PUBLISHER_LOGIN:-}
    if [[ -z $login ]]; then login=$(gh api user --jq .login); fi
    gh api --paginate "$api/issues/$pr/comments?per_page=100" |
      jq -s --arg login "$login" --arg marker "$marker" '[.[][]|select(.user.login==$login and (.body|startswith($marker+"\n")))]|last' > "$tmp/prior-comment"
    comment=$(jq -r '.id // empty' "$tmp/prior-comment")
  fi
  previous='{"generation":0,"step":-1}'
  if [[ -n $comment ]]; then
    previous=$(jq -ce --arg marker "$marker" 'select(.body|startswith($marker+"\n")) |
      .body|split("\n")[1]|capture("^<!-- rv-cursor (?<cursor>.+) -->$").cursor|fromjson' "$tmp/prior-comment")
  fi
  local current_head
  current_head=$(gh api "$api/pulls/$pr" --jq .head.sha)
  disposition=$(jq -er --arg head "$current_head" --argjson previous "$previous" -f "$position" "$tmp/view")
  if [[ $disposition == current ]]; then
    jq --arg detail "$detail" --arg marker "$marker" '
      ({generation,assessment,step,revision}|tojson) as $cursor |
      {body:($marker+"\n<!-- rv-cursor "+$cursor+" -->\n### Release verification\n\n"+.summary+"\n\n[View assessment details]("+$detail+")")}' "$tmp/view" > "$tmp/comment"
    if [[ -z $comment ]]; then
      comment=$(gh api "$api/issues/$pr/comments" --input "$tmp/comment" --jq .id)
    else
      gh api --method PATCH "$api/issues/comments/$comment" --input "$tmp/comment" --silent
    fi
    printf '%s\n' "$comment" > "$tmp/current"
    mv "$tmp/current" "$current"
  fi
  jq -nc --arg revision "$revision" --arg detail "$detail" --arg commit "$commit" --arg comment "$comment" --arg status "$disposition" \
    '{revision:$revision,detail:$detail,commit:$commit,comment:$comment,status:$status}'
}

exec 9>"$state/publish.lock"
while IFS= read -r publication; do
  printf '%s\n' "$publication" > "$tmp/view"
  # Serialize only the archive + pointer transition; a slow runner holds no publisher lock.
  flock -x 9
  publish
  flock -u 9
done
