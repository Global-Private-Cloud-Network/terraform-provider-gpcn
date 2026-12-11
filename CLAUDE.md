# CLAUDE.md

## Project Overview

Terraform provider for GPCN (cloud infrastructure platform) built with Terraform Plugin Framework (v1.19.0), Go 1.26.12 and terraform-plugin-testing v1.16.0 (`go.mod`), and terraform-plugin-docs v0.25.0 (`tools/go.mod`).

Resources: `gpcn_gpu`, `gpcn_l2_segment`, `gpcn_network` (deprecated; create refused), `gpcn_resource_group`, `gpcn_ssh_key`, `gpcn_virtualmachine`, `gpcn_volume`, `gpcn_volume_attachment`, `gpcn_vpc`, `gpcn_vpc_nsg`, `gpcn_vpc_public_ip`, `gpcn_vpc_public_ip_attachment`, `gpcn_vpc_subnet`, `gpcn_vpc_vpn_connection`, `gpcn_vpc_vpn_gateway`.

Data sources: `gpcn_datacenters`, `gpcn_gpu_inventory`, `gpcn_resource_groups`, `gpcn_virtualmachine_images`, `gpcn_virtualmachine_sizes`.

Registration lives in `Resources()` / `DataSources()` in `internal/provider/provider.go`.

## Public Repository

This repository is public: code, comments, commit messages, pull request bodies and review comments are all published. The GPCN™ API's server source is private. Describe API behaviour only as a client observes it: routes, status codes, error codes, response fields and what they mean. Never cite server source: no file paths, line numbers, function, table or column names, commit hashes, or how the server implements a behaviour. Evidence from server source goes to the author privately, never into the repository or a pull request.

## Environment Setup

Required environment variables:

- `GPCN_API_KEY`: API key for authentication
- `GPCN_HOST`: Base URL for the GPCN API

Local development:

1. `go mod tidy && go install .`
2. Create `~/.terraformrc` with dev overrides pointing to your local GOBIN
3. Provider address: `gpcn.com/dev/gpcn`

## Build and Test Commands

```bash
make          # Format, lint, install, and generate (default)
make build    # Build only
make install  # Install locally
make fmt      # Format code
make lint     # Lint
make generate # Generate documentation
make test     # Run unit tests (no API credentials)
make coverage # Unit tests with a coverage profile plus coverage.html
make testacc  # Run acceptance tests (creates real resources, requires credentials)
make testaccnamed TEST='TestNetworksResource$'  # Run one test
make testacc LOGLEVEL=debug  # Control log level
```

`make test` needs a `terraform` binary, taken from `PATH` or downloaded by
terraform-plugin-testing when `PATH` has none. The `resource.UnitTest` cases run
real terraform: the validator cases stop at validation, and the plan-behaviour
tests (`internal/provider/*_resource_plan_test.go`) drive terraform against an
`httptest` mock of the GPCN API. No API credentials are needed.

## Architecture

### Resource Package Pattern

Packages under `internal/{resource}/` usually contain:

- `resource_model.go`: Terraform state model structs
- `crud_actions.go`: HTTP request/response logic and API calls
- `plan_modifiers.go`: Custom plan modifiers (optional)
- `validators.go`: Custom validators (optional)
- `logging.go`: Structured logging constants
- `errors.go`: Error message constants
- `constants.go`: API endpoints and other constants

That is the usual shape, not a rule. Packages add topic files: `networks` has
`network_interfaces.go` and `default_route.go`; `virtualmachines` has
`lifecycle.go`, `sizes.go`, `update_helpers.go`; `volumes` has `sizes.go` and
`virtualmachines.go`; `gpu` has `inventory.go`.

Exceptions:

- `internal/volumeattachments` has no `constants.go` — it composes `volumes` and reuses its endpoints.
- `internal/datacenters` holds only constants and errors; its HTTP is inline in `internal/provider/datacenter_data_source.go`. Copy the newer data-source packages (`internal/virtualmachinesizes`, `internal/virtualmachineimages`) instead.

