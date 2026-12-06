package provider

import (
	"context"
	"fmt"
	"os"
	"regexp"
	"testing"

	"terraform-provider-gpcn/internal/client"
	"terraform-provider-gpcn/internal/gpu"

	"github.com/hashicorp/terraform-plugin-framework/datasource"

	"github.com/hashicorp/terraform-plugin-testing/compare"
	"github.com/hashicorp/terraform-plugin-testing/helper/acctest"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/statecheck"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"
)

var gpcnGPUTest = "gpcn_gpu.test"

const gpuTestDatacenterEnvVar = "GPCN_TEST_GPU_DATACENTER_ID"

// gpuCreateRefusalError matches every diagnostic a create refusal can render:
// the summary, and the two details CheckInventory returns.
var gpuCreateRefusalError = regexp.MustCompile("(Unable to Create GPU|no GPU availability|is not offered)")

// The data source describes its own filters, so it must not send the reader to
// itself. The bytes are the release spec's.
func TestGPUInventoryDataSourceFilterDescriptions(t *testing.T) {
	t.Parallel()

	var resp datasource.SchemaResponse
	NewGPUInventoryDataSource().Schema(context.Background(), datasource.SchemaRequest{}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("Expected a schema, got %v", resp.Diagnostics)
	}

	want := map[string]string{
		"series_code": "Filter by the series code as returned in this data source's series list. Conflicts with series_name.",
		"series_name": "Filter by the series name as returned in this data source's series list. Conflicts with series_code.",
	}
	for name, description := range want {
		attribute, ok := resp.Schema.Attributes[name]
		if !ok {
			t.Fatalf("Expected a %q attribute", name)
		}
		if got := attribute.GetDescription(); got != description {
			t.Errorf("Expected %q description %q, got %q", name, description, got)
		}
	}
}

// The acceptance refusal regexp is worthless if it matches no string the code
// emits. The unit test holds it to the constants.
func TestGPUCreateRefusalRegexpMatchesEmittedDiagnostics(t *testing.T) {
	t.Parallel()

	emitted := []string{
		gpu.ErrSummaryUnableToCreateGPU,
		fmt.Sprintf(gpu.ErrDetailNoInventoryAvailable, "nvidia-a100-series", "dc-1", 4),
		fmt.Sprintf(gpu.ErrDetailNoInventoryAvailableByName, "NVIDIA A100 Series", "dc-1", 4),
		fmt.Sprintf(gpu.ErrDetailUnknownGPUSeries, "nvidia-a100-series", "dc-1", "nvidia-h200-series (NVIDIA H200 Series)"),
	}

	for _, diagnostic := range emitted {
		if !gpuCreateRefusalError.MatchString(diagnostic) {
			t.Errorf("Expected %q to match %q", gpuCreateRefusalError.String(), diagnostic)
		}
	}
}

