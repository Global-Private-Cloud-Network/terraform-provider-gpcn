package provider

import (
	"context"
	"fmt"
	"net/http"
	"regexp"
	"testing"

	"terraform-provider-gpcn/internal/client"
	"terraform-provider-gpcn/internal/vpcpublicips"

	fwresource "github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

// The 422 is the platform's mirror wall between the VPC verbs and the legacy
// per-interface address. The provider forwards its sentence unchanged.
var regexpPublicIpsAttachToVPCInterfacesOnly = regexp.MustCompile(`Public\s+IPs\s+attach\s+to\s+VPC\s+interfaces\s+only`)

// A read-back that fails names both the address and the interface it bound.
// The operator needs both to undo the binding by hand.
var regexpPublicIpAttachedButReadBackFailed = regexp.MustCompile(`(?s)public\s+IP\s+` + vpcPublicIpPlanTestID +
	`\s+was\s+attached\s+to\s+network\s+interface\s+` + vpcPublicIpPlanTestNicID +
	`\s+and\s+is\s+in\s+state,\s+but\s+reading\s+it\s+back\s+failed:.*` +
	`Terraform\s+has\s+marked\s+the\s+attachment\s+tainted,\s+so\s+the\s+next\s+apply\s+detaches\s+it\s+and\s+attaches\s+again\.`)

func vpcPublicIpAttachmentPlanTestConfig(host string) string {
	return vpcPublicIpAttachmentPlanTestConfigForNic(host, vpcPublicIpPlanTestNicID)
}

func vpcPublicIpAttachmentPlanTestConfigForNic(host, nicID string) string {
	return fmt.Sprintf(`
provider "gpcn" {
  host    = %q
  api_key = "test-key"
}

resource "gpcn_vpc_public_ip_attachment" "test" {
  vpc_id       = %q
  public_ip_id = %q
  nic_id       = %q
}
`, host, vpcPublicIpPlanTestVpcID, vpcPublicIpPlanTestID, nicID)
}

// vpcPublicIpAttachmentPlanTestConfigWithoutRetries turns the client retries
// off, so one refused listing is one failed read rather than four.
func vpcPublicIpAttachmentPlanTestConfigWithoutRetries(host string) string {
	return fmt.Sprintf(`
provider "gpcn" {
  host        = %q
  api_key     = "test-key"
  max_retries = 0
}

resource "gpcn_vpc_public_ip_attachment" "test" {
  vpc_id       = %q
  public_ip_id = %q
  nic_id       = %q
}
`, host, vpcPublicIpPlanTestVpcID, vpcPublicIpPlanTestID, vpcPublicIpPlanTestNicID)
}

// The attach names the interface, and the state records the machine the
// platform bound the address to.
func TestVPCPublicIpAttachmentResourcePlanAttachReadAndDetach(t *testing.T) {
	t.Parallel()
	server, row := startVPCPublicIpPlanMockServer(t)
	row.becomeReady()
	config := vpcPublicIpAttachmentPlanTestConfig(server.URL)

	checkAttachBody := func(*terraform.State) error {
		row.mu.Lock()
		defer row.mu.Unlock()
		if row.lastAttachBody == nil {
			return fmt.Errorf("expected an attach POST, got none")
		}
		if got, _ := row.lastAttachBody["nicId"].(string); got != vpcPublicIpPlanTestNicID {
			return fmt.Errorf("expected attach body nicId %q, got %q", vpcPublicIpPlanTestNicID, got)
		}
		return nil
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProtoV6ProviderFactories,
		CheckDestroy:             checkAttachmentDestroyDetachedOnly(row),
		Steps: []resource.TestStep{
			{
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(gpcnVPCPublicIpAttachmentTest, plancheck.ResourceActionCreate),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(gpcnVPCPublicIpAttachmentTest, "id", vpcPublicIpPlanTestID),
					resource.TestCheckResourceAttr(gpcnVPCPublicIpAttachmentTest, "public_ip_id", vpcPublicIpPlanTestID),
					resource.TestCheckResourceAttr(gpcnVPCPublicIpAttachmentTest, "nic_id", vpcPublicIpPlanTestNicID),
					resource.TestCheckResourceAttr(gpcnVPCPublicIpAttachmentTest, "virtual_machine_id", vpcPublicIpPlanTestVmID),
					checkAttachBody,
				),
			},
			{
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(gpcnVPCPublicIpAttachmentTest, plancheck.ResourceActionNoop),
					},
				},
			},
		},
	})
}

