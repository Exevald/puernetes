#!/bin/sh
set -eu

if ! printf '%s' "${PUERBOT_IMAGE:-}" | grep -Eq '^ghcr.io/exevald/puernetes:[0-9a-f]{40}$'; then
  echo 'PUERBOT_IMAGE must be a commit-tagged GHCR image' >&2
  exit 1
fi

previous=""
if [ -f .deployed_image ]; then
  previous=$(cat .deployed_image)
fi

finish() {
  status=$?
  trap - EXIT
  if [ "$status" -ne 0 ]; then
    if [ -f compose.previous.yaml ]; then cp compose.previous.yaml compose.yaml; fi
    if [ -n "$previous" ]; then
      PUERBOT_IMAGE="$previous" docker compose --profile production up -d --no-build app || true
    fi
  fi
  docker logout ghcr.io >/dev/null 2>&1 || true
  exit "$status"
}
trap finish EXIT

docker compose up -d --wait db
docker compose --profile production pull app
docker compose --profile production run --rm --no-deps app migrate
docker compose --profile production up -d --no-build app

attempt=0
until curl -fsS --max-time 2 http://127.0.0.1:8080/readyz >/dev/null; do
  attempt=$((attempt + 1))
  if [ "$attempt" -ge 30 ]; then
    echo 'readiness failed; restoring previous image when available' >&2
    exit 1
  fi
  sleep 2
done

if [ "${MINI_APP_ENABLED:-false}" = true ]; then
  docker compose --profile production --profile miniapp up -d caddy
  attempt=0
  until curl -fsS --max-time 5 "${MINI_APP_URL:?set MINI_APP_URL}/readyz" >/dev/null; do
    attempt=$((attempt + 1))
    if [ "$attempt" -ge 30 ]; then
      echo 'Mini App HTTPS readiness failed' >&2
      exit 1
    fi
    sleep 2
  done
  docker compose --profile production run --rm --no-deps app menu enable
fi

printf '%s\n' "$PUERBOT_IMAGE" > .deployed_image
