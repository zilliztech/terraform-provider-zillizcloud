package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	fwresource "github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/stretchr/testify/require"
	zilliz "github.com/zilliztech/terraform-provider-zillizcloud/client"
)

type cmekTestAPI struct {
	mu                     sync.Mutex
	keys                   map[string]*zilliz.CustomerManagedEncryptionKey
	creates                int
	deletes                int
	prepares               int
	reads                  int
	readCode               int
	readFailOnce           bool
	readHTTP               int
	deleteCode             int
	negativeValidation     bool
	badPagination          bool
	requests               []map[string]any
	authorizationMaterials map[string]any
}

func newCmekTestAPI(t *testing.T) (*cmekTestAPI, *httptest.Server, *zilliz.Client) {
	t.Helper()
	api := &cmekTestAPI{keys: map[string]*zilliz.CustomerManagedEncryptionKey{}}
	server := httptest.NewServer(http.HandlerFunc(api.serve))
	t.Cleanup(server.Close)
	client, err := zilliz.NewClient(
		zilliz.WithApiKey("test"),
		zilliz.WithBaseUrl(server.URL+"/v2"),
		zilliz.WithRateLimiter(10000, 10000),
	)
	require.NoError(t, err)
	return api, server, client
}

func (a *cmekTestAPI) serve(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	defer a.mu.Unlock()

	w.Header().Set("Content-Type", "application/json")
	respond := func(code int, data any) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"code":    code,
			"data":    data,
			"message": fmt.Sprintf("mock code %d", code),
		})
	}

	base := "/v2/customerManagedEncryptionKeys"
	suffix := strings.TrimPrefix(r.URL.Path, base)
	if !strings.HasPrefix(r.URL.Path, base) {
		w.WriteHeader(http.StatusNotFound)
		respond(http.StatusNotFound, nil)
		return
	}

	var body map[string]any
	if r.Method == http.MethodPost {
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		a.requests = append(a.requests, body)
	}

	switch {
	case r.Method == http.MethodPost && suffix == "/authorizationMaterials":
		a.prepares++
		if a.authorizationMaterials != nil {
			respond(0, a.authorizationMaterials)
			return
		}
		region, _ := body["regionId"].(string)
		switch {
		case strings.HasPrefix(region, "aws-"):
			respond(0, map[string]any{
				"trustPolicy":   `{"Version":"2012-10-17","Statement":[]}`,
				"iamPolicy":     `{"Version":"2012-10-17","Statement":[]}`,
				"externalId":    "proj-test",
				"zillizAccount": "123456789012",
			})
		case strings.HasPrefix(region, "gcp-"):
			respond(0, map[string]any{
				"recommendedRoles": []string{
					"roles/cloudkms.cryptoKeyEncrypterDecrypter",
					"roles/cloudkms.viewer",
				},
				"googleCloudServiceAccount": "cmek@identity-project.iam.gserviceaccount.com",
				"gcpProjectId":              "identity-project",
			})
		default:
			respond(0, map[string]any{
				"credential": map[string]any{
					"clusterIssuerUrl":   "https://issuer.example/",
					"namespace":          "milvus",
					"serviceAccountName": "cmek",
				},
			})
		}

	case r.Method == http.MethodPost && suffix == "/validate":
		message := ""
		if a.negativeValidation {
			message = "Cloud identity cannot use key"
		}
		respond(0, map[string]any{"success": !a.negativeValidation, "message": message})

	case r.Method == http.MethodPost && suffix == "":
		encoded, _ := json.Marshal(body)
		var request zilliz.CustomerManagedEncryptionKeyRequest
		_ = json.Unmarshal(encoded, &request)
		a.creates++
		id := fmt.Sprintf("kms-%d", a.creates)
		if request.ExternalCred != nil && request.ExternalCred.RoleARN != "" && request.ExternalCred.ExternalID == "" {
			request.ExternalCred.ExternalID = "proj-test"
		}
		a.keys[id] = &zilliz.CustomerManagedEncryptionKey{
			CustomerManagedEncryptionKeySummary: zilliz.CustomerManagedEncryptionKeySummary{
				IntegrationID: id,
				RegionID:      request.RegionID,
				KeyIdentifier: request.KeyIdentifier,
				ExternalCred:  request.ExternalCred,
				Status:        "AVAILABLE",
				CreateTime:    "2026-12-09T00:00:00Z",
			},
			ProjectID:       request.ProjectID,
			RelatedClusters: []zilliz.CustomerManagedEncryptionKeyCluster{},
		}
		w.WriteHeader(http.StatusCreated)
		respond(0, map[string]any{"integrationId": id})

	case r.Method == http.MethodGet && suffix == "":
		page, _ := strconv.Atoi(r.URL.Query().Get("currentPage"))
		size, _ := strconv.Atoi(r.URL.Query().Get("pageSize"))
		region := r.URL.Query().Get("regionId")
		ids := []string{}
		for id, key := range a.keys {
			if key.ProjectID == r.URL.Query().Get("projectId") && (region == "" || key.RegionID == region) {
				ids = append(ids, id)
			}
		}
		sort.Strings(ids)
		items := []zilliz.CustomerManagedEncryptionKeySummary{}
		for i := (page - 1) * size; i < len(ids) && i < page*size; i++ {
			items = append(items, a.keys[ids[i]].CustomerManagedEncryptionKeySummary)
		}
		if a.badPagination && page > 1 {
			items = []zilliz.CustomerManagedEncryptionKeySummary{}
		}
		respond(0, zilliz.CustomerManagedEncryptionKeysPage{
			CustomerManagedEncryptionKeys: items,
			Count:                         len(ids),
			CurrentPage:                   page,
			PageSize:                      size,
		})

	case r.Method == http.MethodGet:
		a.reads++
		if a.readHTTP != 0 {
			w.WriteHeader(a.readHTTP)
			respond(0, nil)
			return
		}
		if a.readCode != 0 {
			code := a.readCode
			if a.readFailOnce {
				a.readCode = 0
				a.readFailOnce = false
			}
			respond(code, nil)
			return
		}
		key, ok := a.keys[strings.TrimPrefix(suffix, "/")]
		if !ok {
			respond(63254, nil)
			return
		}
		respond(0, key)

	case r.Method == http.MethodDelete:
		if a.deleteCode != 0 {
			respond(a.deleteCode, nil)
			return
		}
		id := strings.TrimPrefix(suffix, "/")
		delete(a.keys, id)
		a.deletes++
		respond(0, map[string]any{"integrationId": id})

	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func cmekProviderConfig(url string) string {
	return fmt.Sprintf(`provider "zillizcloud" {
  api_key      = "test"
  host_address = %q
  qps          = 10000
  burst        = 10000
}
`, url+"/v2")
}

func cmekSampleKey(region string, alternate bool) string {
	switch {
	case strings.HasPrefix(region, "aws-"):
		awsRegion := strings.TrimPrefix(region, "aws-")
		keyID := "12345678-1234-1234-1234-123456789012"
		if alternate {
			keyID = "87654321-4321-4321-4321-210987654321"
		}
		return fmt.Sprintf("arn:aws:kms:%s:123456789012:key/%s", awsRegion, keyID)
	case strings.HasPrefix(region, "gcp-"):
		location := strings.TrimPrefix(region, "gcp-")
		keyName := "key-one"
		if alternate {
			keyName = "key-two"
		}
		return fmt.Sprintf("projects/key-project/locations/%s/keyRings/example/cryptoKeys/%s", location, keyName)
	default:
		keyName := "key-one"
		if alternate {
			keyName = "key-two"
		}
		return "https://example.vault.azure.net/keys/" + keyName
	}
}

func cmekFixture(region string) *zilliz.CustomerManagedEncryptionKey {
	credential := &zilliz.CustomerManagedEncryptionKeyCredential{}
	switch {
	case strings.HasPrefix(region, "aws-"):
		credential.RoleARN = "arn:aws:iam::123456789012:role/cmek"
		credential.ExternalID = "proj-test"
	case strings.HasPrefix(region, "gcp-"):
		credential.GCPProjectID = "identity-project"
		credential.ServiceAccountEmail = "cmek@identity-project.iam.gserviceaccount.com"
	default:
		credential.ClientID = "11111111-1111-1111-1111-111111111111"
		credential.TenantID = "22222222-2222-2222-2222-222222222222"
	}
	return &zilliz.CustomerManagedEncryptionKey{
		CustomerManagedEncryptionKeySummary: zilliz.CustomerManagedEncryptionKeySummary{
			IntegrationID: "kms-1",
			RegionID:      region,
			KeyIdentifier: cmekSampleKey(region, false),
			ExternalCred:  credential,
			Status:        "AVAILABLE",
			CreateTime:    "2026-12-09T00:00:00Z",
		},
		ProjectID:       "proj-test",
		RelatedClusters: []zilliz.CustomerManagedEncryptionKeyCluster{},
	}
}

func cmekCredentialConfig(credential *zilliz.CustomerManagedEncryptionKeyCredential) string {
	parts := []string{}
	fields := []struct {
		name  string
		value string
	}{
		{"role_arn", credential.RoleARN},
		{"external_id", credential.ExternalID},
		{"gcp_project_id", credential.GCPProjectID},
		{"service_account_email", credential.ServiceAccountEmail},
		{"client_id", credential.ClientID},
		{"tenant_id", credential.TenantID},
	}
	for _, field := range fields {
		if field.value != "" {
			parts = append(parts, fmt.Sprintf("%s = %q", field.name, field.value))
		}
	}
	return "external_cred = {\n" + strings.Join(parts, "\n") + "\n}"
}

func TestCMEKTerraformLifecycle(t *testing.T) {
	for _, region := range []string{"aws-us-west-2", "gcp-us-west1", "az-eastus"} {
		t.Run(region, func(t *testing.T) {
			api, server, _ := newCmekTestAPI(t)
			fixture := cmekFixture(region)
			fixture.ExternalCred.ExternalID = "" // Exercise the server-generated AWS default.
			firstKey := cmekSampleKey(region, false)
			secondKey := cmekSampleKey(region, true)

			config := cmekProviderConfig(server.URL) + fmt.Sprintf(`resource "zillizcloud_customer_managed_encryption_key" "test" {
  project_id     = "proj-test"
  region_id      = %q
  key_identifier = %q
  %s
}
`, region, firstKey, cmekCredentialConfig(fixture.ExternalCred))

			dataConfig := config + `data "zillizcloud_customer_managed_encryption_key" "test" {
  id = zillizcloud_customer_managed_encryption_key.test.id
}
data "zillizcloud_customer_managed_encryption_keys" "test" {
  project_id = "proj-test"
}
` + fmt.Sprintf(`data "zillizcloud_customer_managed_encryption_key_validation" "test" {
  project_id     = "proj-test"
  region_id      = %q
  key_identifier = %q
  %s
}
`, region, firstKey, cmekCredentialConfig(fixture.ExternalCred))

			address := "zillizcloud_customer_managed_encryption_key.test"
			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: TestAccProtoV6ProviderFactories,
				Steps: []resource.TestStep{
					{
						Config: config,
						Check: resource.ComposeAggregateTestCheckFunc(
							resource.TestCheckResourceAttr(address, "id", "kms-1"),
							resource.TestCheckResourceAttr(address, "status", "AVAILABLE"),
							resource.TestCheckResourceAttr(address, "related_clusters.#", "0"),
						),
					},
					{
						ResourceName:      address,
						ImportState:       true,
						ImportStateVerify: true,
					},
					{
						Config: dataConfig,
						Check: resource.ComposeAggregateTestCheckFunc(
							resource.TestCheckResourceAttr("data.zillizcloud_customer_managed_encryption_keys.test", "total", "1"),
							resource.TestCheckResourceAttr("data.zillizcloud_customer_managed_encryption_key.test", "region_id", region),
							resource.TestCheckResourceAttr("data.zillizcloud_customer_managed_encryption_key_validation.test", "success", "true"),
						),
					},
					{
						Config:   dataConfig,
						PlanOnly: true,
					},
					{
						PreConfig: func() {
							api.mu.Lock()
							api.keys["kms-1"].Status = "UNAVAILABLE"
							api.keys["kms-1"].Message = "Key disabled"
							api.mu.Unlock()
						},
						Config:   dataConfig,
						PlanOnly: true,
					},
					{
						Config: strings.ReplaceAll(config, firstKey, secondKey),
						Check:  resource.TestCheckResourceAttr(address, "id", "kms-2"),
					},
				},
			})

			api.mu.Lock()
			defer api.mu.Unlock()
			require.Equal(t, 2, api.creates)
			require.Equal(t, 2, api.deletes)
			require.Empty(t, api.keys)
		})
	}
}

