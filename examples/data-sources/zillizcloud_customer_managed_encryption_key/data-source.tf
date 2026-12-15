data "zillizcloud_customer_managed_encryption_key" "example" {
  id = "kms-example"
}

output "key_status" {
  value = data.zillizcloud_customer_managed_encryption_key.example.status
}
output "associated_clusters" {
  value = data.zillizcloud_customer_managed_encryption_key.example.related_clusters
}
