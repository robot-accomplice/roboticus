#!/usr/bin/env bash
set -euo pipefail

usage() {
  cat <<'USAGE'
Usage: scripts/branch-cleanup-report.sh [--delete-local] [--delete-remote] [--base REF ...] [--delete-prefix PREFIX ...]

Produces a markdown branch cleanup report. By default this is a dry run.

Rules:
- protected branches and release/history branches are never deleted
- local branches are prunable only when their tip is contained in at least one base ref
- remote branches are prunable only when their tip is contained in at least one base ref
- delete mode only deletes prunable branches matching at least one --delete-prefix
- ambiguous, missing, or unique-tip branches are retained and reported

Default bases: main develop c/v1.1.0-program
Default delete prefixes: c/v1.1.0-
USAGE
}

delete_local=0
delete_remote=0
bases=()
delete_prefixes=()

while [[ $# -gt 0 ]]; do
  case "$1" in
    --delete-local)
      delete_local=1
      shift
      ;;
    --delete-remote)
      delete_remote=1
      shift
      ;;
    --base)
      shift
      [[ $# -gt 0 ]] || { echo "--base requires a ref" >&2; exit 2; }
      bases+=("$1")
      shift
      ;;
    --delete-prefix)
      shift
      [[ $# -gt 0 ]] || { echo "--delete-prefix requires a prefix" >&2; exit 2; }
      delete_prefixes+=("$1")
      shift
      ;;
    -h|--help)
      usage
      exit 0
      ;;
    *)
      echo "unknown argument: $1" >&2
      usage >&2
      exit 2
      ;;
  esac
done

if [[ ${#bases[@]} -eq 0 ]]; then
  bases=(main develop c/v1.1.0-program)
fi

if [[ ${#delete_prefixes[@]} -eq 0 ]]; then
  delete_prefixes=(c/v1.1.0-)
fi

protected_regex='^(main|develop|HEAD|origin/HEAD|c/v1\.1\.0-program|release/.+|origin/release/.+)$'
current_branch="$(git branch --show-current)"

ref_exists() {
  git rev-parse --verify --quiet "$1^{commit}" >/dev/null
}

contained_by() {
  local ref="$1"
  local base
  for base in "${bases[@]}"; do
    if ref_exists "$base" && git merge-base --is-ancestor "$ref" "$base"; then
      printf '%s' "$base"
      return 0
    fi
  done
  return 1
}

matches_delete_prefix() {
  local branch="$1"
  local prefix
  for prefix in "${delete_prefixes[@]}"; do
    if [[ "$branch" == "$prefix"* ]]; then
      return 0
    fi
  done
  return 1
}

print_header() {
  echo "# Branch Cleanup Report"
  echo
  echo "- Generated: $(date -u '+%Y-%m-%dT%H:%M:%SZ')"
  echo "- Mode: $([[ $delete_local -eq 1 || $delete_remote -eq 1 ]] && echo delete || echo dry-run)"
  echo "- Bases: ${bases[*]}"
  echo "- Delete prefixes: ${delete_prefixes[*]}"
  echo "- Current branch: ${current_branch:-detached}"
  echo
}

print_header

echo "## Local Branches"
echo
echo "| Branch | Status | Evidence | Action |"
echo "|---|---|---|---|"

local_deleted=0
local_prunable=0
local_retained=0

while IFS= read -r branch; do
  [[ -z "$branch" ]] && continue
  if [[ "$branch" =~ $protected_regex || ( -n "$current_branch" && "$branch" == "$current_branch" ) ]]; then
    echo "| \`$branch\` | retained | protected branch | none |"
    local_retained=$((local_retained + 1))
    continue
  fi
  if base=$(contained_by "$branch"); then
    local_prunable=$((local_prunable + 1))
    if [[ $delete_local -eq 1 ]]; then
      if ! matches_delete_prefix "$branch"; then
        echo "| \`$branch\` | retained | tip contained in \`$base\`, but outside delete prefixes | none |"
        local_retained=$((local_retained + 1))
        continue
      fi
      git branch -d "$branch" >/dev/null
      echo "| \`$branch\` | deleted | tip contained in \`$base\` | \`git branch -d $branch\` |"
      local_deleted=$((local_deleted + 1))
    else
      echo "| \`$branch\` | prunable | tip contained in \`$base\` | dry-run |"
    fi
  else
    echo "| \`$branch\` | retained | unique tip or base unavailable | none |"
    local_retained=$((local_retained + 1))
  fi
done < <(git for-each-ref --format='%(refname:short)' refs/heads | sort)

echo
echo "## Remote Branches"
echo
echo "| Branch | Status | Evidence | Action |"
echo "|---|---|---|---|"

remote_deleted=0
remote_prunable=0
remote_retained=0

while IFS= read -r remote; do
  [[ -z "$remote" ]] && continue
  [[ "$remote" == "origin/HEAD" || "$remote" == "origin" ]] && continue
  short="${remote#origin/}"
  if [[ "$short" =~ $protected_regex || "$remote" =~ $protected_regex || ( -n "$current_branch" && "$short" == "$current_branch" ) ]]; then
    echo "| \`$remote\` | retained | protected branch | none |"
    remote_retained=$((remote_retained + 1))
    continue
  fi
  if base=$(contained_by "$remote"); then
    remote_prunable=$((remote_prunable + 1))
    if [[ $delete_remote -eq 1 ]]; then
      if ! matches_delete_prefix "$short"; then
        echo "| \`$remote\` | retained | tip contained in \`$base\`, but outside delete prefixes | none |"
        remote_retained=$((remote_retained + 1))
        continue
      fi
      git push origin --delete "$short" >/dev/null
      echo "| \`$remote\` | deleted | tip contained in \`$base\` | \`git push origin --delete $short\` |"
      remote_deleted=$((remote_deleted + 1))
    else
      echo "| \`$remote\` | prunable | tip contained in \`$base\` | dry-run |"
    fi
  else
    echo "| \`$remote\` | retained | unique tip or base unavailable | none |"
    remote_retained=$((remote_retained + 1))
  fi
done < <(git for-each-ref --format='%(refname:short)' refs/remotes/origin | sort)

echo
echo "## Summary"
echo
echo "- Local contained by configured bases: $local_prunable"
echo "- Local deleted: $local_deleted"
echo "- Local retained/protected: $local_retained"
echo "- Remote contained by configured bases: $remote_prunable"
echo "- Remote deleted: $remote_deleted"
echo "- Remote retained/protected: $remote_retained"
