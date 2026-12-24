#!/usr/bin/env bash
# source.sh 1|2|3: puts the code of a stage into .stages/, builds its frontend, and prints the folder.
# It is the code of the tag, unchanged. Only the Dockerfile is new, because the first two stages had none.
set -euo pipefail
cd "$(dirname "$0")/.."
case $1 in
  1) ref=stage-1-monolith ;;
  2) ref=stage-2-modular ;;
  3) ref=stage-3-microservices ;;
  *) echo "there is no stage $1" >&2 && exit 1 ;;
esac
if [ "$1" = 3 ] && ! git rev-parse --quiet --verify "refs/tags/$ref" >/dev/null; then ref=HEAD; fi # until the tag exists
commit=$(git rev-parse "$ref^{commit}")
folder=$PWD/.stages/$1
if [ "$(cat "$folder/commit" 2>/dev/null)" != "$commit" ]; then
  rm -rf "$folder"
  mkdir -p "$folder"
  git archive "$commit" | tar -x -C "$folder"
  (cd "$folder" && pnpm install --frozen-lockfile --filter web --silent && pnpm --filter web build) >&2
  echo "$commit" >"$folder/commit"
fi
mkdir -p "$folder/deploy"
cp deploy/Dockerfile "$folder/deploy/"
cp .dockerignore "$folder/"
echo "$folder"
