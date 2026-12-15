package client

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
)

const (
	customerManagedEncryptionKeysPath        = "customerManagedEncryptionKeys"
	customerManagedEncryptionKeyNotFoundCode = 63254
)

type CustomerManagedEncryptionKeyCredential struct {
	RoleARN             string `json:"roleArn,omitempty"`
	ExternalID          string `json:"externalId,omitempty"`
	GCPProjectID        string `json:"gcpProjectId,omitempty"`
	ServiceAccountEmail string `json:"serviceAccountEmail,omitempty"`
	ClientID            string `json:"clientId,omitempty"`
	TenantID            string `json:"tenantId,omitempty"`
}

type CustomerManagedEncryptionKeyRequest struct {
	ProjectID     string                                  `json:"projectId"`
	RegionID      string                                  `json:"regionId"`
	KeyIdentifier string                                  `json:"keyIdentifier"`
	ExternalCred  *CustomerManagedEncryptionKeyCredential `json:"externalCred"`
}

type CustomerManagedEncryptionKeyAuthorizationRequest struct {
	ProjectID     string                                  `json:"projectId"`
	RegionID      string                                  `json:"regionId"`
	KeyIdentifier string                                  `json:"keyIdentifier,omitempty"`
	ExternalCred  *CustomerManagedEncryptionKeyCredential `json:"externalCred,omitempty"`
}

type CustomerManagedEncryptionKeySummary struct {
	IntegrationID string                                  `json:"integrationId"`
	RegionID      string                                  `json:"regionId"`
	KeyIdentifier string                                  `json:"keyIdentifier"`
	ExternalCred  *CustomerManagedEncryptionKeyCredential `json:"externalCred"`
	Status        string                                  `json:"status"`
	Message       string                                  `json:"message"`
	CreateTime    string                                  `json:"createTime"`
}

type CustomerManagedEncryptionKeyCluster struct {
	ClusterID   string `json:"clusterId"`
	ClusterName string `json:"clusterName"`
}

type CustomerManagedEncryptionKey struct {
	CustomerManagedEncryptionKeySummary
	ProjectID       string                                `json:"projectId"`
	RelatedClusters []CustomerManagedEncryptionKeyCluster `json:"relatedClusters"`
}

type CustomerManagedEncryptionKeysPage struct {
	CustomerManagedEncryptionKeys []CustomerManagedEncryptionKeySummary `json:"customerManagedEncryptionKeys"`
	Count                         int                                   `json:"count"`
	CurrentPage                   int                                   `json:"currentPage"`
	PageSize                      int                                   `json:"pageSize"`
}

type CustomerManagedEncryptionKeyMutation struct {
	IntegrationID string `json:"integrationId"`
}

type CustomerManagedEncryptionKeyValidation struct {
	Success bool   `json:"success"`
	Message string `json:"message"`
}

type CustomerManagedEncryptionKeyAzureCredential struct {
	ClusterIssuerURL   string `json:"clusterIssuerUrl"`
	Namespace          string `json:"namespace"`
	ServiceAccountName string `json:"serviceAccountName"`
}

type CustomerManagedEncryptionKeyAuthorization struct {
	IAMPolicy                 string                                       `json:"iamPolicy"`
	TrustPolicy               string                                       `json:"trustPolicy"`
	ZillizAccount             string                                       `json:"zillizAccount"`
	ExternalID                string                                       `json:"externalId"`
	RecommendedRoles          []string                                     `json:"recommendedRoles"`
	GoogleCloudServiceAccount string                                       `json:"googleCloudServiceAccount"`
	GCPProjectID              string                                       `json:"gcpProjectId"`
	Credential                *CustomerManagedEncryptionKeyAzureCredential `json:"credential"`
}

// IsCustomerManagedEncryptionKeyNotFound reports whether err is the explicit
// CMEK missing-integration error (63254). Permission and gateway errors return
// false so Terraform never discards managed state on transient or auth errors.
func IsCustomerManagedEncryptionKeyNotFound(err error) bool {
	var pointer *Error
	if errors.As(err, &pointer) {
		return pointer.Code == customerManagedEncryptionKeyNotFoundCode
	}
	var value Error
	return errors.As(err, &value) && value.Code == customerManagedEncryptionKeyNotFoundCode
}

func hasRequiredCustomerManagedEncryptionKeyCredential(regionID string, cred *CustomerManagedEncryptionKeyCredential) bool {
	if cred == nil {
		return false
	}
	switch strings.SplitN(regionID, "-", 2)[0] {
	case "aws":
		return strings.TrimSpace(cred.RoleARN) != ""
	case "gcp":
		return strings.TrimSpace(cred.GCPProjectID) != "" && strings.TrimSpace(cred.ServiceAccountEmail) != ""
	case "az":
		return strings.TrimSpace(cred.ClientID) != "" && strings.TrimSpace(cred.TenantID) != ""
	default:
		return strings.TrimSpace(cred.RoleARN) != "" ||
			(strings.TrimSpace(cred.GCPProjectID) != "" && strings.TrimSpace(cred.ServiceAccountEmail) != "") ||
			(strings.TrimSpace(cred.ClientID) != "" && strings.TrimSpace(cred.TenantID) != "")
	}
}

