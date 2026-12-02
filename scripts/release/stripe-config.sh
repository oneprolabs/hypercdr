#!/usr/bin/env bash

ensure_stripe_config_template() {
  local directory="$1/secrets" file="$1/secrets/stripe.env" legacy="$1/secrets/stripe-sandbox.env"
  [[ ! -L "$directory" && ! -L "$file" && ! -L "$legacy" ]] || { echo "Stripe configuration must not be a symbolic link" >&2; return 1; }
  mkdir -p "$directory"
  chmod 700 "$directory"
  if [[ ! -e "$file" && -f "$legacy" ]]; then
    mv "$legacy" "$file"
  fi
  if [[ ! -e "$file" ]]; then
    (
      umask 077
      set -o noclobber
      cat >"$file" <<'EOF'
HCDR_STRIPE_MODE=test
HCDR_STRIPE_SECRET_KEY=
HCDR_STRIPE_WEBHOOK_SECRET=
HCDR_STRIPE_FLEX_MONTHLY_PRICE_ID=
HCDR_STRIPE_FLEX_ANNUAL_PRICE_ID=
EOF
    ) || return 1
  fi
  [[ -f "$file" ]] || { echo "Stripe configuration must be a regular file" >&2; return 1; }
  chmod 600 "$file"
}

stripe_config_container_path() {
  local configured="${2:-}"
  if [[ "$configured" == /deploy/secrets/stripe-sandbox.env && ! -e "$1/secrets/stripe-sandbox.env" ]]; then
    configured=/deploy/secrets/stripe.env
  fi
  printf '%s\n' "${configured:-/deploy/secrets/stripe.env}"
}