func TestCMEKTerraformAuthorizationMaterials(t *testing.T) {
	for _, region := range []string{"aws-us-west-2", "gcp-us-west1", "az-eastus"} {
		t.Run(region, func(t *testing.T) {
			api, server, _ := newCmekTestAPI(t)
			config := cmekProviderConfig(server.URL) + fmt.Sprintf(`resource "zillizcloud_customer_managed_encryption_key_authorization_materials" "test" {
  project_id = "proj-test"
  region_id  = %q
}
`, region)

			address := "zillizcloud_customer_managed_encryption_key_authorization_materials.test"
			checks := []resource.TestCheckFunc{
				resource.TestCheckResourceAttr(address, "id", "proj-test/"+region),
				resource.TestCheckNoResourceAttr(address, "permission.#"),
			}
			if strings.HasPrefix(region, "gcp-") {
				checks = append(checks,
					resource.TestCheckResourceAttr(address, "recommended_roles.#", "2"),
					resource.TestCheckResourceAttr(address, "recommended_roles.0", "roles/cloudkms.cryptoKeyEncrypterDecrypter"),
					resource.TestCheckResourceAttr(address, "recommended_roles.1", "roles/cloudkms.viewer"),
				)
			} else {
				checks = append(checks, resource.TestCheckNoResourceAttr(address, "recommended_roles.#"))
			}
			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: TestAccProtoV6ProviderFactories,
				Steps: []resource.TestStep{
					{
						Config:             config,
						PlanOnly:           true,
						ExpectNonEmptyPlan: true,
					},
					{
						Config: config,
						Check:  resource.ComposeAggregateTestCheckFunc(checks...),
					},
					{
						Config:   config,
						PlanOnly: true,
					},
					{
						RefreshState: true,
					},
				},
			})

			api.mu.Lock()
			defer api.mu.Unlock()
			require.Equal(t, 1, api.prepares, "preparation must run once, only during apply")
			require.Zero(t, api.creates)
			require.Zero(t, api.deletes)
		})
	}
}

