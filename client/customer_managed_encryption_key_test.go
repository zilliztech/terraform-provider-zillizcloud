package client

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestCMEKCloudRequests(t *testing.T) {
	cases := []struct {
		name       string
		region     string
		credential string
	}{
		{
			name:       "aws",
			region:     "aws-us-west-2",
			credential: `{"roleArn":"arn:aws:iam::123456789012:role/cmek","externalId":"project-external"}`,
		},
		{
			name:       "gcp",
			region:     "gcp-us-west1",
			credential: `{"gcpProjectId":"identity-project","serviceAccountEmail":"cmek@identity-project.iam.gserviceaccount.com"}`,
		},
		{
			name:       "azure",
			region:     "az-eastus",
			credential: `{"clientId":"11111111-1111-1111-1111-111111111111","tenantId":"22222222-2222-2222-2222-222222222222"}`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var credential CustomerManagedEncryptionKeyCredential
			require.NoError(t, json.Unmarshal([]byte(tc.credential), &credential))

			for _, operation := range []string{"create", "validate", "authorizationMaterials"} {
				t.Run(operation, func(t *testing.T) {
					var calls atomic.Int32
					server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
						calls.Add(1)
						require.Equal(t, http.MethodPost, r.Method)
						require.Equal(t, "Bearer test", r.Header.Get("Authorization"))

						suffix := ""
						if operation != "create" {
							suffix = "/" + operation
						}
						require.Equal(t, "/v2/customerManagedEncryptionKeys"+suffix, r.URL.Path)

						var body map[string]any
						require.NoError(t, json.NewDecoder(r.Body).Decode(&body))

						expected := fmt.Sprintf(
							`{"projectId":"proj-test","regionId":%q,"keyIdentifier":"cloud-key","externalCred":%s}`,
							tc.region,
							tc.credential,
						)
						actual, err := json.Marshal(body)
						require.NoError(t, err)
						require.JSONEq(t, expected, string(actual))

						result := `{"integrationId":"kms-1"}`
						if operation == "validate" {
							result = `{"success":false,"message":"Key not usable"}`
						}
						if operation == "authorizationMaterials" {
							result = `{"externalId":"project-external"}`
							if tc.name == "gcp" {
								result = `{"recommendedRoles":["roles/cloudkms.cryptoKeyEncrypterDecrypter","roles/cloudkms.viewer"],"googleCloudServiceAccount":"cmek@identity-project.iam.gserviceaccount.com","gcpProjectId":"identity-project"}`
							}
						}
						if operation == "create" {
							w.WriteHeader(http.StatusCreated)
						}
						_, err = w.Write([]byte(`{"code":0,"data":` + result + `}`))
						require.NoError(t, err)
					}))
					defer server.Close()

					c, err := NewClient(WithApiKey("test"), WithBaseUrl(server.URL+"/v2"))
					require.NoError(t, err)

					request := &CustomerManagedEncryptionKeyRequest{
						ProjectID:     "proj-test",
						RegionID:      tc.region,
						KeyIdentifier: "cloud-key",
						ExternalCred:  &credential,
					}

					switch operation {
					case "create":
						result, err := c.CreateCustomerManagedEncryptionKey(context.Background(), request)
						require.NoError(t, err)
						require.Equal(t, "kms-1", result.IntegrationID)
					case "validate":
						result, err := c.ValidateCustomerManagedEncryptionKey(context.Background(), request)
						require.NoError(t, err)
						require.False(t, result.Success)
						require.Equal(t, "Key not usable", result.Message)
					default:
						materials, err := c.PrepareCustomerManagedEncryptionKeyAuthorization(
							context.Background(),
							&CustomerManagedEncryptionKeyAuthorizationRequest{
								ProjectID:     request.ProjectID,
								RegionID:      request.RegionID,
								KeyIdentifier: request.KeyIdentifier,
								ExternalCred:  request.ExternalCred,
							},
						)
						require.NoError(t, err)
						if tc.name == "gcp" {
							require.Equal(t, []string{"roles/cloudkms.cryptoKeyEncrypterDecrypter", "roles/cloudkms.viewer"}, materials.RecommendedRoles)
							require.Equal(t, "cmek@identity-project.iam.gserviceaccount.com", materials.GoogleCloudServiceAccount)
							require.Equal(t, "identity-project", materials.GCPProjectID)
						} else {
							require.Nil(t, materials.RecommendedRoles)
						}
					}
					require.Equal(t, int32(1), calls.Load())
				})
			}
		})
	}
}