Shared helpers live in `internal/helpers` and `internal/testutil`.

Resource schema definitions live in `internal/provider/{resource}_resource.go`.

### Key Design Patterns

1. **Separation of Concerns**: `internal/provider/` handles Terraform framework integration; `internal/{resource}/` handles API communication
2. **Async Operations**: Only endpoints that return a job are polled — networks, volumes, virtual machines, GPUs, volume attachments, and the whole VPC family (VPC create and delete, subnet create, rebind and delete, security-group create, rule replace and delete, public IP acquire, attach, detach and release, L2 segment create and delete, VPN gateway create and delete, VPN connection create, update and delete). Renames, description changes and resource-group moves on the other new resources are synchronous (a `gpcn_vpc_vpn_connection` rename is a polled update), as are the volume move (`PUT /v1/resource/volumes/{id}`), resource groups and SSH keys. `internal/client/polling.go` long-polls until completion. A 202 carries `data: { job, resource }`, or `data.jobs[]` of such elements on the VM and GPU creates; a job carries `id`, `outcome` (null while the job runs) and `failureReason`. `client.JobResponse.UnmarshalJSON` reads a job wrapped that way and a flat one. `client.JobStatusSingularResponse` (`data`) and `client.JobStatusMultiResponse` (`data.jobs[]`, read via `client.GetJobID` and `client.GetJobResourceID`) carry it, and `Data.Resource` holds a 202's row. The poll decides on `outcome` alone; `abandoned` stops like a cancel. Every create writes the resource ID to state as soon as it is known (the 202 when it names the resource, else the completed job), so a create that fails later is tainted and the next apply replaces it. The jobs endpoint constant lives in `internal/client/constants.go`. A held resource answers 409 `RESOURCE_BUSY` with `heldBy`. The updates, deletes, attaches, detaches, stops and starts of the virtual machine, GPU, volume, L2 segment, subnet, security group and elastic IP go through `client.SendWaitingForHolder`, which waits up to `polling_timeout` for that job and sends again. The job poll after an accepted send has its own full `polling_timeout`, because a shared deadline could end the poll of a job the API accepted, and the platform would then finish a change that the provider no longer watches. A create's own POST does not wait; an attach, detach, stop or start that a create sends does. Each request has its own budget, so one operation can wait several. The security group rules are read and merged again before each send, and the segment attach, the volume attach, the VM resize and the volume resize read the live resource before each send and send nothing when the work is already done (a segment only when its interface is attached, a volume only when it is attached, a VM resize only when no job holds the machine); the volume detach sends nothing when the volume is on another machine or on none. A failed read of the jobs route matches `client.ErrJobReadFailed`, and `IsNotFound` is false for it, so a 404 from a job read never drops a resource from state.
3. **Read refresh**: `gpcn_gpu`, `gpcn_network`, `gpcn_virtualmachine`, `gpcn_vpc`, `gpcn_vpc_subnet`, `gpcn_vpc_nsg` and `gpcn_l2_segment` have a `Refresh<X>ModelFromResponse` that Read calls after the mapper. Each one refreshes `name`, because Terraform reconciles a rename in place. Apart from `resource_group_id` (below), every other configured attribute keeps the configured value, because reconciling an out-of-band change to it can destroy the resource. On `gpcn_virtualmachine` that covers `size_id`: a refreshed value plans a downgrade, and the API refuses one. On `gpcn_volume` it covers `name` and `size_gb`, so neither refreshes and the resource has no such function. A drifted volume name requires replacement, and a drifted grow plans a shrink that requires one. `gpcn_ssh_key` and `gpcn_resource_group` refresh `name` inside their shared mapper, which Create and Update call too. `gpcn_volume_attachment` refreshes nothing; its Read compares the attached VM id. Create and Update keep the planned values. The VPC-family resources with a name (`gpcn_vpc`, `gpcn_vpc_subnet`, `gpcn_vpc_nsg`, `gpcn_l2_segment`) refresh `name` and `description` (the subnet also `nsg_id`, the security group also its rule set), because each reconciles in place; live counters such as `attached_nic_count` carry no plan modifier and plan Unknown. Every resource with a `resource_group_id` (`gpcn_virtualmachine`, `gpcn_gpu`, `gpcn_volume`, `gpcn_vpc`, `gpcn_l2_segment`) writes the API's value on Read, because a move reconciles in place, and on Create and Update only when the plan left it unknown (a known planned value is kept, so a move that lands mid-apply shows as drift on the next plan instead of failing the apply); the attribute is Optional+Computed with `UseNonNullStateForUnknown` (state written by 1.4.0 holds null, and `UseStateForUnknown` plans that null), the provider sends it on create when set and on update only when changed, and it never sends null or `""`. `gpcn_vpc_vpn_connection` refreshes every configured attribute except `psk`, `psk_wo_version` and `vpc_id`, because each reconciles in place and the API never returns the key; `vpn_gateway_id` is refreshed from the VPC's gateway; `gpcn_vpc_vpn_gateway` configures only `vpc_id`. `gpcn_gpu` Read also replaces an `image_name` value that `image_name` does not accept (a display name that an older import wrote, or an unaccepted name an import stored) with the API's `imageName` when that is an accepted name.
4. **Error/Logging Constants**: Centralized in each resource's `errors.go` and `logging.go`
5. **API Versioning**: All endpoints use versioned paths (e.g., `/v1/resource/virtual-machines/`), defined in each resource's `constants.go`
6. **Internal import direction**: `client`, `helpers` and `datacenters` are leaves. `l2segments`, `vpcs`, `vpcsubnets`, `vpcnsgs`, `vpcpublicips`, `networks`, `volumes`, `gpu`, `sshkeys`, `resourcegroups`, `virtualmachineimages` and `virtualmachinesizes` import `client` (and `helpers` where they validate) only; `vpcvpngateways` imports `client` only; `vpcvpnconnections` imports `vpcvpngateways` and `client`; `volumeattachments` imports `volumes` and `client`; `virtualmachines` imports `networks`, `virtualmachineimages`, `vpcpublicips` and `client`, and `vpcpublicips` must never import `virtualmachines`. `testutil` imports `client` only; `provider` imports all of them and nothing imports `provider` except `main.go` and external `_test` packages (e.g. `l2segments/schema_guard_test.go`). Only `sshkeys` imports `helpers` among the resource packages; `provider` imports it for the IPv4 and CIDR validators and the whitespace validator. Keep it acyclic
7. **Plan-test mocks serve the preflight**: `Configure` calls `GET /v1/auth/check` before any resource work, so every `httptest` mock behind a `resource.UnitTest` must answer it with `testutil.HandleAuthCheck`, or every step fails with `Cannot reach the GPCN API`
8. **`gpcn_network` is deprecated**: `ModifyPlan` refuses a create (prior state null) with `ErrDetailNetworkCreateRetired`; existing networks still read and destroy until the API answers 404; GPCN™ has retired legacy networks, so Read then drops the network from state. GPU series are validated against the live inventory (`CheckInventory`), never a fixed list. `volume_type` accepts `SSD`, `NVMe` or a storage component code; the built-in codes `vol-add-ssd` and `vol-add-nvme` are refused at plan in favour of the alias; import writes the alias for the built-in classes

