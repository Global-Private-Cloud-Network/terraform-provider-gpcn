package provider

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"

	"terraform-provider-gpcn/internal/gpu"
	"terraform-provider-gpcn/internal/testutil"

	fwresource "github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"
)

const (
	gpuPlanTestID           = "gpu-1"
	gpuPlanTestDatacenterID = "dc-1"
	gpuPlanTestSeriesID     = "series-a6000"
	gpuPlanTestSeriesName   = "NVIDIA RTX A6000 Series"
	gpuPlanTestSeriesCode   = "nvidia-rtx_a6000-series"
	gpuPlanTestSkuCode      = "gpu_1x_a6000"
	gpuPlanTestImageName    = "ubuntu-22.04"
	// The API returns a longer image name than the configuration, so the fixture
	// proves that Read keeps the configured value.
	gpuPlanTestAPIImageName = "Ubuntu 22.04 LTS (x86_64)"
	gpuPlanTestSshKeyID     = "key-1"
	gpuPlanTestTimestamp    = "2026-01-02T15:04:05Z"
	gpuPlanTestDefaultGroup = "rg-default"
	gpuPlanTestGroupA       = "rg-a"
	gpuPlanTestGroupB       = "rg-b"
)

const (
	gpuCatalogTestSeriesID   = "series-a100"
	gpuCatalogTestSeriesName = "NVIDIA A100 Series"
	gpuCatalogTestSeriesCode = "nvidia-a100-series"
	gpuCatalogTestSkuCode    = "gpu_1x_a100"
)

// gpuPlanTestInventoryBody offers both test series in the same datacenter at the
// same GPU count. The series a configuration names is then the only thing that
// decides which series ID an order carries.
func gpuPlanTestInventoryBody() map[string]any {
	return map[string]any{
		"success": true,
		"message": "ok",
		"data": map[string]any{
			"series": []map[string]any{
				gpuPlanTestSeriesEntry(gpuPlanTestSeriesID, gpuPlanTestSeriesName, gpuPlanTestSeriesCode, gpuPlanTestSkuCode, "1x A6000", 6, 48, 256),
				gpuPlanTestSeriesEntry(gpuCatalogTestSeriesID, gpuCatalogTestSeriesName, gpuCatalogTestSeriesCode, gpuCatalogTestSkuCode, "1x A100", 8, 80, 512),
			},
		},
	}
}

func gpuPlanTestSeriesEntry(id, name, code, skuCode, gpuDescription string, vcpu, memoryGiB, storageGB int64) map[string]any {
	specs := map[string]any{"gpuDescription": gpuDescription, "vcpu": vcpu, "memoryGiB": memoryGiB, "storageGB": storageGB}
	return map[string]any{
		"id":   id,
		"name": name,
		"code": code,
		"availability": []map[string]any{{
			"datacenterId":   gpuPlanTestDatacenterID,
			"datacenterName": "Kansas",
			"datacenterCode": "kansas",
			"gpuCounts": []map[string]any{{
				"count":         1,
				"specs":         specs,
				"availableSkus": []map[string]any{{"skuCode": skuCode, "description": "std", "specs": specs}},
			}},
		}},
	}
}

// Every read the mock serves adds the sentinel configuration, so this envelope
// omits the block.
func gpuPlanTestReadBody(name, group string) map[string]any {
	return map[string]any{
		"data": map[string]any{
			"id":        gpuPlanTestID,
			"name":      name,
			"createdAt": gpuPlanTestTimestamp,
			"updatedAt": gpuPlanTestTimestamp,
			"status":    "Running",
			"ip":        "10.0.0.1",
			"datacenter": map[string]any{
				"id":          gpuPlanTestDatacenterID,
				"name":        "Kansas",
				"region":      "central",
				"countryAbbr": "US",
				"country":     "United States",
			},
			"sshKeyId":        gpuPlanTestSshKeyID,
			"image":           gpuPlanTestAPIImageName,
			"resourceGroupId": group,
		},
	}
}

// gpuPlanTestMock is the state behind the GPU mock. The handler keeps the name
// and the group from the last create or update independently, so the read after
// an apply agrees with the configuration and leaves the refresh plan empty.
type gpuPlanTestMock struct {
	mu         sync.Mutex
	name       string
	group      string
	createBody map[string]any
	putBodies  []map[string]any

	// imageName is the image the read reports. Empty leaves the field out.
	imageName string
	// imageNameOnPut replaces imageName when the next update request is served.
	imageNameOnPut string
	// planSeries serves the series of the configuration in place of the sentinel.
	planSeries bool

	refuseMoveOnce bool
	defaultOnPut   string
	// movedOnPut moves the GPU to this group while the next update request is
	// served, the way a move in the console can land during an apply.
	movedOnPut string
	// movedOnJob does the same while the next job poll is served.
	movedOnJob string
}

// setName renames the GPU out of band, which is how a test creates drift.
func (m *gpuPlanTestMock) setName(newName string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.name = newName
}

func (m *gpuPlanTestMock) setGroup(newGroup string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.group = newGroup
}

func (m *gpuPlanTestMock) lastCreateBody() map[string]any {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.createBody
}

