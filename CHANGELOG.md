## 1.9.1 (December 11, 2026)

SECURITY:

- Built with Go 1.26.12 and `golang.org/x/net` v0.64.0, which fix GO-2026-7037, GO-2026-7039, GO-2026-7049, GO-2026-7051 and GO-2026-7052 in `net/http`, `mime/multipart` and `golang.org/x/net`.

BUG FIXES:

- **Provider**: the error for a rejected API key no longer says that the key may have run out of requests. GPCN™ answers a key over its hourly limit with 429, which the provider retries.
- **L2 Segment**: a create reads the new segment back by the ID the API gave when it accepted the request, as the virtual machine, GPU and volume creates do.
- **VPN Connection, VPN Gateway**: cancelling a create or an update while the provider waits out a rate limit (429) no longer looks for a gateway or connection that the API never created, and an update no longer says that the change may still apply. The API processed none of those requests.
- **Network**: cancelling the destroy of a deprecated `gpcn_network` stops it at once, instead of after up to four pauses between delete attempts.
- **Provider**: a destroy no longer drops a resource from state when the read of its own delete job answers 404. The destroy reports the error and the resource stays in state.
- **Elastic IP Attachment**: a refresh removes an attachment whose address now serves another machine, and a destroy no longer detaches an address from a machine it has moved to. State that 1.9.0 or an earlier version refreshed after the move already names the new machine, so this does not cover it; check such an attachment before you destroy it.
- **Virtual Machine**: an update that gives up `public_ip_id` no longer detaches the address when the machine no longer carries it.
- **Virtual Machine**: turning off `allocate_public_ip` releases the address even when its detach fails or times out. When the release fails too, the error names the address.

## 1.9.0 (December 4, 2026)

BREAKING CHANGES:

- **GPU**: an import needs a GPCN™ API that reports the image on the GPU detail, and is refused until it does. Before, the import succeeded and wrote the image's display name to `image_name`.

ENHANCEMENTS:

- **Virtual Machine, GPU, Volume, Volume Attachment, L2 Segment, Subnet, Security Group, Elastic IP**: an update, a destroy, or an attach, stop or start that a create sends, waits up to `polling_timeout` for another job that holds the resource and then sends the request again. A segment attach, a volume attach or detach, a VM resize and a volume resize first read the resource and send nothing when the work is already done. Each request has its own wait, so a destroy that sends several requests can wait for several jobs. Before, the request failed and had to be run again.

BUG FIXES:

- **Provider**: cancelling an apply or destroy (Ctrl-C) now stops a job poll, a retry backoff and a virtual machine status poll at once, instead of when the current wait ends. The destroy of a deprecated `gpcn_network` still finishes its pause between delete attempts.
- **Virtual Machine, GPU, Volume**: a create reads the new resource back by the ID the API gave when it accepted the request, and a volume resize reads the volume back by its own ID. Before, both depended on the finished job to name it.
- **Virtual Machine**: importing a machine with an SSH key no longer records its username in `initial_auth`, so a configuration whose `initial_auth` sets only `ssh_key_id` plans no change after the import.
- **Virtual Machine**: destroying a machine that a failed create left behind releases its elastic IP by the same rule as any other destroy: only when its primary interface is on a VPC. When the provider cannot read the interfaces, or none of them is primary, it releases the address as before and warns.
- **VPC, VPN Connection, VPN Gateway**: when the wait for the job that holds the resource runs out after a read that did not return that job, the error says that the API key cannot read it. Before, it said that the job had ended.
- **VPN Connection**: an update cancelled while it waits for another job no longer says that the change may still apply.
- **VPC, VPN Connection, VPN Gateway**: a destroy that waits for another job no longer drops the resource from state when the read of that job answers 404.
- **Volume Attachment**: a destroy no longer detaches a volume that has moved to another machine.
- **Virtual Machine**: an update no longer counts an L2 segment as attached when its interface failed to attach. It detaches that interface and attaches the segment again.
- **Virtual Machine**: a resize that another job is still running is waited out instead of being counted as done.
- **Volume Attachment**: an attach that a cancelled job left in status `error` is reported instead of being recorded as attached.
- **GPU**: importing a GPU sets `image_name` from the image the GPU was created with, so the plan after an import no longer proposes replacing the GPU. A state that an earlier import filled with the image's display name is corrected on the next refresh once GPCN™ reports an accepted image name. A GPU whose image `image_name` does not accept is imported with a warning, and `lifecycle { ignore_changes = [image_name] }` adopts it.

