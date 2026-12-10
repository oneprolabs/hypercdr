# Deploy Community to internal host 159

47 deploys from the release workflow. On a successful publish, a separate job
dispatches the 159 workflow on the default branch when repository variable
`HCDR_DEPLOY_159_ENABLED` is `true`. It does not wait for 159. The 159 workflow
has its own queue and concurrency group. A 159 failure or offline runner does
not hold the release queue or change the result of the 47 deployment job.

Onboard 159 before enabling the variable:

1. Use an organization runner group named `hypercdr-deploy-159`. Allow this
   repository and restrict the group to the deployment workflow
   `oneprolabs/hypercdr/.github/workflows/deploy-159.yml@refs/heads/main`. This
   repository is public. Do not register a general-purpose runner that can
   execute its pull requests. Use a group that supports workflow restrictions.
2. Register a runner service on 159 with label `deploy-159` under a dedicated
   account. It needs outbound GitHub and registry connectivity, plus `ip`,
   `sudo`, `gh`, `openssl`, `jq` and `curl`. Configure the
   `internal-159` GitHub environment for the default branch.
3. Verify the existing blue/green installation in `/var/lib/hypercdr`, its
   registry access, and the account's noninteractive sudo permissions for the
   specific commands in `scripts/release/deploy-159.sh`. Keep its local
   environment and Nginx configuration. Keep the runner's registration token
   out of the repository.
4. Enable `HCDR_DEPLOY_159_ENABLED` and dispatch **Deploy Community to 159**
   with the published version. Confirm its signed-manifest validation and
   readiness. A failed 159 deploy can be retried from that workflow without
   dispatching a new release or deploying 47 again.
