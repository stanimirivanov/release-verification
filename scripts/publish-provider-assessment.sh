#!/usr/bin/env bash
# Run only in the trusted provider publisher. stdin: ordered rv assess publications.
set -euo pipefail
repo=${1:?provider owner/repository}
pr=${2:?PR number}
head=${3:?expected PR head SHA}
[[ $repo =~ ^[[:alnum:]_.-]+/[[:alnum:]_.-]+$ && $pr =~ ^[1-9][0-9]*$ && $head =~ ^[0-9a-f]{40,64}$ ]]
api="repos/$repo"
branch="rv-assessments/pr-$pr"
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
# The first publication opens a PR summary. Later evidence edits that comment
# only. A separate invocation leaves earlier summaries attributable to their run.
comment=
while IFS= read -r publication; do
  printf '%s\n' "$publication" > "$tmp/view"
  jq -e --arg repo "$repo" --argjson pr "$pr" --arg head "$head" '
    .repository==$repo and .pr==$pr and .head==$head and
    (.revision|test("^[a-f0-9]{64}$")) and (.summary|type=="string") and (.detail|type=="string")' "$tmp/view" >/dev/null
  revision=$(jq -r .revision "$tmp/view")
  test "$(gh api "$api/pulls/$pr" --jq '.head.sha')" = "$head"

  # Orphan report branch with one disclosed page per tree. Every published
  # page remains reachable at its own commit permalink.
  gh api "$api/git/matching-refs/heads/$branch" > "$tmp/refs"
  parent=$(jq -r --arg ref "refs/heads/$branch" '.[] | select(.ref==$ref) | .object.sha' "$tmp/refs")
  jq '{tree:[{path:"assessment.md",mode:"100644",type:"blob",content:.detail}]}' "$tmp/view" > "$tmp/tree"
  tree=$(gh api "$api/git/trees" --input "$tmp/tree" --jq .sha)
  jq -n --arg tree "$tree" --arg parent "$parent" --arg rev "$revision" \
    '{message:("Publish consumer assessment "+$rev),tree:$tree,parents:([$parent]|map(select(length>0)))}' > "$tmp/commit"
  commit=$(gh api "$api/git/commits" --input "$tmp/commit" --jq .sha)
  if [[ -z $parent ]]; then
    gh api "$api/git/refs" -f ref="refs/heads/$branch" -f sha="$commit" --silent
  else
    gh api --method PATCH "$api/git/refs/heads/$branch" -f sha="$commit" -F force=false --silent
  fi

  detail="https://github.com/$repo/blob/$commit/assessment.md"
  jq --arg detail "$detail" '{body:("### Release verification\n\n"+.summary+"\n\n[View assessment details]("+$detail+")")}' "$tmp/view" > "$tmp/comment"
  if [[ -z $comment ]]; then
    comment=$(gh api "$api/issues/$pr/comments" --input "$tmp/comment" --jq .id)
  else
    gh api --method PATCH "$api/issues/comments/$comment" --input "$tmp/comment" --silent
  fi
  jq -nc --arg revision "$revision" --arg detail "$detail" --arg commit "$commit" --arg comment "$comment" \
    '{revision:$revision,detail:$detail,commit:$commit,comment:$comment}'
done
