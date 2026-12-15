package cluster

import (
	"context"
	"fmt"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/types"

	zilliz "github.com/zilliztech/terraform-provider-zillizcloud/client"
	"github.com/zilliztech/terraform-provider-zillizcloud/internal/util/conv"
)

type ClusterStore interface {
	Get(ctx context.Context, clusterId string) (*ClusterResourceModel, error)
	GetLabels(ctx context.Context, clusterId string) (types.Map, error)
	Create(ctx context.Context, cluster *ClusterResourceModel) (*ClusterResourceModel, error)
	Delete(ctx context.Context, clusterId string) error
	UpgradeCuSize(ctx context.Context, clusterId string, cuSize int) error
	ModifyReplica(ctx context.Context, clusterId string, replica int) error
	SuspendCluster(ctx context.Context, clusterId string) error
	ResumeCluster(ctx context.Context, clusterId string) error
	UpdatePublicAddressEnabled(ctx context.Context, clusterId string, enabled bool) error
	UpdateLabels(ctx context.Context, clusterId string, labels map[string]string) error
	ModifyClusterProperties(ctx context.Context, clusterId string, clusterName string) error
	UpsertSecurityGroups(ctx context.Context, clusterId string, securityGroupIds []string) error
	GetSecurityGroups(ctx context.Context, clusterId string) ([]string, error)
	ModifyAutoscaling(ctx context.Context, clusterId string, params *zilliz.ModifyAutoscalingCombinedParams) error
}

var _ ClusterStore = (*ClusterStoreImpl)(nil)

type ClusterStoreImpl struct {
	client *zilliz.Client
}

func (c *ClusterStoreImpl) Get(ctx context.Context, clusterId string) (*ClusterResourceModel, error) {
	cluster, err := c.client.DescribeCluster(clusterId)
	if err != nil {
		return nil, err
	}

	// Parse CU autoscaling
	var cuDynamic *DynamicScaling
	if cluster.Autoscaling.CU != nil && cluster.Autoscaling.CU.Min != nil && cluster.Autoscaling.CU.Max != nil {
		cuDynamic = &DynamicScaling{
			Min: types.Int64Value(int64(*cluster.Autoscaling.CU.Min)),
			Max: types.Int64Value(int64(*cluster.Autoscaling.CU.Max)),
		}
	}
	var cuSchedules []ScheduleScaling
	if cluster.Autoscaling.CU != nil && len(cluster.Autoscaling.CU.Schedules) > 0 {
		cuSchedules = make([]ScheduleScaling, len(cluster.Autoscaling.CU.Schedules))
		for i, s := range cluster.Autoscaling.CU.Schedules {
			cuSchedules[i] = ScheduleScaling{
				Timezone: types.StringValue(s.Timezone),
				Cron:     types.StringValue(s.Cron),
				Target:   types.Int64Value(int64(s.Target)),
			}
		}
	}
	var cuSettings *CuSettings
	if cuDynamic != nil || len(cuSchedules) > 0 {
		cuSettings = &CuSettings{
			DynamicScaling:  cuDynamic,
			ScheduleScaling: cuSchedules,
		}
	}

	// Parse Replica autoscaling
	var replicaDynamic *DynamicScaling
	if cluster.Autoscaling.Replica != nil && cluster.Autoscaling.Replica.Min != nil && cluster.Autoscaling.Replica.Max != nil {
		replicaDynamic = &DynamicScaling{
			Min: types.Int64Value(int64(*cluster.Autoscaling.Replica.Min)),
			Max: types.Int64Value(int64(*cluster.Autoscaling.Replica.Max)),
		}
	}
	var replicaSchedules []ScheduleScaling
	if cluster.Autoscaling.Replica != nil && len(cluster.Autoscaling.Replica.Schedules) > 0 {
		replicaSchedules = make([]ScheduleScaling, len(cluster.Autoscaling.Replica.Schedules))
		for i, s := range cluster.Autoscaling.Replica.Schedules {
			replicaSchedules[i] = ScheduleScaling{
				Timezone: types.StringValue(s.Timezone),
				Cron:     types.StringValue(s.Cron),
				Target:   types.Int64Value(int64(s.Target)),
			}
		}
	}
	var replicaSettings *ReplicaSettings
	if replicaDynamic != nil || len(replicaSchedules) > 0 {
		replicaSettings = &ReplicaSettings{
			DynamicScaling:  replicaDynamic,
			ScheduleScaling: replicaSchedules,
		}
	}

	return &ClusterResourceModel{
		ClusterId:     types.StringValue(cluster.ClusterId),
		MilvusVersion: types.StringPointerValue(cluster.MilvusVersion),
		Plan:          types.StringValue(cluster.Plan),
		ClusterName:   types.StringValue(cluster.ClusterName),
		CuSize:        types.Int64Value(cluster.CuSize),
		CuType:        types.StringValue(cluster.CuType),
		ProjectId:     types.StringValue(cluster.ProjectId),
		// state fixed by input
		// Username:           types.StringValue(cluster.Username),
		// Password:           types.StringValue(cluster.Password),
		// Prompt:             types.StringValue(cluster.Prompt),
		CreateTime:  types.StringValue(cluster.CreateTime),
		Labels:      types.MapUnknown(types.StringType), // read by GetLabels api
		Description: types.StringValue(cluster.Description),
		RegionId:    types.StringValue(cluster.RegionId),
		Status: types.StringValue(
			func() string {
				switch cluster.Status {
				case "STOPPING":
					return "SUSPENDING"
				case "STOPPED":
					return "SUSPENDED"
				default:
					return cluster.Status
				}
			}(),
		),
		ConnectAddress:     types.StringValue(cluster.ConnectAddress),
		PrivateLinkAddress: types.StringValue(cluster.PrivateLinkAddress),
		// The API omits the field when the toggle does not apply (BYOC has no
		// public address) or the deployment predates it. Pass null through as-is:
		// null is Terraform's documented "not applicable" and lets an unconfigured
		// plan adopt the state value with no diff, while any explicitly configured
		// value is rejected against a null state as a misconfiguration.
		PublicAddressEnabled: conv.BoolFromPtr(cluster.PublicAddressEnabled),
		Replica: types.Int64Value(func() int64 {
			if cluster.Replica == 0 {
				return 1
			}
			return cluster.Replica
		}()),
		KeyIdentifier:   types.StringPointerValue(cluster.KeyIdentifier),
		CuSettings:      cuSettings,
		ReplicaSettings: replicaSettings,
	}, nil
}