## 1.8.0 (November 24, 2026)

BREAKING CHANGES:

- **Provider**: this release needs the GPCN™ API's updated job model. The provider no longer reads the job and accepted answers the API sent before that update.

ENHANCEMENTS:

- **Virtual Machine**: new `first_boot_script`, a script that runs once at the end of the first boot of the machine. GPCN™ accepts it only for an image it sets up. Changing it requires replacement.
- **Virtual Machine**: new `user_data`, your own user data in place of the setup GPCN™ performs, for an image with a first-boot agent such as cloud-init. It can't be set together with `initial_auth` or `first_boot_script`. Changing it requires replacement.
- **Virtual Machine**: `initial_auth` is now optional. Omit it when `user_data` is set, or for an image that takes no credential.
- **Virtual Machine**: `initial_auth.username` is now optional. Omit it to use the login of the image. An image that refuses a username, such as a Windows image, can now be created with a password.
- **Virtual Machine Images data source**: each image reports `managed` (whether GPCN™ sets up a machine created from it), `accepts_ssh_key`, `accepts_password` and `accepts_username`.

BUG FIXES:

- **Virtual Machine**: `initial_auth` with an empty `ssh_key_id` is refused at plan. Before, the create sent an empty password and GPCN™ refused it.
- **Virtual Machine**: an import fills `initial_auth` only for a machine with an SSH key. Before, a machine without one imported a block with only a username, which the provider's own validation refuses.

## 1.7.0 (November 6, 2026)

ENHANCEMENTS:

- **Provider**: works with the GPCN™ API both before and after its update to how it reports jobs. The provider reads both forms of the API's job and accepted answers, so install this release before that API update ships.
- **Provider**: every request sends the User-Agent `terraform-provider-gpcn/<version>`.
- **Virtual Machine, GPU, Volume, L2 Segment**: a create that fails once GPCN™ has made the resource now saves it in state, and Terraform marks it tainted, so the next apply deletes it and creates it again. Before the API update this covers a failure after the create job completes; after it, a failed create job too. VPCs, subnets, security groups, elastic IPs and the VPN resources already did this.
- **VPC, VPN Connection, VPN Gateway**: a destroy, or a VPN connection update, that finds the resource held by another job waits for that job to end and sends the request again, within `polling_timeout`.
- **VPN Gateway**: a removal that stops with a failure reason is sent once more when at least 30 seconds of `polling_timeout` remain. If that removal also stops, the error names its reason.

BUG FIXES:

- **Virtual Machine**: destroying a machine in the Error state no longer stops it first. GPCN™ deletes such a machine directly, and a stop could be refused. A machine that a failed create left behind also skips the network interface detach.
- **Virtual Machine**: reading a machine no longer fails when GPCN™ reports `networkHotplug` as `true` or `false` instead of `1` or `0`. Earlier releases cannot read a virtual machine from an API that does.

## 1.6.0 (October 27, 2026)

FEATURES:

- **New Resource `gpcn_vpc_vpn_gateway`**: the VPN gateway of a VPC, which holds the address your peer gateway connects to for site-to-site VPN. A VPC has one. `kind` reports whether the data center provides it as a `router` or an `appliance`, and `address` is the VPN gateway address. A gateway that fails to build is replaced on the next apply. Import takes the ID of the VPC.
- **New Resource `gpcn_vpc_vpn_connection`**: an encrypted IPsec tunnel between a VPC and a peer gateway at your site. Set the pre-shared key with `psk`, or with the write-only `psk_wo` and `psk_wo_version` (Terraform 1.11 or later). GPCN™ never returns the key. Write each `peer_cidrs` block as its network address. Every attribute except `vpc_id` and `vpn_gateway_id` changes in place. Import takes `<vpc_id>/<connection_id>`.

ENHANCEMENTS:

- **Security Group**: rules that a site-to-site VPN connection adds to a group no longer appear in the `rule` set, and the provider sends them back unchanged whenever it replaces the group's rules. A rule that loses its connection during a replace produces a warning.
- **VPC, Data Centers**: new computed `vpn_capable` on `gpcn_vpc` and on each data center of `gpcn_datacenters`, which also filters on `vpn_capable`. It reports whether the data center offers site-to-site VPN; creating a VPN gateway or VPN connection also needs your organization's Site-to-Site VPN feature.

DEPRECATIONS:

