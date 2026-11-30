# Input is one filtered publication. GitHub supplies the head and the cursor
# from the PR summary under the per-PR publisher lock.
if .head != $head then "historical"
elif .generation > $previous.generation then "current"
elif .generation == $previous.generation and .assessment == $previous.assessment then
  if .step > $previous.step then "current"
  elif .revision == $previous.revision then "unchanged"
  else "historical" end
else "historical" end