func TestCMEKCreateRefreshFailureRecoversWithoutReplace(t *testing.T) {
	api, server, _ := newCmekTestAPI(t)
	// Fail only the immediate post-create GET; subsequent refresh/plan reads succeed.
	api.readCode = 27
	api.readFailOnce = true

	config := cmekProviderConfig(server.URL) + fmt.Sprintf(`resource "zillizcloud_customer_managed_encryption_key" "test" {
  project_id     = "proj-test"
  region_id      = "aws-us-west-2"
  key_identifier = %q
  external_cred = {
    role_arn = "arn:aws:iam::123456789012:role/cmek"
  }
}
`, cmekSampleKey("aws-us-west-2", false))

	address := "zillizcloud_customer_managed_encryption_key.test"
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: TestAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				// Create succeeds with warning (not tainted), then Terraform's post-apply refresh plan is a no-op.
				Config: config,
				Check:  resource.TestCheckResourceAttr(address, "id", "kms-1"),
			},
			{
				Config:   config,
				PlanOnly: true,
			},
			{
				RefreshState: true,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(address, "id", "kms-1"),
					resource.TestCheckResourceAttr(address, "status", "AVAILABLE"),
					resource.TestCheckResourceAttr(address, "external_cred.external_id", "proj-test"),
				),
			},
		},
	})

	api.mu.Lock()
	defer api.mu.Unlock()
	require.GreaterOrEqual(t, api.reads, 2, "must exercise both the failed post-create GET and recovery reads")
	require.Equal(t, 1, api.creates, "recovering read permission must not recreate the registration")
	require.Equal(t, 1, api.deletes, "only final test destroy should delete the registration")
}