- **Virtual Machine**: `network_name`, `network_id`, `gateway_ip` and `network_type` in `network_interfaces` are deprecated. GPCN™ has retired legacy networks, so they are null for every VPC and L2 interface.
- **Network**: GPCN™ has retired legacy networks. The API no longer serves them, so a `gpcn_network` leaves state on the next refresh. The resource stays, deprecated, until 2.0.

## 1.5.1 (October 14, 2026)

DOCUMENTATION:

- **Registry**: a new landing page with a working example, authentication, permissions and timeouts. Resources and data sources are grouped into Compute, Storage, Networking, Identity & Access and Data Centers.
- **Guides**: new *Getting started*, *Organizing with resource groups*, *Migrating from `gpcn_network` to VPCs* and *Upgrading to version 1.5* guides. The migration steps that lived on the `gpcn_network` and `gpcn_virtualmachine` pages moved into the migration guide.
- **Terminology**: descriptions and examples follow GPCN™ product terms: "data center", "security group" and "elastic IP" for addresses a VPC holds. Attribute and resource names are unchanged.

## 1.5.0 (October 13, 2026)

This release follows the GPCN resource-group change: every virtual machine, GPU, volume, VPC and L2 segment belongs to exactly one resource group, and one created without a group joins the tenant's Default group.

UPGRADING FROM 1.4.0:

1. Upgrade when GPCN deploys the resource-group change. 1.4.0 does not work against the new API for a `gpcn_virtualmachine` that sets no `resource_group_id`: GPCN reports the Default group, 1.4.0 plans to unassign it, and GPCN refuses that update. Creating such a machine under 1.4.0 fails with "Provider produced inconsistent result after apply" and taints it.
2. Removing `resource_group_id` from a `gpcn_virtualmachine` block no longer unassigns the machine. It stays in its group. A replacement created while the attribute is unset joins the Default group; set `resource_group_id` to keep it elsewhere. To move it to the Default group, set `resource_group_id` to `default_resource_group_id` from the `gpcn_resource_groups` data source.
3. State upgrades in place. The first plan after the upgrade is empty for a block that sets no `resource_group_id`; the attribute then reports the group GPCN holds.
4. An API key that cannot create in the tenant's Default group must set `resource_group_id` on every virtual machine, GPU, volume, VPC and L2 segment it creates. GPCN answers 403 to a create that names no group.

BREAKING CHANGES:

- **Virtual Machine**: `resource_group_id` is now computed as well as optional. Removing it from configuration leaves the machine in its group; GPCN no longer accepts an unassign.
- **Virtual Machine, GPU, Volume, VPC, L2 Segment**: `resource_group_id = ""` is refused at plan.

FEATURES:

- **New Data Source `gpcn_resource_groups`**: lists the resource groups the API key can see, filters by exact `name`, and reports `default_resource_group_id`.
- **GPU, Volume, VPC, L2 Segment**: new `resource_group_id`. It is optional and computed: omitted, the resource joins the Default group and the attribute reports it; changed, the resource moves in place. Moving a VPC moves its subnets, security groups and public IP addresses with it.
- **Resource Group**: new computed `is_default`.

ENHANCEMENTS:

- **Resource Group**: a destroy that GPCN refuses names the cause. The Default group cannot be deleted, and the error says how to stop managing it; a group that still holds resources lists the counts.
- **Virtual Machine**: with `resource_group_id` unset, an out-of-band move to another resource group is adopted instead of planning an unassign.

## 1.4.0 (September 22, 2026)

This release targets the GPCN API deployed with the VPC networking rollout. It does not work against the previous API: the virtual machine create body changed and the API refuses the old keys.

UPGRADING FROM 1.3.0:

1.4.0 manages virtual machines on VPC subnets only. A machine created by 1.3.0 sits on a legacy network: it has no subnet, `subnet_id` is required, and GPCN refuses to move a legacy machine onto a subnet. The first plan under 1.4.0 fails validation for such a block (`subnet_id` is required and `network_ids` is gone); once the block is rewritten, the plan proposes to destroy and recreate the machine. Before that plan:

1. Remove each legacy machine from state with `terraform state rm gpcn_virtualmachine.<name>`. The machine keeps running; GPCN manages it outside Terraform from then on.
2. Delete or rewrite its block. A new block needs `subnet_id` from a `gpcn_vpc_subnet`, and applying it creates a new machine on that subnet. Move data by attaching a `gpcn_volume` to the new machine. A `gpcn_volume_attachment` whose machine block is deleted must be removed from state; one whose machine block is rewritten replaces itself with the machine.
3. A custom `gpcn_network` that the platform adopted into an L2 segment follows the migration procedure on the `gpcn_network` page.
4. Volumes, GPUs, SSH keys and resource groups upgrade in place. Check `volume_type` spellings (`SSD`, `NVMe`, or a storage code) and the GPU series codes named below before the first apply.

