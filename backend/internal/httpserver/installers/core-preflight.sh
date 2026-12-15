# The probe checks image availability on the node that runs it. A cached
# image can satisfy the probe. Release validation is responsible for checking
# that every published component image exists, so registration only pulls one
# representative image instead of pre-downloading the complete runtime set.
run_image_pull_preflights() {
  [[ "$IMAGE_PULL_PREFLIGHT" == "true" ]] || return 0
  log_info "Checking one representative managed image"
  preflight_image_pull "hypercdr-registry-check" "$AGENT_IMAGE" "      command: [\"${AGENT_COMMAND:-/comm-agent}\"]"
}
