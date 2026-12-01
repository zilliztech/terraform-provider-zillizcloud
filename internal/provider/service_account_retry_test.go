package provider

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

func TestServiceAccountRetryAfterCommittedSyncFailure(t *testing.T) {
	for _, roles := range []bool{
		false,
		true,
	} {
		t.Run(fmt.Sprintf("roles=%t", roles), func(t *testing.T) {
			api, _ := newServiceAccountTestAPI(t)
			mutations := 0
			pendingSync := false
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPatch && r.Method != http.MethodPut {
					api.serveHTTP(w, r)
					return
				}
				// The API commits before publishing key availability/permissions.
				// A GET can see the new values even when publication failed.
				recorder := httptest.NewRecorder()
				api.serveHTTP(recorder, r)
				api.mu.Lock()
				defer api.mu.Unlock()
				mutations++
				if mutations == 1 {
					pendingSync = true
					w.WriteHeader(http.StatusOK)
					fmt.Fprint(w, `{"code":20011,"message":"key sync failed after database commit"}`)
					return
				}
				if recorder.Code == http.StatusOK {
					pendingSync = false
				}
				w.WriteHeader(recorder.Code)
				_, _ = w.Write(recorder.Body.Bytes())
			}))
			defer server.Close()
			config := func(updated bool) string {
				status, grants := "active", "project_assignments = {}"
				if roles {
					if !updated {
						grants = `org_role_id = "r-billing-admin"`
					}
				} else if updated {
					status = "disable"
				}
				return fmt.Sprintf(`
provider "zillizcloud" {
  api_key = "test"
  host_address = %q
}
resource "zillizcloud_service_account" "test" {
  name = "test"
  %s
  status = %q
}
`, server.URL+"/v2", grants, status)
			}
			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: TestAccProtoV6ProviderFactories,
				Steps: []resource.TestStep{
					{Config: config(false)},
					{
						Config: config(true),
						Check: func(_ *terraform.State) error {
							api.mu.Lock()
							defer api.mu.Unlock()
							if pendingSync || mutations != 2 {
								return fmt.Errorf("sync was not retried before apply completed: pending=%t, mutation calls=%d", pendingSync, mutations)
							}
							return nil
						},
					},
				},
			})
		})
	}
}

func TestServiceAccountRetryExhaustionSurvivesRefresh(t *testing.T) {
	for _, tc := range []struct {
		kind        string
		revert      bool
		failRefresh bool
	}{
		{kind: "status"}, {kind: "access"}, {kind: "project"},
		{kind: "status", revert: true}, {kind: "project", revert: true},
		{kind: "status", failRefresh: true},
	} {
		kind := tc.kind
		t.Run(fmt.Sprintf("%s-revert=%t-refresh-fails=%t", kind, tc.revert, tc.failRefresh), func(t *testing.T) {
			api, _ := newServiceAccountTestAPI(t)
			mutations := 0
			refreshFailed := false
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPatch && r.Method != http.MethodPut {
					api.mu.Lock()
					denyRefresh := tc.failRefresh && !refreshFailed && mutations == 4 && r.Method == http.MethodGet
					if denyRefresh {
						refreshFailed = true
					}
					api.mu.Unlock()
					if denyRefresh {
						w.WriteHeader(http.StatusForbidden)
						fmt.Fprint(w, `{"code":403,"message":"read temporarily denied"}`)
						return
					}
					api.serveHTTP(w, r)
					return
				}
				recorder := httptest.NewRecorder()
				api.serveHTTP(recorder, r)
				api.mu.Lock()
				defer api.mu.Unlock()
				mutations++
				if mutations <= 4 {
					fmt.Fprint(w, `{"code":20011,"message":"key sync failed after database commit"}`)
					return
				}
				w.WriteHeader(recorder.Code)
				_, _ = w.Write(recorder.Body.Bytes())
			}))
			defer server.Close()
			config := func(updated bool) string {
				status, grants := "active", "project_assignments = {}"
				switch kind {
				case "status":
					if updated {
						status = "disable"
					}
				case "access":
					if !updated {
						grants = `org_role_id = "r-billing-admin"`
					}
				case "project":
					grants = `project_assignments = { proj-a = ["r-old"] }`
					if updated {
						grants = `project_assignments = { proj-a = [] }`
					}
				}
				return fmt.Sprintf(`
provider "zillizcloud" {
 api_key = "test"
 host_address = %q
}
resource "zillizcloud_service_account" "test" {
 name = "test"
 %s
 status = %q
}
`, server.URL+"/v2", grants, status)
			}
			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: TestAccProtoV6ProviderFactories,
				Steps: []resource.TestStep{
					{Config: config(false)},
					{Config: config(true), ExpectError: regexp.MustCompile("key sync failed")},
					{Config: config(!tc.revert), PlanOnly: true, ExpectNonEmptyPlan: true},
					{Config: config(!tc.revert), Check: func(_ *terraform.State) error {
						api.mu.Lock()
						defer api.mu.Unlock()
						expected := 5
						if tc.revert && kind == "project" {
							expected = 6
						}
						if mutations != expected {
							return fmt.Errorf("pending sync was lost after refresh: calls=%d", mutations)
						}
						return nil
					}},
					{Config: config(!tc.revert), PlanOnly: true},
				},
			})
		})
	}
}