func (m *gpuPlanTestMock) lastPutBody() map[string]any {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.putBodies) == 0 {
		return nil
	}
	return m.putBodies[len(m.putBodies)-1]
}

func (m *gpuPlanTestMock) putCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.putBodies)
}

// startGPUPlanMockServer serves the GPU endpoints a rename or a move needs.
// A GPU the mock creates lands in the Default group unless the create body
// names one.
func startGPUPlanMockServer(t *testing.T) (*httptest.Server, *gpuPlanTestMock) {
	t.Helper()

	mock := &gpuPlanTestMock{group: gpuPlanTestDefaultGroup}
	gpuPath := "/v1/resource/gpu/" + gpuPlanTestID

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/auth/check":
			testutil.HandleAuthCheck(w)
		case r.Method == http.MethodGet && r.URL.Path == "/v1/resource/gpu/inventory":
			testutil.WriteJSONResponse(w, gpuPlanTestInventoryBody())
		case r.Method == http.MethodPost && r.URL.Path == "/v1/resource/gpu/":
			body := testutil.ReadRequestBody(r)
			mock.mu.Lock()
			mock.createBody = body
			mock.name, _ = body["name"].(string)
			if group, ok := body["resourceGroupId"].(string); ok {
				mock.group = group
			}
			mock.mu.Unlock()
			testutil.HandleBatchCreateJobResponse(w, "job-1", map[string]any{"id": gpuPlanTestID})
		case r.Method == http.MethodPost && r.URL.Path == "/v1/resource/jobs/":
			mock.mu.Lock()
			if mock.movedOnJob != "" {
				mock.group = mock.movedOnJob
				mock.movedOnJob = ""
			}
			mock.mu.Unlock()
			testutil.HandleJobResponse(w, "job-1", gpuPlanTestID, true)
		case r.Method == http.MethodPut && r.URL.Path == gpuPath:
			body := testutil.ReadRequestBody(r)
			mock.mu.Lock()
			if _, moves := body["resourceGroupId"].(string); moves && mock.refuseMoveOnce {
				mock.refuseMoveOnce = false
				mock.mu.Unlock()
				w.WriteHeader(http.StatusForbidden)
				_, _ = w.Write([]byte(`{"success":false,"message":"You do not have access to the specified resource group","error":{"code":"Entity Access Denied"}}`))
				return
			}
			mock.putBodies = append(mock.putBodies, body)
			if mock.group == "" && mock.defaultOnPut != "" {
				mock.group = mock.defaultOnPut
			}
			if name, ok := body["name"].(string); ok {
				mock.name = name
			}
			if group, ok := body["resourceGroupId"].(string); ok {
				mock.group = group
			}
			if mock.movedOnPut != "" {
				mock.group = mock.movedOnPut
				mock.movedOnPut = ""
			}
			if mock.imageNameOnPut != "" {
				mock.imageName = mock.imageNameOnPut
				mock.imageNameOnPut = ""
			}
			mock.mu.Unlock()
			testutil.WriteJSONResponse(w, map[string]any{"success": true})
		case r.Method == http.MethodGet && r.URL.Path == gpuPath:
			mock.mu.Lock()
			name, group, imageName, planSeries := mock.name, mock.group, mock.imageName, mock.planSeries
			mock.mu.Unlock()
			body := gpuCatalogTestReadBody(t, name, group)
			data, _ := body["data"].(map[string]any)
			if imageName != "" {
				data["imageName"] = imageName
			}
			if planSeries {
				data["configuration"] = map[string]any{
					"name":     gpuPlanTestSeriesName,
					"code":     gpuPlanTestSeriesCode,
					"skuCode":  gpuPlanTestSkuCode,
					"gpuCount": 1,
					"cpu":      6,
					"ram":      48,
					"disk":     256,
				}
			}
			testutil.WriteJSONResponse(w, body)
		case r.Method == http.MethodDelete && r.URL.Path == gpuPath:
			testutil.HandleCreateJobResponse(w, "job-2")
		default:
			testutil.LogUnexpectedRequest(t, w, r)
		}
	}))
	t.Cleanup(server.Close)

	return server, mock
}

func gpuPlanTestConfig(host, seriesField, name string) string {
	return gpuPlanTestGroupConfig(host, seriesField, name, "")
}

// groupField is a full attribute line, or empty to leave the group unset.
func gpuPlanTestGroupConfig(host, seriesField, name, groupField string) string {
	return fmt.Sprintf(`
provider "gpcn" {
  host    = %q
  api_key = "test-key"
}

resource "gpcn_gpu" "test" {
  name          = %q
  datacenter_id = %q
  %s
  %s
  gpu_count  = 1
  image_name = %q
  initial_auth = {
    ssh_key_id = %q
  }
}
`, host, name, gpuPlanTestDatacenterID, seriesField, groupField, gpuPlanTestImageName, gpuPlanTestSshKeyID)
}

