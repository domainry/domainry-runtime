#!/usr/bin/env bash
set -euo pipefail
umask 077
cd "$(dirname "$0")/.."
export GOWORK=off
build="$(cd ../.. && pwd -P)/.artifacts/procurement-review"
project=procurement
case "$#:${1:-}" in
  1:trade) project=trade; shift ;;
  0:|1:reset|1:snapshots|2:restore) ;;
  *) echo "Usage: review.sh [trade | reset | snapshots | restore SNAPSHOT]" >&2; exit 2 ;;
esac
if [[ -L "$build" || -L "$(dirname "$build")" ]]; then
  echo "Refusing a linked review directory." >&2
  exit 1
fi
store="$build"
if [[ -n "${DOMAINRY_TRADE_DEMO_ROOT:-}" ]]; then
  # A new project build may exercise the current demo in place. Never
  # initialize a second store or move signing material into the source ZIP.
  if [[ "$project" != trade || ! -f ../../trade-project.json || "$DOMAINRY_TRADE_DEMO_ROOT" != /* ]]; then
    echo "Reusing a demo requires a standalone trade build and an absolute demo root." >&2
    exit 2
  fi
  owner="$(cd "$DOMAINRY_TRADE_DEMO_ROOT" && pwd -P)"
  store="$owner/.artifacts/procurement-review"
  if [[ ! -d "$owner/examples/procurement" || -L "$owner/.artifacts" || -L "$store" ||
        ! -s "$store/data/runtime.db" || ! -s "$store/data/trade-ledger.key" ]]; then
    echo "Expected an existing trade demo with its SQLite database and ledger key." >&2
    exit 1
  fi
fi
if command -v lsof >/dev/null && lsof -nP -iTCP:8196 -sTCP:LISTEN >/dev/null; then
  echo "Port 8196 is already in use. Stop the running instance before restarting." >&2
  exit 1
fi
mkdir -p "$build"/{bin,frontend,logs}
chmod 700 "$build"
if [[ -f ../../trade-project.json ]]; then
  go build -trimpath -buildvcs=false -mod=readonly -o "$build/bin/procurement" ./cmd/review
else
  go build -mod=readonly -o "$build/bin/procurement" ./cmd/review
fi
if [[ $# == 0 ]]; then
  # A normal restart follows the active demo, including a restored snapshot.
  # The locked Go store validates the project and key before opening SQLite.
  if [[ -f "$build/data/trade-ledger.key" ]]; then
    project=trade
  fi
  python3 scripts/bundle.py "$build/frontend/source-owned-app.tar" "$project"
fi
if [[ "$store" != "$build" ]]; then
  # The host checks the canonical demo path and takes its exclusive lock.
  # The trade model is embedded in the new executable.
  cd "$owner/examples/procurement"
fi
exec env -i HOME="$HOME" PATH="$PATH" TMPDIR="${TMPDIR:-/tmp}" \
  APP_ENV=development REVIEW_PROJECT="$project" RUNTIME_INSTANCE_ID=procurement-main IDENTITY_AUDIENCE=domainry-runtime \
  AUTH_DEFAULT_PASSWORD='Domainry!123' AUTH_INITIAL_CREDENTIAL_ROTATION_REQUIRED=false \
  DATABASE_DRIVER=sqlite APP_DB_PATH="$store/data/runtime.db" DATABASE_MIGRATION_MODE=apply \
  LOG_LEVEL=warn LOG_ENCODING=json LOG_CONSOLE=true LOG_DIRECTORY="$build/logs" \
  LOG_DIAGNOSTIC_ENABLED=false LOG_HTTP_CONTENT=false LOG_SQL_STATEMENT=false TELEMETRY_EXPORTER=none \
  UPLOAD_DIR="$store/data/uploads" HTTP_PUBLIC_ADDR=127.0.0.1:8196 HTTP_PUBLIC_ORIGINS=http://127.0.0.1:8196 \
  CORS_ALLOWED_ORIGINS=http://127.0.0.1:8196 IDENTITY_REDIRECT_URLS=http://127.0.0.1:8196/auth/callback \
  IDENTITY_BROWSER_RETURN_URLS=http://127.0.0.1:8196/auth/callback \
  INITIAL_TENANT_CREDENTIAL_FILE="$store/data/initial-admin.json" INITIAL_TENANT_CODE=procurement \
  INITIAL_TENANT_NAME=采购验收 INITIAL_TENANT_FIRST_STORE_CODE=main INITIAL_TENANT_FIRST_STORE_NAME=采购部 \
  INITIAL_TENANT_ADMIN_LOGIN_ID=admin@example.com INITIAL_TENANT_ADMIN_NAME=管理员 "$build/bin/procurement" "$@"