func TestCMEKInvalidKeyRejectsBeforeDelete(t *testing.T) {
	api, server, _ := newCmekTestAPI(t)
	validConfig := cmekProviderConfig(server.URL) + fmt.Sprintf(`resource "zillizcloud_customer_managed_encryption_key" "test" {
  project_id     = "proj-test"
  region_id      = "aws-us-west-2"
  key_identifier = %q
  external_cred = {
    role_arn = "arn:aws:iam::123456789012:role/cmek"
  }
}
`, cmekSampleKey("aws-us-west-2", false))

	invalidConfig := cmekProviderConfig(server.URL) + `resource "zillizcloud_customer_managed_encryption_key" "test" {
  project_id     = "proj-test"
  region_id      = "aws-us-west-2"
  key_identifier = "invalid-key"
  external_cred = {
    role_arn = "arn:aws:iam::123456789012:role/cmek"
  }
}
`

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: TestAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: validConfig,
				Check:  resource.TestCheckResourceAttr("zillizcloud_customer_managed_encryption_key.test", "id", "kms-1"),
			},
			{
				Config:      invalidConfig,
				ExpectError: regexp.MustCompile("Invalid AWS KMS key identifier"),
			},
			{
				PreConfig: func() {
					api.mu.Lock()
					defer api.mu.Unlock()
					require.Equal(t, 0, api.deletes, "invalid replacement key must fail before deleting the existing registration")
					require.Equal(t, 1, api.creates)
				},
				Config:   validConfig,
				PlanOnly: true,
			},
		},
	})
}

func TestCMEKIncompleteGetResponsePreservesState(t *testing.T) {
	api, server, _ := newCmekTestAPI(t)
	config := cmekProviderConfig(server.URL) + fmt.Sprintf(`resource "zillizcloud_customer_managed_encryption_key" "test" {
  project_id     = "proj-test"
  region_id      = "aws-us-west-2"
  key_identifier = %q
  external_cred = {
    role_arn = "arn:aws:iam::123456789012:role/cmek"
  }
}
`, cmekSampleKey("aws-us-west-2", false))

	var savedCred *zilliz.CustomerManagedEncryptionKeyCredential
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: TestAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: config,
				Check:  resource.TestCheckResourceAttr("zillizcloud_customer_managed_encryption_key.test", "id", "kms-1"),
			},
			{
				PreConfig: func() {
					api.mu.Lock()
					savedCred = api.keys["kms-1"].ExternalCred
					api.keys["kms-1"].ExternalCred = &zilliz.CustomerManagedEncryptionKeyCredential{}
					api.mu.Unlock()
				},
				Config:      config,
				PlanOnly:    true,
				ExpectError: regexp.MustCompile("incomplete customer-managed encryption key response"),
			},
			{
				PreConfig: func() {
					api.mu.Lock()
					api.keys["kms-1"].ExternalCred = savedCred
					require.Equal(t, 0, api.deletes)
					require.Equal(t, 1, api.creates)
					api.mu.Unlock()
				},
				Config:   config,
				PlanOnly: true,
			},
		},
	})
}

func TestCMEKPreparedGCPNullOptionalReference(t *testing.T) {
	api, server, _ := newCmekTestAPI(t)
	// On an AWS authorization_materials resource, gcp_project_id is unknown at plan
	// and resolves to null at apply. Referencing it in GCP preparation with
	// service_account_email omitted must succeed once resolved to null.
	config := cmekProviderConfig(server.URL) + `resource "zillizcloud_customer_managed_encryption_key_authorization_materials" "aws" {
  project_id = "proj-test"
  region_id  = "aws-us-west-2"
}
resource "zillizcloud_customer_managed_encryption_key_authorization_materials" "gcp" {
  project_id = "proj-test"
  region_id  = "gcp-us-west1"
  external_cred = {
    gcp_project_id = zillizcloud_customer_managed_encryption_key_authorization_materials.aws.gcp_project_id
  }
}
`

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: TestAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:             config,
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
			{
				Config: config,
				Check:  resource.TestCheckResourceAttr("zillizcloud_customer_managed_encryption_key_authorization_materials.gcp", "gcp_project_id", "identity-project"),
			},
			{
				Config:   config,
				PlanOnly: true,
			},
		},
	})

	api.mu.Lock()
	defer api.mu.Unlock()
	require.Equal(t, 2, api.prepares)
}

func TestCMEKValidationBlocksRegistration(t *testing.T) {
	api, server, _ := newCmekTestAPI(t)
	api.negativeValidation = true

	config := cmekProviderConfig(server.URL) + fmt.Sprintf(`locals {
  cmek_aws = {
    project_id     = "proj-test"
    region_id      = "aws-us-west-2"
    key_identifier = %q
    external_cred = {
      role_arn = "arn:aws:iam::123456789012:role/cmek"
    }
  }
}

data "zillizcloud_customer_managed_encryption_key_validation" "example" {
  project_id     = local.cmek_aws.project_id
  region_id      = local.cmek_aws.region_id
  key_identifier = local.cmek_aws.key_identifier
  external_cred  = local.cmek_aws.external_cred

  lifecycle {
    postcondition {
      condition     = self.success
      error_message = self.message
    }
  }
}

resource "zillizcloud_customer_managed_encryption_key" "validated" {
  project_id     = local.cmek_aws.project_id
  region_id      = local.cmek_aws.region_id
  key_identifier = local.cmek_aws.key_identifier
  external_cred  = local.cmek_aws.external_cred

  depends_on = [data.zillizcloud_customer_managed_encryption_key_validation.example]
}
`, cmekSampleKey("aws-us-west-2", false))

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: TestAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:      config,
				ExpectError: regexp.MustCompile("Cloud identity cannot use key"),
			},
		},
	})

	api.mu.Lock()
	defer api.mu.Unlock()
	require.Zero(t, api.creates, "failed validation postcondition must block registration POST")
}