// checkAttachmentDestroyDetachedOnly pins the destroy verb. A release would
// give the billable address back to the platform. It would also orphan the
// gpcn_vpc_public_ip that still owns the address.
func checkAttachmentDestroyDetachedOnly(row *publicIpPlanTestRow) func(*terraform.State) error {
	return func(*terraform.State) error {
		if row.detachCallCount() == 0 {
			return fmt.Errorf("expected the destroy to detach the address, got no detach request")
		}
		if got := row.releaseCallCount(); got != 0 {
			return fmt.Errorf("expected the destroy to send no release, got %d", got)
		}
		if row.isReleased() {
			return fmt.Errorf("expected the address to survive the destroy, but the mock reports it released")
		}
		return nil
	}
}

// GPCN has no verb that re-points a live address. A new nic_id must therefore
// plan a replacement, not an in-place update.
func TestVPCPublicIpAttachmentResourcePlanReplacesOnNicIdChange(t *testing.T) {
	t.Parallel()
	server, row := startVPCPublicIpPlanMockServer(t)
	row.becomeReady()

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: vpcPublicIpAttachmentPlanTestConfig(server.URL),
			},
			{
				Config:             vpcPublicIpAttachmentPlanTestConfigForNic(server.URL, vpcPublicIpPlanTestOtherNic),
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PostApplyPostRefresh: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(gpcnVPCPublicIpAttachmentTest, plancheck.ResourceActionDestroyBeforeCreate),
					},
				},
			},
		},
	})
}

// An address detached outside Terraform holds no machine. The attachment is
// gone, and the next plan attaches it again.
func TestVPCPublicIpAttachmentResourcePlanRemovesDetachedAttachmentFromState(t *testing.T) {
	t.Parallel()
	server, row := startVPCPublicIpPlanMockServer(t)
	row.becomeReady()
	config := vpcPublicIpAttachmentPlanTestConfig(server.URL)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: config,
			},
			{
				PreConfig: row.detach,
				Config:    config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(gpcnVPCPublicIpAttachmentTest, plancheck.ResourceActionCreate),
					},
				},
			},
			// An address released outside Terraform leaves the listing. The
			// read must drop the attachment as well.
			{
				PreConfig:          row.release,
				Config:             config,
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PostApplyPostRefresh: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(gpcnVPCPublicIpAttachmentTest, plancheck.ResourceActionCreate),
					},
				},
			},
		},
	})
}

// A legacy interface is not a VPC interface, and the platform refuses the
// attach with its own sentence.
func TestVPCPublicIpAttachmentResourcePlanSurfacesAttachRefusal(t *testing.T) {
	t.Parallel()
	server, row := startVPCPublicIpPlanMockServer(t)
	row.becomeReady()
	row.refuseAttach(http.StatusUnprocessableEntity, "Public IPs attach to VPC interfaces only")

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:      vpcPublicIpAttachmentPlanTestConfig(server.URL),
				ExpectError: regexpPublicIpsAttachToVPCInterfacesOnly,
			},
		},
	})
}