func TestGPUResource(t *testing.T) {
	t.Parallel()
	rName := acctest.RandString(8)
	gpuName := fmt.Sprintf("gpu-basic-%s", rName)
	gpuNameUpdated := fmt.Sprintf("gpu-basic-updated-%s", rName)
	sshKeyName := fmt.Sprintf("gpu-basic-key-%s", rName)
	groupName := fmt.Sprintf("gpu-basic-group-%s", rName)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			// Create and Read testing
			{
				Config: providerConfig + fmt.Sprintf(`
			data "gpcn_datacenters" "central_us" {
				country_name = "United States"
				region_name  = "central"
				name         = "Kansas"
				gpu_enabled  = true
			}

			data "gpcn_resource_groups" "all" {}

			resource "gpcn_ssh_key" "test" {
				name       = "%s"
				public_key = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOMqqnkVzrm0SdG6UOoqKLsabgH5C9okWi0dh2l9GKJl terraform-acc-test"
			}

			resource "gpcn_gpu" "test" {
				name          = "%s"
				datacenter_id = data.gpcn_datacenters.central_us.datacenters[0].id
				series_name   = "NVIDIA RTX A6000 Series"
				gpu_count     = 1
				image_name    = "ubuntu-22.04"
				initial_auth = {
					ssh_key_id = gpcn_ssh_key.test.id
				}
			}
			`, sshKeyName, gpuName),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(gpcnGPUTest, plancheck.ResourceActionCreate),
					},
				},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.CompareValuePairs(gpcnGPUTest, tfjsonpath.New("resource_group_id"), "data.gpcn_resource_groups.all", tfjsonpath.New("default_resource_group_id"), compare.ValuesSame()),
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrSet(gpcnGPUTest, "id"),
					resource.TestCheckResourceAttrSet(gpcnGPUTest, "created_time"),
					resource.TestCheckResourceAttrSet(gpcnGPUTest, "last_updated"),
					resource.TestCheckResourceAttr(gpcnGPUTest, "series_code", "nvidia-rtx_a6000-series"),
					resource.TestCheckResourceAttrSet(gpcnGPUTest, "location.datacenter"),
					resource.TestCheckResourceAttrSet(gpcnGPUTest, "location.region"),
					resource.TestCheckResourceAttrSet(gpcnGPUTest, "location.country"),
					resource.TestCheckResourceAttr(gpcnGPUTest, "name", gpuName),
					resource.TestCheckResourceAttr(gpcnGPUTest, "series_name", "NVIDIA RTX A6000 Series"),
					resource.TestCheckResourceAttr(gpcnGPUTest, "gpu_count", "1"),
					resource.TestCheckResourceAttrSet(gpcnGPUTest, "initial_auth.ssh_key_id"),
				),
			},
			// ImportState testing
			{
				ResourceName:            gpcnGPUTest,
				ImportState:             true,
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"created_time", "last_updated"},
			},
			// Update and Read testing (name change only — does not trigger replacement)
			{
				Config: providerConfig + fmt.Sprintf(`
			data "gpcn_datacenters" "central_us" {
				country_name = "United States"
				region_name  = "central"
				name         = "Kansas"
				gpu_enabled  = true
			}

			resource "gpcn_ssh_key" "test" {
				name       = "%s"
				public_key = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOMqqnkVzrm0SdG6UOoqKLsabgH5C9okWi0dh2l9GKJl terraform-acc-test"
			}

			resource "gpcn_gpu" "test" {
				name          = "%s"
				datacenter_id = data.gpcn_datacenters.central_us.datacenters[0].id
				series_name   = "NVIDIA RTX A6000 Series"
				gpu_count     = 1
				image_name    = "ubuntu-22.04"
				initial_auth = {
					ssh_key_id = gpcn_ssh_key.test.id
				}
			}
			`, sshKeyName, gpuNameUpdated),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(gpcnGPUTest, plancheck.ResourceActionUpdate),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(gpcnGPUTest, "name", gpuNameUpdated),
				),
			},
			// A move to a group the test creates is an in-place update
			{
				Config: providerConfig + fmt.Sprintf(`
			data "gpcn_datacenters" "central_us" {
				country_name = "United States"
				region_name  = "central"
				name         = "Kansas"
				gpu_enabled  = true
			}

			resource "gpcn_ssh_key" "test" {
				name       = "%s"
				public_key = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOMqqnkVzrm0SdG6UOoqKLsabgH5C9okWi0dh2l9GKJl terraform-acc-test"
			}

			resource "gpcn_resource_group" "moved" {
				name = "%s"
			}

			resource "gpcn_gpu" "test" {
				name              = "%s"
				datacenter_id     = data.gpcn_datacenters.central_us.datacenters[0].id
				series_name       = "NVIDIA RTX A6000 Series"
				gpu_count         = 1
				image_name        = "ubuntu-22.04"
				resource_group_id = gpcn_resource_group.moved.id
				initial_auth = {
					ssh_key_id = gpcn_ssh_key.test.id
				}
			}
			`, sshKeyName, groupName, gpuNameUpdated),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(gpcnGPUTest, plancheck.ResourceActionUpdate),
					},
				},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.CompareValuePairs(gpcnGPUTest, tfjsonpath.New("resource_group_id"), "gpcn_resource_group.moved", tfjsonpath.New("id"), compare.ValuesSame()),
				},
			},
		},
	})
}