func TestGPUResourcePlanRenameWithSeriesCode(t *testing.T) {
	t.Parallel()
	server, _ := startGPUPlanMockServer(t)

	seriesField := fmt.Sprintf("series_code = %q\n  sku_code    = %q", gpuPlanTestSeriesCode, gpuPlanTestSkuCode)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: gpuPlanTestConfig(server.URL, seriesField, "gpu-plan-a"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(gpcnGPUTest, plancheck.ResourceActionCreate),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(gpcnGPUTest, "name", "gpu-plan-a"),
					resource.TestCheckResourceAttr(gpcnGPUTest, "series_code", gpuPlanTestSeriesCode),
					resource.TestCheckResourceAttr(gpcnGPUTest, "sku_code", gpuPlanTestSkuCode),
				),
			},
			{
				Config: gpuPlanTestConfig(server.URL, seriesField, "gpu-plan-b"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(gpcnGPUTest, plancheck.ResourceActionUpdate),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(gpcnGPUTest, "name", "gpu-plan-b"),
				),
			},
		},
	})
}

// The test pins the in-place rename path. It does not guard a fix.
func TestGPUResourcePlanRenameWithSeriesName(t *testing.T) {
	t.Parallel()
	server, _ := startGPUPlanMockServer(t)

	seriesField := fmt.Sprintf("series_name = %q", gpuPlanTestSeriesName)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: gpuPlanTestConfig(server.URL, seriesField, "gpu-plan-a"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(gpcnGPUTest, plancheck.ResourceActionCreate),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(gpcnGPUTest, "name", "gpu-plan-a"),
					resource.TestCheckResourceAttr(gpcnGPUTest, "series_name", gpuPlanTestSeriesName),
					resource.TestCheckResourceAttr(gpcnGPUTest, "series_code", gpuPlanTestSeriesCode),
				),
			},
			{
				Config: gpuPlanTestConfig(server.URL, seriesField, "gpu-plan-b"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(gpcnGPUTest, plancheck.ResourceActionUpdate),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(gpcnGPUTest, "name", "gpu-plan-b"),
				),
			},
		},
	})
}

func TestGPUResourcePlanDetectsOutOfBandRename(t *testing.T) {
	t.Parallel()
	server, mock := startGPUPlanMockServer(t)

	seriesField := fmt.Sprintf("series_code = %q\n  sku_code    = %q", gpuPlanTestSeriesCode, gpuPlanTestSkuCode)
	config := gpuPlanTestConfig(server.URL, seriesField, "gpu-plan-a")

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(gpcnGPUTest, plancheck.ResourceActionCreate),
					},
				},
			},
			{
				PreConfig: func() { mock.setName("renamed-out-of-band") },
				Config:    config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(gpcnGPUTest, plancheck.ResourceActionUpdate),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(gpcnGPUTest, "name", "gpu-plan-a"),
				),
			},
		},
	})
}

// gpuCatalogTestReadBody answers with the sentinel series the API returns when
// its own series lookup misses. The state must still carry the code the
// inventory resolved. The read echo cannot be the source of that code.
func gpuCatalogTestReadBody(t *testing.T, name, group string) map[string]any {
	t.Helper()

	body := gpuPlanTestReadBody(name, group)
	data, ok := body["data"].(map[string]any)
	if !ok {
		t.Fatalf("Expected a data object in the read body, got %T", body["data"])
	}
	data["configuration"] = map[string]any{
		"name":     "Unknown",
		"code":     "unknown",
		"skuCode":  gpuCatalogTestSkuCode,
		"gpuCount": 1,
		"cpu":      8,
		"ram":      80,
		"disk":     512,
	}
	return body
}

// A configuration that names a catalog series must reach the API as the series
// the inventory resolved. The create POST carries the series ID, and the state
// carries the code, so the test pins both.
func TestGPUResourcePlanAcceptsCatalogSeriesCode(t *testing.T) {
	t.Parallel()
	server, mock := startGPUPlanMockServer(t)

	seriesField := fmt.Sprintf("series_name = %q", gpuCatalogTestSeriesName)

	checkCreateBody := func(*terraform.State) error {
		body := mock.lastCreateBody()
		if body == nil {
			return fmt.Errorf("expected a create POST, got none")
		}
		if got, _ := body["seriesId"].(string); got != gpuCatalogTestSeriesID {
			return fmt.Errorf("expected create body seriesId %q, got %q", gpuCatalogTestSeriesID, got)
		}
		return nil
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: gpuPlanTestConfig(server.URL, seriesField, "gpu-catalog-a"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(gpcnGPUTest, plancheck.ResourceActionCreate),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(gpcnGPUTest, "series_name", gpuCatalogTestSeriesName),
					resource.TestCheckResourceAttr(gpcnGPUTest, "series_code", gpuCatalogTestSeriesCode),
					checkCreateBody,
				),
			},
		},
	})
}

// An empty series_code satisfies ConflictsWith, so only the length rule
// refuses it. The inventory request then carries no filter, and the read
// lists every series the datacenter offers.
func TestGPUInventoryDataSourcePlanRefusesEmptySeriesCode(t *testing.T) {
	t.Parallel()
	server, _ := startGPUPlanMockServer(t)

	config := fmt.Sprintf(`
provider "gpcn" {
  host    = %q
  api_key = "test-key"
}

data "gpcn_gpu_inventory" "test" {
  datacenter_id = %q
  series_code   = ""
}
`, server.URL, gpuPlanTestDatacenterID)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config:      config,
			ExpectError: regexp.MustCompile(`(?s)Invalid Attribute Value Length`),
		}},
	})
}

