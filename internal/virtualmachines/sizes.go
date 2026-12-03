package virtualmachines

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"

	"terraform-provider-gpcn/internal/client"

	"github.com/hashicorp/terraform-plugin-log/tflog"
)

// CarriesSize reports whether the machine shows the SKU and no job holds it. During
// a resize, a read shows the target SKU before the resize runs. It shows the old SKU
// again when the resize fails.
func CarriesSize(live *ReadVirtualMachinesResponse, skuId string) bool {
	return client.ActiveJobID(live.Data.HeldBy) == nil && live.Data.Configuration.SkuId == skuId
}

// resizeWait returns the start and the deadline of a resize wait. It counts them
// the way client.SendWaitingForHolder does.
func resizeWait(gpcnClient *client.GpcnClient) (time.Time, time.Time) {
	start := time.Now()
	timeout := client.DefaultPollingConfig().Timeout
	if config := gpcnClient.Config(); config != nil && config.PollingTimeout > 0 {
		timeout = config.PollingTimeout
	}
	return start, start.Add(timeout)
}

// readWithoutHolder reads the machine until the read names no holder. It waits for
// each holder the read names.
func readWithoutHolder(gpcnClient *client.GpcnClient, ctx context.Context, virtualMachineId string, start, deadline time.Time) (*ReadVirtualMachinesResponse, error) {
	for {
		live, err := GetVirtualMachine(gpcnClient, ctx, virtualMachineId)
		if err != nil {
			return nil, err
		}
		holder := client.ActiveJobID(live.Data.HeldBy)
		if holder == nil {
			return live, nil
		}
		outcome, err := client.AwaitHolder(gpcnClient, ctx, *holder, start, deadline)
		if err != nil {
			return nil, err
		}
		select {
		case <-ctx.Done():
			return nil, client.BusyWaitEnded(ctx.Err())
		case <-time.After(BusyRetryInterval):
		}
		if !time.Now().Before(deadline) {
			return nil, client.HolderDeadline(outcome, *holder, start)
		}
	}
}

// UpdateVirtualMachineSize resizes the VM to the given SKU ID.
func UpdateVirtualMachineSize(gpcnClient *client.GpcnClient, ctx context.Context, virtualMachineId string, skuId string) error {
	tflog.Info(ctx, fmt.Sprintf(LogStartingUpdateVMSizeWithID, virtualMachineId))

	updateVMRequestBody := map[string]any{
		"skuId": skuId,
	}

	jsonUpdateVMRequestBody, err := json.Marshal(updateVMRequestBody)
	if err != nil {
		return err
	}
	// The holder can have made this resize, so each send reads the machine again.
	start, deadline := resizeWait(gpcnClient)
	response, err := client.SendWaitingForHolder(gpcnClient, ctx, BusyRetryInterval, func() (*http.Response, error) {
		live, err := readWithoutHolder(gpcnClient, ctx, virtualMachineId, start, deadline)
		if err != nil {
			return nil, err
		}
		if live.Data.Configuration.SkuId == skuId {
			return nil, nil
		}

		request, err := http.NewRequestWithContext(ctx, "PUT", BASE_URL_V1+virtualMachineId+"/size", bytes.NewBuffer(jsonUpdateVMRequestBody))
		if err != nil {
			return nil, err
		}
		return gpcnClient.DoWithRetry(request)
	})
	if err != nil {
		return err
	}
	if response == nil {
		tflog.Info(ctx, LogVirtualMachineAlreadyCarriesTheSize)
		return nil
	}
	defer response.Body.Close()

	body, err := io.ReadAll(response.Body)
	if err != nil {
		return err
	}

	var updateVirtualMachineSizeResponse client.JobStatusSingularResponse
	err = json.Unmarshal(body, &updateVirtualMachineSizeResponse)
	if err != nil {
		return err
	}

	_, err = client.PerformLongPolling(gpcnClient, ctx, "Update Virtual Machine Size", updateVirtualMachineSizeResponse.Data.JobID)
	if err != nil {
		return err
	}

	tflog.Info(ctx, LogSuccessfullyUpdatedVMSize)
	return nil
}