func TestGPUResourceInitialAuthNoOp(t *testing.T) {
	t.Parallel()
	rName := acctest.RandString(8)
	gpuName := fmt.Sprintf("gpu-auth-replace-%s", rName)
	key1Name := fmt.Sprintf("gpu-auth-key-1-%s", rName)
	key2Name := fmt.Sprintf("gpu-auth-key-2-%s", rName)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: providerConfig + fmt.Sprintf(`
			data "gpcn_datacenters" "central_us" {
				country_name = "United States"
				region_name  = "central"
				name         = "Kansas"
				gpu_enabled  = true
			}

			resource "gpcn_ssh_key" "key1" {
				name       = "%s"
				public_key = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOMqqnkVzrm0SdG6UOoqKLsabgH5C9okWi0dh2l9GKJl key1"
			}

			resource "gpcn_gpu" "test" {
				name          = "%s"
				datacenter_id = data.gpcn_datacenters.central_us.datacenters[0].id
				series_name   = "NVIDIA RTX A6000 Series"
				gpu_count     = 1
				image_name    = "ubuntu-22.04"
				initial_auth = {
					ssh_key_id = gpcn_ssh_key.key1.id
				}
			}
			`, key1Name, gpuName),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(gpcnGPUTest, plancheck.ResourceActionCreate),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrSet(gpcnGPUTest, "id"),
				),
			},
			// Changing initial_auth is a no-op - state is updated with new config values but no API calls are made
			{
				Config: providerConfig + fmt.Sprintf(`
			data "gpcn_datacenters" "central_us" {
				country_name = "United States"
				region_name  = "central"
				name         = "Kansas"
				gpu_enabled  = true
			}

			resource "gpcn_ssh_key" "key2" {
				name       = "%s"
				public_key = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOMqqnkVzrm0SdG6UOoqKLsabgH5C9okWi0dh2l9GKJl key2"
			}

			resource "gpcn_gpu" "test" {
				name          = "%s"
				datacenter_id = data.gpcn_datacenters.central_us.datacenters[0].id
				series_name   = "NVIDIA RTX A6000 Series"
				gpu_count     = 1
				image_name    = "ubuntu-22.04"
				initial_auth = {
					ssh_key_id = gpcn_ssh_key.key2.id
				}
			}
			`, key2Name, gpuName),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(gpcnGPUTest, plancheck.ResourceActionUpdate),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrSet(gpcnGPUTest, "initial_auth.ssh_key_id"),
				),
			},
		},
	})
}

func TestGPUResourceNoAvailability(t *testing.T) {
	t.Parallel()
	rName := acctest.RandString(8)
	gpuName := fmt.Sprintf("gpu-no-avail-%s", rName)
	sshKeyName := fmt.Sprintf("gpu-no-avail-key-%s", rName)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: providerConfig + fmt.Sprintf(`
			data "gpcn_datacenters" "central_us" {
				country_name = "United States"
				region_name  = "east"
				name = "Maryland"
			}

			resource "gpcn_ssh_key" "test" {
				name       = "%s"
				public_key = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOMqqnkVzrm0SdG6UOoqKLsabgH5C9okWi0dh2l9GKJl terraform-acc-test"
			}

			resource "gpcn_gpu" "test" {
				name          = "%s"
				datacenter_id = data.gpcn_datacenters.central_us.datacenters[0].id
				series_code   = "nvidia-a100-series"
				gpu_count     = 4
				image_name    = "ubuntu-22.04"
				initial_auth = {
					ssh_key_id = gpcn_ssh_key.test.id
				}
			}
			`, sshKeyName, gpuName),
				ExpectError: gpuCreateRefusalError,
			},
		},
	})
}