func TestCMEKResourceFailureState(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name string
		code int
		http int
		gone bool
	}{
		{name: "business deleted", code: 63254, gone: true},
		{name: "permission denied", code: 27, gone: false},
		{name: "gateway404", http: http.StatusNotFound, gone: false},
		{name: "unavailable", gone: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			api, _, client := newCmekTestAPI(t)
			key := cmekFixture("aws-us-west-2")
			key.Status = "UNAVAILABLE"
			api.keys[key.IntegrationID] = key
			api.readCode = tc.code
			api.readHTTP = tc.http

			r := &CustomerManagedEncryptionKeyResource{client: client}
			var schemaResponse fwresource.SchemaResponse
			r.Schema(ctx, fwresource.SchemaRequest{}, &schemaResponse)

			var data customerManagedEncryptionKeyModel
			require.False(t, data.populate(key).HasError())
			state := tfsdk.State{Schema: schemaResponse.Schema}
			require.False(t, state.Set(ctx, &data).HasError())

			response := fwresource.ReadResponse{State: state}
			r.Read(ctx, fwresource.ReadRequest{State: state}, &response)
			require.Equal(t, tc.gone, response.State.Raw.IsNull())
			require.Equal(t, !tc.gone && (tc.code != 0 || tc.http != 0), response.Diagnostics.HasError())
		})
	}

	t.Run("create succeeds refresh fails warns without taint", func(t *testing.T) {
		api, _, client := newCmekTestAPI(t)
		api.readCode = 27

		r := &CustomerManagedEncryptionKeyResource{client: client}
		var schemaResponse fwresource.SchemaResponse
		r.Schema(ctx, fwresource.SchemaRequest{}, &schemaResponse)

		var data customerManagedEncryptionKeyModel
		require.False(t, data.populate(cmekFixture("aws-us-west-2")).HasError())
		data.ID = types.StringUnknown()

		plan := tfsdk.Plan{Schema: schemaResponse.Schema}
		require.False(t, plan.Set(ctx, &data).HasError())

		response := fwresource.CreateResponse{State: tfsdk.State{Schema: schemaResponse.Schema}}
		r.Create(ctx, fwresource.CreateRequest{Plan: plan}, &response)
		require.False(t, response.Diagnostics.HasError())
		require.Equal(t, 1, response.Diagnostics.WarningsCount())

		var saved customerManagedEncryptionKeyModel
		require.False(t, response.State.Get(ctx, &saved).HasError())
		require.Equal(t, "kms-1", saved.ID.ValueString())
		require.Equal(t, 1, api.creates)
	})

	t.Run("in use delete", func(t *testing.T) {
		api, _, client := newCmekTestAPI(t)
		api.deleteCode = 63253

		r := &CustomerManagedEncryptionKeyResource{client: client}
		var schemaResponse fwresource.SchemaResponse
		r.Schema(ctx, fwresource.SchemaRequest{}, &schemaResponse)

		var data customerManagedEncryptionKeyModel
		require.False(t, data.populate(cmekFixture("aws-us-west-2")).HasError())
		state := tfsdk.State{Schema: schemaResponse.Schema}
		require.False(t, state.Set(ctx, &data).HasError())

		response := fwresource.DeleteResponse{State: state}
		r.Delete(ctx, fwresource.DeleteRequest{State: state}, &response)
		require.True(t, response.Diagnostics.HasError())
		require.False(t, response.State.Raw.IsNull())
	})
}

func TestCMEKTerraformPaginationAndValidation(t *testing.T) {
	api, server, _ := newCmekTestAPI(t)
	for i := 0; i < 101; i++ {
		key := cmekFixture("aws-us-west-2")
		key.IntegrationID = fmt.Sprintf("kms-%03d", i)
		api.keys[key.IntegrationID] = key
	}
	api.negativeValidation = true

	config := cmekProviderConfig(server.URL) + fmt.Sprintf(`data "zillizcloud_customer_managed_encryption_keys" "test" {
  project_id = "proj-test"
  region_id  = "aws-us-west-2"
}
data "zillizcloud_customer_managed_encryption_key_validation" "test" {
  project_id     = "proj-test"
  region_id      = "aws-us-west-2"
  key_identifier = %q
  external_cred = {
    role_arn = "arn:aws:iam::123456789012:role/cmek"
  }
}
`, cmekSampleKey("aws-us-west-2", false))

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: TestAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: config,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("data.zillizcloud_customer_managed_encryption_keys.test", "total", "101"),
					resource.TestCheckResourceAttr("data.zillizcloud_customer_managed_encryption_keys.test", "customer_managed_encryption_keys.#", "101"),
					resource.TestCheckResourceAttr("data.zillizcloud_customer_managed_encryption_key_validation.test", "success", "false"),
					resource.TestCheckResourceAttr("data.zillizcloud_customer_managed_encryption_key_validation.test", "message", "Cloud identity cannot use key"),
				),
			},
			{
				PreConfig: func() {
					api.mu.Lock()
					api.badPagination = true
					api.mu.Unlock()
				},
				Config:      config,
				PlanOnly:    true,
				ExpectError: regexp.MustCompile("Inconsistent CMEK pagination"),
			},
		},
	})
}

