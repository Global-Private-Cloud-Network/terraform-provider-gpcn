package virtualmachines

import (
	"context"
	"io"
	"net/http"
	"slices"
	"sync"
	"testing"
	"time"

	"terraform-provider-gpcn/internal/client"
	"terraform-provider-gpcn/internal/testutil"

	"github.com/hashicorp/terraform-plugin-framework/types"
)

// busyOnce records one function call whose first send finds a holder.
type busyOnce struct {
	mu     sync.Mutex
	events []string
	bodies []string
}

// setupBusyOnce answers the named request busy once and then with accepted. Every
// job ends with success. Every other request goes to other.
func setupBusyOnce(t *testing.T, method, path string, accepted, other http.HandlerFunc) (*client.GpcnClient, *busyOnce) {
	t.Helper()

	previous := BusyRetryInterval
	BusyRetryInterval = time.Millisecond
	t.Cleanup(func() { BusyRetryInterval = previous })

	recorded := &busyOnce{}
	_, gpcnClient := testutil.SetupMockServerWithRealTransport(testutil.MockServerConfig{
		T: t,
		Handler: func(w http.ResponseWriter, r *http.Request) {
			recorded.mu.Lock()
			defer recorded.mu.Unlock()
			switch {
			case r.Method == method && r.URL.Path == path:
				raw, _ := io.ReadAll(r.Body)
				recorded.bodies = append(recorded.bodies, string(raw))
				recorded.events = append(recorded.events, "send")
				if len(recorded.bodies) == 1 {
					testutil.HandleBusyResponse(w, "holder-job")
					return
				}
				accepted(w, r)
			case r.Method == http.MethodPost && r.URL.Path == client.JOBS_BASE_URL_V1:
				ids, _ := testutil.ReadRequestBody(r)["jobIds"].([]any)
				jobID, _ := ids[0].(string)
				recorded.events = append(recorded.events, "poll "+jobID)
				testutil.HandleJobResponse(w, jobID, "", true)
			case other != nil:
				recorded.events = append(recorded.events, r.Method+" "+r.URL.Path)
				other(w, r)
			default:
				testutil.LogUnexpectedRequest(t, w, r)
			}
		},
	})
	return gpcnClient, recorded
}

func (b *busyOnce) check(t *testing.T, wantBody string, wantEvents ...string) {
	t.Helper()
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.bodies) != 2 {
		t.Fatalf("sends = %d, want 2", len(b.bodies))
	}
	if b.bodies[1] != wantBody {
		t.Errorf("second body = %q, want %q", b.bodies[1], wantBody)
	}
	if !slices.Equal(b.events, wantEvents) {
		t.Errorf("events = %q, want %q", b.events, wantEvents)
	}
}

func acceptOwnJob(w http.ResponseWriter, _ *http.Request) {
	testutil.HandleCreateJobResponse(w, "own-job")
}

func acceptSync(w http.ResponseWriter, _ *http.Request) {
	testutil.WriteJSONResponse(w, map[string]any{"success": true, "data": map[string]any{}})
}

func TestUpdateVirtualMachineWaitsOutBusyHolder(t *testing.T) {
	gpcnClient, recorded := setupBusyOnce(t, http.MethodPut, BASE_URL_V1+"vm-1", acceptSync, nil)

	if err := UpdateVirtualMachine(gpcnClient, context.Background(), "vm-1", map[string]any{"name": "renamed"}); err != nil {
		t.Fatalf("UpdateVirtualMachine = %v, want nil", err)
	}
	recorded.check(t, `{"name":"renamed"}`, "send", "poll holder-job", "send")
}

// machineRow is the SKU, the status and the holder job that one machine read shows.
// An empty holder reads as a null heldBy.
type machineRow struct {
	sku, status, holder string
}

func running(sku string) machineRow { return machineRow{sku: sku, status: "Running"} }

// machineOnSizes answers each machine read with the next row of the list.
func machineOnSizes(rows ...machineRow) http.HandlerFunc {
	reads := 0
	return func(w http.ResponseWriter, _ *http.Request) {
		row := rows[min(reads, len(rows)-1)]
		reads++
		var heldBy any
		if row.holder != "" {
			heldBy = map[string]any{"jobId": row.holder}
		}
		testutil.WriteJSONResponse(w, map[string]any{"success": true, "data": map[string]any{
			"id": "vm-1", "status": row.status, "configuration": map[string]any{"skuId": row.sku}, "heldBy": heldBy,
		}})
	}
}

