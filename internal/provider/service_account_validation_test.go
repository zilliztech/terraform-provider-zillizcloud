package provider

import (
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/stretchr/testify/require"
)

func TestServiceAccountUnknownScopeConditional(t *testing.T) {
	for _, project := range []bool{false, true} {
		t.Run(fmt.Sprint(project), func(t *testing.T) {
			_, server := newServiceAccountTestAPI(t)
			config := fmt.Sprintf(`
provider "zillizcloud" {
 api_key = "test"
 host_address = %q
}
resource "terraform_data" "scope" { input = %t }
resource "zillizcloud_service_account" "test" {
 name = "conditional"
 project_scope = terraform_data.scope.output ? "proj-a" : null
 org_role_id = terraform_data.scope.output ? null : "r-org-owner"
}
`, server.URL+"/v2", project)
			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: TestAccProtoV6ProviderFactories,
				Steps:                    []resource.TestStep{{Config: config}},
			})
		})
	}
}

func TestServiceAccountDisabledCreateRejected(t *testing.T) {
	for _, scope := range []string{"", "project_scope = \"proj-a\""} {
		t.Run(scope, func(t *testing.T) {
			api, server := newServiceAccountTestAPI(t)
			permissions := "project_assignments = {}"
			if scope != "" {
				permissions = scope
			}
			config := fmt.Sprintf(`
provider "zillizcloud" {
 api_key = "test"
 host_address = %q
}
resource "zillizcloud_service_account" "test" {
 name = "disabled"
 status = "disable"
 %s
}
`, server.URL+"/v2", permissions)
			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: TestAccProtoV6ProviderFactories,
				Steps: []resource.TestStep{
					{Config: config, ExpectError: regexp.MustCompile("Invalid initial Service Account status")},
				},
			})
			api.mu.Lock()
			defer api.mu.Unlock()
			require.Zero(t, api.next, "disabled accounts must not be created")
		})
	}
}

func TestServiceAccountUnknownScopeRejectsResolvedConflict(t *testing.T) {
	api, server := newServiceAccountTestAPI(t)
	config := fmt.Sprintf(`
provider "zillizcloud" {
 api_key = "test"
 host_address = %q
}
resource "terraform_data" "scope" { input = true }
resource "zillizcloud_service_account" "test" {
 name = "invalid-conditional"
 project_scope = terraform_data.scope.output ? "proj-a" : null
 org_role_id = "r-org-owner"
}
`, server.URL+"/v2")
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: TestAccProtoV6ProviderFactories,
		Steps:                    []resource.TestStep{{Config: config, ExpectError: regexp.MustCompile("Invalid project-local permissions")}},
	})
	api.mu.Lock()
	defer api.mu.Unlock()
	require.Zero(t, api.next, "resolved invalid configuration must not create an account")
}