### Virtual Machine Specifics

- `size_id` is required: a SKU ID from the `gpcn_virtualmachine_sizes` data source (categories are `general-purpose` and `memory-optimized`)
- Whether a `size_id` change is an in-place update or a replacement is decided in `ModifyPlan`, which asks the API for the VM's legal upgrade targets (`GET /v1/resource/data-centers/{id}/virtual-machine-sizes?vmId=`). A lookup failure fails the plan rather than proposing a destroy
- `image_id` comes from the `gpcn_virtualmachine_images` data source; changing it requires replacement
- `initial_auth` is optional and create-only: later changes update Terraform state with no API call. The create derives `authMethod` from what is set: `user_data` sends `custom` with `userData`; `initial_auth` sends `ssh-key` or `password`; neither sends no `authMethod`, and the API decides by image. `user_data` conflicts with `initial_auth` and `first_boot_script`
- `first_boot_script` and `user_data` are sensitive, create-only and never returned by a read, so a change to either requires replacement. Rules of the config alone are checked at plan (`MaxBytesValidator`, `BasicPlaneValidator`); rules that depend on the image are left to the API's 400 at apply
- `initial_auth.username` is optional and sent only when set, so the API applies the login of the image; some images refuse a username (`accepts_username` on the images data source). It is not Computed: Read never writes the API's username into a configured block
- Read fills `initial_auth` from the API only on import (a null `name` at the mapper's entry), and only for a machine with an SSH key. Any other fill fails the apply of a config without the block. The import records the key and never the username
- Networking is VPC-based: `subnet_id` is required and replaces the machine when changed; `l2_segment_ids` (up to four) attaches layer-2 segments after the machine exists, with a stop and start when the image has no network hotplug; `allocate_public_ip` (optional, default false) acquires an elastic address on the VPC, `public_ip_id` attaches one the operator holds, and the two conflict. An import never infers `allocate_public_ip`: it records the address as `public_ip_id`. `network_interfaces` is computed, one entry per interface, and reports the interface's world (`vpc` or `l2`)
- Delete reads the machine first. A machine in `Error` skips the stop, because the platform deletes it without one and a stop of such a machine can be refused. A machine in `Error` with a `failureReason` (a failed create the API left behind) also skips the detach. It lists the interfaces only when `allocate_public_ip` is true, to decide the elastic IP release as the ordinary delete does; an empty listing releases nothing; when the listing fails or lists interfaces with none primary, it releases by the configuration and warns
- Update runs every step after a stop through one runner: a failed step starts the machine again, and a failed start reports a `Virtual machine left stopped` detail that says what to do next. A retry never repeats work the live machine already carries (segment adds are computed against the live interface list; a resize the machine already has is treated as done once no job holds the machine; the stop decision compares the plan against the live machine). An update detaches a `failed` interface on a segment it adds and attaches the segment again, and the stop decision counts an added segment until an `attached` interface carries it and a removed one while any interface on it remains

### VPN Specifics

- `gpcn_vpc_vpn_gateway` is a singleton per VPC. Its API route carries the VPC id and no gateway id, so import takes the VPC id. A gateway that reads `failed` plans replacement (`ModifyPlan` marks `state` unknown and requires replace on it), because the API has no retry
- `gpcn_vpc_vpn_connection` takes the key as `psk` (sensitive, stored) or `psk_wo` with `psk_wo_version` (write-only, Terraform 1.11+); exactly one. The API never returns the key, so Read keeps the state value. The key is never logged: `vpcvpnconnections/logging.go` carries no request body. Import is `<vpc_id>/<connection_id>` and leaves `psk` and `psk_wo_version` null, so the first apply re-sends the key
- `peer_address` and `peer_cidrs` are checked at plan by `helpers.IPv4AddressValidator` and `helpers.IPv4CIDRValidator`: no leading zeros, and a CIDR with host bits is refused because the API rewrites it and the plan would never settle
- A connection adds ingress rules to the security groups of the VPC. `gpcn_vpc_nsg` hides rules whose `vpnConnectionId` is set from its rule set and re-sends them, read fresh, on every rules replace (`vpcnsgs.MergeVpnRuleBodies`)
- `client.DoOnce` sends the create POSTs for the gateway and the connection, and the connection update PUT. It retries a 429 only, honouring `Retry-After` up to `MaxRetries`, and never sends the request again after a 5xx or a transport error, because a second POST can create a second row, and a second PUT starts a second job, or meets a 409 `RESOURCE_BUSY` while the first one runs. A cancel during that backoff matches `client.ErrBusyWaitExhausted`, because no request was processed: a create looks for no row and an update carries no note that the change may still apply.
- After a create POST fails, Create adopts only a row this request could have made. It records the request start before the POST and adopts a gateway whose `createdAt` is at most two minutes before that start. A connection also needs a matching name and a `peerAddress` equal to the plan. Any other row produces an error that names the import command, and no state. The lookups run on `context.WithoutCancel`, bounded by the request timeout, so a cancelled apply still finds the row. When a connection lookup fails, the error says a connection may exist. After an adopted row that a job holds (`heldBy`), Create polls that job, best effort, before the final read
- Read stores the private key `job_active` (a job holds the row: `client.ActiveJobID` of `heldBy`; a subnet job that holds every tunnel of its VPC counts). `ModifyPlan` plans an update that sends the saved settings again only when `desired_applied` is false, the state is not `creating` or `removing`, and `job_active` is false. The warning about unapplied settings shows under the same predicate
- Read stores the private key `update_refused` when a connection failed and its `acceptedVerbs` has no `update`. `ModifyPlan` then plans a replacement
- A VPN gateway delete polls its removal job and then waits for the 404, whether the job succeeded or failed. A VPN connection delete returns as soon as a successful removal job ends, and waits for the 404 only after a failed one. The VPC delete returns when its job ends. A connection delete that parks in `removing` with a failure reason is sent once more only when at least `ResendMinBudget` (30s) of the polling budget remains; otherwise the error reports the parked reason. A second park is reported. A 409 `RESOURCE_BUSY` on the resend is waited out, and any other 409 ends the wait with the API's message. The job poll and the wait share one deadline, except that a VPC delete that met no busy holder polls its job with a full timeout
- A held resource answers 409 `RESOURCE_BUSY` with `heldBy`. The connection, gateway and VPC deletes and the connection update wait out that job with `client.AwaitHolder` and send the request again; they never branch on `heldBy.operation`, because a subnet job can hold a tunnel. A parked gateway removal gets one resend when at least `vpcvpngateways.ResendMinBudget` (30s) remains; a resend lost in transit keeps the wait going. A holder the job read does not return to this API key is waited out the same way; when the deadline passes after such a read, the error says that the read does not return it
- `gpcn_vpc_nsg` keeps an owned rule in its set when a declared rule copies it exactly, description included, and sends it once. Before a rules replace it refuses a set over 100 rules, and a failed ownership read after the replace is a warning
- Acceptance tests read `GPCN_TEST_VPN_DATACENTER_ID` (a data center that offers site-to-site VPN) and skip when it is unset

### GPU Specifics

- Specify GPU series by `series_name` (human-readable) or `series_code`; exactly one required
- `sku_code` is optional and pins an exact SKU within the series; discover SKUs with the `gpcn_gpu_inventory` data source
- `gpu_count` must be 1, 2, 4, or 8
- `image_name` specifies the OS image; must be `"ubuntu-22.04"` or `"ubuntu-24.04"` (required, changing requires replacement)
- `initial_auth.ssh_key_id` is required and create-only
- Inventory is checked before creation via `CheckInventory()`

## Testing

The only unit/acceptance split is `TF_ACC`: `resource.Test` cases skip without it,
`resource.UnitTest` cases always run. An acceptance test is any function that
calls `resource.Test`; there is no `TestAcc*` prefix in this repo, and the name
carries no marker either — `TestNetworksResource` and
`TestVirtualMachinesSizeUpgrade` are both acceptance cases, while
`TestNetworksResourceInvalidType` is a `resource.UnitTest` one. Identify an
acceptance test by that call, and pass its exact function name to
`make testaccnamed TEST=...`, anchored with a trailing `$`. The target's
`-run` regexp is unanchored, so a bare `TestNetworksResource` also runs the
five longer names that start with it.

- **Unit tests**: `testutil.SetupMockServerWithGpcnClient` (`internal/testutil/mock_http.go`) serves mocked HTTP. It bypasses `authTransport`, so not-found and `HTTPError` paths cannot be tested through it — use `testutil.SetupMockServerWithRealTransport`, or `client.NewGpcnClient` against an `httptest` server, for those. Run with `make test`.
- **Job fixtures**: `testutil.HandleJobResponse` and `HandleJobOutcomeResponse` answer a job read; `HandleCreateJobResponse`, `HandleCreateJobResponseWithResource` and `HandleBatchCreateJobResponse` answer a 202. Fixtures write literal JSON, never the client structs, so a decoder change cannot make its own fixtures agree with it
- **Acceptance tests**: Create real resources, and there are no sweepers, so a failed run leaves them behind. Run with `make testacc`. Run individual tests to iterate faster. The VPN and VPN-rule cases read `GPCN_TEST_VPN_DATACENTER_ID` and build their own VPC and subnet in 10.120.0.0/16 (gateway), 10.121.0.0/16 (connection) and 10.122.0.0/16 (security group). The network case reads `GPCN_TEST_NETWORK_ID` (an existing network the key can see) and skips when it is unset, because the provider refuses to create a `gpcn_network`. The GPU SKU case reads `GPCN_TEST_GPU_DATACENTER_ID` (a data center with RTX A6000 capacity) and skips when it is unset. The L2 segment case and `TestVirtualMachinesL2Segment` read `GPCN_TEST_L2_DATACENTER_ID`, and the public IP cases read `GPCN_TEST_VPC_ID` and `GPCN_TEST_VPC_NIC_ID`; the virtual machine cases build their own VPC and subnet, each in a fixed /16 inside 10.112.0.0/12 (second octets 112 to 119; the VPN cases take 120 to 122 of the same /12; the VPC, subnet and security group cases take windows of 16 second octets starting at 64, 80 and 96) with `acknowledge_overlap` set, so a leftover from a failed run does not block the next.
- `TestCase.ErrorCheck` never runs for a step that sets `ExpectError`; assert an error's absence in `ErrorCheck` on a step without `ExpectError`.

## Documentation

`make generate` (`tools/tools.go`) runs `terraform fmt` on `examples/` and then tfplugindocs. `docs/` is generated: never edit it by hand; CI regenerates it and fails on any diff.

- Landing page: `templates/index.md.tmpl` (embeds `examples/provider/provider.tf`).
- Resources and data sources: `templates/resources.md.tmpl` and `templates/data-sources.md.tmpl` are the fallbacks. Their `subcategory:` line is an if/else chain: resources default to Networking (Compute: `gpcn_virtualmachine`, `gpcn_gpu`; Storage: `gpcn_volume`, `gpcn_volume_attachment`; Identity & Access: `gpcn_resource_group`, `gpcn_ssh_key`); data sources default to Data Centers (Compute: images, sizes, gpu_inventory; Identity & Access: resource_groups). Add a new name to the right branch. `templates/resources/<name>.md.tmpl` overrides one page (`network`, `virtualmachine`, `vpc_vpn_gateway`, `vpc_vpn_connection`) and hard-codes its subcategory.
- Examples: `examples/resources/gpcn_<name>/resource.tf` and `import.sh`, `examples/data-sources/gpcn_<name>/data-source.tf`.
- Guides: `templates/guides/*.md.tmpl`, with runnable configs under `examples/guides/<guide>/`.
- Prose follows GPCN Hub style: "GPCN™" (with ™), "data center" (two words; `datacenter_id` and other identifiers keep their names), "security group" (not NSG), "elastic IP" for an address a VPC holds. Schema Descriptions follow the same rule, because they render into docs.

## Code Quality

### Linting

The project uses golangci-lint (`.golangci.yml`). Key enabled linters (also enabled: `misspell`, `nilerr`, `prealloc`, `unconvert`, `unparam`, `wastedassign`):

- `gosec`: Security scanner - use `//nolint:gosec` with explanation for false positives
- `bodyclose`: Ensures HTTP response bodies are closed
- `contextcheck`: Validates context usage
- `errorlint`: Proper error wrapping patterns
- `noctx`: Ensures HTTP requests use context

Run `make lint` before committing.

### Code Style Requirements

1. **Handle all return values**: Never use blank identifiers (`_`) to ignore errors from `types.*ValueFrom()`. Always check `diag.Diagnostics` and handle errors (typically by setting a null value as fallback).

2. **Unexport internal fields**: Struct fields used only within a package should be unexported (lowercase), e.g., `apiKey` not `ApiKey`.

3. **gosec annotations**: When suppressing gosec warnings, always include an explanation:
   ```go
   //nolint:gosec // G704: URL is constructed from validated config, not user input
   ```

### GPCN Client

The `internal/client/` package provides a configurable HTTP client:

- **Correlation IDs**: Nothing adds one automatically. Call `client.WithCorrelationID(ctx)` at the start of a CRUD method; only then does the ID appear in logs and in the request header.

- **Configurable timeouts**: Users can customize via provider config:
  - `request_timeout`: Individual HTTP request timeout (default: 60s)
  - `polling_timeout`: Max wait for async operations (default: 10m)
  - `max_retries`: Retry count for transient failures (default: 3)

- **Retry with backoff**: Use `client.DoWithRetry(req)` for requests that should retry on transient failures. A cancelled request context ends the backoff and the job poll at once; `PollForVirtualMachineStatus` returns the last read when the cancel lands during its settle wait, because the machine has already reached the target.

- **User-Agent**: `provider.Configure` sets `client.Config.UserAgent` to `terraform-provider-gpcn/<version>`; the transport sends it on every request.

### CI

- `test.yml` (PRs and `main`): lint, unit tests (`go test -race` with coverage uploaded to Codecov, terraform installed), build, and a docs-drift check that regenerates docs and fails on any difference.
- `security.yml`: govulncheck and CodeQL, on PRs, `main`, and weekly.
- Both skip every job on a draft pull request and run in full when it is marked ready for review, opened or reopened non-draft, or pushed to while not a draft. Pushes to `main`, the weekly scan and manual runs are not gated.
- `release.yml`: goreleaser on `v*` tags, with GPG-signed checksums.
- Dependabot: gomod at `/` and GitHub Actions, both weekly. `tools/go.mod` (terraform-plugin-docs) is not covered; bump it by hand.
- Acceptance tests never run in CI.

## Commits

Read `.claude/rules/commit-conventions.md` before you commit, push, or open a pull request, including a draft pull request.

## Releasing

To prepare a new release:

1. Update `CHANGELOG.md` with the new version and release notes, and replace `(Unreleased)` with the release date
2. On a minor or major release, update the pin `version = "~>X.Y.0"` in every example file under `examples/` (`grep -rln 'version *=' examples` lists them): `resources/gpcn_*/resource.tf`, `data-sources/gpcn_*/data-source.tf`, `provider/provider.tf`, `guides/getting-started/main.tf` and `provider-install-verification/main.tf`; and `README.md` (`~> X.Y`). A patch release needs no pin change.
3. Run `make` to regenerate documentation (this renders `docs/` from templates and examples, including the landing page and guides)
4. Commit all changes
5. Create the tag (`git tag vX.Y.Z`) and ask the user to push it — pushing needs explicit authorization, see `.claude/rules/commit-conventions.md`

## MCP Servers

Always use Context7 when I need library/API documentation, code generation, setup or configuration steps without me having to explicitly ask.
