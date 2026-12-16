package client

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

type ModifyClusterParams struct {
	CuSize int `json:"cuSize"`
}

type ClusterResponse struct {
	ClusterId string `json:"clusterId"`
}

type UpsertSecurityGroupsParams struct {
	Ids []string `json:"ids"`
}

// upsert security groups
func (c *Client) UpsertSecurityGroups(clusterId string, params *UpsertSecurityGroupsParams) (*string, error) {
	var response zillizResponse[ClusterResponse]
	err := c.do("PUT", "clusters/"+clusterId+"/securityGroups", params, &response)
	if err != nil {
		return nil, err
	}
	return &response.Data.ClusterId, nil
}

type GetSecurityGroupsResponse struct {
	Ids []string `json:"ids"`
}

// get security groups
func (c *Client) GetSecurityGroups(clusterId string) ([]string, error) {
	var response zillizResponse[GetSecurityGroupsResponse]
	err := c.do("GET", "clusters/"+clusterId+"/securityGroups", nil, &response)
	if err != nil {
		return nil, err
	}
	return response.Data.Ids, nil
}

// suspend cluster

func (c *Client) SuspendCluster(clusterId string) (*string, error) {
	var response zillizResponse[ClusterResponse]
	err := c.do("POST", "clusters/"+clusterId+"/suspend", nil, &response)
	if err != nil {
		return nil, err
	}
	return &response.Data.ClusterId, err
}

func (c *Client) ResumeCluster(clusterId string) (*string, error) {
	var response zillizResponse[ClusterResponse]
	err := c.do("POST", "clusters/"+clusterId+"/resume", nil, &response)
	if err != nil {
		return nil, err
	}
	return &response.Data.ClusterId, err
}

// UpdatePublicAddressEnabledParams carries the public-address toggle on the
// cluster-properties PATCH. The field is a *bool so an omitted value is left
// unchanged on the server side (merge-patch semantics).
type UpdatePublicAddressEnabledParams struct {
	PublicAddressEnabled *bool `json:"publicAddressEnabled,omitempty"`
}

// UpdatePublicAddressEnabled enables or disables the cluster's public address via the
// cluster-properties PATCH. Disabling requires an existing private link; the
// server rejects the whole patch synchronously (40059) before any other
// property changes.
func (c *Client) UpdatePublicAddressEnabled(clusterId string, enabled bool) (*string, error) {
	var response zillizResponse[ClusterResponse]
	err := c.do("PATCH", "clusters/"+clusterId, &UpdatePublicAddressEnabledParams{PublicAddressEnabled: &enabled}, &response)
	if err != nil {
		return nil, err
	}
	return &response.Data.ClusterId, err
}

func (c *Client) ModifyCluster(clusterId string, params *ModifyClusterParams) (*string, error) {
	return c.ModifyClusterContext(context.Background(), clusterId, params)
}

func (c *Client) ModifyClusterContext(ctx context.Context, clusterId string, params *ModifyClusterParams) (*string, error) {
	var response zillizResponse[ClusterResponse]
	err := c.doContext(ctx, "POST", "clusters/"+clusterId+"/modify", params, &response)
	if err != nil {
		return nil, err
	}
	return &response.Data.ClusterId, err
}

// ScheduleConfig represents a scheduled scaling configuration
type ScheduleConfig struct {
	Timezone string `json:"timezone"`
	Cron     string `json:"cron"`
	Target   int    `json:"target"`
}

// modify cluster cu size
type ModifyClusterAutoscalingParams struct {
	Autoscaling AutoscalingConfig `json:"autoscaling"`
}

type ModifyReplicaSettings struct {
	Autoscaling AutoscalingConfig `json:"autoscaling"`
}

func (c *Client) ModifyReplicaSettings(clusterId string, params *ModifyReplicaSettings) (*string, error) {
	var response zillizResponse[ClusterResponse]
	err := c.do("POST", "clusters/"+clusterId+"/modify", params, &response)
	if err != nil {
		return nil, err
	}
	return &response.Data.ClusterId, err
}

// ModifyAutoscalingCombinedParams sends both cu and replica autoscaling in a single request
// to avoid the later call overwriting the earlier one.
type ModifyAutoscalingCombinedParams struct {
	Autoscaling AutoscalingConfig `json:"autoscaling"`
}

