data "zillizcloud_customer_managed_encryption_key_validation" "example" {
  project_id     = "proj-example"
  region_id      = "aws-us-west-2"
  key_identifier = "arn:aws:kms:us-west-2:123456789012:key/12345678-1234-1234-1234-123456789012"
  external_cred = {
    role_arn = "arn:aws:iam::123456789012:role/zilliz-cmek"
  }

  lifecycle {
    postcondition {
      condition     = self.success
      error_message = self.message
    }
  }
}
