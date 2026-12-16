package cluster

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func keyIdentifierTestState(t *testing.T, r *ClusterResource, values map[string]any) tfsdk.State {
	t.Helper()
	ctx := context.Background()
	var schema resource.SchemaResponse
	r.Schema(ctx, resource.SchemaRequest{}, &schema)
	objectType, ok := schema.Schema.Type().TerraformType(ctx).(tftypes.Object)
	require.True(t, ok, "expected object schema")
	raw := make(map[string]tftypes.Value, len(objectType.AttributeTypes))
	for name, attrType := range objectType.AttributeTypes {
		raw[name] = tftypes.NewValue(attrType, nil)
	}
	for name, value := range values {
		attrType, ok := objectType.AttributeTypes[name]
		require.True(t, ok, "missing schema attribute %q", name)
		raw[name] = tftypes.NewValue(attrType, value)
	}
	return tfsdk.State{Schema: schema.Schema, Raw: tftypes.NewValue(objectType, raw)}
}

func TestClusterKeyIdentifierSchemaAndUpgrade(t *testing.T) {
	ctx := context.Background()
	r := &ClusterResource{}
	var schema resource.SchemaResponse
	r.Schema(ctx, resource.SchemaRequest{}, &schema)
	require.EqualValues(t, 1, schema.Schema.Version)
	for _, name := range []string{"key_identifier", "aws_cse_key_arn"} {
		attribute, ok := schema.Schema.Attributes[name]
		require.True(t, ok, "missing attribute %s", name)
		assert.True(t, attribute.IsOptional(), "%s must be Optional", name)
		assert.True(t, attribute.IsComputed(), "%s must be Computed", name)
	}
	upgradeResource, ok := any(r).(resource.ResourceWithUpgradeState)
	require.True(t, ok, "cluster must upgrade schema-zero state")
	upgrade, ok := upgradeResource.UpgradeState(ctx)[0]
	require.True(t, ok, "missing schema-zero state upgrader")
	for _, tc := range []struct {
		name string
		key  any
	}{
		{"encrypted", "arn:aws:kms:us-east-2:123456789012:key/test"},
		{"not encrypted", nil},
		{"legacy empty string", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			previous := map[string]any{}
			for name := range schema.Schema.Attributes {
				if name != "key_identifier" {
					previous[name] = nil
				}
			}
			previous["id"] = "in01-existing"
			previous["cluster_name"] = "keep-cluster"
			previous["project_id"] = "project-existing"
			previous["region_id"] = "aws-us-east-2"
			previous["cu_size"] = 8
			previous["password"] = "keep-sensitive-state"
			previous["labels"] = map[string]string{"team": "keep-team"}
			previous["bucket_info"] = map[string]string{"bucket_name": "keep-bucket", "prefix": "keep-prefix"}
			previous["aws_cse_key_arn"] = tc.key
			encoded, err := json.Marshal(previous)
			require.NoError(t, err)
			resp := resource.UpgradeStateResponse{State: tfsdk.State{Schema: schema.Schema}}
			upgrade.StateUpgrader(ctx, resource.UpgradeStateRequest{RawState: &tfprotov6.RawState{JSON: encoded}}, &resp)
			require.False(t, resp.Diagnostics.HasError(), "upgrade: %v", resp.Diagnostics)
			previous["key_identifier"] = tc.key
			expectedJSON, err := json.Marshal(previous)
			require.NoError(t, err)
			expectedRaw := tfprotov6.RawState{JSON: expectedJSON}
			expectedValue, err := expectedRaw.Unmarshal(schema.Schema.Type().TerraformType(ctx))
			require.NoError(t, err)
			upgradedValue := resp.State.Raw
			if resp.DynamicValue != nil {
				upgradedValue, err = resp.DynamicValue.Unmarshal(schema.Schema.Type().TerraformType(ctx))
				require.NoError(t, err)
			}
			assert.True(t, expectedValue.Equal(upgradedValue), "upgrade must preserve all existing state and copy the legacy key to key_identifier:\nwant %s\ngot %s", expectedValue, upgradedValue)
		})
	}
}

// An uninitialized store makes every remote operation panic. The
// resource must reject the key change before any write, even when CU also changes.
func TestClusterUpdateRejectsKeyChangeBeforeStoreOperations(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct{ name, key, legacy, diagnostic string }{
		{"change", "new-key", "new-key", "Cannot change cluster encryption key"},
		{"clear", "", "", "Cannot change cluster encryption key"},
		{"conflicting aliases", "new-key", "old-key", "Conflicting cluster encryption keys"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := &ClusterResource{}
			state := keyIdentifierTestState(t, r, map[string]any{
				"id": "in01-existing", "plan": "Enterprise", "cu_size": int64(1),
				"key_identifier": "old-key", "aws_cse_key_arn": "old-key",
			})
			planned := keyIdentifierTestState(t, r, map[string]any{
				"id": "in01-existing", "plan": "Enterprise", "cu_size": int64(2),
				"key_identifier": tc.key, "aws_cse_key_arn": tc.legacy,
			})
			resp := resource.UpdateResponse{State: state}
			r.Update(ctx, resource.UpdateRequest{State: state, Plan: tfsdk.Plan(planned)}, &resp)
			require.True(t, resp.Diagnostics.HasError(), "immutable or conflicting key change was accepted")
			assert.Contains(t, fmt.Sprint(resp.Diagnostics), tc.diagnostic)
		})
	}
}

func TestClusterReadKeepsOrRefreshesKeyIdentifier(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name, prior, api, want string
	}{
		{"API omission retains known key", "known-key", "", "known-key"},
		{"API key backfills imported state", "", "remote-key", "remote-key"},
		{"API omission cannot infer encryption", "", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := &ClusterResource{}
			values := map[string]any{"id": "in01-existing"}
			if tc.prior != "" {
				values["key_identifier"] = tc.prior
				values["aws_cse_key_arn"] = tc.prior
			}
			state := keyIdentifierTestState(t, r, values)
			apiValues := map[string]any{"id": "in01-existing"}
			if tc.api != "" {
				apiValues["key_identifier"] = tc.api
				apiValues["aws_cse_key_arn"] = tc.api
			}
			apiState := keyIdentifierTestState(t, r, apiValues)
			var apiModel ClusterResourceModel
			require.False(t, apiState.Get(ctx, &apiModel).HasError())
			r.store = keyIdentifierReadStore{cluster: &apiModel}
			resp := resource.ReadResponse{State: state}
			r.Read(ctx, resource.ReadRequest{State: state}, &resp)
			require.False(t, resp.Diagnostics.HasError(), "read: %v", resp.Diagnostics)
			for _, attribute := range []string{"key_identifier", "aws_cse_key_arn"} {
				var value types.String
				require.False(t, resp.State.GetAttribute(ctx, path.Root(attribute), &value).HasError())
				assert.Equal(t, tc.want, value.ValueString(), attribute)
				if tc.want == "" {
					assert.True(t, value.IsNull(), "%s must be null when absent", attribute)
				}
			}
		})
	}
}

type keyIdentifierReadStore struct {
	ClusterStore
	cluster *ClusterResourceModel
}

func (s keyIdentifierReadStore) Get(context.Context, string) (*ClusterResourceModel, error) {
	return s.cluster, nil
}

func (s keyIdentifierReadStore) GetLabels(context.Context, string) (types.Map, error) {
	return types.MapNull(types.StringType), nil
}