// The test reads the SKU once, before it builds the config. Every step then
// uses the same literal, whatever the inventory reports later.
func TestGPUResourceSkuCode(t *testing.T) {
	t.Parallel()
	if os.Getenv(resource.EnvTfAcc) == "" {
		t.Skip("acceptance test; set TF_ACC")
	}
	datacenterID := os.Getenv(gpuTestDatacenterEnvVar)
	if datacenterID == "" {
		t.Skip(gpuTestDatacenterEnvVar + " is not set")
	}

	gpcnClient, err := client.NewGpcnClient(client.DefaultConfig(os.Getenv("GPCN_HOST"), os.Getenv("GPCN_API_KEY")))
	if err != nil {
		t.Fatalf("failed to create GPCN client: %v", err)
	}
	inventory, err := gpu.FetchInventory(gpcnClient, t.Context(), datacenterID, "nvidia-rtx_a6000-series", "", 1)
	if err != nil {
		t.Skipf("cannot read the GPU inventory of data center %s: %v", datacenterID, err)
	}
	if len(inventory) == 0 {
		t.Skipf("data center %s has no RTX A6000 capacity for one GPU", datacenterID)
	}
	skuCode := inventory[0].SkuCode

	rName := acctest.RandString(8)
	gpuName := fmt.Sprintf("gpu-sku-%s", rName)
	gpuNameUpdated := fmt.Sprintf("gpu-sku-updated-%s", rName)
	sshKeyName := fmt.Sprintf("gpu-sku-key-%s", rName)

	config := func(name string) string {
		return providerConfig + fmt.Sprintf(`
			data "gpcn_gpu_inventory" "a6000" {
				datacenter_id = %[1]q
				series_code   = "nvidia-rtx_a6000-series"
				gpu_count     = 1
			}

			resource "gpcn_ssh_key" "test" {
				name       = %[2]q
				public_key = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOMqqnkVzrm0SdG6UOoqKLsabgH5C9okWi0dh2l9GKJl terraform-acc-test"
			}

			resource "gpcn_gpu" "test" {
				name          = %[3]q
				datacenter_id = %[1]q
				series_code   = "nvidia-rtx_a6000-series"
				gpu_count     = 1
				sku_code      = %[4]q
				image_name    = "ubuntu-22.04"
				initial_auth = {
					ssh_key_id = gpcn_ssh_key.test.id
				}
			}
			`, datacenterID, sshKeyName, name, skuCode)
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			// Create from the SKU chosen before the config
			{
				Config: config(gpuName),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(gpcnGPUTest, plancheck.ResourceActionCreate),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrSet("data.gpcn_gpu_inventory.a6000", "inventory.0.sku_code"),
					resource.TestCheckResourceAttrSet(gpcnGPUTest, "id"),
					resource.TestCheckResourceAttr(gpcnGPUTest, "sku_code", skuCode),
					// The read back-fills the series and count the SKU resolves to
					resource.TestCheckResourceAttr(gpcnGPUTest, "series_code", "nvidia-rtx_a6000-series"),
					resource.TestCheckResourceAttr(gpcnGPUTest, "gpu_count", "1"),
					resource.TestCheckResourceAttr(gpcnGPUTest, "name", gpuName),
				),
			},
			// ImportState testing
			{
				ResourceName:            gpcnGPUTest,
				ImportState:             true,
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"created_time", "last_updated"},
			},
			// A name change must not replace a GPU that pins its series by series_code.
			{
				Config: config(gpuNameUpdated),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(gpcnGPUTest, plancheck.ResourceActionUpdate),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(gpcnGPUTest, "name", gpuNameUpdated),
				),
			},
		},
	})
}