func (c *Client) ModifyAutoscalingCombined(clusterId string, params *ModifyAutoscalingCombinedParams) (*string, error) {
	var response zillizResponse[ClusterResponse]
	err := c.do("POST", "clusters/"+clusterId+"/modify", params, &response)
	if err != nil {
		return nil, err
	}
	return &response.Data.ClusterId, err
}

func (c *Client) ModifyClusterAutoscaling(clusterId string, params *ModifyClusterAutoscalingParams) (*string, error) {
	var response zillizResponse[ClusterResponse]
	err := c.do("POST", "clusters/"+clusterId+"/modify", params, &response)
	if err != nil {
		return nil, err
	}
	return &response.Data.ClusterId, err
}

// ModifyPropertiesParams carries the cluster properties to update.
type ModifyPropertiesParams struct {
	ClusterName string  `json:"clusterName,omitempty"`
	Description *string `json:"description,omitempty"`
}

func (c *Client) ModifyClusterProperties(clusterId string, params *ModifyPropertiesParams) (*string, error) {
	return c.ModifyClusterPropertiesContext(context.Background(), clusterId, params)
}

func (c *Client) ModifyClusterPropertiesContext(ctx context.Context, clusterId string, params *ModifyPropertiesParams) (*string, error) {
	var response zillizResponse[ClusterResponse]
	err := c.doContext(ctx, "POST", "clusters/"+clusterId+"/modifyProperties", params, &response)
	if err != nil {
		return nil, err
	}
	return &response.Data.ClusterId, err
}

// modifyReplica.
type ModifyReplicaParams struct {
	Replica int `json:"replica"`
}

func (c *Client) ModifyReplica(clusterId string, params *ModifyReplicaParams) (*string, error) {
	var response zillizResponse[ClusterResponse]
	err := c.do("POST", "clusters/"+clusterId+"/modifyReplica", params, &response)
	if err != nil {
		return nil, err
	}
	return &response.Data.ClusterId, err
}

// update labels
type UpdateLabelsParams struct {
	Labels map[string]string `json:"labels"`
}

func (c *Client) UpdateLabels(clusterId string, params *UpdateLabelsParams) (*string, error) {
	var response zillizResponse[ClusterResponse]
	err := c.do("PUT", "clusters/"+clusterId+"/labels", params, &response)
	if err != nil {
		return nil, err
	}
	return &response.Data.ClusterId, err
}

func (c *Client) GetLabels(clusterId string) (map[string]string, error) {
	var response zillizResponse[struct {
		Labels map[string]string `json:"labels"`
	}]
	err := c.do("GET", "clusters/"+clusterId+"/labels", nil, &response)
	return response.Data.Labels, err
}

type DropClusterResponse struct {
	ClusterId string `json:"clusterId"`
}

func (c *Client) DropCluster(clusterId string) (*string, error) {
	return c.DropClusterContext(context.Background(), clusterId)
}

func (c *Client) DropClusterContext(ctx context.Context, clusterId string) (*string, error) {
	var response zillizResponse[DropClusterResponse]
	err := c.doContext(ctx, "DELETE", "clusters/"+clusterId+"/drop", nil, &response)
	if err != nil {
		return nil, err
	}
	return &response.Data.ClusterId, err
}

type Clusters struct {
	zillizPage
	Clusters []Cluster `json:"clusters"`
}

type Cluster struct {
	ClusterId          string  `json:"clusterId"`
	ClusterName        string  `json:"clusterName"`
	Description        string  `json:"description"`
	RegionId           string  `json:"regionId"`
	MilvusVersion      *string `json:"milvusVersion,omitempty"`
	ClusterType        string  `json:"clusterType"`
	CuType             string  `json:"cuType"`
	Plan               string  `json:"plan"`
	CuSize             int64   `json:"cuSize"`
	Status             string  `json:"status"`
	ConnectAddress     string  `json:"connectAddress"`
	PrivateLinkAddress string  `json:"privateLinkAddress"`
	// nil when the API omits the field — the toggle does not apply (BYOC, which
	// has no public address) or the deployment predates it
	PublicAddressEnabled *bool             `json:"publicAddressEnabled,omitempty"`
	CreateTime           string            `json:"createTime"`
	ProjectId            string            `json:"projectId"`
	Labels               map[string]string `json:"labels,omitempty"`
	Replica              int64             `json:"replica,omitempty"`
	KeyIdentifier        *string           `json:"keyIdentifier,omitempty"`
	Autoscaling          AutoscalingConfig `json:"autoscaling"`
	// Deprecated: use KeyIdentifier. Both fields read the REST keyIdentifier value.
	AwsCseKeyArn string `json:"-"`
	// decodedKey records the key copied into both aliases during UnmarshalJSON so
	// single-alias updates after decode do not conflict with the untouched alias.
	decodedKey *string
}

