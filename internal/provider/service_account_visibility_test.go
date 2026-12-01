package provider

import (
	"context"
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/stretchr/testify/require"
	zilliz "github.com/zilliztech/terraform-provider-zillizcloud/client"
)

func TestServiceAccountTerraformProjectRoleVisibility(t *testing.T) {
	api, server := newServiceAccountTestAPI(t)
	config := fmt.Sprintf(`
provider "zillizcloud" {
  api_key = "test"
  host_address = %q
}
resource "zillizcloud_service_account" "test" {
  name = "test"
  project_assignments = { proj-a = [], proj-b = [] }
}
`, server.URL+"/v2")
	dataConfig := fmt.Sprintf(`
provider "zillizcloud" {
  api_key = "test"
  host_address = %q
}
data "zillizcloud_service_account" "single" {
  id = "sa-1"
}
data "zillizcloud_service_accounts" "all" {}
output "single" {
  value = jsonencode(data.zillizcloud_service_account.single.project_assignments)
}
output "all" {
  value = jsonencode(data.zillizcloud_service_accounts.all.items[0].project_assignments)
}
`, server.URL+"/v2")
	setVisible := func(visible bool) func() {
		return func() {
			api.mu.Lock()
			defer api.mu.Unlock()
			for i, assignment := range api.accounts["sa-1"].ProjectAssignments {
				if assignment.ProjectId == "proj-b" {
					var roles []zilliz.ServiceAccountRole
					if visible {
						roles = []zilliz.ServiceAccountRole{}
					}
					api.accounts["sa-1"].ProjectAssignments[i].ProjectRoles = roles
				}
			}
		}
	}
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: TestAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: config},
			{
				PreConfig:   setVisible(false),
				Config:      config,
				PlanOnly:    true,
				ExpectError: regexp.MustCompile("Cannot read all Service Account project roles"),
			},
			{PreConfig: setVisible(true), Config: config, PlanOnly: true},
		},
	})
	// Use a separate workspace for the read-only data sources.
	api.mu.Lock()
	api.accounts["sa-1"] = &zilliz.ServiceAccountResponse{
		ServiceAccountId: "sa-1",
		Name:             "test",
		Status:           "active",
		ProjectAssignments: []zilliz.ServiceAccountProjectAssignment{
			{ProjectId: "proj-a", ProjectRoles: []zilliz.ServiceAccountRole{}},
			{ProjectId: "proj-b"},
		},
	}
	api.mu.Unlock()
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: TestAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: dataConfig,
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckOutput("single", `{"proj-a":[],"proj-b":null}`),
				resource.TestCheckOutput("all", `{"proj-a":[],"proj-b":null}`),
			),
		}},
	})
}

func TestServiceAccountLocalRoleVisibility(t *testing.T) {
	ctx := context.Background()
	project := "proj-a"
	account := &zilliz.ServiceAccountResponse{
		ServiceAccountId: "sa-1",
		ProjectScope:     &project,
		ProjectAssignments: []zilliz.ServiceAccountProjectAssignment{
			{ProjectId: project},
		},
	}
	plannedRoles := types.SetValueMust(types.StringType, nil)
	plan := &ServiceAccountModel{ProjectScope: types.StringValue(project), ProjectRoleIds: plannedRoles}
	var data ServiceAccountModel
	require.False(t, data.populate(ctx, account).HasError())
	require.True(t, data.ProjectRoleIds.IsNull())
	require.False(t, data.populateFromResponse(ctx, account, plan).HasError())
	require.Equal(t, plannedRoles, data.ProjectRoleIds)
	account.ProjectAssignments[0].ProjectRoles = []zilliz.ServiceAccountRole{}
	require.False(t, data.populate(ctx, account).HasError())
	require.False(t, data.ProjectRoleIds.IsNull())
	require.Empty(t, data.ProjectRoleIds.Elements())
}