// The schema carries one length rule per filter attribute. A test of the
// series_code rule proves nothing about the series_name rule, so the twin
// pins the second one.
func TestGPUInventoryDataSourcePlanRefusesEmptySeriesName(t *testing.T) {
	t.Parallel()
	server, _ := startGPUPlanMockServer(t)

	config := fmt.Sprintf(`
provider "gpcn" {
  host    = %q
  api_key = "test-key"
}

data "gpcn_gpu_inventory" "test" {
  datacenter_id = %q
  series_name   = ""
}
`, server.URL, gpuPlanTestDatacenterID)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config:      config,
			ExpectError: regexp.MustCompile(`(?s)Invalid Attribute Value Length`),
		}},
	})
}

const gpuPlanTestSeriesFieldCode = "series_code = \"" + gpuPlanTestSeriesCode + "\""

func gpuPlanTestGroupField(group string) string {
	return fmt.Sprintf("resource_group_id = %q", group)
}

func gpuPlanTestCheckKeys(body map[string]any, wantGroup string) error {
	if body == nil {
		return fmt.Errorf("expected a request body, got none")
	}
	got, has := body["resourceGroupId"]
	if wantGroup == "" {
		if has {
			return fmt.Errorf("expected no resourceGroupId key, got %v", got)
		}
		return nil
	}
	if got != wantGroup {
		return fmt.Errorf("expected resourceGroupId %q, got %v", wantGroup, got)
	}
	return nil
}

func gpuPlanTestNoop() resource.ConfigPlanChecks {
	return resource.ConfigPlanChecks{
		PreApply: []plancheck.PlanCheck{
			plancheck.ExpectResourceAction(gpcnGPUTest, plancheck.ResourceActionNoop),
		},
	}
}

func gpuPlanTestAction(action plancheck.ResourceActionType) resource.ConfigPlanChecks {
	return resource.ConfigPlanChecks{
		PreApply: []plancheck.PlanCheck{
			plancheck.ExpectResourceAction(gpcnGPUTest, action),
		},
	}
}

func TestGPUResourcePlanCreateWithoutGroupAdoptsDefault(t *testing.T) {
	t.Parallel()
	server, mock := startGPUPlanMockServer(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: gpuPlanTestGroupConfig(server.URL, gpuPlanTestSeriesFieldCode, "gpu-plan-a", ""),
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr(gpcnGPUTest, "resource_group_id", gpuPlanTestDefaultGroup),
				func(*terraform.State) error { return gpuPlanTestCheckKeys(mock.lastCreateBody(), "") },
			),
		}},
	})
}

func TestGPUResourcePlanCreateWithGroupSendsIt(t *testing.T) {
	t.Parallel()
	server, mock := startGPUPlanMockServer(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: gpuPlanTestGroupConfig(server.URL, gpuPlanTestSeriesFieldCode, "gpu-plan-a", gpuPlanTestGroupField(gpuPlanTestGroupA)),
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr(gpcnGPUTest, "resource_group_id", gpuPlanTestGroupA),
				func(*terraform.State) error { return gpuPlanTestCheckKeys(mock.lastCreateBody(), gpuPlanTestGroupA) },
			),
		}},
	})
}

func TestGPUResourcePlanMovesGroupInPlace(t *testing.T) {
	t.Parallel()
	server, mock := startGPUPlanMockServer(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: gpuPlanTestGroupConfig(server.URL, gpuPlanTestSeriesFieldCode, "gpu-plan-a", gpuPlanTestGroupField(gpuPlanTestGroupA)),
			},
			{
				Config:           gpuPlanTestGroupConfig(server.URL, gpuPlanTestSeriesFieldCode, "gpu-plan-a", gpuPlanTestGroupField(gpuPlanTestGroupB)),
				ConfigPlanChecks: gpuPlanTestAction(plancheck.ResourceActionUpdate),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(gpcnGPUTest, "resource_group_id", gpuPlanTestGroupB),
					func(*terraform.State) error { return gpuPlanTestCheckKeys(mock.lastPutBody(), gpuPlanTestGroupB) },
				),
			},
		},
	})
}

func TestGPUResourcePlanRemovedGroupPlansEmpty(t *testing.T) {
	t.Parallel()
	server, mock := startGPUPlanMockServer(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: gpuPlanTestGroupConfig(server.URL, gpuPlanTestSeriesFieldCode, "gpu-plan-a", gpuPlanTestGroupField(gpuPlanTestGroupA)),
			},
			{
				Config:           gpuPlanTestGroupConfig(server.URL, gpuPlanTestSeriesFieldCode, "gpu-plan-a", ""),
				ConfigPlanChecks: gpuPlanTestNoop(),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(gpcnGPUTest, "resource_group_id", gpuPlanTestGroupA),
					func(*terraform.State) error {
						if n := mock.putCount(); n != 0 {
							return fmt.Errorf("expected no PUT, got %d", n)
						}
						return nil
					},
				),
			},
		},
	})
}

