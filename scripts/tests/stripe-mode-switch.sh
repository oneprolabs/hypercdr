#!/usr/bin/env bash
set -euo pipefail
root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
work="$(mktemp -d "${root}/../hypercdr-runtime/validation/stripe-switch.XXXXXX")"
trap 'rm -rf "$work"' EXIT
mkdir -p "$work/bin"
cat > "$work/bin/docker" <<'MOCK'
#!/usr/bin/env bash
set -euo pipefail
printf '%s\n' "$*" >> "$FAKE_HOME/commands"
case " $* " in
  *' --status '*) cat "$FAKE_HOME/mode" ;;
  *' --check-config '*) [[ "${FAKE_BAD_CONFIG:-false}" != true ]] ;;
  *' --from '*)
    while [[ $# -gt 0 ]]; do
      if [[ "$1" == --to ]]; then
        printf '%s\n' "$2" > "$FAKE_HOME/mode"
        [[ "${FAKE_SWITCH_FAIL:-false}" != true || "$2" != live ]]
        break
      fi
      shift
    done ;;
  *' pg_dump '*) [[ "${FAKE_DUMP_FAIL:-false}" != true ]]; printf 'FAKE DATABASE ARCHIVE\n' ;;
  *' pg_restore --list '*) cat >/dev/null; [[ "${FAKE_VERIFY_FAIL:-false}" != true ]]; echo verified ;;
  *' wget '*) [[ "${FAKE_READY_FAIL:-false}" != true || "$(cat "$FAKE_HOME/mode")" != live ]] ;;
esac
MOCK
printf '#!/usr/bin/env bash\nexit 0\n' > "$work/bin/sleep"
chmod +x "$work/bin/"*
export PATH="$work/bin:$PATH"
setup() {
  export FAKE_HOME="$work/$1"
  mkdir -p "$FAKE_HOME/secrets"
  cp "$root/backend/cmd/platform-stripe-mode/switch-stripe-mode.sh" "$FAKE_HOME/switch-stripe-mode.sh"
  printf 'HCDR_STRIPE_CONFIG_FILE=/deploy/secrets/stripe.env\nHCDR_DATABASE_URL=postgres://hypercdr:fixture@hypercdr-postgres:5432/hypercdr?sslmode=disable\n' > "$FAKE_HOME/.env"
  printf 'services: {}\n' > "$FAKE_HOME/docker-compose.yaml"
  printf 'blue\n' > "$FAKE_HOME/.active_color"
  printf 'test\n' > "$FAKE_HOME/mode"
  printf 'old-private-test-config\n' > "$FAKE_HOME/secrets/stripe.env"
  printf 'new-private-live-config\n' > "$FAKE_HOME/secrets/stripe-live.env"
  : > "$FAKE_HOME/commands"
}
run() { bash "$FAKE_HOME/switch-stripe-mode.sh" "$@" > "$FAKE_HOME/result" 2>&1; }
setup template
rm "$FAKE_HOME/secrets/stripe-live.env"
run prepare --to live
test "$(stat -c %a "$FAKE_HOME/secrets/stripe-live.env")" = 600
grep -q '^HCDR_STRIPE_MODE=live$' "$FAKE_HOME/secrets/stripe-live.env"
test ! -s "$FAKE_HOME/commands"
printf 'preserved-private-config\n' > "$FAKE_HOME/secrets/stripe-live.env"
run prepare --to live
grep -qx 'preserved-private-config' "$FAKE_HOME/secrets/stripe-live.env"
test ! -s "$FAKE_HOME/commands"
for operation in check switch; do
  setup "missing-$operation"
  rm "$FAKE_HOME/secrets/stripe-live.env"
  if run "$operation" --to live; then exit 1; fi
  test ! -e "$FAKE_HOME/secrets/stripe-live.env"
  ! grep -q ' stop ' "$FAKE_HOME/commands"
