package virtualmachines

// Error summary constants
const (
	ErrSummaryUnexpectedConfigureType             = "Unexpected Data Source Configure Type"
	ErrSummaryUnableToCreateVM                    = "Unable to create GPCN Virtual Machine"
	ErrSummaryRetrievingVMInfoFailed              = "Retrieving information about the Virtual Machine failed"
	ErrSummaryErrorUpdatingVMSize                 = "Error updating Virtual Machine size"
	ErrSummaryErrorUpdatingVMAttributes           = "Error updating Virtual Machine attributes"
	ErrSummaryErrorRetrievingNetworkIfaces        = "Error retrieving network interfaces"
	ErrSummaryErrorUpdatingNetworkInterfaces      = "Error updating network interfaces"
	ErrSummaryUnableToCreateDeleteRequest         = "Unable to create a request for deleting a new GPCN Virtual Machine"
	ErrSummaryUnableToDeleteVM                    = "Unable to delete GPCN Virtual Machine"
	ErrSummaryUnableToUpdateVM                    = "Unable to update GPCN Virtual Machine"
	ErrSummaryErrorReadingDeleteBody              = "Error reading body response GPCN Virtual Machine - Delete"
	ErrSummaryErrorUnmarshalingDelete             = "Error unmarshaling GPCN Virtual Machine - Delete"
	ErrSummaryEncounteredErrorGettingJobInfo      = "Encountered an error getting job info"
	ErrSummaryUnableToUpdatePublicIPConfiguration = "Unable to update public IP configuration"
	ErrSummaryUnableToDetermineSizeChange         = "Unable to determine whether size_id change requires replacement"
	ErrSummaryNoPrimaryNetworkInterface           = "No primary network interface"
	ErrSummaryPublicIpConflict                    = "Invalid public IP configuration"
	ErrSummaryVMCreatedAttachFailed               = "Virtual machine created but a network interface attach failed"
	ErrSummaryVMLeftStopped                       = "Virtual machine left stopped"
	ErrSummaryTextTooLong                         = "Text too long"
	ErrSummaryUserDataCharacter                   = "Unsupported character in user_data"
)

// Warning summary constants
const (
	WarnSummaryRemovingNetworkInterfaceFailed = "Removing network interface failed"
	WarnSummaryParkedReleaseFellBack          = "Could not tell which network the virtual machine is on"
	WarnSummaryPublicIpReleasedWithoutDetach  = "Public IP released without a finished detach"
)

// Error detail message templates
const (
	ErrDetailExpectedGpcnClient              = "Expected *client.GpcnClient, got: %T. Please report this issue to the provider developers."
	ErrDetailNetworkInterfacesForVM          = "Error retrieving network interfaces for virtual machine with ID %s"
	ErrDetailVMInfoFailedCanImport           = "Retrieving information about the Virtual Machine failed. The job was successful, but Terraform could not read more information about its value. You can import the id to repair the state with terraform import"
	ErrDetailNoResourceIDInJob               = "the create job succeeded but named no virtual machine ID, so a virtual machine may exist that Terraform does not track. Find it in the GPCN™ dashboard, then import it with terraform import or delete it there"
	ErrDetailUnableToDeleteVMWithID          = "Unable to delete GPCN Virtual Machine with ID %s"
	ErrDetailUnmarshalingDeleteWithID        = "Error unmarshaling GPCN Virtual Machine - Delete with ID %s"
	ErrDetailJobInfoCheckDashboard           = "Encountered an error getting job info. The request may still have succeeded. Check the GPCN dashboard for more information"
	ErrDetailStoppingVM                      = "Error stopping virtual machine with ID %s"
	ErrDetailReadingVMBeforeDelete           = "Error reading virtual machine with ID %s before deleting it"
	ErrDetailPublicIpIdConflictsWithAllocate = "public_ip_id and allocate_public_ip are mutually exclusive"
	ErrDetailFetchUpgradeSizesFailed         = "The provider could not fetch the valid upgrade targets for this Virtual Machine, so it cannot tell whether the size_id change is an in-place upgrade. This error is often transient. Re-run the plan. Underlying error: %s"
	ErrDetailNoPrimaryNetworkInterface       = "No network interface on virtual machine with ID %s is marked primary, so the public IP cannot be changed"
	ErrDetailPrimaryInterfaceNotOnAVpc       = "the primary network interface of virtual machine %s is not on a VPC subnet, and a public IP attaches to a VPC interface only"
	ErrDetailVMCreatedAttachFailed           = "virtual machine %s was created and is in state, but attaching %s failed: %s. Terraform has marked the machine tainted: run terraform untaint on it and apply again to attach the remaining networks, or let the next apply replace it."
	ErrDetailParkedDeleteFailed              = "GPCN™ could not delete virtual machine %s, which a failed create left behind: %s. Run the destroy or apply again to retry the delete"
	ErrDetailTextTooLong                     = "The value must be at most %d bytes of UTF-8, got %d."
	ErrDetailUserDataCharacter               = "user_data must not contain a character above U+FFFF, such as an emoji. GPCN™ refuses it."
)