func TestCMEKDataSourceInputValidation(t *testing.T) {
	_, server, _ := newCmekTestAPI(t)
	cases := []struct {
		name   string
		config string
	}{
		{
			name: "empty id on describe",
			config: cmekProviderConfig(server.URL) + `data "zillizcloud_customer_managed_encryption_key" "test" {
  id = ""
}
`,
		},
		{
			name: "empty project_id on list",
			config: cmekProviderConfig(server.URL) + `data "zillizcloud_customer_managed_encryption_keys" "test" {
  project_id = ""
}
`,
		},
		{
			name: "empty key_identifier on validate",
			config: cmekProviderConfig(server.URL) + `data "zillizcloud_customer_managed_encryption_key_validation" "test" {
  project_id     = "proj-test"
  region_id      = "aws-us-west-2"
  key_identifier = ""
  external_cred = {
    role_arn = "arn:aws:iam::123456789012:role/cmek"
  }
}
`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: TestAccProtoV6ProviderFactories,
				Steps: []resource.TestStep{
					{
						Config:      tc.config,
						PlanOnly:    true,
						ExpectError: regexp.MustCompile("Invalid Attribute Value Length"),
					},
				},
			})
		})
	}
}

func TestCMEKCredentialValidation(t *testing.T) {
	cases := []struct {
		name          string
		region        string
		keyIdentifier types.String
		credential    *zilliz.CustomerManagedEncryptionKeyCredential
		preparation   bool
		wantError     bool
	}{
		{name: "aws", region: "aws-us-west-2", keyIdentifier: types.StringValue(cmekSampleKey("aws-us-west-2", false)), credential: cmekFixture("aws-us-west-2").ExternalCred},
		{name: "aws cn partition", region: "aws-cn-northwest-1", keyIdentifier: types.StringValue("arn:aws-cn:kms:cn-northwest-1:123456789012:key/12345678-1234-1234-1234-123456789012"), credential: cmekFixture("aws-us-west-2").ExternalCred},
		{name: "aws wrong region", region: "aws-us-west-2", keyIdentifier: types.StringValue(cmekSampleKey("aws-us-east-1", false)), credential: cmekFixture("aws-us-west-2").ExternalCred, wantError: true},
		{name: "aws invalid key", region: "aws-us-west-2", keyIdentifier: types.StringValue("invalid-key"), credential: cmekFixture("aws-us-west-2").ExternalCred, wantError: true},
		{name: "gcp", region: "gcp-us-west1", keyIdentifier: types.StringValue(cmekSampleKey("gcp-us-west1", false)), credential: cmekFixture("gcp-us-west1").ExternalCred},
		{name: "gcp wrong region", region: "gcp-us-west1", keyIdentifier: types.StringValue(cmekSampleKey("gcp-us-central1", false)), credential: cmekFixture("gcp-us-west1").ExternalCred, wantError: true},
		{name: "azure", region: "az-eastus", keyIdentifier: types.StringValue(cmekSampleKey("az-eastus", false)), credential: cmekFixture("az-eastus").ExternalCred},
		{name: "azure versioned key rejected", region: "az-eastus", keyIdentifier: types.StringValue("https://example.vault.azure.net/keys/example/12345678901234567890123456789012"), credential: cmekFixture("az-eastus").ExternalCred, wantError: true},
		{name: "mixed", region: "aws-us-west-2", keyIdentifier: types.StringValue(cmekSampleKey("aws-us-west-2", false)), credential: cmekFixture("gcp-us-west1").ExternalCred, wantError: true},
		{name: "missing", region: "aws-us-west-2", keyIdentifier: types.StringValue(cmekSampleKey("aws-us-west-2", false)), credential: nil, wantError: true},
		{name: "prepare no credential", region: "gcp-us-west1", keyIdentifier: types.StringNull(), credential: nil, preparation: true},
		{name: "gcp incomplete reuse", region: "gcp-us-west1", keyIdentifier: types.StringNull(), credential: &zilliz.CustomerManagedEncryptionKeyCredential{GCPProjectID: "identity-project"}, preparation: true, wantError: true},
		{name: "unsupported cloud", region: "ali-cn-hangzhou", keyIdentifier: types.StringNull(), credential: nil, preparation: true, wantError: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			value, diags := cmekCredentialValue(tc.credential)
			validateCmekConfiguration(types.StringValue(tc.region), tc.keyIdentifier, value, tc.preparation, &diags)
			require.Equal(t, tc.wantError, diags.HasError())
		})
	}

	// Unknown references must survive planning, then be validated when resolved.
	value := types.ObjectUnknown(cmekCredentialTypes)
	var diags fwresource.ValidateConfigResponse
	validateCmekConfiguration(types.StringUnknown(), types.StringUnknown(), value, false, &diags.Diagnostics)
	require.False(t, diags.Diagnostics.HasError())

	value = types.ObjectValueMust(cmekCredentialTypes, map[string]attr.Value{
		"role_arn":              types.StringUnknown(),
		"external_id":           types.StringNull(),
		"gcp_project_id":        types.StringNull(),
		"service_account_email": types.StringNull(),
		"client_id":             types.StringNull(),
		"tenant_id":             types.StringNull(),
	})
	validateCmekConfiguration(types.StringValue("aws-us-west-2"), types.StringUnknown(), value, false, &diags.Diagnostics)
	require.False(t, diags.Diagnostics.HasError())

	// Unknown GCP project reference with omitted service account email must be deferred to apply.
	value = types.ObjectValueMust(cmekCredentialTypes, map[string]attr.Value{
		"role_arn":              types.StringNull(),
		"external_id":           types.StringNull(),
		"gcp_project_id":        types.StringUnknown(),
		"service_account_email": types.StringNull(),
		"client_id":             types.StringNull(),
		"tenant_id":             types.StringNull(),
	})
	validateCmekConfiguration(types.StringValue("gcp-us-west1"), types.StringNull(), value, true, &diags.Diagnostics)
	require.False(t, diags.Diagnostics.HasError())
}