func TestUpdateVirtualMachineSizeWaitsOutBusyHolder(t *testing.T) {
	gpcnClient, recorded := setupBusyOnce(t, http.MethodPut, BASE_URL_V1+"vm-1/size", acceptOwnJob, machineOnSizes(running("sku-1")))

	if err := UpdateVirtualMachineSize(gpcnClient, context.Background(), "vm-1", "sku-2"); err != nil {
		t.Fatalf("UpdateVirtualMachineSize = %v, want nil", err)
	}
	read := "GET " + BASE_URL_V1 + "vm-1"
	recorded.check(t, `{"skuId":"sku-2"}`, read, "send", "poll holder-job", read, "send", "poll own-job")
}

func TestUpdateVirtualMachineSizeLeavesASizeTheHolderSet(t *testing.T) {
	gpcnClient, recorded := setupBusyOnce(t, http.MethodPut, BASE_URL_V1+"vm-1/size", acceptOwnJob, machineOnSizes(running("sku-1"), running("sku-2")))

	if err := UpdateVirtualMachineSize(gpcnClient, context.Background(), "vm-1", "sku-2"); err != nil {
		t.Fatalf("UpdateVirtualMachineSize = %v, want nil", err)
	}
	recorded.mu.Lock()
	defer recorded.mu.Unlock()
	read := "GET " + BASE_URL_V1 + "vm-1"
	if want := []string{read, "send", "poll holder-job", read}; !slices.Equal(recorded.events, want) {
		t.Errorf("events = %q, want %q", recorded.events, want)
	}
}

// resizeEvents records a resize. The machine reads answer with rows, the holder
// job ends with holderOutcome, and the resize PUT is accepted.
func resizeEvents(t *testing.T, holderOutcome string, rows ...machineRow) (*client.GpcnClient, func() []string) {
	t.Helper()
	previous := BusyRetryInterval
	BusyRetryInterval = time.Millisecond
	t.Cleanup(func() { BusyRetryInterval = previous })

	var mu sync.Mutex
	var events []string
	readMachine := machineOnSizes(rows...)
	_, gpcnClient := testutil.SetupMockServerWithRealTransport(testutil.MockServerConfig{
		T: t,
		Handler: func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			defer mu.Unlock()
			switch {
			case r.Method == http.MethodGet && r.URL.Path == BASE_URL_V1+"vm-1":
				events = append(events, "read")
				readMachine(w, r)
			case r.Method == http.MethodPut && r.URL.Path == BASE_URL_V1+"vm-1/size":
				raw, _ := io.ReadAll(r.Body)
				events = append(events, "send "+string(raw))
				acceptOwnJob(w, r)
			case r.Method == http.MethodPost && r.URL.Path == client.JOBS_BASE_URL_V1:
				ids, _ := testutil.ReadRequestBody(r)["jobIds"].([]any)
				jobID, _ := ids[0].(string)
				events = append(events, "poll "+jobID)
				if jobID == "own-job" {
					testutil.HandleJobResponse(w, jobID, "", true)
					return
				}
				testutil.HandleJobOutcomeResponse(w, jobID, "", holderOutcome, "")
			default:
				testutil.LogUnexpectedRequest(t, w, r)
			}
		},
	})
	return gpcnClient, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(events)
	}
}

func TestUpdateVirtualMachineSizeWaitsForTheHolderTheDetailNames(t *testing.T) {
	gpcnClient, events := resizeEvents(t, "succeeded",
		machineRow{sku: "sku-2", status: "Resizing", holder: "job-9"}, running("sku-2"))

	if err := UpdateVirtualMachineSize(gpcnClient, context.Background(), "vm-1", "sku-2"); err != nil {
		t.Fatalf("UpdateVirtualMachineSize = %v, want nil", err)
	}
	if want := []string{"read", "poll job-9", "read"}; !slices.Equal(events(), want) {
		t.Errorf("events = %q, want %q", events(), want)
	}
}

