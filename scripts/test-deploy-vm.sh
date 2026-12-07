#!/bin/sh
set -eu

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
mkdir -p "$tmp/bin"
cat > "$tmp/bin/docker" <<'EOF'
#!/bin/sh
printf '%s %s\n' "${PUERBOT_IMAGE:-}" "$*" >> "$FAKE_DOCKER_LOG"
if [ "${FAKE_MIGRATE_FAIL:-}" = 1 ] && [ "$*" = 'compose --profile production run --rm --no-deps app migrate' ]; then
  exit 1
fi
EOF
cat > "$tmp/bin/curl" <<'EOF'
#!/bin/sh
if [ "${FAKE_READINESS_FAIL:-}" = 1 ]; then exit 1; fi
exit 0
EOF
cat > "$tmp/bin/sleep" <<'EOF'
#!/bin/sh
exit 0
EOF
chmod +x "$tmp/bin/docker" "$tmp/bin/curl" "$tmp/bin/sleep"
script=$(cd "$(dirname "$0")" && pwd)/deploy-vm.sh
image=ghcr.io/exevald/puernetes:0123456789abcdef0123456789abcdef01234567
old=ghcr.io/exevald/puernetes:abcdef0123456789abcdef0123456789abcdef01
export PATH="$tmp/bin:$PATH" FAKE_DOCKER_LOG="$tmp/docker.log"
cd "$tmp"
printf '%s\n' "$old" > .deployed_image
printf 'previous\n' > compose.previous.yaml
printf 'new\n' > compose.yaml
if FAKE_MIGRATE_FAIL=1 PUERBOT_IMAGE="$image" sh "$script" >/dev/null 2>&1; then
  echo 'migration failure should stop deploy' >&2
  exit 1
fi
test "$(cat compose.yaml)" = previous
grep -q "$old compose --profile production up -d --no-build app" "$FAKE_DOCKER_LOG"
printf 'new\n' > compose.yaml
if FAKE_READINESS_FAIL=1 PUERBOT_IMAGE="$image" sh "$script" >/dev/null 2>&1; then
  echo 'readiness failure should stop deploy' >&2
  exit 1
fi
test "$(cat compose.yaml)" = previous
printf 'new\n' > compose.yaml
PUERBOT_IMAGE="$image" sh "$script"
test "$(cat .deployed_image)" = "$image"
MINI_APP_ENABLED=true MINI_APP_URL=https://72-56-109-87.sslip.io PUERBOT_IMAGE="$image" sh "$script"
grep -q 'compose --profile production --profile miniapp up -d caddy' "$FAKE_DOCKER_LOG"
grep -q 'compose --profile production run --rm --no-deps app menu enable' "$FAKE_DOCKER_LOG"
