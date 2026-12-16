package cluster_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/stretchr/testify/assert"
	"github.com/zilliztech/terraform-provider-zillizcloud/internal/provider"
)

const keyClusterAddress = "zillizcloud_cluster.test"

func keyClusterConfig(server *httptest.Server, region, attributes string) string {
	return versionTestProvider(server) + fmt.Sprintf(`
resource "zillizcloud_cluster" "test" {
  cluster_name   = "key-test"
  project_id     = "project-1"
  region_id      = %q
  plan           = "Enterprise"
  cu_size        = 1
  desired_status = "RUNNING"
  %s
}
`, region, attributes)
}

// All requests stay inside this server. Unexpected mutations fail the test,
// including a resize attempted before an immutable-key diagnostic.
func keyClusterServer(t *testing.T, region, key string, creates *atomic.Int32, omitKey *atomic.Bool) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "POST /v2/clusters/createDedicated":
			creates.Add(1)
			var body map[string]json.RawMessage
			assert.NoError(t, json.NewDecoder(r.Body).Decode(&body), "decode create")
			assert.NotContains(t, body, "awsCseKeyArn", "REST payload must not contain awsCseKeyArn")
			if key == "" {
				if value, ok := body["keyIdentifier"]; ok {
					assert.Equal(t, "null", string(value), "unencrypted create keyIdentifier")
				}
			} else {
				assert.JSONEq(t, fmt.Sprintf("%q", key), string(body["keyIdentifier"]), "create keyIdentifier")
			}
			writeVersionTestResponse(t, w, map[string]string{"clusterId": "in01-key", "username": "db_admin", "password": "test", "prompt": "created"})
		case "GET /v2/clusters/in01-key":
			data := map[string]any{
				"clusterId": "in01-key", "clusterName": "key-test", "projectId": "project-1",
				"regionId": region, "plan": "Enterprise", "cuType": "Performance-optimized",
				"cuSize": 1, "replica": 1, "status": "RUNNING",
			}
			if key != "" && !omitKey.Load() {
				data["keyIdentifier"] = key
			}
			writeVersionTestResponse(t, w, data)
		case "GET /v2/clusters/in01-key/labels":
			writeVersionTestResponse(t, w, map[string]any{"labels": map[string]string{}})
		case "DELETE /v2/clusters/in01-key/drop":
			writeVersionTestResponse(t, w, nil)
		default:
			assert.Fail(t, "unexpected request", "%s %s", r.Method, r.URL)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	return server
}

func TestTerraformClusterKeyIdentifierAliases(t *testing.T) {
	for _, tc := range []struct{ name, region, key, initial string }{
		{"AWS legacy", "aws-us-east-2", "arn:aws:kms:us-east-2:123456789012:key/test", "aws_cse_key_arn"},
		{"Azure", "az-westus3", "https://example.vault.azure.net/keys/key", "key_identifier"},
		{"GCP", "gcp-us-west1", "projects/test/locations/us-west1/keyRings/test/cryptoKeys/test", "key_identifier"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var creates atomic.Int32
			var omitKey atomic.Bool
			// Old describe responses omitted the key; configured state must survive.
			omitKey.Store(true)
			server := keyClusterServer(t, tc.region, tc.key, &creates, &omitKey)
			config := func(attrs string) string { return keyClusterConfig(server, tc.region, attrs) }
			check := resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr(keyClusterAddress, "key_identifier", tc.key),
				resource.TestCheckResourceAttr(keyClusterAddress, "aws_cse_key_arn", tc.key),
			)
			noop := resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
				plancheck.ExpectResourceAction(keyClusterAddress, plancheck.ResourceActionNoop),
			}}
			update := resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
				plancheck.ExpectResourceAction(keyClusterAddress, plancheck.ResourceActionUpdate),
			}}
			generic := fmt.Sprintf("key_identifier = %q", tc.key)
			legacy := fmt.Sprintf("aws_cse_key_arn = %q", tc.key)
			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: provider.TestAccProtoV6ProviderFactories,
				Steps: []resource.TestStep{
					{Config: config(fmt.Sprintf("%s = %q", tc.initial, tc.key)), Check: check},
					{Config: config(generic), ConfigPlanChecks: noop, Check: check},
					{Config: config(legacy), ConfigPlanChecks: noop, Check: check},
					{Config: config(generic + "\n" + legacy), ConfigPlanChecks: noop, Check: check},
					// API omission during refresh cannot erase a known encryption key.
					{Config: config(""), ConfigPlanChecks: noop, Check: check},
					{
						PreConfig: func() { omitKey.Store(false) }, Config: config(generic),
						ConfigPlanChecks: noop, Check: check,
					},
					{
						ResourceName: keyClusterAddress, ImportState: true,
						ImportStateId: "in01-key," + tc.region, ImportStateVerify: true,
						ImportStateVerifyIgnore: []string{"password", "prompt", "username", "timeouts"},
					},
					{
						Config:           strings.Replace(config(`key_identifier = "different-key"`), "cu_size        = 1", "cu_size        = 2", 1),
						ConfigPlanChecks: update, ExpectError: regexp.MustCompile(`Cannot change cluster encryption key`),
					},
					{
						Config:           strings.Replace(config(`key_identifier = ""`), "cu_size        = 1", "cu_size        = 2", 1),
						ConfigPlanChecks: update, ExpectError: regexp.MustCompile(`Cannot change cluster encryption key`),
					},
				},
			})
			assert.EqualValues(t, 1, creates.Load(), "create requests")
		})
	}
}