/*
*
----- Unit tests -----
*
*/
func TestGPUResourceInvalidSeries(t *testing.T) {
	gpuConfigWithSeries := func(seriesField, gpuCount, imageName string) string {
		return providerConfig + fmt.Sprintf(`
		resource "gpcn_gpu" "test" {
		  name          = "terraform-gpu-series-test"
		  datacenter_id = "any-datacenter-id"
		  %s
		  gpu_count  = %s
		  image_name = %q
		  initial_auth = {
		    ssh_key_id = "any-ssh-key-id"
		  }
		}
		`, seriesField, gpuCount, imageName)
	}

	tests := []struct {
		name        string
		seriesField string
		gpuCount    string
		imageName   string
		wantErr     string
	}{
		// An unknown series is no longer a configuration error. The inventory
		// response decides which series a datacenter offers. The refusal
		// arrives during apply.
		{
			name:        "both_code_and_name",
			seriesField: `series_name = "NVIDIA RTX A6000 Series"` + "\n" + `		  series_code = "nvidia-rtx_a6000-series"`,
			gpuCount:    "1", imageName: "ubuntu-22.04",
			wantErr: "2 attributes specified",
		},
		{
			name:        "neither_code_nor_name",
			seriesField: "",
			gpuCount:    "1", imageName: "ubuntu-22.04",
			wantErr: "No attribute specified when one",
		},
		// ExactlyOneOf counts an empty string as an answer, so the length
		// validator is the only gate on it.
		{
			name:        "empty_code",
			seriesField: `series_code = ""`,
			gpuCount:    "1", imageName: "ubuntu-22.04",
			wantErr: "Attribute series_code string length must be at least 1",
		},
		{
			name:        "empty_name",
			seriesField: `series_name = ""`,
			gpuCount:    "1", imageName: "ubuntu-22.04",
			wantErr: "Attribute series_name string length must be at least 1",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: testProtoV6ProviderFactories,
				Steps: []resource.TestStep{
					{
						Config:      gpuConfigWithSeries(tc.seriesField, tc.gpuCount, tc.imageName),
						ExpectError: regexp.MustCompile(tc.wantErr),
					},
				},
			})
		})
	}
}

func TestGPUResourceInvalidImageName(t *testing.T) {
	t.Parallel()
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: providerConfig + `
			resource "gpcn_gpu" "test" {
				name          = "terraform-gpu-invalid-image"
				datacenter_id = "any-datacenter-id"
				series_name   = "NVIDIA RTX A6000 Series"
				gpu_count     = 1
				image_name    = "Invalid Image Name"
				initial_auth = {
					ssh_key_id = "any-ssh-key-id"
				}
			}
			`,
				ExpectError: regexp.MustCompile("Attribute image_name value must be one of"),
			},
		},
	})
}

func TestGPUResourceInvalidGPUCount(t *testing.T) {
	t.Run("gpu_count_zero", func(t *testing.T) {
		t.Parallel()
		resource.UnitTest(t, resource.TestCase{
			ProtoV6ProviderFactories: testProtoV6ProviderFactories,
			Steps: []resource.TestStep{
				{
					Config: providerConfig + `
				resource "gpcn_gpu" "test" {
					name          = "terraform-gpu-invalid-count"
					datacenter_id = "any-datacenter-id"
					series_name   = "NVIDIA RTX A6000 Series"
					gpu_count     = 0
					image_name    = "ubuntu-22.04"
					initial_auth = {
						ssh_key_id = "any-ssh-key-id"
					}
				}
				`,
					ExpectError: regexp.MustCompile("Attribute gpu_count value must be one of"),
				},
			},
		})
	})
}

func TestGPUResourceMissingAuth(t *testing.T) {
	t.Parallel()
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: providerConfig + `
			resource "gpcn_gpu" "test" {
				name          = "terraform-gpu-missing-auth"
				datacenter_id = "any-datacenter-id"
				series_name   = "NVIDIA RTX A6000 Series"
				gpu_count     = 1
				image_name    = "ubuntu-22.04"
			}
			`,
				ExpectError: regexp.MustCompile(`The argument "initial_auth" is required`),
			},
		},
	})
}
