package vpcpublicips

// Error summary constants
const (
	ErrSummaryUnexpectedConfigureType  = "Unexpected Resource Configure Type"
	ErrSummaryUnableToAcquirePublicIp  = "Unable to acquire GPCN VPC public IP"
	ErrSummaryUnableToGetPublicIp      = "Unable to get GPCN VPC public IP"
	ErrSummaryUnableToReleasePublicIp  = "Unable to release GPCN VPC public IP"
	ErrSummaryUnableToAttachPublicIp   = "Unable to attach GPCN VPC public IP"
	ErrSummaryUnableToDetachPublicIp   = "Unable to detach GPCN VPC public IP"
	ErrSummaryUnexpectedImportID       = "Unexpected import identifier"
	ErrSummaryPublicIpAttachmentImport = "Import is not supported"
)

// Error detail message templates
//
//nolint:gosec // G101: These are diagnostic sentences about an address, not a key.
const (
	ErrDetailExpectedGpcnClient            = "Expected *client.GpcnClient, got: %T. Please report this issue to the provider developers."
	ErrDetailUnableToGetPublicIpWithID     = "Unable to get GPCN VPC public IP with ID '%s' in VPC '%s'"
	ErrDetailUnableToReleasePublicIpWithID = "Unable to release GPCN VPC public IP with ID '%s' in VPC '%s'"
	ErrDetailUnableToAttachPublicIpWithID  = "Unable to attach GPCN VPC public IP with ID '%s' to network interface '%s'"
	ErrDetailUnableToDetachPublicIpWithID  = "Unable to detach GPCN VPC public IP with ID '%s'"
	ErrDetailAcquiredPublicIpJobFailed     = "public IP %s was acquired and is in state, but its acquisition job failed: %s. Terraform has marked the address tainted, so the next apply releases it and acquires another."
	ErrDetailAcquiredPublicIpReadFailed    = "public IP %s was acquired and is in state, but reading it back failed: %s. Terraform has marked the address tainted, so the next apply releases it and acquires another."
	ErrDetailAttachedPublicIpReadFailed    = "public IP %s was attached to network interface %s and is in state, but reading it back failed: %s. Terraform has marked the attachment tainted, so the next apply detaches it and attaches again."
	ErrDetailPublicIpImportID              = "Expected an import identifier of the form <vpc_id>/<public_ip_id>, got: '%s'"
	ErrDetailPublicIpAttachmentImport      = "gpcn_vpc_public_ip_attachment cannot be imported: the API does not report which interface holds an address"
	ErrDetailPublicIpNotFound              = "Public IP not found"
	ErrDetailPublicIpListingTruncated      = "the public IP listing of VPC '%[2]s' still reported more rows after %[1]d pages, so the address could not be found or ruled out"
)

// Warning strings for an address the platform parked in the failed state.
const (
	WarnSummaryPublicIpFailed        = "Public IP is in the failed state"
	WarnDetailPublicIpFailed         = "Public IP %s is in the failed state: %s. Release the address and acquire another."
	WarnDetailPublicIpFailedNoReason = "Public IP %s is in the failed state. Release the address and acquire another."
)

// Warning strings for a destroy that finds the address off the recorded
// machine. Nothing of the attachment is left to detach.
const (
	WarnSummaryPublicIpNotDetached    = "Public IP not detached"
	WarnDetailPublicIpServesNoMachine = "Public IP %s serves no virtual machine now, so the provider removed the attachment from state without detaching it."
	WarnDetailPublicIpMoved           = "Public IP %s now serves virtual machine %s instead of %s, so the provider removed the attachment from state without detaching it."
)