func (c Cluster) MarshalJSON() ([]byte, error) {
	type clusterJSON Cluster
	var legacy *string
	if c.AwsCseKeyArn != "" {
		legacy = &c.AwsCseKeyArn
	} else if c.decodedKey != nil && *c.decodedKey == "" {
		legacy = c.decodedKey
	}
	key, err := resolveClusterKeyIdentifier(c.KeyIdentifier, legacy, c.decodedKey)
	if err != nil {
		return nil, err
	}
	encoded := clusterJSON(c)
	encoded.KeyIdentifier = key
	return json.Marshal(encoded)
}

func (c *Cluster) UnmarshalJSON(data []byte) error {
	type clusterJSON Cluster
	decoded := clusterJSON(*c)
	if decoded.KeyIdentifier == nil && decoded.AwsCseKeyArn != "" {
		legacy := decoded.AwsCseKeyArn
		decoded.KeyIdentifier = &legacy
	}
	if err := json.Unmarshal(data, &decoded); err != nil {
		return err
	}
	decoded.AwsCseKeyArn = ""
	decoded.decodedKey = nil
	if decoded.KeyIdentifier != nil {
		val := *decoded.KeyIdentifier
		keyCopy := val
		snapCopy := val
		decoded.KeyIdentifier = &keyCopy
		decoded.AwsCseKeyArn = val
		decoded.decodedKey = &snapCopy
	}
	*c = Cluster(decoded)
	return nil
}

type AutoscalingPolicy struct {
	Min       *int             `json:"min,omitempty"`
	Max       *int             `json:"max,omitempty"`
	Schedules []ScheduleConfig `json:"schedules,omitempty"`
}

type AutoscalingConfig struct {
	CU      *AutoscalingPolicy `json:"cu,omitempty"`
	Replica *AutoscalingPolicy `json:"replica,omitempty"`
}

func (c *Client) ListClusters() (Clusters, error) {
	var clusters zillizResponse[Clusters]
	err := c.do("GET", "clusters", nil, &clusters)
	return clusters.Data, err
}

func (c *Client) DescribeCluster(clusterId string) (Cluster, error) {
	return c.DescribeClusterContext(context.Background(), clusterId)
}

func (c *Client) DescribeClusterContext(ctx context.Context, clusterId string) (Cluster, error) {
	if clusterId == "" {
		return Cluster{}, fmt.Errorf("clusterId is required")
	}
	var response zillizResponse[Cluster]
	err := c.doContext(ctx, "GET", "clusters/"+clusterId, nil, &response)
	if err != nil {
		return Cluster{}, err
	}
	cluster := response.Data

	// TODO: remove this once we have a better way to determine the plan
	// in03- is a free cluster
	if strings.HasPrefix(cluster.ClusterId, "in03-") {
		cluster.Plan = "Free"
	}

	switch cluster.Status {
	case "STOPPING":
		cluster.Status = "SUSPENDING"
	case "STOPPED":
		cluster.Status = "SUSPENDED"
	}

	return cluster, err
}

type CreateClusterParams struct {
	Plan          *string                  `json:"plan,omitempty"`
	ClusterName   string                   `json:"clusterName"`
	CUSize        *int                     `json:"cuSize,omitempty"`
	CUType        string                   `json:"cuType"`
	ProjectId     string                   `json:"projectId"`
	RegionId      string                   `json:"regionId"`
	Replica       *int                     `json:"replica,omitempty"`
	Autoscaling   *AutoscalingConfig       `json:"autoscaling,omitempty"`
	Labels        map[string]string        `json:"labels,omitempty"`
	BucketInfo    *BucketInfo              `json:"bucketInfo,omitempty"`
	KeyIdentifier *string                  `json:"keyIdentifier,omitempty"`
	Version       *ClusterVersionSelection `json:"version,omitempty"`
	// Deprecated: use KeyIdentifier. Requests still send only REST keyIdentifier.
	AwsCseKeyArn *string `json:"-"`
	// decodedKey records the key copied into both aliases during UnmarshalJSON so
	// single-alias updates after decode do not conflict with the untouched alias.
	decodedKey *string
}