func TestCMEKReadListDeleteAndErrors(t *testing.T) {
	cases := []struct {
		name      string
		method    string
		path      string
		response  string
		status    int
		call      func(*Client) error
		notFound  bool
		wantError bool
	}{
		{
			name:     "describe",
			method:   "GET",
			path:     "/v2/customerManagedEncryptionKeys/kms-1",
			response: `{"code":0,"data":{"integrationId":"kms-1","projectId":"proj-test","regionId":"aws-us-west-2","keyIdentifier":"key","externalCred":{"roleArn":"role"},"status":"UNAVAILABLE","message":"Disabled"}}`,
			call: func(c *Client) error {
				key, err := c.GetCustomerManagedEncryptionKey(context.Background(), "kms-1")
				if err == nil {
					require.Equal(t, "UNAVAILABLE", key.Status)
				}
				return err
			},
		},
		{
			name:     "list",
			method:   "GET",
			path:     "/v2/customerManagedEncryptionKeys?currentPage=2&pageSize=100&projectId=proj+a%26b&regionId=aws-us-west-2",
			response: `{"code":0,"data":{"customerManagedEncryptionKeys":[],"count":0,"currentPage":2,"pageSize":100}}`,
			call: func(c *Client) error {
				_, err := c.ListCustomerManagedEncryptionKeys(context.Background(), "proj a&b", "aws-us-west-2", 2, 100)
				return err
			},
		},
		{
			name:     "delete",
			method:   "DELETE",
			path:     "/v2/customerManagedEncryptionKeys/kms-1",
			response: `{"code":0,"data":{"integrationId":"kms-1"}}`,
			call: func(c *Client) error {
				return c.DeleteCustomerManagedEncryptionKey(context.Background(), "kms-1")
			},
		},
		{
			name:      "business missing",
			response:  `{"code":63254,"message":"Not found"}`,
			wantError: true,
			notFound:  true,
		},
		{
			name:      "business forbidden",
			response:  `{"code":27,"message":"Forbidden"}`,
			wantError: true,
		},
		{
			name:      "gateway missing",
			status:    http.StatusNotFound,
			response:  `{"message":"Route missing"}`,
			wantError: true,
		},
		{
			name:      "missing data",
			response:  `{"code":0}`,
			wantError: true,
		},
		{
			name:      "empty aws externalCred",
			response:  `{"code":0,"data":{"integrationId":"kms-1","projectId":"proj-test","regionId":"aws-us-west-2","keyIdentifier":"key","externalCred":{},"status":"AVAILABLE","message":""}}`,
			wantError: true,
		},
		{
			name:      "incomplete gcp externalCred",
			response:  `{"code":0,"data":{"integrationId":"kms-1","projectId":"proj-test","regionId":"gcp-us-west1","keyIdentifier":"key","externalCred":{"gcpProjectId":"identity-project"},"status":"AVAILABLE","message":""}}`,
			wantError: true,
		},
		{
			name:      "incomplete azure externalCred",
			response:  `{"code":0,"data":{"integrationId":"kms-1","projectId":"proj-test","regionId":"az-eastus","keyIdentifier":"key","externalCred":{"clientId":"11111111-1111-1111-1111-111111111111"},"status":"AVAILABLE","message":""}}`,
			wantError: true,
		},
		{
			name:      "list empty externalCred",
			response:  `{"code":0,"data":{"customerManagedEncryptionKeys":[{"integrationId":"kms-1","regionId":"aws-us-west-2","keyIdentifier":"key","externalCred":{},"status":"AVAILABLE","message":""}],"count":1,"currentPage":1,"pageSize":100}}`,
			wantError: true,
			call: func(c *Client) error {
				_, err := c.ListCustomerManagedEncryptionKeys(context.Background(), "proj-test", "", 1, 100)
				return err
			},
		},
		{
			name:      "missing validation fields",
			response:  `{"code":0,"data":{}}`,
			wantError: true,
			call: func(c *Client) error {
				_, err := c.ValidateCustomerManagedEncryptionKey(context.Background(), &CustomerManagedEncryptionKeyRequest{})
				return err
			},
		},
		{
			name:      "old list field",
			response:  `{"code":0,"data":{"customerManagedKeys":[],"count":0}}`,
			wantError: true,
			call: func(c *Client) error {
				_, err := c.ListCustomerManagedEncryptionKeys(context.Background(), "proj-test", "", 1, 100)
				return err
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tc.method != "" {
					require.Equal(t, tc.method, r.Method)
					require.Equal(t, tc.path, r.URL.RequestURI())
				}
				if tc.status != 0 {
					w.WriteHeader(tc.status)
				}
				_, err := w.Write([]byte(tc.response))
				require.NoError(t, err)
			}))
			defer server.Close()

			c, err := NewClient(WithApiKey("test"), WithBaseUrl(server.URL+"/v2"))
			require.NoError(t, err)

			if tc.call != nil {
				err = tc.call(c)
			} else {
				_, err = c.GetCustomerManagedEncryptionKey(context.Background(), "kms-1")
			}
			require.Equal(t, tc.wantError, err != nil)
			require.Equal(t, tc.notFound, IsCustomerManagedEncryptionKeyNotFound(err))
		})
	}
}