func (c *Client) ListCustomerManagedEncryptionKeys(ctx context.Context, projectID, regionID string, currentPage, pageSize int) (*CustomerManagedEncryptionKeysPage, error) {
	q := url.Values{
		"projectId":   {projectID},
		"currentPage": {strconv.Itoa(currentPage)},
		"pageSize":    {strconv.Itoa(pageSize)},
	}
	if regionID != "" {
		q.Set("regionId", regionID)
	}

	var response zillizResponse[*CustomerManagedEncryptionKeysPage]
	if err := c.doWithRetry(ctx, "GET", customerManagedEncryptionKeysPath+"?"+q.Encode(), nil, &response); err != nil {
		return nil, err
	}
	if response.Data == nil || response.Data.CustomerManagedEncryptionKeys == nil {
		return nil, fmt.Errorf("missing customerManagedEncryptionKeys list response")
	}
	for _, key := range response.Data.CustomerManagedEncryptionKeys {
		if !hasRequiredCustomerManagedEncryptionKeyCredential(key.RegionID, key.ExternalCred) {
			return nil, fmt.Errorf("incomplete externalCred in customerManagedEncryptionKeys list response for %s", key.IntegrationID)
		}
	}
	return response.Data, nil
}

func (c *Client) GetCustomerManagedEncryptionKey(ctx context.Context, integrationID string) (*CustomerManagedEncryptionKey, error) {
	var response zillizResponse[*CustomerManagedEncryptionKey]
	if err := c.doWithRetry(ctx, "GET", customerManagedEncryptionKeysPath+"/"+url.PathEscape(integrationID), nil, &response); err != nil {
		return nil, err
	}
	if response.Data == nil ||
		response.Data.IntegrationID != integrationID ||
		response.Data.ProjectID == "" ||
		response.Data.RegionID == "" ||
		response.Data.KeyIdentifier == "" ||
		!hasRequiredCustomerManagedEncryptionKeyCredential(response.Data.RegionID, response.Data.ExternalCred) {
		return nil, fmt.Errorf("incomplete customer-managed encryption key response for %s", integrationID)
	}
	return response.Data, nil
}

func (c *Client) CreateCustomerManagedEncryptionKey(ctx context.Context, request *CustomerManagedEncryptionKeyRequest) (*CustomerManagedEncryptionKeyMutation, error) {
	var response zillizResponse[*CustomerManagedEncryptionKeyMutation]
	if err := c.doContext(ctx, "POST", customerManagedEncryptionKeysPath, request, &response); err != nil {
		return nil, err
	}
	if response.Data == nil || response.Data.IntegrationID == "" {
		return nil, fmt.Errorf("missing integrationId in create customer-managed encryption key response")
	}
	return response.Data, nil
}

func (c *Client) DeleteCustomerManagedEncryptionKey(ctx context.Context, integrationID string) error {
	var response zillizResponse[*CustomerManagedEncryptionKeyMutation]
	if err := c.doWithRetry(ctx, "DELETE", customerManagedEncryptionKeysPath+"/"+url.PathEscape(integrationID), nil, &response); err != nil {
		return err
	}
	if response.Data == nil || response.Data.IntegrationID != integrationID {
		return fmt.Errorf("unexpected integrationId in delete customer-managed encryption key response")
	}
	return nil
}

func (c *Client) PrepareCustomerManagedEncryptionKeyAuthorization(ctx context.Context, request *CustomerManagedEncryptionKeyAuthorizationRequest) (*CustomerManagedEncryptionKeyAuthorization, error) {
	var response zillizResponse[*CustomerManagedEncryptionKeyAuthorization]
	if err := c.doContext(ctx, "POST", customerManagedEncryptionKeysPath+"/authorizationMaterials", request, &response); err != nil {
		return nil, err
	}
	if response.Data == nil {
		return nil, fmt.Errorf("missing customer-managed encryption key authorization materials")
	}
	return response.Data, nil
}

func (c *Client) ValidateCustomerManagedEncryptionKey(ctx context.Context, request *CustomerManagedEncryptionKeyRequest) (*CustomerManagedEncryptionKeyValidation, error) {
	var response zillizResponse[*struct {
		Success *bool   `json:"success"`
		Message *string `json:"message"`
	}]
	if err := c.doWithRetry(ctx, "POST", customerManagedEncryptionKeysPath+"/validate", request, &response); err != nil {
		return nil, err
	}
	if response.Data == nil || response.Data.Success == nil || response.Data.Message == nil {
		return nil, fmt.Errorf("missing customer-managed encryption key validation result")
	}
	return &CustomerManagedEncryptionKeyValidation{
		Success: *response.Data.Success,
		Message: *response.Data.Message,
	}, nil
}
