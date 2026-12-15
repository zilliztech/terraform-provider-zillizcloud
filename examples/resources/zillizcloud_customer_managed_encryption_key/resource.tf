# Choose the registration for your cloud. Configure cloud-side permissions first.
resource "zillizcloud_customer_managed_encryption_key" "aws" {
  project_id     = "proj-example"
  region_id      = "aws-us-west-2"
  key_identifier = "arn:aws:kms:us-west-2:123456789012:key/12345678-1234-1234-1234-123456789012"
  external_cred = {
    role_arn = "arn:aws:iam::123456789012:role/zilliz-cmek"
    # Omit external_id to use the project's External ID, or set an owned value.
  }
}

resource "zillizcloud_customer_managed_encryption_key" "gcp" {
  project_id     = "proj-example"
  region_id      = "gcp-us-west1"
  key_identifier = "projects/key-project/locations/us-west1/keyRings/example/cryptoKeys/example"
  external_cred = {
    # Use the identity returned by the authorization materials resource.
    gcp_project_id        = "identity-project"
    service_account_email = "cmek@identity-project.iam.gserviceaccount.com"
  }
}

resource "zillizcloud_customer_managed_encryption_key" "azure" {
  project_id     = "proj-example"
  region_id      = "az-eastus"
  key_identifier = "https://example.vault.azure.net/keys/example"
  external_cred = {
    client_id = "11111111-1111-1111-1111-111111111111"
    tenant_id = "22222222-2222-2222-2222-222222222222"
  }
}
