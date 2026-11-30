package virtualmachines

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"terraform-provider-gpcn/internal/client"

	"github.com/hashicorp/terraform-plugin-log/tflog"
)

// carriesSize reports whether the machine has the SKU and no resize runs. A resize
// writes the new SKU early and writes the old one back when it fails.
func carriesSize(live *ReadVirtualMachinesResponse, skuId string) bool {
	return live.Data.Configuration.SkuId == skuId &&
		!strings.EqualFold(live.Data.Status, VMStatusResizing.String())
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
	response, err := client.SendWaitingForHolder(gpcnClient, ctx, BusyRetryInterval, func() (*http.Response, error) {
		live, err := GetVirtualMachine(gpcnClient, ctx, virtualMachineId)
		if err != nil {
			return nil, err
		}
		if carriesSize(live, skuId) {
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
