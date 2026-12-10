---
page_title: "Managing Customer-Managed Encryption Keys"
subcategory: ""
description: |-
  Prepare authorization materials and register AWS, GCP and Azure customer-managed encryption keys.
---

# Managing Customer-Managed Encryption Keys

These resources use `/v2/customerManagedEncryptionKeys` to manage CMEK integrations
in a Zilliz Cloud project. They manage registrations and authorization materials;
cloud KMS keys and cloud IAM permissions are managed separately. Registering a key
does not attach it to a cluster.

Configure an API key with the project's CMEK permissions and a `host_address`
where these REST endpoints are deployed. Omit `host_address` to use the provider's
default API endpoint. SaaS and BYOC projects use the same resource and request
fields; deployment mode, region availability and permissions are checked by the
service. No Terraform-only BYOC restriction is imposed.

## REST mapping

| Terraform object | REST operation | Behavior |
| --- | --- | --- |
| `zillizcloud_customer_managed_encryption_key` resource | POST collection, GET /{integrationId}, DELETE /{integrationId} | Create, refresh, import and destroy a registration |
| `zillizcloud_customer_managed_encryption_key` data source | GET /{integrationId} | Read a registration and related clusters |
| `zillizcloud_customer_managed_encryption_keys` data source | GET collection | List all pages; optional region filter |
| `zillizcloud_customer_managed_encryption_key_validation` data source | POST /validate | Check credentials and key without registering |
| `zillizcloud_customer_managed_encryption_key_authorization_materials` resource | POST /authorizationMaterials | Prepare and save authorization materials at apply time |

Terraform uses snake_case field names. `id` is the REST `integrationId`. The list
output `total` corresponds to REST `count`, since `count` is a Terraform reserved
argument. List entries omit `project_id` because the project is an input. Detail
responses include `project_id` and `related_clusters`. Both expose `status`,
`message` and optional `create_time`, with no separate display key name or reason.

## Prepare and authorize

1. Apply an authorization materials resource for the target project and region.
2. Use its outputs to configure the cloud identity and permissions.
3. Register the key with that identity, optionally validating it first.

Use separate configurations for these stages if your cloud administrator applies
permissions outside Terraform. If managing cloud IAM with Terraform, reference
material outputs in the IAM resources and make registration depend on completed
permission grants. A dependency controls ordering; cloud IAM propagation may
still require time before the service can use a new identity.

The preparation endpoint may create or reuse a shared GCP service account, so
preparation is a resource executed during apply. Plan and refresh keep the saved
materials without calling the endpoint. Destroying the preparation resource only
removes its state; it does not delete shared identities or revoke permissions.
After a platform identity or OIDC issuer change, explicitly regenerate materials:

```shell
terraform apply -replace=zillizcloud_customer_managed_encryption_key_authorization_materials.example
```

### AWS

```terraform
resource "zillizcloud_customer_managed_encryption_key_authorization_materials" "aws" {
  project_id     = "proj-example"
  region_id      = "aws-us-west-2"
  key_identifier = "arn:aws:kms:us-west-2:123456789012:key/12345678-1234-1234-1234-123456789012"
}

# After configuring a role with the returned trust_policy and iam_policy:
resource "zillizcloud_customer_managed_encryption_key" "aws" {
  project_id     = zillizcloud_customer_managed_encryption_key_authorization_materials.aws.project_id
  region_id      = zillizcloud_customer_managed_encryption_key_authorization_materials.aws.region_id
  key_identifier = zillizcloud_customer_managed_encryption_key_authorization_materials.aws.key_identifier
  external_cred = {
    role_arn    = "arn:aws:iam::123456789012:role/zilliz-cmek"
    external_id = zillizcloud_customer_managed_encryption_key_authorization_materials.aws.external_id
  }
}
```

The role must trust the returned Zilliz principal and External ID, and have the
required KMS permissions. Supplying `key_identifier` during preparation returns a
key-scoped `iam_policy`. The key policy must also allow the requested access.
An existing authorized role can be used directly without a preparation resource.
Omit `external_cred.external_id` to use the project's External ID. A custom value
must be owned by this project and match the role's trust policy. Removing a
previously configured `external_id` keeps the stored state value rather than
triggering replacement; use `terraform apply -replace` to switch back to the
project default.

### GCP