func TestTerraformClusterWithoutKeyIdentifier(t *testing.T) {
	var creates atomic.Int32
	var omitKey atomic.Bool
	server := keyClusterServer(t, "aws-us-east-2", "", &creates, &omitKey)
	config := keyClusterConfig(server, "aws-us-east-2", "")
	check := resource.ComposeAggregateTestCheckFunc(
		resource.TestCheckNoResourceAttr(keyClusterAddress, "key_identifier"),
		resource.TestCheckNoResourceAttr(keyClusterAddress, "aws_cse_key_arn"),
	)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: provider.TestAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: config, Check: check},
			{Config: config, PlanOnly: true, Check: check},
			{
				ResourceName: keyClusterAddress, ImportState: true, ImportStateId: "in01-key,aws-us-east-2",
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"password", "prompt", "username", "timeouts"},
			},
		},
	})
}

func TestTerraformClusterKeyIdentifierConflictUnknown(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Fail(t, "invalid keys called API", "%s %s", r.Method, r.URL)
		http.NotFound(w, r)
	}))
	defer server.Close()
	config := func(legacy string) string {
		return keyClusterConfig(server, "aws-us-east-2", `key_identifier = "key-one"`+"\naws_cse_key_arn = "+legacy) + `
resource "terraform_data" "key" {
  input = "key-two"
}
`
	}
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: provider.TestAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: config(`"key-two"`), PlanOnly: true, ExpectError: regexp.MustCompile(`Conflicting cluster encryption keys`)},
			{Config: config(`terraform_data.key.output`), PlanOnly: true, ExpectNonEmptyPlan: true},
			{Config: config(`terraform_data.key.output`), ExpectError: regexp.MustCompile(`Conflicting cluster encryption keys`)},
		},
	})
}

func TestTerraformClusterUnknownMatchingKeyAliases(t *testing.T) {
	const key = "arn:aws:kms:us-east-2:123456789012:key/test"
	var creates atomic.Int32
	var omitKey atomic.Bool
	server := keyClusterServer(t, "aws-us-east-2", key, &creates, &omitKey)
	config := keyClusterConfig(server, "aws-us-east-2", fmt.Sprintf(`
  key_identifier  = %q
  aws_cse_key_arn  = terraform_data.key.output
`, key)) + fmt.Sprintf(`
resource "terraform_data" "key" {
  input = %q
}
`, key)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: provider.TestAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: config, PlanOnly: true, ExpectNonEmptyPlan: true},
			{
				Config: config,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(keyClusterAddress, "key_identifier", key),
					resource.TestCheckResourceAttr(keyClusterAddress, "aws_cse_key_arn", key),
				),
			},
			{Config: config, PlanOnly: true},
		},
	})
	assert.EqualValues(t, 1, creates.Load(), "create requests")
}