// GPCN reports one address row whatever bound the address. A
// gpcn_vpc_public_ip_attachment binds one, and an unwind whose release also failed
// leaves another. The provider cannot tell them apart, so the refusal names only what
// it observes. The remedy puts the release first. A failed release parks the row for
// a retry, and an import then adopts a row the platform tears down. The last sentence
// covers the address another resource manages: releasing that one makes both resources
// leave state, and the next apply acquires a different address without a word.
const ErrDetailPrimaryInterfaceCarriesAForeignAddress = "the primary network interface of virtual machine %s already carries public IP %s. Release that address, or import it as gpcn_vpc_public_ip and name it in public_ip_id. If another resource already manages it, drop allocate_public_ip from this machine instead."

// A start that fails after the provider stopped the machine leaves it stopped. The
// remedy differs by path. Create taints the machine, so the next apply replaces it.
// The tail of Update writes state, so a second apply changes nothing. A failure between
// the stop and the state write records nothing. Earlier steps of that update can still
// have succeeded, so the user reads the next plan before applying it.
const (
	ErrDetailVMLeftStoppedCreate = "virtual machine %s was stopped for the change and did not start again: %s. Start it in the portal, then run terraform untaint on it; otherwise the next apply replaces the machine."
	ErrDetailVMLeftStoppedUpdate = "virtual machine %s was stopped for the change and did not start again: %s. Start it in the portal."
	ErrDetailVMLeftStoppedRetry  = "virtual machine %s was stopped for the change and did not start again: %s. Start it in the portal, then run terraform plan and check the proposed changes before applying."
)

// An address the provider took, or gave up, can outlive the verb that failed. The
// provider gives that address back, and the report says so. Only a release that fails
// too leaves one to find. No attribute records that address, so the report is the only
// place the operator reads its id. One phrase remains below, and it names the release
// that failed after a successful detach. A failed detach is followed by a release too,
// and the report names the address when both fail.
const (
	ErrDetailPublicIpOrphaned                  = "public IP %s was acquired for virtual machine %s but %s: %s. Release it in the portal or import it as gpcn_vpc_public_ip."
	ErrDetailPublicIpDetachAndReleaseFailed    = "public IP %s of virtual machine %s was neither detached (%s) nor released (%s). Release it in the portal or import it as gpcn_vpc_public_ip."
	ErrDetailPublicIpAttachFailedReleased      = "public IP %s was acquired for virtual machine %s but attaching it failed: %s; the address was released."
	ErrDetailPublicIpAttachFailedReleaseFailed = "public IP %s was acquired for virtual machine %s but attaching it failed: %s; releasing it failed too: %s. Release it in the portal or import it as gpcn_vpc_public_ip."
	ErrPhrasePublicIpReleaseFailed             = "releasing it failed"

	ErrDetailPublicIpAcquireJobFailedReleased      = "public IP %s was acquired for virtual machine %s but its acquisition job failed: %s; the address was released."
	ErrDetailPublicIpAcquireJobFailedReleaseFailed = "public IP %s was acquired for virtual machine %s but its acquisition job failed: %s; releasing it failed too: %s. Release it in the portal or import it as gpcn_vpc_public_ip."
)

// A step that fails after a successful acquire leaves an address the update records
// nowhere. The runner gives that address back, so the machine ends where it started and
// the retry acquires afresh. Only a release that fails too leaves one to find, and that
// report names it.
const (
	ErrDetailAcquiredAddressReleasedAfterStepFailure      = "public IP %s was acquired for virtual machine %s but the update failed afterwards: %s; the address was released."
	ErrDetailAcquiredAddressReleaseFailedAfterStepFailure = "public IP %s was acquired for virtual machine %s but the update failed afterwards: %s; releasing it failed too: %s. Release it in the portal or import it as gpcn_vpc_public_ip."
)

// Warning detail message templates
const (
	WarnDetailRemovingNetworkInterfaceWithIDFailed = "Removing the network interface with ID '%s' failed"
	WarnDetailParkedReleaseFellBack                = "The provider could not read which network the primary interface of virtual machine %s is on (%s), so the delete asks GPCN™ to release the elastic IP because allocate_public_ip is true"
	ReasonNoPrimaryInterface                       = "no interface is marked primary"
	WarnDetailPublicIpReleasedWithoutDetach        = "The detach of public IP %s from virtual machine %s did not finish (%s), so the provider released the address directly."
)

// Polling constants
const (
	ErrVirtualMachineStatusTimeoutTemplate = "After %d seconds, the virtual machine was still not in the target status. Please check the GPCN API for more information"
	ErrDetailVMTerminalStatus              = "virtual machine %s reached status %q while waiting for %s"
)