// GPCN refuses a second attach until the address detaches. A binding the
// read-back could not confirm must still reach state. The destroy then
// detaches it instead of wedging every later apply.
func TestVPCPublicIpAttachmentResourcePlanKeepsBindingWhenReadBackFails(t *testing.T) {
	t.Parallel()
	server, row := startVPCPublicIpPlanMockServer(t)
	row.becomeReady()
	row.failListingGets()

	config := vpcPublicIpAttachmentPlanTestConfigWithoutRetries(server.URL)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:      config,
				ExpectError: regexpPublicIpAttachedButReadBackFailed,
			},
			{
				PreConfig: row.healListingGets,
				Config:    config,
				Destroy:   true,
				Check:     checkAttachmentDestroySentOneDetach(row),
			},
		},
	})
}

// checkAttachmentDestroySentOneDetach proves the failed read-back wrote the
// binding to state. A create that keeps it to itself leaves the destroy
// nothing to detach. The address then stays bound outside Terraform.
func checkAttachmentDestroySentOneDetach(row *publicIpPlanTestRow) func(*terraform.State) error {
	return func(*terraform.State) error {
		if got := row.detachCallCount(); got != 1 {
			return fmt.Errorf("expected the destroy to send exactly one detach, got %d", got)
		}
		if got := row.releaseCallCount(); got != 0 {
			return fmt.Errorf("expected the destroy to send no release, got %d", got)
		}
		return nil
	}
}

func TestVPCPublicIpAttachmentResourcePlanDestroyWaitsOutBusyHolder(t *testing.T) {
	shortenBusyRetry(t, &vpcpublicips.BusyRetryInterval)
	server, row := startVPCPublicIpPlanMockServer(t)
	row.becomeReady()
	deleteRequest := "POST /v1/resource/vpcs/" + vpcPublicIpPlanTestVpcID + "/public-ips/" + vpcPublicIpPlanTestID + "/detach"
	proxy := startBusyPlanTestProxy(t, server, deleteRequest)

	runBusyDestroyPlanTest(t, vpcPublicIpAttachmentPlanTestConfig(proxy.url))
	proxy.checkSentAgain(t, map[string]string{deleteRequest: ""})
}

const vpcPublicIpPlanTestOtherVmID = "77777777-7777-7777-7777-777777777777"

// moveAddress rebinds the mock row the way an attach outside Terraform does.
// A nil machine leaves the address held by its VPC.
func moveAddress(row *publicIpPlanTestRow, machineID *string) {
	row.mu.Lock()
	defer row.mu.Unlock()
	row.machineID = machineID
}

// An address moved to another machine outside Terraform serves that machine
// now. The refresh drops the attachment, so the destroy detaches nothing.
func TestVPCPublicIpAttachmentResourcePlanDropsAttachmentWhenTheAddressMoved(t *testing.T) {
	t.Parallel()
	server, row := startVPCPublicIpPlanMockServer(t)
	row.becomeReady()
	config := vpcPublicIpAttachmentPlanTestConfig(server.URL)
	otherMachine := vpcPublicIpPlanTestOtherVmID

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProtoV6ProviderFactories,
		CheckDestroy: func(*terraform.State) error {
			if got := row.detachCallCount(); got != 0 {
				return fmt.Errorf("expected no detach after the move, got %d", got)
			}
			return nil
		},
		Steps: []resource.TestStep{
			{
				Config: config,
				Check:  resource.TestCheckResourceAttr(gpcnVPCPublicIpAttachmentTest, "virtual_machine_id", vpcPublicIpPlanTestVmID),
			},
			{
				PreConfig:          func() { moveAddress(row, &otherMachine) },
				Config:             config,
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PostApplyPostRefresh: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(gpcnVPCPublicIpAttachmentTest, plancheck.ResourceActionCreate),
					},
				},
			},
		},
	})
}