func TestTerraformClusterUnknownKeyChangeBlocksResize(t *testing.T) {
	const key = "arn:aws:kms:us-east-2:123456789012:key/test"
	var creates atomic.Int32
	var omitKey atomic.Bool
	server := keyClusterServer(t, "aws-us-east-2", key, &creates, &omitKey)
	initial := keyClusterConfig(server, "aws-us-east-2", fmt.Sprintf("key_identifier = %q", key))
	updated := keyClusterConfig(server, "aws-us-east-2", `key_identifier = terraform_data.key.output`) + `
resource "terraform_data" "key" {
  input = "different-key"
}
`
	updated = strings.Replace(updated, "cu_size        = 1", "cu_size        = 2", 1)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: provider.TestAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: initial},
			// Resolution is deferred until terraform_data has been applied.
			{Config: updated, PlanOnly: true, ExpectNonEmptyPlan: true},
			{Config: updated, ExpectError: regexp.MustCompile(`Cannot change cluster encryption key`)},
		},
	})
	assert.EqualValues(t, 1, creates.Load(), "create requests")
}

func TestTerraformClusterNonDedicatedKeyRejected(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Fail(t, "non-Dedicated key called API", "%s %s", r.Method, r.URL)
		http.NotFound(w, r)
	}))
	defer server.Close()
	for _, plan := range []string{"Free", "Serverless"} {
		t.Run(plan, func(t *testing.T) {
			config := strings.Replace(keyClusterConfig(server, "aws-us-east-2", `key_identifier = "test-key"`), `plan           = "Enterprise"`, fmt.Sprintf("plan           = %q", plan), 1)
			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: provider.TestAccProtoV6ProviderFactories,
				Steps: []resource.TestStep{{
					Config: config, PlanOnly: true,
					ExpectError: regexp.MustCompile(`Encryption key requires a Dedicated cluster`),
				}},
			})
		})
	}
}

