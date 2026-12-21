#!/bin/sh
# Checks the API image entrypoint with a stub `api` on PATH: startup order is
# migrate, seed, then the command; a failing step stops the startup.
# Run from anywhere: sh backend/docker-entrypoint_test.sh
set -eu

backend_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
tmp_dir=$(mktemp -d)
trap 'rm -rf "$tmp_dir"' EXIT HUP INT TERM
mkdir -p "$tmp_dir/bin"

cat >"$tmp_dir/bin/api" <<'EOF'
#!/bin/sh
printf 'api %s\n' "$*" >>"$CALL_LOG"
[ "$1" != "${FAIL_STEP:-}" ]
EOF
chmod +x "$tmp_dir/bin/api"

calls() {
  awk '{ if (NR > 1) printf "\n"; printf "%s", $0 }' "$CALL_LOG"
}

check() {
  if [ "$2" != "$3" ]; then
    printf '%s\nExpected startup calls:\n%s\nObserved startup calls:\n%s\n' "$1" "$2" "$3" >&2
    exit 1
  fi
}

export CALL_LOG="$tmp_dir/calls.log"
PATH="$tmp_dir/bin:$PATH" "$backend_dir/docker-entrypoint.sh" api serve
check "startup order" "$(printf 'api migrate\napi seed\napi serve')" "$(calls)"

: >"$CALL_LOG"
if FAIL_STEP=migrate PATH="$tmp_dir/bin:$PATH" "$backend_dir/docker-entrypoint.sh" api serve; then
  printf 'entrypoint succeeded although migrate failed\n' >&2
  exit 1
fi
check "failed migrate" "api migrate" "$(calls)"

: >"$CALL_LOG"
if FAIL_STEP=seed PATH="$tmp_dir/bin:$PATH" "$backend_dir/docker-entrypoint.sh" api serve; then
  printf 'entrypoint succeeded although seed failed\n' >&2
  exit 1
fi
check "failed seed" "$(printf 'api migrate\napi seed')" "$(calls)"

printf 'docker entrypoint startup order: PASS\n'
