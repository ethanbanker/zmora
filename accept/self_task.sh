#!/bin/sh
# A change to Zmora made by Zmora. An agent asks for it; a person decides about it.
#   self_task.sh new FOLDER NAME    a clean copy of this branch in the agent's FOLDER, for one task
#   self_task.sh take FOLDER NAME   runs the check again, outside the task, and puts the change here,
#                                   not committed, for somebody to read
# The task's request names the folder NAME and its check is: $ cd NAME && accept/self.sh TESTS
set -eu
[ $# -eq 3 ] || { sed -n 2,6p "$0"; exit 1; }
repo=$(cd "$(dirname "$0")/.." && pwd); at=$2/$3
case $1 in
new)
	git clone -q --no-hardlinks --single-branch "$repo" "$at"
	git -C "$at" remote remove origin
	echo "$at at $(git -C "$at" log --format=%h -1)" ;;
take)
	[ -z "$(git -C "$repo" status --porcelain)" ] || { echo "commit what is here first"; exit 1; }
	was=$(git -C "$at" rev-parse HEAD)
	git -C "$repo" merge-base --is-ancestor "$was" HEAD || { echo "the copy has commits of its own"; exit 1; }
	git -C "$at" add -A
	patch=$(mktemp); trap 'rm -f "$patch"' EXIT
	git -C "$at" diff --cached --binary > "$patch"
	# The check decides, so a task may not change it; nor what runs by itself on a commit.
	if git -C "$at" diff --cached --name-only | grep -E '^(accept/self|\.git|\.github/|go\.(mod|sum)$)'; then echo "it touches these, which only a person changes"; exit 1; fi
	git -C "$repo" apply --3way "$patch"
	(cd "$repo" && accept/self.sh) || { echo "the check fails here; git restore --staged --worktree . undoes it"; exit 1; }
	git -C "$repo" diff --cached --stat ;;
*) sed -n 2,6p "$0"; exit 1 ;;
esac
