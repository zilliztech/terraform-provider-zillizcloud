---
page_title: "Managing Service Accounts"
subcategory: ""
description: |-
  Manage Service Accounts, permissions, and API keys with Terraform.
---

# Managing Service Accounts

Use `zillizcloud_service_account` to manage an account and its permissions, and
`zillizcloud_service_account_api_key` to manage each credential belonging to it.
Reference the account ID from the key resource so Terraform deletes keys before
it deletes the account. Keys created outside Terraform must also be deleted
before the account can be deleted.

## Account scope and permissions

Creating an organization account requires exactly one of `org_role_id` or
`project_assignments`. `org_role_id` is a single predefined Billing Admin or Org
Owner role ID, not a list or a role name. An Org Owner credential is required to
create organization accounts or replace their access. Use `project_assignments = {}`
to create an account without access. On an existing account, omit both access fields to preserve its current grants when changing status.

```terraform
resource "zillizcloud_service_account" "ingestion" {
  name = "ingestion-service"
  project_assignments = {
    "proj-a" = ["r-project-writer"]
    "proj-b" = []
  }
}

resource "zillizcloud_service_account_api_key" "ingestion" {
  service_account_id = zillizcloud_service_account.ingestion.id
  name               = "ingestion-key"
  expire_days        = 90
}
```

The account resource owns its complete permission configuration. Removing a
project from `project_assignments` removes its assignment and roles. Keeping the
project with `[]` clears only its roles. To clear all access, omit `org_role_id`
and set `project_assignments = {}`. Adding or removing projects, changing the
organization role, or switching between organization and project access uses
`PUT /access` to replace the complete configuration in one request and requires
an Org Owner credential. Changing between an organization role and project access
removes all previous access.

When an organization account has no organization role and its assigned projects
stay the same, changes to project roles use `PATCH /projectAssignments/{projectId}`
for each changed project. Unchanged projects are not written. These updates require
`service_account.modify` and `project_role.grant` in each changed project, or Org
Owner permissions. Multiple project updates are sequential; if a later update
fails, the provider refreshes the actual permissions so the next apply can finish
the remaining changes. Do not manage these same grants through another tool.

For a project-local account, set `project_scope` and optionally
`project_role_ids`. It always belongs to that project and cannot be assigned to
other projects or granted organization roles. Changing `project_scope` replaces
the account. Role changes use `PATCH /projectAssignments/{projectId}` and leave
the owning project assignment intact, including when the role set is empty.

## Disable and re-enable

`status = "disable"` makes all associated keys unusable. To edit permissions or
metadata on a disabled account, set `status = "active"` in the same apply or
apply that status change first. The provider enables the account before editing
it and disables it after any requested edits. It never temporarily enables an
account whose desired status is still `disable`.

New accounts must use `status = "active"` (the default). To disable an account,
create it first, then change its status in a subsequent apply. Existing disabled
accounts can still be imported and managed.

The Service Account resource needs permission to view roles in every assigned
project. If any roles are unreadable, refresh, including during import or plan,
returns an error. The Service Account data sources keep the assigned project IDs
and return `null` for unreadable role sets. An empty set means the API key can
view the roles and none are granted.

Create or update keys only while their account is active. Apply an account's
status change separately from key changes when disabling it. Re-enabling an
account does not renew expired keys.

## Credentials and import

New keys require `expire_days` between 1 and 730. Changing this value replaces
the key; it does not extend the existing credential. For rotation, consider
`lifecycle { create_before_destroy = true }` and update credential consumers
before retiring the old key.

The key's `secret` is sensitive and returned only when it is created. Terraform
stores it in state. Restrict access to your state backend. Refresh and metadata
updates preserve that value; data sources and import cannot recover it.

```shell
terraform import zillizcloud_service_account.ingestion sa-example
terraform import zillizcloud_service_account_api_key.ingestion sa-example/key-example
```

