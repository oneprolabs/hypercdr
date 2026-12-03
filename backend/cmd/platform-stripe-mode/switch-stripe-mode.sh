#!/usr/bin/env bash
set -Eeuo pipefail
umask 077
install_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
target=""
action=""
confirmed=false
usage() {
  cat <<'HELP'
HyperCDR Stripe billing mode management

Usage:
  bash switch-stripe-mode.sh prepare --to live|test
  bash switch-stripe-mode.sh check   --to live|test
  bash switch-stripe-mode.sh switch  --to live|test [--confirm]
  bash switch-stripe-mode.sh --help

Actions:
  prepare  Create secrets/stripe-live.env or stripe-test.env with private
           permissions. Never overwrite an existing file. No Docker or Stripe
           calls; no changes to active configuration, services or database.
  check    Validate the prepared file, key mode and both Flex prices using
           read-only Stripe requests. Does not create configuration/backup files
           or switch modes.
  switch   Validate, confirm, back up, stop both APIs, switch configuration and
           database mode, restart the active API and check readiness. Attempts
           to restore the original mode/configuration on failure.

Options:
  --to live|test  Required target environment.
  --confirm      switch only: explicitly skip the interactive confirmation.
  -h, --help     Show this help without accessing Docker, Stripe or the database.

Example (run on the installation host):
  cd /var/lib/hypercdr
  sudo bash ./switch-stripe-mode.sh prepare --to live
  sudo nano ./secrets/stripe-live.env
  sudo bash ./switch-stripe-mode.sh check --to live
  sudo bash ./switch-stripe-mode.sh switch --to live

Fill in the target restricted key, webhook signing secret and monthly/annual
price IDs locally. Never edit the active stripe.env before switching.
Use --to test for the reverse direction. Backups are stored under backups/.
Only standard single-host blue/green Docker deployments with internal PostgreSQL
are supported. Switching briefly interrupts the API. Test and live subscriptions
remain separate. Switching away from live does NOT cancel real Stripe charges.
Webhook delivery and actual payments require separate acceptance testing.
HELP
}
[[ $# -gt 0 ]] || { usage; exit 0; }
while [[ $# -gt 0 ]]; do
  case "$1" in
    prepare|check|switch) [[ -z "$action" ]] || { usage >&2; exit 2; }; action="$1"; shift ;;
    --to) target="${2:?missing target}"; shift 2 ;;
    --confirm) confirmed=true; shift ;;
    help|-h|--help) usage; exit 0 ;;
    *) echo "Unknown option: $1" >&2; usage >&2; exit 2 ;;
  esac
done
die() { echo "[stripe-switch] $*" >&2; exit 1; }
[[ -n "$action" ]] || { usage >&2; die "Select prepare, check or switch explicitly."; }
[[ "$target" == test || "$target" == live ]] || die "Use --to live or --to test."
[[ "$confirmed" != true || "$action" == switch ]] || die "--confirm is only valid for switch."
for dependency in flock install mktemp; do
  command -v "$dependency" >/dev/null || die "Missing command: $dependency"
done
cd "$install_dir"
[[ -f .env && -f docker-compose.yaml && -f .active_color ]] || die "Run this script from an installed blue/green Docker platform."
exec 9> .deploy.lock
flock -n 9 || die "A deployment or billing switch is running. Retry after it finishes."
[[ ! -d .deploy.lock.d ]] || die "A legacy deployment lock exists."
candidate="$install_dir/secrets/stripe-$target.env"
[[ ! -L secrets && ! -L "$candidate" ]] || die "Configuration symlinks are not supported."
if [[ "$action" == prepare ]]; then
  if [[ -e "$candidate" ]]; then
    [[ -f "$candidate" ]] || die "Target configuration is not a regular file."
    echo "Already exists: $candidate. File retained unchanged."
    exit 0
  fi
  mkdir -p secrets
  chmod 700 secrets
  (set -o noclobber; printf 'HCDR_STRIPE_MODE=%s\nHCDR_STRIPE_SECRET_KEY=\nHCDR_STRIPE_WEBHOOK_SECRET=\nHCDR_STRIPE_FLEX_MONTHLY_PRICE_ID=\nHCDR_STRIPE_FLEX_ANNUAL_PRICE_ID=\n' "$target" > "$candidate")
  echo "Created $candidate. Fill in the $target key, webhook secret and both price IDs locally, then run check --to $target. Active configuration is unchanged."
  exit 0
