#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
RUNTIME_DIR="$(mktemp -d)"
trap 'rm -rf "${RUNTIME_DIR}"' EXIT
ENV_FILE="${RUNTIME_DIR}/.env"
cat >"${ENV_FILE}" <<'EOF'
POSTGRES_IMAGE=postgres:16
HCDR_POSTGRES_PASSWORD=test-password
HCDR_DATABASE_URL=postgres://hypercdr:test-password@hypercdr-postgres:5432/hypercdr?sslmode=disable
HCDR_IMAGE_REGISTRY=registry.example/hypercdr
HCDR_RELEASE_TOKEN=test-release-token
HCDR_REGISTRATION_EXECUTOR_TOKEN=test-registration-token
HCDR_DOMAIN=hypercdr.com
HCDR_TLS_DIR=/tmp/tls
HCDR_HTTPS_PORT=12443
HCDR_INSTALL_DIR=/srv/hypercdr-custom
HCDR_STRIPE_CONFIG_FILE=/deploy/secrets/stripe.env
HCDR_RELEASE_MANIFEST_PATH=/deploy/current-release.json
HCDR_TLS_CERT_FILE=/tmp/tls.crt
HCDR_TLS_KEY_FILE=/tmp/tls.key
PLATFORM_API_BLUE_IMAGE=registry.example/hypercdr/platform-api:test
PLATFORM_FRONTEND_BLUE_IMAGE=registry.example/hypercdr/platform-frontend:test
PLATFORM_API_GREEN_IMAGE=registry.example/hypercdr/platform-api:test
PLATFORM_FRONTEND_GREEN_IMAGE=registry.example/hypercdr/platform-frontend:test
REGISTRATION_EXECUTOR_IMAGE=registry.example/hypercdr/cluster-registration-executor:test
EOF

rendered="${RUNTIME_DIR}/compose.yaml"
docker compose --env-file "${ENV_FILE}" -f "${ROOT_DIR}/docker-compose.yml" \
  --profile blue --profile green --profile website config >"${rendered}"
docker compose --env-file "${ENV_FILE}" -f "${ROOT_DIR}/docker-compose.yml" \
  --profile blue --profile green --profile website config --format json >"${RUNTIME_DIR}/compose.json"

for service in \
  hypercdr-edge hypercdr-postgres \
  hypercdr-platform-api-blue hypercdr-platform-frontend-blue \
  hypercdr-platform-api-green hypercdr-platform-frontend-green \
  hypercdr-cluster-registration-executor; do
  grep -Fq "  ${service}:" "${rendered}"
done

! grep -Fq 'hypercdr-platform-upgrader:' "${rendered}"
grep -Fq 'hypercdr-website:' "${rendered}"
grep -Fq 'profiles:' "${rendered}"
grep -Fq 'profiles:' "${rendered}"
grep -Fq 'published: "12443"' "${rendered}"
grep -Fq 'published: "12445"' "${rendered}"
grep -Fq 'target: 443' "${rendered}"
! grep -Eq 'published: "(80|443|18080|3002|5432)"' "${rendered}"
grep -Fq 'hypercdr-edge:' "${rendered}"
grep -Fq 'image: registry.cn-beijing.aliyuncs.com/oneprolabs/hypercdr:nginx-1.27-alpine' "${rendered}"
grep -Fq 'networks: [hypercdr-proxy, hypercdr-blue, hypercdr-green]' "${ROOT_DIR}/docker-compose.yml"
grep -Fq 'hypercdr-platform-api-blue:18080' "${ROOT_DIR}/docker/nginx/upstream.conf.default"
grep -Fq 'resolver 127.0.0.11 valid=10s' "${ROOT_DIR}/docker/nginx/edge.conf"
grep -Fq 'proxy_pass http://$hypercdr_api_active' "${ROOT_DIR}/docker/nginx/edge.conf"
grep -Fq 'proxy_pass http://$hypercdr_frontend_active' "${ROOT_DIR}/docker/nginx/edge.conf"
grep -Fq 'listen 443 ssl default_server;' "${ROOT_DIR}/docker/nginx/edge.conf"
grep -Fq 'ssl_certificate /etc/hypercdr/tls/tls.crt;' "${ROOT_DIR}/docker/nginx/edge.conf"
# Preserve the external authority (including custom HTTPS ports) for installers.
grep -Fq 'proxy_set_header Host $http_host;' "${ROOT_DIR}/docker/nginx/edge.conf"
! grep -Fq 'proxy_set_header Host $host;' "${ROOT_DIR}/docker/nginx/edge.conf"
jq -e '.services["hypercdr-platform-api-blue"].networks | has("hypercdr-egress")' "${RUNTIME_DIR}/compose.json" >/dev/null
jq -e '.services["hypercdr-platform-api-green"].networks | has("hypercdr-egress")' "${RUNTIME_DIR}/compose.json" >/dev/null
jq -e '(.services["hypercdr-platform-frontend-blue"].networks | has("hypercdr-egress")) | not' "${RUNTIME_DIR}/compose.json" >/dev/null
jq -e '(.services["hypercdr-platform-frontend-green"].networks | has("hypercdr-egress")) | not' "${RUNTIME_DIR}/compose.json" >/dev/null
jq -e '.networks["hypercdr-egress"].internal != true' "${RUNTIME_DIR}/compose.json" >/dev/null
for color in blue green; do
  jq -e --arg service "hypercdr-platform-api-${color}" '
    .services[$service] |
    .environment.HCDR_RELEASE_MANIFEST_PATH == "/deploy/current-release.json" and
    .environment.HCDR_STRIPE_CONFIG_FILE == "/deploy/secrets/stripe.env" and
    any(.volumes[]; .source == "/srv/hypercdr-custom" and .target == "/deploy")
  ' "${RUNTIME_DIR}/compose.json" >/dev/null
done
grep -Fxq 'HCDR_RELEASE_MANIFEST_PATH=/deploy/current-release.json' "${ROOT_DIR}/scripts/release/install-blue-green.sh"

echo "blue-green compose contract passed"

! grep -Eq "external: true|nginx-proxy-manager|HCDR_NPM_UPSTREAM_READY" "${ROOT_DIR}/docker-compose.yml"

# Allow the executor to finish its bounded TERM rollback and persist failure.
jq -e ' .services["hypercdr-cluster-registration-executor"].stop_grace_period == "1m0s" ' "${RUNTIME_DIR}/compose.json" >/dev/null