// deleteAttachmentRecordedOn drives Delete directly with state that records
// the given machine. The plan harness carries no warning assertion.
func deleteAttachmentRecordedOn(t *testing.T, host, recordedMachineID string) fwresource.DeleteResponse {
	t.Helper()
	ctx := context.Background()

	gpcnClient, err := client.NewGpcnClient(client.DefaultConfig(host, "test-key"))
	if err != nil {
		t.Fatalf("failed to create GPCN client: %v", err)
	}
	attachmentResource := &vpcPublicIpAttachmentResource{client: gpcnClient}

	var schemaResponse fwresource.SchemaResponse
	attachmentResource.Schema(ctx, fwresource.SchemaRequest{}, &schemaResponse)

	priorState := tfsdk.State{Schema: schemaResponse.Schema}
	diags := priorState.Set(ctx, vpcpublicips.AttachmentResourceModel{
		ID:               types.StringValue(vpcPublicIpPlanTestID),
		VpcID:            types.StringValue(vpcPublicIpPlanTestVpcID),
		PublicIpID:       types.StringValue(vpcPublicIpPlanTestID),
		NicID:            types.StringValue(vpcPublicIpPlanTestNicID),
		VirtualMachineID: types.StringValue(recordedMachineID),
	})
	if diags.HasError() {
		t.Fatalf("failed to build the prior state: %v", diags)
	}

	deleteResponse := fwresource.DeleteResponse{
		State: tfsdk.State{Schema: schemaResponse.Schema, Raw: priorState.Raw},
	}
	attachmentResource.Delete(ctx, fwresource.DeleteRequest{State: priorState}, &deleteResponse)
	if deleteResponse.Diagnostics.HasError() {
		t.Fatalf("Delete reported errors: %v", deleteResponse.Diagnostics.Errors())
	}
	return deleteResponse
}

func TestVPCPublicIpAttachmentDeleteSkipsDetachForAMovedAddress(t *testing.T) {
	t.Parallel()
	server, row := startVPCPublicIpPlanMockServer(t)
	row.becomeReady()
	otherMachine := vpcPublicIpPlanTestOtherVmID
	moveAddress(row, &otherMachine)

	deleteResponse := deleteAttachmentRecordedOn(t, server.URL, vpcPublicIpPlanTestVmID)

	if got := row.detachCallCount(); got != 0 {
		t.Errorf("detach requests = %d, want 0", got)
	}
	warnings := deleteResponse.Diagnostics.Warnings()
	if len(warnings) != 1 {
		t.Fatalf("warnings = %v, want exactly one", warnings)
	}
	if got := warnings[0].Summary(); got != "Public IP not detached" {
		t.Errorf("summary = %q, want %q", got, "Public IP not detached")
	}
	wantDetail := fmt.Sprintf("Public IP %s now serves virtual machine %s instead of %s, so the provider removed the attachment from state without detaching it.",
		vpcPublicIpPlanTestID, vpcPublicIpPlanTestOtherVmID, vpcPublicIpPlanTestVmID)
	if got := warnings[0].Detail(); got != wantDetail {
		t.Errorf("detail = %q, want %q", got, wantDetail)
	}
}

func TestVPCPublicIpAttachmentDeleteSkipsDetachForAnAddressServingNoMachine(t *testing.T) {
	t.Parallel()
	server, row := startVPCPublicIpPlanMockServer(t)
	row.becomeReady()
	moveAddress(row, nil)

	deleteResponse := deleteAttachmentRecordedOn(t, server.URL, vpcPublicIpPlanTestVmID)

	if got := row.detachCallCount(); got != 0 {
		t.Errorf("detach requests = %d, want 0", got)
	}
	warnings := deleteResponse.Diagnostics.Warnings()
	if len(warnings) != 1 {
		t.Fatalf("warnings = %v, want exactly one", warnings)
	}
	if got := warnings[0].Summary(); got != "Public IP not detached" {
		t.Errorf("summary = %q, want %q", got, "Public IP not detached")
	}
	wantDetail := fmt.Sprintf("Public IP %s serves no virtual machine now, so the provider removed the attachment from state without detaching it.", vpcPublicIpPlanTestID)
	if got := warnings[0].Detail(); got != wantDetail {
		t.Errorf("detail = %q, want %q", got, wantDetail)
	}
}