```terraform
resource "zillizcloud_customer_managed_encryption_key_authorization_materials" "gcp" {
  project_id = "proj-example"
  region_id  = "gcp-us-west1"
}

# After granting the returned permission list on the key to this service account:
resource "zillizcloud_customer_managed_encryption_key" "gcp" {
  project_id     = zillizcloud_customer_managed_encryption_key_authorization_materials.gcp.project_id
  region_id      = zillizcloud_customer_managed_encryption_key_authorization_materials.gcp.region_id
  key_identifier = "projects/key-project/locations/us-west1/keyRings/example/cryptoKeys/example"
  external_cred = {
    gcp_project_id        = zillizcloud_customer_managed_encryption_key_authorization_materials.gcp.gcp_project_id
    service_account_email = zillizcloud_customer_managed_encryption_key_authorization_materials.gcp.google_cloud_service_account
  }
}
```

Use the prepared service account returned for this Zilliz project and region.
`gcp_project_id` identifies its identity project, which can differ from the
project containing the key. To reuse a previously prepared identity, supply both
`gcp_project_id` and `service_account_email` in preparation's `external_cred`.
The provider does not expose `identityId` or `clientRequestId`.

### Azure

```terraform
resource "zillizcloud_customer_managed_encryption_key_authorization_materials" "azure" {
  project_id = "proj-example"
  region_id  = "az-eastus"
}

# After creating application federation and granting access to the Key Vault key:
resource "zillizcloud_customer_managed_encryption_key" "azure" {
  project_id     = zillizcloud_customer_managed_encryption_key_authorization_materials.azure.project_id
  region_id      = zillizcloud_customer_managed_encryption_key_authorization_materials.azure.region_id
  key_identifier = "https://example.vault.azure.net/keys/example"
  external_cred = {
    client_id = "11111111-1111-1111-1111-111111111111"
    tenant_id = "22222222-2222-2222-2222-222222222222"
  }
}
```

The preparation output `credential` contains `cluster_issuer_url`, `namespace`
and `service_account_name`. Configure the application's federated identity with
the issuer and subject `system:serviceaccount:<namespace>:<service_account_name>`,
and allow the application to use the key. Use a versionless Azure Key Vault key
URL (`https://<vault-name>.vault.azure.net/keys/<key-name>`) and the resulting
application client ID and tenant ID in `external_cred`.

## Validation and discovery

The validation data source exposes exactly `success` and `message` as its
results. A completed negative validation is data (`success = false`), while
HTTP failures and nonzero API codes are Terraform errors. To prevent
registration when validation fails, share the same inputs via `locals`, add a
lifecycle `postcondition` to the validation data source, and make the
registration resource depend on it:

```terraform
locals {
  cmek_aws = {
    project_id     = "proj-example"
    region_id      = "aws-us-west-2"
    key_identifier = "arn:aws:kms:us-west-2:123456789012:key/12345678-1234-1234-1234-123456789012"
    external_cred = {
      role_arn = "arn:aws:iam::123456789012:role/zilliz-cmek"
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

data "zillizcloud_customer_managed_encryption_keys" "project" {
  project_id = "proj-example"
}

data "zillizcloud_customer_managed_encryption_key" "existing" {
  id = "kms-example"
}
```

Listing includes unavailable keys, fetches every page internally and fails if
the API returns inconsistent pagination. It does not silently truncate results.
There are no Terraform `cloud_id`, `last_checked_time`, `protection_level` or
`reason` fields.

## Import, replacement and deletion

```shell
terraform import zillizcloud_customer_managed_encryption_key.example kms-example
```

Declare the resource with its existing project, region, key and cloud identity
before importing it. There is no update REST endpoint; changes to any of those
inputs replace the registration. Replacement destroys the old registration before
creating the new one by default. Do not set `create_before_destroy` for an
identical key because duplicate registrations are rejected. Cluster references
must be removed before deletion; an in-use error preserves Terraform state.

An `UNAVAILABLE` or `UNKNOWN` key remains managed. Only the API's explicit missing
integration error (63254) removes a registration from state during refresh.
Authentication failures, permission errors and gateway HTTP 404 responses are
reported without discarding the resource. If creation succeeds but its follow-up read fails, a warning is emitted and the
integration ID is retained in state without tainting the resource so a later
refresh can populate the remaining attributes.
Cloud key material is never returned or stored by these resources.