func TestCMEKTerraformPreparedGCPIdentity(t *testing.T) {
	api, server, _ := newCmekTestAPI(t)
	config := cmekProviderConfig(server.URL) + `resource "zillizcloud_customer_managed_encryption_key_authorization_materials" "test" {
  project_id = "proj-test"
  region_id  = "gcp-us-west1"
}
resource "zillizcloud_customer_managed_encryption_key" "test" {
  project_id     = "proj-test"
  region_id      = "gcp-us-west1"
  key_identifier = "projects/key-project/locations/us-west1/keyRings/example/cryptoKeys/example"
  external_cred = {
    gcp_project_id        = zillizcloud_customer_managed_encryption_key_authorization_materials.test.gcp_project_id
    service_account_email = zillizcloud_customer_managed_encryption_key_authorization_materials.test.google_cloud_service_account
  }
}
`

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: TestAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: config,
				Check:  resource.TestCheckResourceAttr("zillizcloud_customer_managed_encryption_key.test", "external_cred.service_account_email", "cmek@identity-project.iam.gserviceaccount.com"),
			},
			{
				Config:   config,
				PlanOnly: true,
			},
		},
	})

	api.mu.Lock()
	defer api.mu.Unlock()
	require.Equal(t, 1, api.prepares)
	require.Equal(t, 1, api.creates)
	require.Equal(t, 1, api.deletes)
}

func TestCMEKTerraformAuthorizationRolesFromBackend(t *testing.T) {
	for _, roles := range [][]string{
		{"projects/key-project/roles/cmekCustom"},
		{"roles/cloudkms.viewer", "roles/cloudkms.cryptoKeyEncrypter", "roles/cloudkms.cryptoKeyDecrypter"},
	} {
		t.Run(fmt.Sprintf("%d roles", len(roles)), func(t *testing.T) {
			api, server, _ := newCmekTestAPI(t)
			api.authorizationMaterials = map[string]any{
				"googleCloudServiceAccount": "cmek@identity-project.iam.gserviceaccount.com",
				"gcpProjectId":              "identity-project",
				"recommendedRoles":          roles,
			}
			address := "zillizcloud_customer_managed_encryption_key_authorization_materials.test"
			checks := []resource.TestCheckFunc{
				resource.TestCheckResourceAttr(address, "recommended_roles.#", strconv.Itoa(len(roles))),
				resource.TestCheckNoResourceAttr(address, "permission.#"),
			}
			for i, role := range roles {
				checks = append(checks, resource.TestCheckResourceAttr(address, fmt.Sprintf("recommended_roles.%d", i), role))
			}
			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: TestAccProtoV6ProviderFactories,
				Steps: []resource.TestStep{{
					Config: cmekProviderConfig(server.URL) + `resource "zillizcloud_customer_managed_encryption_key_authorization_materials" "test" {
  project_id = "proj-test"
  region_id  = "gcp-us-west1"
}
`,
					Check: resource.ComposeAggregateTestCheckFunc(checks...),
				}},
			})
			api.mu.Lock()
			defer api.mu.Unlock()
			require.Equal(t, 1, api.prepares)
		})
	}
}

func TestCMEKTerraformAuthorizationRequiresRoles(t *testing.T) {
	for _, tc := range []struct {
		name  string
		roles []string
	}{
		{name: "missing"},
		{name: "empty list", roles: []string{}},
		{name: "empty entry", roles: []string{""}},
		{name: "blank entry", roles: []string{" \t"}},
		{name: "partial list", roles: []string{"roles/cloudkms.viewer", ""}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			api, server, _ := newCmekTestAPI(t)
			api.authorizationMaterials = map[string]any{
				"googleCloudServiceAccount": "cmek@identity-project.iam.gserviceaccount.com",
				"gcpProjectId":              "identity-project",
				// The old permission list must not substitute for missing roles.
				"permission": []string{"cloudkms.cryptoKeys.get"},
			}
			if tc.roles != nil {
				api.authorizationMaterials["recommendedRoles"] = tc.roles
			}
			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: TestAccProtoV6ProviderFactories,
				Steps: []resource.TestStep{{
					Config: cmekProviderConfig(server.URL) + `resource "zillizcloud_customer_managed_encryption_key_authorization_materials" "test" {
  project_id = "proj-test"
  region_id  = "gcp-us-west1"
}
`,
					ExpectError: regexp.MustCompile("Incomplete CMEK authorization materials"),
				}},
			})
			api.mu.Lock()
			defer api.mu.Unlock()
			require.Equal(t, 1, api.prepares, "invalid guidance must not trigger automatic preparation retries")
			require.Zero(t, api.creates)
		})
	}
}