BREAKING CHANGES:

- **Network**: `gpcn_network` is deprecated. Creating one is refused at plan time: GPCN networking is VPC-based, and this release adds `gpcn_vpc`, `gpcn_vpc_subnet` and `gpcn_l2_segment`. Existing networks can still be read, renamed and destroyed. A custom network the platform adopted into an L2 segment leaves state with a warning that names the import command.
- **Virtual Machine**: a machine is created on a VPC subnet. `network_ids` is removed; `subnet_id` is required and replaces the machine when changed; `l2_segment_ids` (up to four) attaches layer-2 segments after the machine exists; `allocate_public_ip` is optional and defaults to false; `public_ip_id` attaches an address you already hold. The create request sends `subnetId`, `acquirePublicIp` and `publicIpId`. When the image lacks network hotplug the provider stops the machine for an attach and starts it again. A failed attach leaves the machine in state, tainted, and names the segment. A change that stops the machine and cannot start it again reports `Virtual machine left stopped` and says what to do next. `network_interfaces` reports the interface's world (`legacy`, `vpc` or `l2`), its subnet, VPC and segment ids and names, and its MAC address. A 1.3.0 state file loads, but a machine it describes sits on a legacy network and cannot be moved to a subnet; the first plan fails validation for its block, and a rewritten block proposes to replace the machine. See *Upgrading from 1.3.0*. An imported machine records its address as `public_ip_id`, never as one Terraform acquired.
- **Volume**: `volume_type_id` is deprecated and always null; the API identifies a storage class by code. Use the new computed `volume_type_code`. `volume_type` accepts `SSD`, `NVMe`, or a storage component code the datacenter offers. The built-in classes are written `SSD` and `NVMe`; their codes `vol-add-ssd` and `vol-add-nvme` are refused at plan time with the spelling to use.
- **GPU**: `series_name` and `series_code` are validated against the datacenter's live inventory instead of a fixed list. The H100 and A100 series codes are `nvidia-h100-series` and `nvidia-a100-series`; the previous codes never matched the catalog. The disabled `NVIDIA L40 Series` is no longer advertised.
- **SSH Key**: `name` is validated at plan time with GPCN's rule (1 to 30 characters, letters, numbers, spaces, periods, hyphens and `_ ( ) ' #`, beginning and ending with a letter or number). A name with leading or trailing whitespace is refused, because GPCN trims it.

FEATURES:
- **New Resource `gpcn_vpc`**: a routed private network with a super-CIDR (/16 to /24, RFC 1918), optional DNS resolvers and an `acknowledge_overlap` switch for a CIDR the tenant already uses elsewhere. Read warns when the platform parks the VPC in `failed`.
- **New Resource `gpcn_vpc_subnet`**: a block carved inside the VPC by `cidr` or by `prefix` length, bound to a security group; rebinding is in place. `prefix` is read from the carved block, so an import never plans a replacement.
- **New Resource `gpcn_vpc_nsg`**: a network security group with inline `rule` blocks; the rule set is replaced as a whole. Changing the rules of the VPC's default group warns at plan time that the platform posture is replaced.
- **New Resource `gpcn_vpc_public_ip`** and **`gpcn_vpc_public_ip_attachment`**: an elastic address held by the VPC and its binding to a machine's interface. An address acquired or attached that then cannot be read back stays in state, tainted, so the next apply releases or detaches it instead of orphaning it. Releasing an attached address succeeds and cuts the machine off. The attachment cannot be imported.
- **New Resource `gpcn_l2_segment`**: a layer-2 network inside one datacenter, the successor of custom `gpcn_network`. Read warns when the platform parks the segment in `failed`.
- **Data Source `gpcn_datacenters`**: new `vpc_capable` and `l2_capable` fields and filters.

- **Provider**: the provider checks the API key when it configures (`GET /v1/auth/check`). A revoked, expired or unbound key fails once with a clear message; a key expiring within seven days warns.
- **Data Source `gpcn_datacenters`**: new `code`, `continent_code` and `continent_name` per datacenter; `gpu_enabled` is filtered by the API; the list is paged up to 10,000 rows, with a warning when the cap is hit.