func TestGPUResourcePlanDetectsOutOfBandMove(t *testing.T) {
	t.Parallel()
	server, mock := startGPUPlanMockServer(t)

	config := gpuPlanTestGroupConfig(server.URL, gpuPlanTestSeriesFieldCode, "gpu-plan-a", gpuPlanTestGroupField(gpuPlanTestGroupA))

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: config},
			{
				PreConfig:        func() { mock.setGroup(gpuPlanTestGroupB) },
				Config:           config,
				ConfigPlanChecks: gpuPlanTestAction(plancheck.ResourceActionUpdate),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(gpcnGPUTest, "resource_group_id", gpuPlanTestGroupA),
					func(*terraform.State) error { return gpuPlanTestCheckKeys(mock.lastPutBody(), gpuPlanTestGroupA) },
				),
			},
		},
	})
}

func TestGPUResourcePlanImportReadsGroup(t *testing.T) {
	t.Parallel()
	server, mock := startGPUPlanMockServer(t)

	mock.setName("gpu-plan-a")
	mock.setGroup(gpuPlanTestGroupA)
	mock.imageName = gpuPlanTestImageName

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:        gpuPlanTestGroupConfig(server.URL, gpuPlanTestSeriesFieldCode, "gpu-plan-a", ""),
				ResourceName:  gpcnGPUTest,
				ImportState:   true,
				ImportStateId: gpuPlanTestID,
				ImportStateCheck: func(states []*terraform.InstanceState) error {
					if len(states) != 1 {
						return fmt.Errorf("expected 1 imported state, got %d", len(states))
					}
					if got := states[0].Attributes["resource_group_id"]; got != gpuPlanTestGroupA {
						return fmt.Errorf("imported resource_group_id = %q, want %q", got, gpuPlanTestGroupA)
					}
					return nil
				},
			},
		},
	})
}

func TestGPUResourcePlanRenameSendsNoGroup(t *testing.T) {
	t.Parallel()
	server, mock := startGPUPlanMockServer(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: gpuPlanTestGroupConfig(server.URL, gpuPlanTestSeriesFieldCode, "gpu-plan-a", gpuPlanTestGroupField(gpuPlanTestGroupA)),
			},
			{
				Config:           gpuPlanTestGroupConfig(server.URL, gpuPlanTestSeriesFieldCode, "gpu-plan-b", gpuPlanTestGroupField(gpuPlanTestGroupA)),
				ConfigPlanChecks: gpuPlanTestAction(plancheck.ResourceActionUpdate),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(gpcnGPUTest, "name", "gpu-plan-b"),
					func(*terraform.State) error {
						body := mock.lastPutBody()
						if err := gpuPlanTestCheckKeys(body, ""); err != nil {
							return err
						}
						if body["name"] != "gpu-plan-b" {
							return fmt.Errorf("expected name gpu-plan-b, got %v", body["name"])
						}
						return nil
					},
				),
			},
		},
	})
}

func TestGPUResourcePlanRenameWithUnsetGroupKeepsItKnown(t *testing.T) {
	t.Parallel()
	server, _ := startGPUPlanMockServer(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: gpuPlanTestGroupConfig(server.URL, gpuPlanTestSeriesFieldCode, "gpu-plan-a", ""),
				Check:  resource.TestCheckResourceAttr(gpcnGPUTest, "resource_group_id", gpuPlanTestDefaultGroup),
			},
			{
				Config: gpuPlanTestGroupConfig(server.URL, gpuPlanTestSeriesFieldCode, "gpu-plan-b", ""),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(gpcnGPUTest, plancheck.ResourceActionUpdate),
						plancheck.ExpectKnownValue(gpcnGPUTest, tfjsonpath.New("resource_group_id"), knownvalue.StringExact(gpuPlanTestDefaultGroup)),
					},
				},
			},
		},
	})
}

// The mock reports no group until the first update, which leaves state null as a
// 1.4.0 state with no group is.
func TestGPUResourcePlanNullGroupStateSurvivesAnUpdate(t *testing.T) {
	t.Parallel()
	server, mock := startGPUPlanMockServer(t)
	mock.setGroup("")
	mock.mu.Lock()
	mock.defaultOnPut = gpuPlanTestDefaultGroup
	mock.mu.Unlock()

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: gpuPlanTestGroupConfig(server.URL, gpuPlanTestSeriesFieldCode, "gpu-plan-a", ""),
				Check:  resource.TestCheckNoResourceAttr(gpcnGPUTest, "resource_group_id"),
			},
			{
				Config:           gpuPlanTestGroupConfig(server.URL, gpuPlanTestSeriesFieldCode, "gpu-plan-b", ""),
				ConfigPlanChecks: gpuPlanTestAction(plancheck.ResourceActionUpdate),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(gpcnGPUTest, "resource_group_id", gpuPlanTestDefaultGroup),
					func(*terraform.State) error { return gpuPlanTestCheckKeys(mock.lastPutBody(), "") },
				),
			},
		},
	})
}