func TestUpdateVirtualMachineSizeSendsWhenTheHolderFailed(t *testing.T) {
	gpcnClient, events := resizeEvents(t, "failed",
		machineRow{sku: "sku-2", status: "Resizing", holder: "job-9"}, running("sku-1"))

	if err := UpdateVirtualMachineSize(gpcnClient, context.Background(), "vm-1", "sku-2"); err != nil {
		t.Fatalf("UpdateVirtualMachineSize = %v, want nil", err)
	}
	if want := []string{"read", "poll job-9", "read", `send {"skuId":"sku-2"}`, "poll own-job"}; !slices.Equal(events(), want) {
		t.Errorf("events = %q, want %q", events(), want)
	}
}

// A resize can start between the read and the PUT. The PUT then meets it as the
// holder, and the next read names it while the machine shows the target SKU.
func TestUpdateVirtualMachineSizeWaitsForAResizeThatStartsAfterTheRead(t *testing.T) {
	gpcnClient, recorded := setupBusyOnce(t, http.MethodPut, BASE_URL_V1+"vm-1/size", acceptOwnJob, machineOnSizes(
		running("sku-1"), machineRow{sku: "sku-2", status: "Resizing", holder: "holder-job"}, running("sku-2")))

	if err := UpdateVirtualMachineSize(gpcnClient, context.Background(), "vm-1", "sku-2"); err != nil {
		t.Fatalf("UpdateVirtualMachineSize = %v, want nil", err)
	}
	recorded.mu.Lock()
	defer recorded.mu.Unlock()
	read := "GET " + BASE_URL_V1 + "vm-1"
	if want := []string{read, "send", "poll holder-job", read, "poll holder-job", read}; !slices.Equal(recorded.events, want) {
		t.Errorf("events = %q, want %q", recorded.events, want)
	}
}

func TestUpdateSizeIfChangedWaitsForAMachineThatIsResizing(t *testing.T) {
	gpcnClient, events := resizeEvents(t, "succeeded",
		machineRow{sku: "sku-2", status: "Resizing", holder: "job-9"}, running("sku-2"))

	state := createTestVMModel("test-vm", testVMImage, false)
	state.SizeId = types.StringValue("sku-1")
	plan := createTestVMModel("test-vm", testVMImage, false)
	plan.SizeId = types.StringValue("sku-2")
	live := newVMResponse("vm-1", "test-vm")
	live.Data.Configuration.SkuId = "sku-2"
	live.Data.Status = "Resizing"
	live.Data.HeldBy = &client.HeldBy{JobID: "job-9"}

	if diags := UpdateSizeIfChanged(gpcnClient, context.Background(), "vm-1", state, plan, live); diags.HasError() {
		t.Fatalf("UpdateSizeIfChanged = %v, want no error", diags)
	}
	if want := []string{"read", "poll job-9", "read"}; !slices.Equal(events(), want) {
		t.Errorf("events = %q, want %q", events(), want)
	}
}

func TestStopVirtualMachineWaitsOutBusyHolder(t *testing.T) {
	useFastVMStatusPollInterval(t)
	gpcnClient, recorded := setupBusyOnce(t, http.MethodPost, BASE_URL_V1+"vm-1/stop", acceptSync, func(w http.ResponseWriter, _ *http.Request) {
		testutil.WriteJSONResponse(w, map[string]any{"success": true, "data": map[string]any{"id": "vm-1", "status": "Shutoff"}})
	})

	if err := StopVirtualMachine(gpcnClient, context.Background(), "vm-1"); err != nil {
		t.Fatalf("StopVirtualMachine = %v, want nil", err)
	}
	recorded.check(t, "", "send", "poll holder-job", "send", "GET "+BASE_URL_V1+"vm-1")
}

func TestStartVirtualMachineWaitsOutBusyHolder(t *testing.T) {
	useFastVMStatusPollInterval(t)
	gpcnClient, recorded := setupBusyOnce(t, http.MethodPost, BASE_URL_V1+"vm-1/start", acceptSync, func(w http.ResponseWriter, _ *http.Request) {
		testutil.WriteJSONResponse(w, map[string]any{"success": true, "data": map[string]any{"id": "vm-1", "status": "Running"}})
	})

	if err := StartVirtualMachine(gpcnClient, context.Background(), "vm-1"); err != nil {
		t.Fatalf("StartVirtualMachine = %v, want nil", err)
	}
	recorded.check(t, "", "send", "poll holder-job", "send", "GET "+BASE_URL_V1+"vm-1")
}