ENHANCEMENTS:
- **Validation**: `name` and `description` on the new resources refuse leading or trailing whitespace at plan time, because GPCN trims them and the plan would never settle.
- **Imports**: `gpcn_vpc_subnet`, `gpcn_vpc_nsg` and `gpcn_vpc_public_ip` import as `<vpc_id>/<id>`; `gpcn_vpc` and `gpcn_l2_segment` import by id.

- **Errors**: API refusals render as `HTTP <status> (<code>): <message>` instead of a raw JSON body.
- **Jobs**: a job the platform cancels fails immediately instead of after the polling timeout; a failed job reports the worker's own error message.
- **Virtual Machine**: the status poller accepts `Stopped` and fails fast when a machine is `Deleting` or `Destroyed`; destroying a machine the platform is already removing succeeds.
- **Volume**: importing a volume of a built-in storage class records `SSD` or `NVMe`, so a configuration that names the alias plans no change.
- **Client**: a 429 waits the interval the API asks for; a job that is not visible to the API key fails immediately instead of polling to the timeout; a credential that is not an API key warns at configure time.
- **Volume Attachment**: attach and detach no longer stop and restart the virtual machine; GPCN attaches to a machine that is Running, Stopped or Shutoff and refuses with its own message otherwise.

BUG FIXES:

- **Network**: renaming or re-describing a custom network no longer fails on an empty `cidrBlock`.
- **Data Source `gpcn_datacenters`**: the empty-result suggestion no longer calls two routes the API never had.

## 1.3.0 (September 11, 2026)

FEATURES:

- **Virtual Machine**: New computed `network_interfaces` attribute on `gpcn_virtualmachine` lists the attached interfaces. Each entry exposes `private_ip`, `public_ip`, `public_ip_id`, `is_primary`, and the associated network details (`network_id`, `network_name`, `cidr_block`, `gateway_ip`, `network_type`).

## 1.2.0 (September 10, 2026)

FEATURES:

- **Data Source: `gpcn_gpu_inventory`**: New data source to list the available GPU SKUs for a datacenter, with optional filtering by GPU series (`series_name` or `series_code`) and `gpu_count`. Each entry exposes a `sku_code`.

ENHANCEMENTS:

- **GPU**: New optional `sku_code` attribute on `gpcn_gpu` pins an exact SKU within the series. When omitted, the API picks the first available SKU. Changing it requires replacement.

## 1.1.0 (September 9, 2026)

BREAKING CHANGES:

- **Network**: The computed `gateway` attribute is renamed to `gateway_ip`. Update configurations and references from `gateway` to `gateway_ip`.
- **Network**: Changing `cidr_block` or `gateway_ip` now requires replacing the network.

FEATURES:

- **Network**: `gateway_ip` is now configurable and sets the network default route. It must be an IPv4 address inside `cidr_block`. For standard networks, when omitted it defaults to the first usable host of `cidr_block`

ENHANCEMENTS:

- **State**: A resource deleted outside Terraform is removed from state on read and treated as success on delete, instead of wedging the resource so that plan, refresh, and destroy all fail. Applies to every resource.
- Upgraded `google.golang.org/grpc` to v1.83.2, `terraform-plugin-log`, and other dependencies; upgraded Go to 1.26.6.

BUG FIXES:

- **Network**: The default route of `10.0.0.1` has been removed, instead relying on a user-provided or, if omitted, the first entry in a `cidr_block`
- **Provider**: `request_timeout`, `polling_timeout`, and `max_retries` now reject zero or negative values at plan time instead of disabling the timeout or skipping retries.
- **Virtual Machines**: A transient API error during size lookup now fails the plan instead of forcing a destroy and re-create.
- **Datacenters**: The `gpu_enabled` and `custom_images` filters are now applied when set to `false`, which was previously ignored.
- **Networks**: `dns_servers` returned by the API without a space after the comma now parse correctly.
- **Client**: The API key is now sent as a single `x-api-key` header value.
- **Client**: Job failure errors now include the server's message, such as a quota limit, so the cause is actionable.

## 1.0.2 (July 12, 2026)

ENHANCEMENTS:

- Upgraded Go to 1.26.5 and bumped transitive dependencies to resolve security advisories

## 1.0.1 (July 1, 2026)

BUG FIXES:

- **SSH Key**: Corrected the `name` attribute length validator from 1-255 to the API-enforced maximum of 1-30 characters

ENHANCEMENTS:

- Upgraded Go dependencies (golang.org/x/crypto, golang.org/x/sync, golang.org/x/net, golang.org/x/sys, golang.org/x/text, google.golang.org/grpc)
- Upgraded terraform-plugin-docs to v0.25.0

## 1.0.0 (June 18, 2026)

BREAKING CHANGES:

- **Virtual Machines**: The `auth` block has been renamed to `initial_auth`. Existing configurations must be updated.
- **GPU**: The `auth` block has been renamed to `initial_auth`. Existing configurations must be updated.
- **Virtual Machines**: The `image` attribute has been renamed to `image_id`. Use the new `gpcn_virtualmachine_images` data source to look up image IDs.
- **Virtual Machines**: The `volume_ids` attribute has been removed. Volumes must now be attached using the new `gpcn_volume_attachment` resource.
- **Virtual Machines**: The `size` block has been replaced by a `size_id` string attribute. Use the new `gpcn_virtualmachine_sizes` data source to look up size IDs.
- **Virtual Machines**: The VM size category value `"general"` has been renamed to `"general-purpose"` and `"memory"` has been renamed to `"memory-optimized"`.

FEATURES:

- **Data Source: `gpcn_virtualmachine_images`**: New data source to list available OS images for a given datacenter, with optional filtering by image type or name substring.
- **Data Source: `gpcn_virtualmachine_sizes`**: New data source to list available VM sizes for a given datacenter, with optional filtering by category, minimum CPU, minimum memory, and minimum base storage size.
- **Resource: `gpcn_volume_attachment`**: New resource for attaching a volume to a virtual machine. Replaces the `volume_ids` attribute on `gpcn_virtualmachine`.
- **Datacenters**: `gpcn_datacenters` data source now exposes `gpu_enabled` and `custom_images` boolean attributes for filtering datacenters by capability.
- GPU name, virtualmachine name, network name, and volume name now have appropriate length and special character validators

ENHANCEMENTS:

- **Virtual Machines**: Size upgrades within the same category are again performed in-place without requiring resource replacement.

## 0.5.4 (May 12, 2026)

ENHANCEMENTS:

- **GPU**: Updated GPU structure and inventory to match API changes; GPU availability now determined via `availableSkus` using `skuId`
- **Volumes**: Updated volume size selection to use `skuId`-based API model
- **Virtual Machines**: Updated VM size selection to use `skuId`-based API model
- **Virtual Machine images**: Image validation now emits a warning instead of an error when an unrecognized image is specified, preventing provider breakage when new images are added before the provider is updated
- Upgraded Go dependencies

BREAKING CHANGES:

- **Virtual Machines**: Updating a virtual machine's size is no longer done in-place and requires a destroy and re-create. This will be reverted when the GPCN API SKU updates have been finalized
- **GPU**: Updated valid GPU series name and codes list

## 0.5.3 (April 16, 2026)

BUG FIXES:

- **Virtual Machine images**: Updated image lookup to handle the new nested category structure returned by the API. Image IDs are now strings (UUIDs) instead of integers, matching the current API format.

## 0.5.2 (March 30, 2026)

FEATURES:

- **Resource Group Resource**: New `gpcn_resource_group` resource for creating and managing resource groups. Virtual machines can now be attached to a resource group via the `resource_group_id` attribute on `gpcn_virtualmachine`.

## 0.5.1 (March 29, 2026)

BUG FIXES:

- **Datacenter `country_id`**: Fixed `country_id` field in the `gpcn_datacenters` data source to match updated API response format

ENHANCEMENTS:

- Upgraded Terraform plugin dependencies: terraform-plugin-framework 1.19.0, terraform-plugin-go 0.31.0, terraform-plugin-testing 1.15.0

## 0.5.0 (March 18, 2026)

BREAKING CHANGES:

- **Network `dns_servers`**: The `dns_servers` attribute on `gpcn_network` is now a list of strings instead of a comma-delimited string. Existing configurations must be updated (e.g., `dns_servers = "8.8.8.8,1.1.1.1"` → `dns_servers = ["8.8.8.8", "1.1.1.1"]`)
- **Virtual Machine `auth` block**: The `auth` block is now mandatory on `gpcn_virtualmachine`. The previous `display_secrets`/`secrets` logic has been removed; credentials are now user-provided via the `auth` block
- **GPU `auth` block**: `gpcn_gpu` now requires an `auth` block containing an `ssh_key_id` to associate an SSH key with GPU instances
- **Virtual machine `wait_for_startup`**: As the API has evolved, this has become less necessary and is now the default behavior