func TestGPUResourcePlanMoveDuringApplyKeepsPlannedGroup(t *testing.T) {
	t.Parallel()
	server, mock := startGPUPlanMockServer(t)
	renamed := gpuPlanTestGroupConfig(server.URL, gpuPlanTestSeriesFieldCode, "gpu-plan-b", gpuPlanTestGroupField(gpuPlanTestGroupA))

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: gpuPlanTestGroupConfig(server.URL, gpuPlanTestSeriesFieldCode, "gpu-plan-a", gpuPlanTestGroupField(gpuPlanTestGroupA)),
			},
			{
				PreConfig: func() {
					mock.mu.Lock()
					mock.movedOnPut = gpuPlanTestGroupB
					mock.mu.Unlock()
				},
				Config:             renamed,
				ExpectNonEmptyPlan: true,
				Check:              resource.TestCheckResourceAttr(gpcnGPUTest, "resource_group_id", gpuPlanTestGroupA),
			},
			{
				Config:           renamed,
				ConfigPlanChecks: gpuPlanTestAction(plancheck.ResourceActionUpdate),
				Check:            resource.TestCheckResourceAttr(gpcnGPUTest, "resource_group_id", gpuPlanTestGroupA),
			},
		},
	})
}

func TestGPUResourcePlanMoveDuringCreateKeepsPlannedGroup(t *testing.T) {
	t.Parallel()
	server, mock := startGPUPlanMockServer(t)
	mock.mu.Lock()
	mock.movedOnJob = gpuPlanTestGroupB
	mock.mu.Unlock()
	config := gpuPlanTestGroupConfig(server.URL, gpuPlanTestSeriesFieldCode, "gpu-plan-a", gpuPlanTestGroupField(gpuPlanTestGroupA))

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:             config,
				ExpectNonEmptyPlan: true,
				Check:              resource.TestCheckResourceAttr(gpcnGPUTest, "resource_group_id", gpuPlanTestGroupA),
			},
			{
				Config:           config,
				ConfigPlanChecks: gpuPlanTestAction(plancheck.ResourceActionUpdate),
				Check:            resource.TestCheckResourceAttr(gpcnGPUTest, "resource_group_id", gpuPlanTestGroupA),
			},
		},
	})
}

func TestGPUResourcePlanRefusedMoveShowsAPIError(t *testing.T) {
	t.Parallel()
	server, mock := startGPUPlanMockServer(t)
	moveConfig := gpuPlanTestGroupConfig(server.URL, gpuPlanTestSeriesFieldCode, "gpu-plan-a", gpuPlanTestGroupField(gpuPlanTestGroupB))

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: gpuPlanTestGroupConfig(server.URL, gpuPlanTestSeriesFieldCode, "gpu-plan-a", gpuPlanTestGroupField(gpuPlanTestGroupA)),
				Check:  resource.TestCheckResourceAttr(gpcnGPUTest, "resource_group_id", gpuPlanTestGroupA),
			},
			{
				PreConfig: func() {
					mock.mu.Lock()
					mock.refuseMoveOnce = true
					mock.mu.Unlock()
				},
				Config:      moveConfig,
				ExpectError: regexp.MustCompile(`You\s+do\s+not\s+have\s+access\s+to\s+the\s+specified\s+resource\s+group`),
			},
			{
				RefreshState:       true,
				ExpectNonEmptyPlan: true,
				Check:              resource.TestCheckResourceAttr(gpcnGPUTest, "resource_group_id", gpuPlanTestGroupA),
			},
			{
				Config: moveConfig,
				Check:  resource.TestCheckResourceAttr(gpcnGPUTest, "resource_group_id", gpuPlanTestGroupB),
			},
		},
	})
}

func TestGPUResourcePlanAdoptsOutOfBandMoveWhenUnset(t *testing.T) {
	t.Parallel()
	server, mock := startGPUPlanMockServer(t)
	config := gpuPlanTestGroupConfig(server.URL, gpuPlanTestSeriesFieldCode, "gpu-plan-a", "")

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: config,
				Check:  resource.TestCheckResourceAttr(gpcnGPUTest, "resource_group_id", gpuPlanTestDefaultGroup),
			},
			{
				PreConfig:        func() { mock.setGroup(gpuPlanTestGroupB) },
				Config:           config,
				ConfigPlanChecks: gpuPlanTestNoop(),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(gpcnGPUTest, "resource_group_id", gpuPlanTestGroupB),
					func(*terraform.State) error {
						if n := mock.putCount(); n != 0 {
							return fmt.Errorf("expected no PUT, got %d", n)
						}
						return nil
					},
				),
			},
		},
	})
}

func TestGPUResourcePlanRefusesEmptyGroup(t *testing.T) {
	t.Parallel()
	server, mock := startGPUPlanMockServer(t)
	config := gpuPlanTestGroupConfig(server.URL, gpuPlanTestSeriesFieldCode, "gpu-plan-a", `resource_group_id = ""`)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config:      config,
			ExpectError: regexp.MustCompile(`(?s)Invalid Attribute Value Length`),
		}},
	})

	if body := mock.lastCreateBody(); body != nil {
		t.Errorf("expected no create request, saw %v", body)
	}
}

