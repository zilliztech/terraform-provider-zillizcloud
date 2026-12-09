# Choose the preparation resource for your cloud. Materials are generated at apply.
resource "zillizcloud_customer_managed_encryption_key_authorization_materials" "aws" {
  project_id     = "proj-example"
  region_id      = "aws-us-west-2"
  key_identifier = "arn:aws:kms:us-west-2:123456789012:key/12345678-1234-1234-1234-123456789012"
}

output "aws_trust_policy" {
  value = zillizcloud_customer_managed_encryption_key_authorization_materials.aws.trust_policy
}
output "aws_iam_policy" {
  value = zillizcloud_customer_managed_encryption_key_authorization_materials.aws.iam_policy
}
output "aws_external_id" {
  value = zillizcloud_customer_managed_encryption_key_authorization_materials.aws.external_id
}

resource "zillizcloud_customer_managed_encryption_key_authorization_materials" "gcp" {
  project_id = "proj-example"
  region_id  = "gcp-us-west1"
}

output "gcp_service_account" {
  value = zillizcloud_customer_managed_encryption_key_authorization_materials.gcp.google_cloud_service_account
}
output "gcp_identity_project" {
  value = zillizcloud_customer_managed_encryption_key_authorization_materials.gcp.gcp_project_id
}
output "gcp_required_permissions" {
  value = zillizcloud_customer_managed_encryption_key_authorization_materials.gcp.permission
}

resource "zillizcloud_customer_managed_encryption_key_authorization_materials" "azure" {
  project_id = "proj-example"
  region_id  = "az-eastus"
}

output "azure_federation" {
  value = zillizcloud_customer_managed_encryption_key_authorization_materials.azure.credential
}