FEATURES:

- **SSH Key Resource**: New `gpcn_ssh_key` resource for managing SSH public keys uploaded to GPCN

ENHANCEMENTS:

- Acceptance tests can now run in parallel for faster CI feedback

BUG FIXES:

- Fixed ImportState case for GPUs where the image name wasn't properly being set

## 0.4.2 (March 11, 2026)

FEATURES:

- **Network Hotplug Support**: Virtual machines now check `network_hotplug` capability to determine if they need to be in Shutoff status before making network or volume changes. VMs with hotplug enabled can be modified while running.

ENHANCEMENTS:

- Added 30-second delay before polling for virtual machine status after creation, improving reliability for VMs that take longer to initialize
- Upgraded Go dependencies from 1.26.0 to 1.26.1 to fix built-in vulnerabilities

## 0.4.1 (March 5, 2026)

FEATURES:

- **GPCN Client is now more configurable**: New provider configuration options for customizing HTTP behavior:
  - `request_timeout`: Individual HTTP request timeout (default: 60s)
  - `polling_timeout`: Maximum wait time for async operations (default: 10m)
  - `max_retries`: Retry count for transient failures (default: 3)
- **Correlation IDs**: All API requests now include correlation IDs for improved tracing and debugging

ENHANCEMENTS:

- Added GitHub Actions workflows for automated testing, security scanning, and dependency management
- Added golangci-lint configuration for consistent code quality
- Added Dependabot configuration for automated dependency updates
- Upgraded Go dependencies from 1.25.0 to 1.26.0

BUG FIXES:

- Fixed custom network creation and updates to match latest API changes
- Fixed VM creation to reflect latest API changes
- Fixed gosec security issues with explanatory annotations
- Resolved dependency vulnerabilities

## 0.4.0 (February 23, 2026)

BREAKING CHANGES:

- **GPU Resource**: Added required `image_name` attribute to `gpcn_gpu` resource. Existing configurations must be updated to include this attribute. Valid values are `"ubuntu-22.04"` or `"ubuntu-24.04"`

ENHANCEMENTS:

- Updated GPU inventory response handling to use `availableSkus` array instead of `available` count
- Marked virtual machine `secrets` attribute as sensitive in the schema

## 0.3.2 (January 22, 2026)

FIXES:

- Fixed case where state could be tainted due to public_ip defaulting to empty string and then being replaced

## 0.3.1 (January 22, 2026)

FEATURES:

- **Virtual Machine Secrets**: Added `display_secrets` optional attribute and `secrets` computed attribute to virtual machines
  - When `display_secrets` is true, fetches username, password, and SSH private key from the API
  - Secrets are stored in Terraform state (warning included in schema description)
- **Virtual Machine Public IP**: Added `public_ip` computed attribute to virtual machines, populated when `allocate_public_ip` is true

ENHANCEMENTS:

- Extracted custom plan modifiers into dedicated `plan_modifiers` file for virtual machines

TESTING:

- Significantly reduced complexity of unit tests across all resource packages (networks, volumes, virtual machines, GPUs)

## 0.3.0 (January 10, 2026)

FEATURES:

- **GPU Resource**: Added new `gpcn_gpu` resource for managing dedicated GPU instances
  - Support for multiple GPU series: H100 Series, A100 Series, RTX A6000 Series, RTX PRO 6000 Blackwell Series
  - Flexible series specification via human-readable `series_name` or machine-readable `series_code`
  - Automatic series name to code lookup using static mapping
  - GPU count options: 1, 2, or 4 GPUs per instance
  - Inventory validation to ensure availability before creation
  - Datacenter-specific deployment
  - Full lifecycle support including terraform import

ENHANCEMENTS:

- Refactored CRUD response handling across all resources to use anonymous inline structs for improved code readability
- Enhanced structured logging throughout all resource operations
- Improved error messaging consistency
- Import logic now correctly imports missing attributes for all resources
  - Known issue: Importing a gpcn_virtualmachine from scratch does not import attached volumes

TESTING:

- Added comprehensive unit tests for GPU resources using mock HTTP servers
- Added acceptance tests for GPU resource lifecycle operations
- Improved datacenter specification in tests to avoid region-specific issues

BUG FIXES:

- Removed extraneous error messages that weren't used
- Fixed linting errors across the codebase
- The name parameter in datacenters now correctly filters by that name, instead of doing nothing

