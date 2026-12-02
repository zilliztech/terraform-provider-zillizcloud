package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"
	zilliz "github.com/zilliztech/terraform-provider-zillizcloud/client"
)

var _ resource.ResourceWithModifyPlan = &ServiceAccountResource{}

const serviceAccountPendingSyncKey = "service_account_pending_sync"

type serviceAccountSyncError struct {
	err       error
	operation string
	projectID string
}

func (e *serviceAccountSyncError) Error() string { return e.err.Error() }
func (e *serviceAccountSyncError) Unwrap() error { return e.err }

type serviceAccountPendingSync struct {
	Operation string `json:"operation"`
	ProjectID string `json:"project_id,omitempty"`
}

func (r *ServiceAccountResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() {
		return
	}
	var config, state ServiceAccountResourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	creating := req.State.Raw.IsNull()
	if !creating {
		resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	}
	if resp.Diagnostics.HasError() {
		return
	}
	// Omitted access fields inherit the refreshed grants for the same account.
	// Selecting the other access mode explicitly clears the previous one.
	sameOrgAccount := !creating && state.ProjectScope.IsNull() && config.ProjectScope.IsNull()
	if config.OrgRoleId.IsNull() {
		role := types.StringNull()
		if sameOrgAccount && config.ProjectAssignments.IsNull() {
			role = state.OrgRoleId
		} else if !creating && (config.ProjectScope.IsUnknown() || config.ProjectAssignments.IsUnknown()) {
			role = types.StringUnknown()
		}
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("org_role_id"), role)...)
	}
	if config.ProjectAssignments.IsNull() {
		assignments := types.MapValueMust(serviceAccountRoleSetType, nil)
		if sameOrgAccount && config.OrgRoleId.IsNull() {
			assignments = state.ProjectAssignments
		} else if !creating && (config.ProjectScope.IsUnknown() || config.OrgRoleId.IsUnknown()) {
			assignments = types.MapUnknown(serviceAccountRoleSetType)
		}
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("project_assignments"), assignments)...)
	}
	if config.ProjectRoleIds.IsNull() {
		roles := types.SetValueMust(types.StringType, nil)
		if !creating && config.ProjectScope.IsUnknown() {
			roles = types.SetUnknown(types.StringType)
		} else if !creating && !config.ProjectScope.IsNull() && config.ProjectScope.Equal(state.ProjectScope) {
			roles = state.ProjectRoleIds
		}
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("project_role_ids"), roles)...)
	}
	if creating || (!config.ProjectScope.IsUnknown() && !config.ProjectScope.Equal(state.ProjectScope)) {
		if config.ProjectScope.IsNull() && config.OrgRoleId.IsNull() && config.ProjectAssignments.IsNull() {
			resp.Diagnostics.AddError("Missing or conflicting organization permissions", "Creating an organization account requires exactly one of org_role_id or project_assignments.")
			return
		}
		var status types.String
		resp.Diagnostics.Append(req.Plan.GetAttribute(ctx, path.Root("status"), &status)...)
		if !status.IsUnknown() && status.ValueString() != "active" {
			resp.Diagnostics.AddAttributeError(path.Root("status"), "Invalid initial Service Account status",
				"New Service Accounts must be active. Create the account first, then set status to disable in a subsequent apply.")
			return
		}
	}
	// A pending write remains visible as an in-place update even when the
	// refreshed database fields already match the configuration.
	resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("sync_pending"), types.BoolValue(false))...)
}

func recordServiceAccountSync(ctx context.Context, err error, resp *resource.UpdateResponse) {
	if err == nil && !resp.Diagnostics.HasError() {
		if resp.Private != nil {
			resp.Diagnostics.Append(resp.Private.SetKey(ctx, serviceAccountPendingSyncKey, nil)...)
		}
		return
	}
	var syncErr *serviceAccountSyncError
	if !errors.As(err, &syncErr) {
		return
	}
	pending, marshalErr := json.Marshal(serviceAccountPendingSync{Operation: syncErr.operation, ProjectID: syncErr.projectID})
	if marshalErr != nil {
		resp.Diagnostics.AddError("Failed to record pending Service Account synchronization", marshalErr.Error())
		return
	}
	resp.Diagnostics.Append(resp.Private.SetKey(ctx, serviceAccountPendingSyncKey, pending)...)
	// Preserve the pending flag even if the following GET fails.
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("sync_pending"), types.BoolValue(true))...)
}

func (r *ServiceAccountResource) resumeServiceAccountSync(ctx context.Context, plan, state *ServiceAccountResourceModel, req resource.UpdateRequest, resp *resource.UpdateResponse) error {
	if req.Private == nil {
		return nil
	}
	pending, diagnostics := req.Private.GetKey(ctx, serviceAccountPendingSyncKey)
	resp.Diagnostics.Append(diagnostics...)
	if len(pending) == 0 || resp.Diagnostics.HasError() {
		return nil
	}
	var operation serviceAccountPendingSync
	if err := json.Unmarshal(pending, &operation); err != nil {
		return fmt.Errorf("decode pending Service Account synchronization: %w", err)
	}
	// A requested status change republishes all permissions. Let updateAccount
	// preserve enable-before-edit and disable-after-edit ordering in that case.
	if !plan.Status.Equal(state.Status) {
		return nil
	}
	// Use the current plan, never replay an old grant after the user changes it.
	var err error
	switch operation.Operation {
	case "status":
		status := plan.Status.ValueString()
		_, err = r.client.UpdateServiceAccount(ctx, plan.Id.ValueString(), &zilliz.UpdateServiceAccountRequest{Status: &status})
	case "access":
		err = r.replaceAccountAccess(ctx, plan, &resp.Diagnostics)
	case "project":
		roles, assigned := plan.ProjectAssignments.Elements()[operation.ProjectID]
		if plan.ProjectScope.ValueString() == operation.ProjectID {
			roles, assigned = plan.ProjectRoleIds, true
		}
		if !assigned || !plan.OrgRoleId.IsNull() {
			err = r.replaceAccountAccess(ctx, plan, &resp.Diagnostics)
		} else {
			roleIDs := serviceAccountRoles(ctx, roles, &resp.Diagnostics)
			if !resp.Diagnostics.HasError() {
				_, err = r.client.UpdateServiceAccountProjectRoles(ctx, plan.Id.ValueString(), operation.ProjectID,
					&zilliz.UpdateServiceAccountProjectRolesRequest{ProjectRoleIds: roleIDs})
			}
		}
	default:
		return fmt.Errorf("unknown pending Service Account synchronization operation %q", operation.Operation)
	}
	if err == nil && !resp.Diagnostics.HasError() {
		resp.Diagnostics.Append(resp.Private.SetKey(ctx, serviceAccountPendingSyncKey, nil)...)
	}
	return err
}

func (r *ServiceAccountResource) replaceAccountAccess(ctx context.Context, plan *ServiceAccountResourceModel, diagnostics *diag.Diagnostics) error {
	access := &zilliz.ReplaceServiceAccountAccessRequest{}
	if !plan.OrgRoleId.IsNull() {
		access.OrgRoleId = plan.OrgRoleId.ValueStringPointer()
	} else {
		assignments := serviceAccountAssignments(ctx, plan.ProjectAssignments, diagnostics)
		access.ProjectAssignments = &assignments
	}
	if diagnostics.HasError() {
		return fmt.Errorf("invalid project assignments")
	}
	_, err := r.client.ReplaceServiceAccountAccess(ctx, plan.Id.ValueString(), access)
	if err != nil {
		return &serviceAccountSyncError{err: err, operation: "access"}
	}
	return nil
}