done
setup help
for option in --help -h help ''; do
  if [[ -n "$option" ]]; then run "$option"; else run; fi
  grep -q 'prepare --to live|test' "$FAKE_HOME/result"
  grep -q 'check   --to live|test' "$FAKE_HOME/result"
  grep -q 'switch  --to live|test' "$FAKE_HOME/result"
  grep -q 'does NOT cancel real Stripe charges' "$FAKE_HOME/result"
  test ! -s "$FAKE_HOME/commands"
done
if run --to live --confirm; then exit 1; fi
if run check --to live --confirm; then exit 1; fi
if run prepare check --to live; then exit 1; fi
test ! -s "$FAKE_HOME/commands"
setup preflight
run check --to live
! grep -q ' stop ' "$FAKE_HOME/commands"
test "$(cat "$FAKE_HOME/mode")" = test
setup invalid
if FAKE_BAD_CONFIG=true run switch --to live --confirm; then exit 1; fi
! grep -q ' stop ' "$FAKE_HOME/commands"
setup canceled
if printf 'NO\n' | run switch --to live; then exit 1; fi
! grep -q ' stop ' "$FAKE_HOME/commands"
setup success
run switch --to live --confirm
test "$(cat "$FAKE_HOME/mode")" = live
grep -q '^new-private-live-config$' "$FAKE_HOME/secrets/stripe.env"
grep -q '^old-private-test-config$' "$FAKE_HOME/secrets/stripe-test.env"
backup="$(find "$FAKE_HOME/backups" -mindepth 1 -maxdepth 1 -type d)"
test "$(stat -c %a "$backup")" = 700
test "$(stat -c %a "$backup/platform.dump")" = 600
grep -q '^old-private-test-config$' "$backup/stripe.env"
grep -q 'pg_restore --list' "$FAKE_HOME/commands"
grep -q 'stop hypercdr-platform-api-blue hypercdr-platform-api-green' "$FAKE_HOME/commands"
run switch --to live --confirm
grep -q 'Already in live mode' "$FAKE_HOME/result"
run switch --to test --confirm
test "$(cat "$FAKE_HOME/mode")" = test
grep -q '^old-private-test-config$' "$FAKE_HOME/secrets/stripe.env"
for failure in dump verify switch ready; do
  setup "$failure"
  case "$failure" in
    dump) export FAKE_DUMP_FAIL=true ;;
    verify) export FAKE_VERIFY_FAIL=true ;;
    switch) export FAKE_SWITCH_FAIL=true ;;
    ready) export FAKE_READY_FAIL=true ;;
  esac
  if run switch --to live --confirm; then exit 1; fi
  test "$(cat "$FAKE_HOME/mode")" = test
  grep -q '^old-private-test-config$' "$FAKE_HOME/secrets/stripe.env"
  grep -q 'Original billing mode and configuration restored' "$FAKE_HOME/result"
  unset FAKE_DUMP_FAIL FAKE_VERIFY_FAIL FAKE_SWITCH_FAIL FAKE_READY_FAIL
done
setup symlink
rm "$FAKE_HOME/secrets/stripe-live.env"
ln -s "$FAKE_HOME/secrets/stripe.env" "$FAKE_HOME/secrets/stripe-live.env"
if run switch --to live --confirm; then exit 1; fi
! grep -q ' stop ' "$FAKE_HOME/commands"
setup external
printf 'HCDR_DATABASE_URL=postgres://external.invalid/production\n' > "$FAKE_HOME/.env"
if run switch --to live --confirm; then exit 1; fi
! grep -q ' stop ' "$FAKE_HOME/commands"
setup locked
(
  exec 8> "$FAKE_HOME/.deploy.lock"
  flock -n 8
  if run switch --to live --confirm; then exit 1; fi
  grep -q 'deployment or billing switch is running' "$FAKE_HOME/result"
)
echo 'Stripe switch: template, preflight, cancellation, backup, round-trip, idempotence, recovery, symlink and deployment-lock tests passed'