## 0.2.0 (January 05, 2026)

BREAKING CHANGES:

- Virtual machine sizing logic has been restructured to use category and tier codes, aligning with GPCN API changes

FEATURES:

- **Virtual Machines**: Added support for specifying category and tier codes directly, enabling broader VM sizing configurations beyond General Purpose
- **Import Improvements**: Enhanced import functionality for virtual machines to include network interfaces and comprehensive state information

ENHANCEMENTS:

- Simplified virtual machine sizing configuration by removing separate `additionalImages` and `additionalSizes` response objects
- Updated virtual machine response models to reflect GPCN API changes for size configurations
- Improved logging throughout virtual machine operations with consistent ID references
- Enhanced network interface handling for virtual machine resources

TESTING:

- Added unit test coverage for networks, volumes, and virtual machines
- Refactored acceptance tests to improve clarity

BUG FIXES:

- Importing a virtualmachine into Terraform state should now correctly fetch related information

DOCUMENTATION:

- Updated virtual machine resource documentation to reflect new category and tier code attributes

## 0.1.2 (December 23, 2025)

ENHANCEMENTS:

- Updated all API endpoints to use versioned paths
- Added documentation to provider configuration attributes
- Improved consistency in error messages and ID field references across all resources

DOCUMENTATION:

- Enhanced provider configuration documentation with usage guidance
- Updated examples for networks, virtual machines, and volumes with improved clarity
- Added better explanations for how to use example files locally during development

## 0.1.1 (December 04, 2025)

ENHANCEMENTS:

- Added LICENSE file to repository
- Updated documentation with improved examples and clarity
- Updated provider source address to `Global-Private-Cloud-Network/gpcn` in examples

## 0.1.0 (Initial Release)

**Initial public release of the GPCN Terraform Provider**

This is the first release of the official Terraform provider for GPCN, enabling infrastructure-as-code management of GPCN cloud resources.

FEATURES:

**Resources:**

- **gpcn_network** - Manage virtual networks with support for standard (fully managed) and custom network types
  - CIDR block configuration with custom IP ranges
  - DHCP allocation pool management
  - DNS server configuration
  - Automatic SNAT, gateway, and DHCP for standard networks
  - Full lifecycle support including terraform import

- **gpcn_volume** - Manage block storage volumes
  - SSD and NVMe storage types
  - Dynamic volume sizing with growth support (size increases without replacement)
  - Multi-VM attachment capability (volumes can be attached to up to 5 VMs)
  - Datacenter-specific deployment
  - Full lifecycle support including terraform import

- **gpcn_virtualmachine** - Manage virtual machine instances
  - Flexible compute sizing with CPU/RAM/Disk configuration
  - Multiple OS image support per datacenter
  - Network interface management (up to 5 networks per VM)
  - Volume attachment support (up to 5 volumes per VM)
  - Public IP allocation control
  - Power state management with automatic start on creation
  - Smart lifecycle operations (automatic VM stop/start during updates when needed)
  - Size upgrades without replacement (downgrades require replacement)
  - Full lifecycle support including terraform import

**Data Sources:**

- **gpcn_datacenters** - Query available datacenters with multi-level filtering
  - Filter by country, region, or datacenter name
  - Hierarchical geographic organization
  - Complete location metadata (country, region, datacenter details)

**Provider Features:**

- API key authentication with secure credential handling
- Environment variable configuration support (GPCN_API_KEY, GPCN_HOST)
- Built with Terraform Plugin Framework v1.16.1
- Asynchronous operation support with long polling (10-minute timeout)
- Comprehensive error handling with actionable messages
- Structured logging for debugging
- Masked logging for sensitive values

**Developer Experience:**

- Full acceptance test suite with automatic resource cleanup
- Local development setup via .terraformrc dev overrides
- Comprehensive documentation in docs/ directory
- Example configurations for all resources
- Makefile with common development tasks (build, test, lint, format)

TECHNICAL DETAILS:

- Built with Go 1.24.0
- Terraform Plugin Framework v1.16.1
- Smart state management with conditional updates
- Resource import support for all resources
- Long polling for asynchronous operations (3-second interval, 600-second timeout)

KNOWN LIMITATIONS:

- Maximum 5 networks per VM
- Maximum 5 volumes per VM
- Volume can only be attached to one VM at a time
- Network type changes require resource replacement
- VM image changes require resource replacement
- VM size downgrades require resource replacement
- Volume size can grow but shrinking requires resource replacement