func TestCMEKContextAndRetryPolicy(t *testing.T) {
	var createCalls atomic.Int32
	createServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		createCalls.Add(1)
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer createServer.Close()

	c, err := NewClient(WithApiKey("test"), WithBaseUrl(createServer.URL+"/v2"))
	require.NoError(t, err)

	// Create and authorization preparation must not auto-retry because they may have side effects.
	_, err = c.CreateCustomerManagedEncryptionKey(context.Background(), &CustomerManagedEncryptionKeyRequest{})
	require.Error(t, err)
	require.Equal(t, int32(1), createCalls.Load())

	_, err = c.PrepareCustomerManagedEncryptionKeyAuthorization(context.Background(), &CustomerManagedEncryptionKeyAuthorizationRequest{})
	require.Error(t, err)
	require.Equal(t, int32(2), createCalls.Load())

	// Context cancellation stops calls before sending any request.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = c.GetCustomerManagedEncryptionKey(ctx, "kms-1")
	require.ErrorIs(t, err, context.Canceled)
	require.Equal(t, int32(2), createCalls.Load())

	// Idempotent reads retry transient 503 responses.
	var getCalls atomic.Int32
	retryServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if getCalls.Add(1) == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		_, writeErr := w.Write([]byte(`{"code":0,"data":{"integrationId":"kms-1","projectId":"proj-test","regionId":"aws-us-west-2","keyIdentifier":"key","externalCred":{"roleArn":"role"},"status":"AVAILABLE","message":""}}`))
		require.NoError(t, writeErr)
	}))
	defer retryServer.Close()

	retryClient, err := NewClient(WithApiKey("test"), WithBaseUrl(retryServer.URL+"/v2"))
	require.NoError(t, err)

	key, err := retryClient.GetCustomerManagedEncryptionKey(context.Background(), "kms-1")
	require.NoError(t, err)
	require.Equal(t, "kms-1", key.IntegrationID)
	require.Equal(t, int32(2), getCalls.Load())
}