func (c *ClusterStoreImpl) Create(ctx context.Context, cluster *ClusterResourceModel) (ret *ClusterResourceModel, err error) {
	var response *zilliz.CreateClusterResponse
	ptrInt := func(v int64) *int { i := int(v); return &i }

	regionId := cluster.RegionId.ValueString()
	if cluster.RegionId.IsNull() || cluster.RegionId.ValueString() == "" {
		regionId = c.client.RegionId
	}

	version, err := versionSelection(ctx, cluster.Version)
	if err != nil {
		return nil, err
	}
	if version != nil && strings.TrimSpace(regionId) == "" {
		return nil, fmt.Errorf("region_id is required when selecting a Milvus version")
	}

	// Convert terraform map to Go map for labels
	labels := make(map[string]string)
	if !cluster.Labels.IsNull() && !cluster.Labels.IsUnknown() {
		elements := cluster.Labels.Elements()
		for k, v := range elements {
			if strValue, ok := v.(types.String); ok {
				labels[k] = strValue.ValueString()
			}
		}
	}
	zillizPlan := cluster.Plan.ValueString()
	if version != nil && (zillizPlan == FreePlan || zillizPlan == ServerlessPlan) {
		return nil, fmt.Errorf("version selection is only available for Dedicated clusters")
	}
	switch zillizPlan {
	case FreePlan:
		response, err = c.client.CreateFreeCluster(zilliz.CreateServerlessClusterParams{
			RegionId:    regionId,
			ClusterName: cluster.ClusterName.ValueString(),
			ProjectId:   cluster.ProjectId.ValueString(),
		})
	case ServerlessPlan:
		response, err = c.client.CreateServerlessCluster(zilliz.CreateServerlessClusterParams{
			RegionId:    regionId,
			ClusterName: cluster.ClusterName.ValueString(),
			ProjectId:   cluster.ProjectId.ValueString(),
		})
	default:

		// only for the byoc case
		var bucketInfo *zilliz.BucketInfo
		if cluster.BucketInfo != nil {
			bucketInfo = &zilliz.BucketInfo{
				BucketName: cluster.BucketInfo.BucketName.ValueString(),
				Prefix:     cluster.BucketInfo.Prefix.ValueStringPointer(),
			}
		}

		// Dedicated clusters use the same key identifier on AWS, GCP and Azure.
		var keyIdentifier *string
		key := cluster.keyIdentifier()
		if key.IsUnknown() {
			return nil, fmt.Errorf("cluster key_identifier must be known before creation")
		}
		if !key.IsNull() && key.ValueString() != "" {
			keyIdentifier = conv.StringPtr(key.ValueString())
		}

		params := zilliz.CreateClusterParams{
			RegionId: regionId,
			Plan: func() *string {
				if cluster.Plan.IsNull() || cluster.Plan.IsUnknown() {
					return nil
				}
				return conv.StringPtr(cluster.Plan.ValueString())
			}(),
			ClusterName:   cluster.ClusterName.ValueString(),
			CUType:        cluster.CuType.ValueString(),
			ProjectId:     cluster.ProjectId.ValueString(),
			Labels:        labels,
			BucketInfo:    bucketInfo,
			KeyIdentifier: keyIdentifier,
			Version:       version,
		}
		if cluster.CuSettings != nil && !cluster.CuSettings.IsDynamicScalingNull() {
			params.Autoscaling = &zilliz.AutoscalingConfig{
				CU: &zilliz.AutoscalingPolicy{
					Min: ptrInt(cluster.CuSettings.DynamicScaling.Min.ValueInt64()),
					Max: ptrInt(cluster.CuSettings.DynamicScaling.Max.ValueInt64()),
				},
			}
		} else {
			if cluster.CuSize.IsNull() || cluster.CuSize.IsUnknown() {
				params.CUSize = ptrInt(1)
			} else {
				params.CUSize = ptrInt(cluster.CuSize.ValueInt64())
			}
		}
		if !cluster.Replica.IsNull() && !cluster.Replica.IsUnknown() {
			params.Replica = ptrInt(cluster.Replica.ValueInt64())
		}

		// dedicated:
		response, err = c.client.CreateDedicatedCluster(params)
	}

	if err != nil {
		return nil, err
	}

	ret = &ClusterResourceModel{
		ClusterId: types.StringValue(response.ClusterId),
		Username:  types.StringValue(response.Username),
		Password:  types.StringValue(response.Password),
		Prompt:    types.StringValue(response.Prompt),
	}
	return ret, nil
}