func TestCMEKTerraformLegacyAuthorizationSnapshotDoesNotPrepare(t *testing.T) {
	api, server, _ := newCmekTestAPI(t)
	workingDir := t.TempDir()
	address := "zillizcloud_customer_managed_encryption_key_authorization_materials.test"
	checks := resource.ComposeAggregateTestCheckFunc(
		resource.TestCheckResourceAttr(address, "permission.0", "cloudkms.cryptoKeys.get"),
		resource.TestCheckResourceAttr(address, "google_cloud_service_account", "saved@identity-project.iam.gserviceaccount.com"),
		resource.TestCheckNoResourceAttr(address, "recommended_roles.#"),
		resource.TestCheckOutput("legacy_permission", "cloudkms.cryptoKeys.get"),
	)
	config := cmekProviderConfig(server.URL) + `resource "zillizcloud_customer_managed_encryption_key_authorization_materials" "test" {
  project_id = "proj-test"
  region_id  = "gcp-us-west1"
}
output "legacy_permission" {
  value = zillizcloud_customer_managed_encryption_key_authorization_materials.test.permission[0]
}
`
	resource.UnitTest(t, resource.TestCase{
		WorkingDir:               workingDir,
		ProtoV6ProviderFactories: TestAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				PreConfig: func() {
					// Seed a real pre-roles snapshot with the new attribute absent.
					dirs, err := filepath.Glob(filepath.Join(workingDir, "work*"))
					require.NoError(t, err)
					require.Len(t, dirs, 1)
					state := `{
  "version": 4,
  "terraform_version": "1.11.0",
  "serial": 1,
  "lineage": "ecbc5b15-8a25-40df-8be2-78ce27cc34ff",
  "outputs": {"legacy_permission": {"value": "cloudkms.cryptoKeys.get", "type": "string"}},
  "resources": [{
    "mode": "managed",
    "type": "zillizcloud_customer_managed_encryption_key_authorization_materials",
    "name": "test",
    "provider": "provider[\"registry.terraform.io/hashicorp/zillizcloud\"]",
    "instances": [{
      "schema_version": 0,
      "attributes": {
        "id": "proj-test/gcp-us-west1",
        "project_id": "proj-test",
        "region_id": "gcp-us-west1",
        "key_identifier": null,
        "external_cred": null,
        "iam_policy": null,
        "trust_policy": null,
        "zilliz_account": null,
        "external_id": null,
        "permission": ["cloudkms.cryptoKeys.get"],
        "google_cloud_service_account": "saved@identity-project.iam.gserviceaccount.com",
        "gcp_project_id": "identity-project",
        "credential": null
      },
      "sensitive_attributes": []
    }]
  }]
}`
					require.NoError(t, os.WriteFile(filepath.Join(dirs[0], "terraform.tfstate"), []byte(state), 0600))
				},
				Config:   config,
				PlanOnly: true,
			},
			{RefreshState: true, Check: checks},
			{Config: config, Check: checks},
		},
	})
	api.mu.Lock()
	defer api.mu.Unlock()
	require.Zero(t, api.prepares, "plan, refresh, no-op apply and destroy must preserve the saved snapshot without POST")
	require.Empty(t, api.requests)
}

func TestCMEKTerraformMalformedIdentityRejectedBeforeDelete(t *testing.T) {
	for _, tc := range []struct {
		name        string
		region      string
		validCred   string
		invalidCred string
		wantError   string
	}{
		{
			name:        "AWS malformed role_arn",
			region:      "aws-us-east-2",
			validCred:   `role_arn = "arn:aws:iam::123456789012:role/cmek"`,
			invalidCred: `role_arn = "bad-role"`,
			wantError:   "Invalid AWS IAM role ARN",
		},
		{
			name:   "Azure malformed client_id",
			region: "az-eastus",
			validCred: `client_id = "11111111-1111-1111-1111-111111111111"
    tenant_id = "22222222-2222-2222-2222-222222222222"`,
			invalidCred: `client_id = "not-a-uuid"
    tenant_id = "22222222-2222-2222-2222-222222222222"`,
			wantError: "Invalid Azure identity UUID",
		},
		{
			name:   "Azure malformed tenant_id",
			region: "az-eastus",
			validCred: `client_id = "11111111-1111-1111-1111-111111111111"
    tenant_id = "22222222-2222-2222-2222-222222222222"`,
			invalidCred: `client_id = "11111111-1111-1111-1111-111111111111"
    tenant_id = "bad-tenant"`,
			wantError: "Invalid Azure identity UUID",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			api, server, _ := newCmekTestAPI(t)
			key := cmekSampleKey(tc.region, false)
			makeConfig := func(cred string) string {
				return cmekProviderConfig(server.URL) + fmt.Sprintf(`resource "zillizcloud_customer_managed_encryption_key" "test" {
  project_id     = "proj-test"
  region_id      = %q
  key_identifier = %q
  external_cred = {
    %s
  }
}
`, tc.region, key, cred)
			}

			deletesDuringMalformedStep := 0
			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: TestAccProtoV6ProviderFactories,
				Steps: []resource.TestStep{
					{
						Config: makeConfig(tc.validCred),
						Check:  resource.TestCheckResourceAttr("zillizcloud_customer_managed_encryption_key.test", "id", "kms-1"),
					},
					{
						Config:      makeConfig(tc.invalidCred),
						ExpectError: regexp.MustCompile(tc.wantError),
					},
					{
						PreConfig: func() {
							api.mu.Lock()
							deletesDuringMalformedStep = api.deletes
							api.mu.Unlock()
						},
						Config:   makeConfig(tc.validCred),
						PlanOnly: true,
					},
				},
			})

			api.mu.Lock()
			defer api.mu.Unlock()
			require.Zero(t, deletesDuringMalformedStep, "malformed identity must fail at validate/plan time with zero DELETE calls")
			require.Equal(t, 1, api.creates, "only initial registration should be created")
			require.Equal(t, 1, api.deletes, "only final test teardown should delete the registration")
		})
	}
}