fi
command -v docker >/dev/null || die "Missing command: docker"
database="$(sed -n 's/^HCDR_DATABASE_URL=//p' .env | tail -1)"
[[ "$database" =~ ^postgres(ql)?://hypercdr:[^@]+@hypercdr-postgres:5432/hypercdr(\?.*)?$ ]] || die "Automatic backup supports only the standard internal PostgreSQL database. Use an administrator maintenance plan for a custom database."
[[ -z "${HCDR_DATABASE_URL:-}" || "$HCDR_DATABASE_URL" == "$database" ]] || die "An inherited database override is set. Run from a clean administration shell."
color="$(tr -d '[:space:]' < .active_color)"
[[ "$color" == blue || "$color" == green ]] || die "Invalid active release marker."
service="hypercdr-platform-api-$color"
compose() { docker compose --env-file "$install_dir/.env" -f "$install_dir/docker-compose.yaml" --project-name hypercdr --profile blue --profile green "$@"; }
tool() { compose run --rm --no-deps -T --entrypoint platform-stripe-mode "$service" "$@"; }
current="$(tool --status)"
[[ "$current" == test || "$current" == live ]] || die "Cannot determine database mode. Upgrade the platform first."
configured="$(sed -n 's/^HCDR_STRIPE_CONFIG_FILE=//p' .env | tail -1)"
[[ -n "$configured" ]] || die "Stripe configuration path is not enabled. Upgrade the installation first."
[[ -z "${HCDR_STRIPE_CONFIG_FILE:-}" || "$HCDR_STRIPE_CONFIG_FILE" == "$configured" ]] || die "An inherited Stripe configuration override is set. Run from a clean administration shell."
[[ "$configured" == /deploy/secrets/stripe.env || "$configured" == /deploy/secrets/stripe-sandbox.env ]] || die "Custom configuration path is unsupported. Use /deploy/secrets/stripe.env."
active="$install_dir/${configured#/deploy/}"
candidate="$install_dir/secrets/stripe-$target.env"
[[ "$active" != "$candidate" ]] || die "Active configuration must use stripe.env, not the target preparation file."
[[ ! -L secrets && ! -L "$active" && ! -L "$candidate" ]] || die "Configuration symlinks are not supported."
[[ -f "$active" ]] || die "Active Stripe configuration is missing."
if [[ "$action" == switch && "$current" == "$target" ]]; then
  tool --check-config "$configured" --to "$target"
  echo "Already in $target mode. Active configuration verified. No changes made."
  exit 0
fi
[[ -f "$candidate" ]] || die "Target configuration is missing or not a regular file. Run prepare --to $target and fill it in first."
tool --check-config "/deploy/secrets/stripe-$target.env" --to "$target"
echo "Switch: $current -> $target. Test and live subscriptions remain separate. Users without a paid subscription in the target mode use Free; manual licenses are retained."
echo "Existing Stripe subscriptions are NOT canceled; switching away from live does NOT stop real charges."
if [[ "$action" == check ]]; then
  echo "Preflight passed. No services, active configuration or database mode were changed."
  exit 0
fi
if [[ "$confirmed" != true ]]; then
  read -r -p "Type SWITCH TO ${target^^} to back up and switch: " answer
  [[ "$answer" == "SWITCH TO ${target^^}" ]] || die "Canceled. No billing changes made."
fi
[[ ! -L backups ]] || die "Backup directory must not be a symlink."
mkdir -p backups
backup="$(mktemp -d "$install_dir/backups/stripe-switch-$(date -u +%Y%m%dT%H%M%SZ)-XXXXXX")"
chmod 700 "$backup"
install -m 600 "$active" "$backup/stripe.env"
install -m 600 "$candidate" "$backup/target.env"
install -m 600 .env "$backup/platform.env"
install -m 600 docker-compose.yaml "$backup/docker-compose.yaml"
printf '%s\n' "$current" > "$backup/original-mode"
install -m 600 .active_color "$backup/active-color"
[[ ! -L "$install_dir/secrets/stripe-$current.env" ]] || die "Source preparation file must not be a symlink."
install -m 600 "$backup/stripe.env" "$install_dir/secrets/stripe-$current.env"
tool --check-config "/deploy/${backup#"$install_dir/"}/target.env" --to "$target"
stopped=false
finished=false
atomic_config() {
  local temporary
  temporary="$(mktemp "${active}.XXXXXX")"
  install -m 600 "$1" "$temporary"
  mv -f "$temporary" "$active"
}
ready() {
  local attempt
  for ((attempt=0; attempt<30; attempt++)); do
    if docker exec hypercdr-edge wget -T 5 -q -O /dev/null "http://$service:18080/readyz" >/dev/null 2>&1; then return 0; fi
    sleep 2
  done
  return 1
}
recover() {
  local result=$? observed
  trap - EXIT INT TERM
  if [[ "$finished" != true && "$stopped" == true ]]; then
    echo "Switch interrupted. Attempting to restore $current mode; backup: $backup" >&2
    if compose stop hypercdr-platform-api-blue hypercdr-platform-api-green; then
      observed="$(tool --status)" || observed=unknown
      if [[ "$observed" == "$target" ]]; then
        tool --from "$target" --to "$current" --confirm || observed=unknown
        [[ "$observed" == unknown ]] || observed="$current"
      fi
      if [[ "$observed" == "$current" ]] && atomic_config "$backup/stripe.env" && compose up -d --no-deps "$service" && ready; then
        echo "Original billing mode and configuration restored. No database restore was performed." >&2
      else
        compose stop hypercdr-platform-api-blue hypercdr-platform-api-green || true
        echo "Automatic recovery incomplete. Keep APIs stopped; use backup $backup for administrator recovery. Do not restore the database blindly." >&2
      fi
    else
      echo "Could not stop APIs. Administrator intervention required; backup: $backup" >&2
    fi
  fi
  exit "$result"
}
trap recover EXIT
trap 'exit 130' INT
trap 'exit 143' TERM
stopped=true
compose stop hypercdr-platform-api-blue hypercdr-platform-api-green
compose exec -T hypercdr-postgres pg_dump -U hypercdr -d hypercdr -Fc > "$backup/platform.dump"
test -s "$backup/platform.dump"
compose exec -T hypercdr-postgres pg_restore --list < "$backup/platform.dump" > "$backup/database-contents.txt"
echo "Private backup verified: $backup"
atomic_config "$backup/target.env"
tool --from "$current" --to "$target" --confirm
compose up -d --no-deps "$service"
ready || die "API readiness check failed."
[[ "$(tool --status)" == "$target" ]] || die "Database mode verification failed."
finished=true
echo "Switched to $target. Backup: $backup. Verify webhook delivery and subscription behavior separately. No payment was initiated by this script."