func TestTerraformClusterReplacementAcceptsNewKey(t *testing.T) {
	for _, trigger := range []string{"project_id", "version", "explicit replace"} {
		t.Run(trigger, func(t *testing.T) {
			var mu sync.Mutex
			var creates, deletes int
			clusters := make(map[string]map[string]any)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				defer mu.Unlock()
				if r.Method == http.MethodPost && r.URL.Path == "/v2/clusters/createDedicated" {
					var body struct {
						Project string `json:"projectId"`
						Key     string `json:"keyIdentifier"`
						Version *struct {
							MilvusVersion string `json:"milvusVersion"`
						} `json:"version"`
					}
					assert.NoError(t, json.NewDecoder(r.Body).Decode(&body))
					creates++
					id := fmt.Sprintf("in01-key-%d", creates)
					wantKey, wantProject := "old-key", "project-1"
					if creates == 2 {
						wantKey = "new-key"
						if trigger == "project_id" {
							wantProject = "project-2"
						}
						assert.Equal(t, 1, deletes, "old cluster must be deleted before replacement creation")
					}
					assert.Equal(t, wantKey, body.Key, "new cluster create key")
					assert.Equal(t, wantProject, body.Project)
					version := "2.6.x"
					if body.Version != nil {
						version = body.Version.MilvusVersion
					}
					clusters[id] = map[string]any{
						"clusterId": id, "clusterName": "key-test", "projectId": body.Project,
						"regionId": "aws-us-east-2", "plan": "Enterprise", "cuType": "Performance-optimized",
						"cuSize": 1, "replica": 1, "status": "RUNNING", "keyIdentifier": body.Key,
						"milvusVersion": version,
					}
					writeVersionTestResponse(t, w, map[string]string{"clusterId": id, "username": "db_admin", "password": "test", "prompt": "created"})
					return
				}
				parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/v2/clusters/"), "/")
				cluster, exists := clusters[parts[0]]
				if r.Method == http.MethodGet && len(parts) == 1 && exists {
					writeVersionTestResponse(t, w, cluster)
					return
				}
				if r.Method == http.MethodGet && len(parts) == 2 && parts[1] == "labels" && exists {
					writeVersionTestResponse(t, w, map[string]any{"labels": map[string]string{}})
					return
				}
				if r.Method == http.MethodDelete && len(parts) == 2 && parts[1] == "drop" && exists {
					deletes++
					delete(clusters, parts[0])
					writeVersionTestResponse(t, w, nil)
					return
				}
				assert.Fail(t, "unexpected request during replacement", "%s %s", r.Method, r.URL)
				http.NotFound(w, r)
			}))
			defer server.Close()
			initial := keyClusterConfig(server, "aws-us-east-2", `aws_cse_key_arn = "old-key"`)
			updated := keyClusterConfig(server, "aws-us-east-2", `key_identifier = "new-key"`)
			switch trigger {
			case "project_id":
				updated = strings.Replace(updated, `project_id     = "project-1"`, `project_id     = "project-2"`, 1)
			case "version":
				initial = keyClusterConfig(server, "aws-us-east-2", `aws_cse_key_arn = "old-key"
  version = { milvus_version = "2.6.x", channel = "GA" }`)
				updated = keyClusterConfig(server, "aws-us-east-2", `key_identifier = "new-key"
  version = { milvus_version = "3.0.x", channel = "GA" }`)
			}
			replacement := resource.TestStep{
				Config: updated,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(keyClusterAddress, plancheck.ResourceActionDestroyBeforeCreate),
				}},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(keyClusterAddress, "id", "in01-key-2"),
					resource.TestCheckResourceAttr(keyClusterAddress, "key_identifier", "new-key"),
					resource.TestCheckResourceAttr(keyClusterAddress, "aws_cse_key_arn", "new-key"),
				),
			}
			if trigger == "explicit replace" {
				replacement.PreConfig = func() { t.Setenv("TF_CLI_ARGS_plan", "-replace="+keyClusterAddress) }
				// The CLI flag also requests a replacement in the post-apply plan.
				replacement.ExpectNonEmptyPlan = true
			}
			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: provider.TestAccProtoV6ProviderFactories,
				Steps: []resource.TestStep{
					{Config: initial},
					replacement,
				},
			})
			mu.Lock()
			defer mu.Unlock()
			assert.Equal(t, 2, creates, "replacement must create a new cluster")
			assert.Equal(t, 2, deletes, "replacement and teardown delete each cluster once")
		})
	}
}