For an imported account, match its scope and status in configuration. Omit
the access fields to preserve its current permissions. To clear permissions
explicitly, set `project_assignments = {}` on an organization account or
`project_role_ids = []` on a project-local account.

For an imported key with an original lifetime of 1 to 730 whole days, set
`expire_days` to that lifetime. Terraform derives the value from the creation
and expiration timestamps. A different configured lifetime plans a replacement.
For a key with no expiration or a lifetime Terraform cannot represent, follow
the retention steps below. The imported secret remains null.

## Migrating a legacy API key

This provider version removes the `zillizcloud_api_key` resource. Before upgrading,
identify the service account ID and key ID for each legacy key, and securely
retain any key value you still need. Import cannot recover the secret.

With the previous provider version still selected, back up your state securely
and use `terraform state rm zillizcloud_api_key.example` for each legacy address.
This releases Terraform ownership while keeping the remote key. Replace the
legacy configuration and any references to it before running another apply.
Upgrade the provider, then import the existing service account (if not already
managed) and its key using the import formats above.

### Keep a legacy key with no expiration

For a key with no expiration or a lifetime `expire_days` cannot represent, set
`expire_days` to any valid value and add `ignore_changes = [expire_days]`
before importing the key. Match its existing name and description.

```terraform
resource "zillizcloud_service_account_api_key" "legacy" {
  service_account_id = zillizcloud_service_account.ingestion.id
  name               = "existing-key-name"
  expire_days        = 730

  lifecycle {
    ignore_changes = [expire_days]
  }
}
```

Import the account first if it is not already managed, then import the key.

```shell
terraform import zillizcloud_service_account.ingestion sa-example
terraform import zillizcloud_service_account_api_key.legacy sa-example/key-example
```

Check that the first `terraform plan` shows no key replacement or permission
changes before applying. `expire_days` is used on creation. The imported key
keeps its existing expiration and secret, which stays with its consumers.

To rotate later, create a key with a different name and Terraform address,
switch consumers to its new secret, and confirm they work before removing
the old key.

## Updating an earlier SA configuration

The previous `org_role_ids` field is now `org_role_id`. Replace a one-element
set with its single ID string. Replace `org_role_ids = []` with
`project_assignments = {}`. Data sources also expose the singular `org_role_id`.
The provider upgrades existing account state automatically when it contains zero
or one organization role. Multiple roles require reconciling the account to the
current API's supported access model and re-importing it; no role is silently
chosen or dropped. API key resources and their stored secrets are unchanged.

## Queries

Use `zillizcloud_service_account` and `zillizcloud_service_account_api_key` data
sources to look up individual records. The plural `zillizcloud_service_accounts`
and `zillizcloud_service_account_api_keys` data sources follow pagination and
return matching records in `items`. Name and ID filters are substring matches;
when both are supplied they are combined with AND. Queries return metadata,
never secrets.

## Transient failures

Reads, complete access replacements, project role updates, safely repeatable
metadata/status updates, assignments, unassignments, and deletes retry transient network failures and HTTP 429, 500, 502, 503, and 504
responses, including internal error code `20011` carried in HTTP 200. Requests use the provider's shared backoff implementation, with at
most four attempts and a one-minute total deadline per operation. Cancellation
stops both an in-flight request and its retry wait. Permission, validation, and
not-found errors are returned immediately.

Creating an account or API key is not automatically retried because the API does
not provide an idempotency key. The account resource sends metadata and status
changes separately; combined metadata/status API requests are not retried because
metadata cannot be edited after disabling an account.

If a status or permission write fails, the provider records the pending operation
in private Terraform state. Refresh does not clear it merely because database
values match the configuration. The read-only `sync_pending` attribute stays true,
and the next plan schedules an update to clear it. The next apply retries
synchronization using the current configuration. Successful synchronization
clears the pending operation. This recovery requires another
apply and a successfully saved Terraform state; it is not a background repair
mechanism for an interrupted Terraform process.
