package cluster

import (
	"context"
	"encoding/json"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
)

func (c *ClusterResourceModel) keyIdentifier() types.String {
	if !c.KeyIdentifier.IsNull() && !c.KeyIdentifier.IsUnknown() {
		return c.KeyIdentifier
	}
	if !c.AwsCseKeyArn.IsNull() && !c.AwsCseKeyArn.IsUnknown() {
		return c.AwsCseKeyArn
	}
	if c.KeyIdentifier.IsUnknown() || c.AwsCseKeyArn.IsUnknown() {
		return types.StringUnknown()
	}
	return types.StringNull()
}

func (c *ClusterResourceModel) syncKeyIdentifier(remote *ClusterResourceModel) {
	key := remote.keyIdentifier()
	// Older cluster APIs omit keyIdentifier. That is not evidence that encryption
	// was disabled; retain the key already recorded by creation or state upgrade.
	if key.IsNull() {
		key = c.keyIdentifier()
	}
	c.KeyIdentifier = key
	c.AwsCseKeyArn = key
}

func clusterKeyConfigPath(config ClusterResourceModel) path.Path {
	if !config.KeyIdentifier.IsNull() {
		return path.Root("key_identifier")
	}
	return path.Root("aws_cse_key_arn")
}

func validateClusterKeyIdentifiers(config ClusterResourceModel) diag.Diagnostics {
	var diags diag.Diagnostics
	canonical, legacy := config.KeyIdentifier, config.AwsCseKeyArn
	if !canonical.IsNull() && !canonical.IsUnknown() && !legacy.IsNull() && !legacy.IsUnknown() && !canonical.Equal(legacy) {
		diags.AddAttributeError(path.Root("key_identifier"), "Conflicting cluster encryption keys", "key_identifier and aws_cse_key_arn are aliases and must contain the same key when both are configured.")
	}
	key := config.keyIdentifier()
	if key.ValueString() != "" && (config.Plan.ValueString() == FreePlan || config.Plan.ValueString() == ServerlessPlan) {
		diags.AddAttributeError(clusterKeyConfigPath(config), "Encryption key requires a Dedicated cluster", "Free and Serverless create APIs do not accept an encryption key. Choose a Dedicated plan or omit the key.")
	}
	return diags
}

func (r *ClusterResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var config ClusterResourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(validateClusterKeyIdentifiers(config)...)
}

func (r *ClusterResource) UpgradeState(_ context.Context) map[int64]resource.StateUpgrader {
	return map[int64]resource.StateUpgrader{
		0: {StateUpgrader: func(_ context.Context, req resource.UpgradeStateRequest, resp *resource.UpgradeStateResponse) {
			var state map[string]json.RawMessage
			if req.RawState == nil {
				resp.Diagnostics.AddError("Cannot upgrade cluster state", "The prior cluster state is missing.")
				return
			}
			if err := json.Unmarshal(req.RawState.JSON, &state); err != nil || state == nil {
				resp.Diagnostics.AddError("Cannot upgrade cluster state", "The prior cluster state must be a JSON object.")
				return
			}
			key, exists := state["aws_cse_key_arn"]
			if !exists {
				key = json.RawMessage("null")
				state["aws_cse_key_arn"] = key
			}
			state["key_identifier"] = key
			encoded, err := json.Marshal(state)
			if err != nil {
				resp.Diagnostics.AddError("Cannot upgrade cluster state", err.Error())
				return
			}
			resp.DynamicValue = &tfprotov6.DynamicValue{JSON: encoded}
		}},
	}
}
