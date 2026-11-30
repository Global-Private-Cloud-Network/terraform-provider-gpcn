package gpu

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

type ResourceModel struct {
	ID           types.String `tfsdk:"id"`
	Name         types.String `tfsdk:"name"`
	DatacenterId types.String `tfsdk:"datacenter_id"`
	SeriesName   types.String `tfsdk:"series_name"`
	SeriesCode   types.String `tfsdk:"series_code"`
	SkuCode      types.String `tfsdk:"sku_code"`
	GPUCount     types.Int64  `tfsdk:"gpu_count"`
	ImageName    types.String `tfsdk:"image_name"`
	InitialAuth  types.Object `tfsdk:"initial_auth"`
	CreatedTime  types.String `tfsdk:"created_time"`
	LastUpdated  types.String `tfsdk:"last_updated"`
	Location     types.Map    `tfsdk:"location"`

	ResourceGroupId types.String `tfsdk:"resource_group_id"`
}

type ResourceModelInitialAuth struct {
	SshKeyId types.String `tfsdk:"ssh_key_id"`
}

func (o ResourceModelInitialAuth) AttrTypes() map[string]attr.Type {
	return map[string]attr.Type{
		"ssh_key_id": types.StringType,
	}
}

// ModelFromPlanWithID returns the planned model with the GPU ID, for a create
// that failed after the row existed. State cannot hold an unknown, so every
// computed attribute the plan left unknown becomes null. The next refresh fills
// them.
func ModelFromPlanWithID(plan ResourceModel, id string) ResourceModel {
	plan.ID = types.StringValue(id)
	if plan.SeriesName.IsUnknown() {
		plan.SeriesName = types.StringNull()
	}
	if plan.SeriesCode.IsUnknown() {
		plan.SeriesCode = types.StringNull()
	}
	if plan.SkuCode.IsUnknown() {
		plan.SkuCode = types.StringNull()
	}
	if plan.CreatedTime.IsUnknown() {
		plan.CreatedTime = types.StringNull()
	}
	if plan.LastUpdated.IsUnknown() {
		plan.LastUpdated = types.StringNull()
	}
	if plan.Location.IsUnknown() {
		plan.Location = types.MapNull(types.StringType)
	}
	if plan.ResourceGroupId.IsUnknown() {
		plan.ResourceGroupId = types.StringNull()
	}
	return plan
}

// Update the plan or state with new values from the GET response
func MapGPUResponseToModel(ctx context.Context, response *readGPUResponse, model ResourceModel) (ResourceModel, diag.Diagnostics) {
	model.ID = types.StringValue(response.Data.ID)

	// Construct time entries
	createdTime, err := time.Parse(time.RFC3339, response.Data.CreatedAt)
	if err != nil {
		model.CreatedTime = types.StringValue("unknown")
	} else {
		model.CreatedTime = types.StringValue(createdTime.Format(time.RFC850))
	}
	updatedTime, err := time.Parse(time.RFC3339, response.Data.UpdatedAt)
	if err != nil {
		model.LastUpdated = types.StringValue("unknown")
	} else {
		model.LastUpdated = types.StringValue(updatedTime.Format(time.RFC850))
	}

	// An empty id comes from a backend that predates resource groups.
	model.ResourceGroupId = types.StringNull()
	if response.Data.ResourceGroupId != "" {
		model.ResourceGroupId = types.StringValue(response.Data.ResourceGroupId)
	}

	// Construct the location object
	var diags diag.Diagnostics
	model.Location, diags = types.MapValueFrom(ctx, types.StringType, map[string]string{
		"country":    response.Data.Datacenter.Country,
		"region":     response.Data.Datacenter.Region,
		"datacenter": response.Data.Datacenter.Name,
	})
	if diags.HasError() {
		model.Location = types.MapNull(types.StringType)
	}

	// If model doesn't already have these populated, set them
	return setModelValuesNotPresent(ctx, response, model)
}

func setModelValuesNotPresent(ctx context.Context, response *readGPUResponse, model ResourceModel) (ResourceModel, diag.Diagnostics) {
	var diags diag.Diagnostics
	if model.DatacenterId.IsNull() {
		model.DatacenterId = types.StringValue(response.Data.Datacenter.ID)
	}
	if model.Name.IsNull() {
		model.Name = types.StringValue(response.Data.Name)
	}
	if model.SeriesName.IsNull() || model.SeriesName.ValueString() == "" {
		model.SeriesName = types.StringValue(response.Data.Configuration.Name)
	}
	if model.SeriesCode.IsNull() || model.SeriesCode.ValueString() == "" {
		model.SeriesCode = types.StringValue(response.Data.Configuration.Code)
	}
	if model.SkuCode.IsNull() || model.SkuCode.ValueString() == "" {
		model.SkuCode = types.StringValue(response.Data.Configuration.SkuCode)
	}
	if model.GPUCount.IsNull() {
		model.GPUCount = types.Int64Value(response.Data.Configuration.GPUCount)
	}

	// A value that differs from the image of the create plans a replacement, so
	// the fill never guesses.
	if model.ImageName.ValueString() == "" {
		model.ImageName = types.StringNull()
		diags.Append(importedImageName(response, &model)...)
	}

	// initial_auth changes the state only, so the API value must not win.
	if model.InitialAuth.IsNull() && response.Data.SshKeyId != "" {
		authObj, authDiags := types.ObjectValueFrom(ctx, ResourceModelInitialAuth{}.AttrTypes(), ResourceModelInitialAuth{
			SshKeyId: types.StringValue(response.Data.SshKeyId),
		})
		if !authDiags.HasError() {
			model.InitialAuth = authObj
		}
	}
	return model, diags
}

func importedImageName(response *readGPUResponse, model *ResourceModel) diag.Diagnostics {
	var diags diag.Diagnostics
	reported := response.Data.ImageName
	if reported == "" {
		diags.AddError(ErrSummaryCannotImportImage, fmt.Sprintf(ErrDetailImageNameNotReported, response.Data.ID))
		return diags
	}
	imageName := strings.ToLower(reported)
	if !slices.Contains(GPUImageNames, imageName) {
		diags.AddWarning(WarnSummaryImageNameNotAccepted, fmt.Sprintf(WarnDetailImageNameNotAccepted, response.Data.ID, reported, strings.Join(GPUImageNames, ", ")))
		model.ImageName = types.StringValue(reported)
		return diags
	}
	model.ImageName = types.StringValue(imageName)
	return diags
}

// An older import stored the display name of the image, which no configuration can hold.
// Create and Update must keep the planned value, so only Read calls this.
func RefreshImageNameFromResponse(response *readGPUResponse, model ResourceModel) ResourceModel {
	stored := model.ImageName.ValueString()
	if stored == "" || slices.Contains(GPUImageNames, stored) {
		return model
	}
	reported := strings.ToLower(response.Data.ImageName)
	if slices.Contains(GPUImageNames, reported) {
		model.ImageName = types.StringValue(reported)
	}
	return model
}

// Only the name can change out of band and reconcile in place. A refresh of any other
// attribute risks a false diff that replaces the GPU.
// setModelValuesNotPresent still fills those attributes when the state leaves them unset.
// An empty name is an omission, not a rename.
func RefreshGPUModelFromResponse(response *readGPUResponse, model ResourceModel) ResourceModel {
	if response.Data.Name != "" {
		model.Name = types.StringValue(response.Data.Name)
	}
	return model
}