func TestGPUResourcePlanGroupDescriptionBytes(t *testing.T) {
	t.Parallel()

	schemaResponse := &fwresource.SchemaResponse{}
	NewGPUResource().Schema(context.Background(), fwresource.SchemaRequest{}, schemaResponse)
	if schemaResponse.Diagnostics.HasError() {
		t.Fatalf("Expected a schema, got %v", schemaResponse.Diagnostics)
	}

	want := "ID of the resource group this GPU instance belongs to. When omitted, the GPU instance is created in the tenant's Default resource group and this attribute reports that group. Changing it moves the GPU instance in place. Removing it from configuration leaves the GPU instance where it is, but a replacement created while it is unset joins the Default resource group"
	got := schemaResponse.Schema.Attributes["resource_group_id"].GetDescription()
	if got != want {
		t.Errorf("Description = %q, want %q", got, want)
	}
}

const gpuUpdatedPlanTestFailureReason = "no GPU host had capacity"

// A create job that fails leaves the GPU behind. The 202
// named it, so the create saves its ID, Terraform taints it, and the next
// apply replaces it.
func TestGpuCreateJobFailedIsReplaced(t *testing.T) {
	t.Parallel()

	var mu sync.Mutex
	failCreateJob := true
	name := ""
	deletes := 0
	gpuPath := "/v1/resource/gpu/" + gpuPlanTestID
	job := func(jobID, stage string, outcome, failureReason any) map[string]any {
		return map[string]any{
			"id":            jobID,
			"operation":     "create",
			"resourceId":    gpuPlanTestID,
			"stage":         stage,
			"outcome":       outcome,
			"progress":      0,
			"message":       nil,
			"failureReason": failureReason,
		}
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/auth/check":
			testutil.HandleAuthCheck(w)
		case r.Method == http.MethodGet && r.URL.Path == "/v1/resource/gpu/inventory":
			testutil.WriteJSONResponse(w, gpuPlanTestInventoryBody())
		case r.Method == http.MethodPost && r.URL.Path == "/v1/resource/gpu/":
			body := testutil.ReadRequestBody(r)
			mu.Lock()
			name, _ = body["name"].(string)
			created := name
			mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusAccepted)
			testutil.WriteJSONResponse(w, map[string]any{"success": true, "data": map[string]any{"jobs": []map[string]any{{
				"job":      job("job-create", "queued", nil, nil),
				"resource": map[string]any{"id": gpuPlanTestID, "name": created, "status": "Building"},
			}}}})
		case r.Method == http.MethodPost && r.URL.Path == "/v1/resource/jobs/":
			jobID := "job-create"
			if ids, ok := testutil.ReadRequestBody(r)["jobIds"].([]any); ok && len(ids) > 0 {
				jobID, _ = ids[0].(string)
			}
			mu.Lock()
			failing := jobID == "job-create" && failCreateJob
			mu.Unlock()
			answer := job(jobID, "completed", "succeeded", nil)
			if failing {
				answer = job(jobID, "failed", "failed", gpuUpdatedPlanTestFailureReason)
			}
			testutil.WriteJSONResponse(w, map[string]any{"success": true, "data": map[string]any{
				"jobs": []map[string]any{answer}, "notFound": []string{},
			}})
		case r.Method == http.MethodGet && r.URL.Path == gpuPath:
			mu.Lock()
			current := name
			mu.Unlock()
			testutil.WriteJSONResponse(w, gpuCatalogTestReadBody(t, current, gpuPlanTestDefaultGroup))
		case r.Method == http.MethodDelete && r.URL.Path == gpuPath:
			mu.Lock()
			deletes++
			mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusAccepted)
			testutil.WriteJSONResponse(w, map[string]any{"success": true, "data": map[string]any{
				"job": job("job-delete", "queued", nil, nil),
			}})
		default:
			testutil.LogUnexpectedRequest(t, w, r)
		}
	}))
	t.Cleanup(server.Close)

	config := gpuPlanTestConfig(server.URL, fmt.Sprintf("series_code = %q", gpuPlanTestSeriesCode), "gpu-updated-failed-create")

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:      config,
				ExpectError: regexp.MustCompile(`no\s+GPU\s+host\s+had\s+capacity`),
			},
			{
				PreConfig: func() {
					mu.Lock()
					failCreateJob = false
					mu.Unlock()
				},
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(gpcnGPUTest, plancheck.ResourceActionReplace),
					},
				},
				Check: func(*terraform.State) error {
					mu.Lock()
					defer mu.Unlock()
					if deletes != 1 {
						return fmt.Errorf("expected the replacement to delete the failed GPU once, got %d", deletes)
					}
					return nil
				},
			},
		},
	})
}

