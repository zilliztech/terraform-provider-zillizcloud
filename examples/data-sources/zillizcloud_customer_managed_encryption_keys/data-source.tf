data "zillizcloud_customer_managed_encryption_keys" "example" {
  project_id = "proj-example"
  # Omit region_id to list all accessible regions in this project.
  region_id = "aws-us-west-2"
}

output "registrations" {
  value = data.zillizcloud_customer_managed_encryption_keys.example.customer_managed_encryption_keys
}
output "total" {
  value = data.zillizcloud_customer_managed_encryption_keys.example.total
}