func (c *ClusterStoreImpl) Delete(ctx context.Context, clusterId string) error {
	_, err := c.client.DropCluster(clusterId)
	return err
}

func (c *ClusterStoreImpl) UpgradeCuSize(ctx context.Context, clusterId string, cuSize int) error {
	_, err := c.client.ModifyCluster(clusterId, &zilliz.ModifyClusterParams{
		CuSize: cuSize,
	})
	return err
}

func (c *ClusterStoreImpl) ModifyReplica(ctx context.Context, clusterId string, replica int) error {
	_, err := c.client.ModifyReplica(clusterId, &zilliz.ModifyReplicaParams{
		Replica: replica,
	})
	return err
}

func (c *ClusterStoreImpl) SuspendCluster(ctx context.Context, clusterId string) error {
	_, err := c.client.SuspendCluster(clusterId)
	return err
}

func (c *ClusterStoreImpl) ResumeCluster(ctx context.Context, clusterId string) error {
	_, err := c.client.ResumeCluster(clusterId)
	return err
}

func (c *ClusterStoreImpl) UpdatePublicAddressEnabled(ctx context.Context, clusterId string, enabled bool) error {
	_, err := c.client.UpdatePublicAddressEnabled(clusterId, enabled)
	return err
}

func (c *ClusterStoreImpl) UpdateLabels(ctx context.Context, clusterId string, labels map[string]string) error {
	_, err := c.client.UpdateLabels(clusterId, &zilliz.UpdateLabelsParams{
		Labels: labels,
	})
	return err
}

func (c *ClusterStoreImpl) GetLabels(ctx context.Context, clusterId string) (types.Map, error) {
	labels, err := c.client.GetLabels(clusterId)
	if err != nil {
		return types.MapValueMust(types.StringType, map[string]attr.Value{}), err
	}
	return convertLabelsToTypesMap(labels), nil
}

func (c *ClusterStoreImpl) ModifyClusterProperties(ctx context.Context, clusterId string, clusterName string) error {
	_, err := c.client.ModifyClusterProperties(clusterId, &zilliz.ModifyPropertiesParams{
		ClusterName: clusterName,
	})
	return err
}

func (c *ClusterStoreImpl) UpsertSecurityGroups(ctx context.Context, clusterId string, securityGroupIds []string) error {
	_, err := c.client.UpsertSecurityGroups(clusterId, &zilliz.UpsertSecurityGroupsParams{
		Ids: securityGroupIds,
	})
	return err
}

func (c *ClusterStoreImpl) GetSecurityGroups(ctx context.Context, clusterId string) ([]string, error) {
	return c.client.GetSecurityGroups(clusterId)
}

func (c *ClusterStoreImpl) ModifyAutoscaling(ctx context.Context, clusterId string, params *zilliz.ModifyAutoscalingCombinedParams) error {
	_, err := c.client.ModifyAutoscalingCombined(clusterId, params)
	return err
}

// convertLabelsToTypesMap converts a map[string]string into a Terraform types.Map of strings.
// Returns an empty map value when the input is nil or empty.
func convertLabelsToTypesMap(src map[string]string) types.Map {
	if len(src) == 0 {
		return types.MapValueMust(types.StringType, map[string]attr.Value{})
	}
	values := make(map[string]attr.Value, len(src))
	for k, v := range src {
		values[k] = types.StringValue(v)
	}
	ret, _ := types.MapValue(types.StringType, values)
	return ret
}

// convertStringSliceToTypesSet converts a []string into a Terraform types.Set of strings.
// Returns an empty set value when the input is nil or empty.
func convertStringSliceToTypesSet(src []string) types.Set {
	if len(src) == 0 {
		return types.SetValueMust(types.StringType, []attr.Value{})
	}
	values := make([]attr.Value, len(src))
	for i, v := range src {
		values[i] = types.StringValue(v)
	}
	ret, _ := types.SetValue(types.StringType, values)
	return ret
}