func TestGPUResourcePlanDestroyWaitsOutBusyHolder(t *testing.T) {
	shortenBusyRetry(t, &gpu.BusyRetryInterval)
	server, _ := startGPUPlanMockServer(t)
	seriesField := fmt.Sprintf("series_code = %q\n  sku_code    = %q", gpuPlanTestSeriesCode, gpuPlanTestSkuCode)
	deleteRequest := "DELETE /v1/resource/gpu/" + gpuPlanTestID
	proxy := startBusyPlanTestProxy(t, server, deleteRequest)

	runBusyDestroyPlanTest(t, gpuPlanTestConfig(proxy.url, seriesField, "gpu-plan-busy"))
	proxy.checkSentAgain(t, map[string]string{deleteRequest: ""})
}

func TestGPUResourcePlanImportSetsImageName(t *testing.T) {
	t.Parallel()
	server, mock := startGPUPlanMockServer(t)
	mock.planSeries = true
	mock.imageName = "Ubuntu-22.04"
	mock.setName("gpu-plan-a")

	config := gpuPlanTestConfig(server.URL, gpuPlanTestSeriesFieldCode, "gpu-plan-a")

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:             config,
				ResourceName:       gpcnGPUTest,
				ImportState:        true,
				ImportStateId:      gpuPlanTestID,
				ImportStatePersist: true,
				ImportStateCheck: func(states []*terraform.InstanceState) error {
					if len(states) != 1 {
						return fmt.Errorf("expected 1 imported state, got %d", len(states))
					}
					for attribute, want := range map[string]string{
						"id":         gpuPlanTestID,
						"image_name": gpuPlanTestImageName,
					} {
						if got := states[0].Attributes[attribute]; got != want {
							return fmt.Errorf("imported %s = %q, want %q", attribute, got, want)
						}
					}
					return nil
				},
			},
			{
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
		},
	})
}

func TestGPUResourcePlanImportRefusesAMissingImageName(t *testing.T) {
	t.Parallel()
	server, mock := startGPUPlanMockServer(t)

	mock.setName("gpu-plan-a")

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:        gpuPlanTestConfig(server.URL, gpuPlanTestSeriesFieldCode, "gpu-plan-a"),
				ResourceName:  gpcnGPUTest,
				ImportState:   true,
				ImportStateId: gpuPlanTestID,
				ExpectError:   regexp.MustCompile(`Cannot read the GPU's image`),
			},
		},
	})
}

func TestGPUResourcePlanImportAdoptsAnUnacceptedImageWithIgnoreChanges(t *testing.T) {
	t.Parallel()
	server, mock := startGPUPlanMockServer(t)
	mock.planSeries = true
	mock.imageName = "massed-compute-default"
	mock.setName("gpu-plan-a")

	config := strings.Replace(gpuPlanTestConfig(server.URL, gpuPlanTestSeriesFieldCode, "gpu-plan-a"),
		"  initial_auth = {", "  lifecycle {\n    ignore_changes = [image_name]\n  }\n  initial_auth = {", 1)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:             config,
				ResourceName:       gpcnGPUTest,
				ImportState:        true,
				ImportStateId:      gpuPlanTestID,
				ImportStatePersist: true,
				ImportStateCheck: func(states []*terraform.InstanceState) error {
					if len(states) != 1 {
						return fmt.Errorf("expected 1 imported state, got %d", len(states))
					}
					if got := states[0].Attributes["image_name"]; got != "massed-compute-default" {
						return fmt.Errorf("imported image_name = %q, want %q", got, "massed-compute-default")
					}
					return nil
				},
			},
			{
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
		},
	})
}

func TestGPUResourcePlanUpdateKeepsAPlannedUnacceptedImageName(t *testing.T) {
	t.Parallel()
	server, mock := startGPUPlanMockServer(t)
	mock.planSeries = true
	mock.imageName = "massed-compute-default"
	mock.setName("gpu-plan-a")

	ignoreImage := func(name string) string {
		return strings.Replace(gpuPlanTestConfig(server.URL, gpuPlanTestSeriesFieldCode, name),
			"  initial_auth = {", "  lifecycle {\n    ignore_changes = [image_name]\n  }\n  initial_auth = {", 1)
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:             ignoreImage("gpu-plan-a"),
				ResourceName:       gpcnGPUTest,
				ImportState:        true,
				ImportStateId:      gpuPlanTestID,
				ImportStatePersist: true,
			},
			{
				// The refresh before the plan reads no image name, so the plan keeps the
				// stored one. Only the read after the rename reports an accepted name.
				PreConfig: func() {
					mock.mu.Lock()
					defer mock.mu.Unlock()
					mock.imageName = ""
					mock.imageNameOnPut = gpuPlanTestImageName
				},
				Config: ignoreImage("gpu-plan-b"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(gpcnGPUTest, plancheck.ResourceActionUpdate),
						plancheck.ExpectKnownValue(gpcnGPUTest, tfjsonpath.New("image_name"), knownvalue.StringExact("massed-compute-default")),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(gpcnGPUTest, "name", "gpu-plan-b"),
					func(*terraform.State) error {
						if got := mock.lastPutBody()["name"]; got != "gpu-plan-b" {
							return fmt.Errorf("PUT name = %v, want gpu-plan-b", got)
						}
						return nil
					},
				),
			},
		},
	})
}