func (p CreateClusterParams) MarshalJSON() ([]byte, error) {
	type paramsJSON CreateClusterParams
	key, err := resolveClusterKeyIdentifier(p.KeyIdentifier, p.AwsCseKeyArn, p.decodedKey)
	if err != nil {
		return nil, err
	}
	encoded := paramsJSON(p)
	encoded.KeyIdentifier = key
	return json.Marshal(encoded)
}

func (p *CreateClusterParams) UnmarshalJSON(data []byte) error {
	type paramsJSON CreateClusterParams
	decoded := paramsJSON(*p)
	if decoded.KeyIdentifier == nil {
		decoded.KeyIdentifier = decoded.AwsCseKeyArn
	}
	if err := json.Unmarshal(data, &decoded); err != nil {
		return err
	}
	decoded.AwsCseKeyArn = nil
	decoded.decodedKey = nil
	if decoded.KeyIdentifier != nil {
		val := *decoded.KeyIdentifier
		keyCopy := val
		legacyCopy := val
		snapCopy := val
		decoded.KeyIdentifier = &keyCopy
		decoded.AwsCseKeyArn = &legacyCopy
		decoded.decodedKey = &snapCopy
	}
	*p = CreateClusterParams(decoded)
	return nil
}

func stringPtrEqual(a, b *string) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func resolveClusterKeyIdentifier(key, legacy, decoded *string) (*string, error) {
	if decoded != nil {
		keyUnchanged := stringPtrEqual(key, decoded)
		legacyUnchanged := stringPtrEqual(legacy, decoded)
		if keyUnchanged && !legacyUnchanged {
			return legacy, nil
		}
		if legacyUnchanged && !keyUnchanged {
			return key, nil
		}
	}
	if key == nil {
		return legacy, nil
	}
	if legacy != nil && *key != *legacy {
		return nil, fmt.Errorf("KeyIdentifier and AwsCseKeyArn must match when both are set")
	}
	return key, nil
}

type BucketInfo struct {
	BucketName string  `json:"bucketName"`
	Prefix     *string `json:"prefix,omitempty"`
}

type CreateServerlessClusterParams struct {
	ClusterName string            `json:"clusterName"`
	ProjectId   string            `json:"projectId"`
	RegionId    string            `json:"regionId"`
	Labels      map[string]string `json:"labels,omitempty"`
}

type CreateClusterResponse struct {
	ClusterId string `json:"clusterId"`
	Username  string `json:"username"`
	Password  string `json:"password"`
	Prompt    string `json:"prompt"`
}

func (c *Client) CreateCluster(params CreateClusterParams) (*CreateClusterResponse, error) {
	if params.RegionId == "" && c.RegionId == "" {
		return nil, errRegionIdRequired
	}
	var clusterResponse zillizResponse[CreateClusterResponse]
	err := c.do("POST", "clusters/create", params, &clusterResponse)
	return &clusterResponse.Data, err
}

func (c *Client) CreateDedicatedCluster(params CreateClusterParams) (*CreateClusterResponse, error) {
	var clusterResponse zillizResponse[CreateClusterResponse]
	err := c.do("POST", "clusters/createDedicated", params, &clusterResponse)
	return &clusterResponse.Data, err
}

func (c *Client) CreateFreeCluster(params CreateServerlessClusterParams) (*CreateClusterResponse, error) {
	if params.RegionId == "" && c.RegionId == "" {
		return nil, errRegionIdRequired
	}
	var clusterResponse zillizResponse[CreateClusterResponse]
	err := c.do("POST", "clusters/createFree", params, &clusterResponse)
	return &clusterResponse.Data, err
}

func (c *Client) CreateServerlessCluster(params CreateServerlessClusterParams) (*CreateClusterResponse, error) {
	var clusterResponse zillizResponse[CreateClusterResponse]
	err := c.do("POST", "clusters/createServerless", params, &clusterResponse)
	return &clusterResponse.Data, err
}
