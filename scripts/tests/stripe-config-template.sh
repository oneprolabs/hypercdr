#!/usr/bin/env bash
set -euo pipefail
ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
source "$ROOT_DIR/scripts/release/stripe-config.sh"
work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
ensure_stripe_config_template "$work/fresh"
file="$work/fresh/secrets/stripe.env"
test "$(stat -c %a "$file")" = 600
test "$(stat -c %a "$work/fresh/secrets")" = 700
grep -Fxq HCDR_STRIPE_SECRET_KEY= "$file"
test "$(stripe_config_container_path "$work/fresh")" = /deploy/secrets/stripe.env
printf 'private-existing-content\n' >"$file"
ensure_stripe_config_template "$work/fresh"
test "$(cat "$file")" = private-existing-content
mkdir -p "$work/legacy/secrets"
printf 'private-legacy-content\n' >"$work/legacy/secrets/stripe-sandbox.env"
ensure_stripe_config_template "$work/legacy"
test "$(cat "$work/legacy/secrets/stripe.env")" = private-legacy-content
test ! -e "$work/legacy/secrets/stripe-sandbox.env"
test "$(stripe_config_container_path "$work/legacy" /deploy/secrets/stripe-sandbox.env)" = /deploy/secrets/stripe.env
test "$(stripe_config_container_path "$work/legacy" /custom/stripe.env)" = /custom/stripe.env
mkdir -p "$work/link/secrets"
ln -s "$file" "$work/link/secrets/stripe.env"
if ensure_stripe_config_template "$work/link" 2>/dev/null; then exit 1; fi
test "$(cat "$file")" = private-existing-content
echo 'Stripe template creation, permissions, preservation, migration and symlink checks passed'