func TestTerraformClusterReplacementOmittedKeyGuard(t *testing.T) {
	for _, tc := range []struct {
		name    string
		trigger string
	}{
		{name: "same project version change", trigger: "version"},
		{name: "cross project change", trigger: "project_id"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var mu sync.Mutex
			var creates, deletes int
			var createKeys []string
			clusters := make(map[string]map[string]any)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				defer mu.Unlock()
				if r.Method == http.MethodPost && r.URL.Path == "/v2/clusters/createDedicated" {
					var body struct {
						Project string  `json:"projectId"`
						Key     *string `json:"keyIdentifier"`
						Version *struct {
							MilvusVersion string `json:"milvusVersion"`
						} `json:"version"`
					}
					assert.NoError(t, json.NewDecoder(r.Body).Decode(&body))
					creates++
					key := ""
					if body.Key != nil {
						key = *body.Key
					}
					createKeys = append(createKeys, key)
					id := fmt.Sprintf("in01-guard-%d", creates)
					version := "2.6.x"
					if body.Version != nil {
						version = body.Version.MilvusVersion
					}
					cluster := map[string]any{
						"clusterId": id, "clusterName": "key-test", "projectId": body.Project,
						"regionId": "aws-us-east-2", "plan": "Enterprise", "cuType": "Performance-optimized",
						"cuSize": 1, "replica": 1, "status": "RUNNING", "milvusVersion": version,
					}
					if key != "" {
						cluster["keyIdentifier"] = key
					}
					clusters[id] = cluster
					writeVersionTestResponse(t, w, map[string]string{"clusterId": id, "username": "db_admin", "password": "test", "prompt": "created"})
					return
				}
				parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/v2/clusters/"), "/")
				cluster, exists := clusters[parts[0]]
				if r.Method == http.MethodGet && len(parts) == 1 && exists {
					writeVersionTestResponse(t, w, cluster)
					return
				}
				if r.Method == http.MethodGet && len(parts) == 2 && parts[1] == "labels" && exists {
					writeVersionTestResponse(t, w, map[string]any{"labels": map[string]string{}})
					return
				}
				if r.Method == http.MethodDelete && len(parts) == 2 && parts[1] == "drop" && exists {
					deletes++
					delete(clusters, parts[0])
					writeVersionTestResponse(t, w, nil)
					return
				}
				assert.Fail(t, "unexpected request", "%s %s", r.Method, r.URL)
				http.NotFound(w, r)
			}))
			defer server.Close()

			const oldKey = "arn:aws:kms:us-east-2:123456789012:key/old"
			initialAttrs := fmt.Sprintf("key_identifier = %q\n  version = { milvus_version = \"2.6.x\", channel = \"GA\" }", oldKey)
			omittedAttrs := `version = { milvus_version = "2.6.x", channel = "GA" }`
			replaceOmitted := keyClusterConfig(server, "aws-us-east-2", `version = { milvus_version = "3.0.x", channel = "GA" }`)
			replaceExplicitEmpty := keyClusterConfig(server, "aws-us-east-2", "key_identifier = \"\"\n  version = { milvus_version = \"3.0.x\", channel = \"GA\" }")
			if tc.trigger == "project_id" {
				replaceOmitted = strings.Replace(keyClusterConfig(server, "aws-us-east-2", omittedAttrs), `project_id     = "project-1"`, `project_id     = "project-2"`, 1)
				replaceExplicitEmpty = strings.Replace(keyClusterConfig(server, "aws-us-east-2", "key_identifier = \"\"\n  "+omittedAttrs), `project_id     = "project-1"`, `project_id     = "project-2"`, 1)
			}

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: provider.TestAccProtoV6ProviderFactories,
				Steps: []resource.TestStep{
					{Config: keyClusterConfig(server, "aws-us-east-2", initialAttrs)},
					// Omitting both key fields preserves CMEK during in-place no-op plans.
					{
						Config: keyClusterConfig(server, "aws-us-east-2", omittedAttrs),
						ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
							plancheck.ExpectResourceAction(keyClusterAddress, plancheck.ResourceActionNoop),
						}},
						Check: resource.TestCheckResourceAttr(keyClusterAddress, "key_identifier", oldKey),
					},
					// Triggering replacement while omitting key fields must fail at plan time before deleting the old cluster.
					{
						Config:      replaceOmitted,
						ExpectError: regexp.MustCompile(`Cluster replacement requires explicit encryption key choice`),
					},
					// Explicitly opting out with key_identifier = "" allows replacing with an unencrypted cluster.
					{
						Config: replaceExplicitEmpty,
						ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
							plancheck.ExpectResourceAction(keyClusterAddress, plancheck.ResourceActionDestroyBeforeCreate),
						}},
						Check: resource.ComposeAggregateTestCheckFunc(
							resource.TestCheckResourceAttr(keyClusterAddress, "id", "in01-guard-2"),
							resource.TestCheckResourceAttr(keyClusterAddress, "key_identifier", ""),
							resource.TestCheckResourceAttr(keyClusterAddress, "aws_cse_key_arn", ""),
						),
					},
				},
			})

			mu.Lock()
			defer mu.Unlock()
			assert.Equal(t, []string{oldKey, ""}, createKeys, "only initial encrypted create and explicit opt-out replacement should occur")
			assert.Equal(t, 2, deletes, "old cluster deleted once on explicit replacement, plus test teardown")
		})
	}
}
