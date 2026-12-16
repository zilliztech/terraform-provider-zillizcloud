terraform {
  required_providers {
    zillizcloud = {
      source = "zilliztech/zillizcloud"
    }
  }
}

provider "zillizcloud" {
}

data "zillizcloud_project" "default" {
  # Fetching the default project information to be used in cluster provisioning
}

resource "zillizcloud_cluster" "free_plan_cluster" {
  cluster_name = "Cluster-01"                        # The name of the cluster
  plan         = "Free"                              # The service plan for the cluster The name of the cluster
  project_id   = data.zillizcloud_project.default.id # Linking to the project ID fetched earlier
}

resource "zillizcloud_cluster" "serverless_plan_cluster" {
  cluster_name = "Cluster-02"                        # The name of the cluster
  plan         = "Serverless"                        # The service plan for the cluster# The name of the cluster
  project_id   = data.zillizcloud_project.default.id # Linking to the project ID fetched earlier
}


resource "zillizcloud_cluster" "standard_plan_cluster" {
  cluster_name = "Cluster-03"                        # The name of the cluster
  region_id    = "aws-us-east-2"                     # The region where the cluster will be deployed
  plan         = "Standard"                          # The service plan for the cluster
  cu_size      = 1                                   # The size of the compute unit
  cu_type      = "Performance-optimized"             # The type of compute unit, optimized for performance
  project_id   = data.zillizcloud_project.default.id # Linking to the project ID fetched earlier
}


resource "zillizcloud_cluster" "enterprise_plan_cluster" {
  cluster_name = "Cluster-04"                        # The name of the cluster
  region_id    = "aws-us-east-2"                     # The region where the cluster will be deployed
  plan         = "Enterprise"                        # The service plan for the cluster
  cu_size      = 1                                   # The size of the compute unit
  cu_type      = "Performance-optimized"             # The type of compute unit, optimized for performance
  project_id   = data.zillizcloud_project.default.id # Linking to the project ID fetched earlier
}

# Choose a version offered in the target region at creation.
resource "zillizcloud_cluster" "versioned_cluster" {
  cluster_name = "Cluster-versioned"
  region_id    = "aws-us-east-2"
  plan         = "Enterprise"
  cu_type      = "Performance-optimized"
  cu_size      = 1
  project_id   = data.zillizcloud_project.default.id
  version = {
    milvus_version = "3.0.x"
    channel        = "PUBLIC_PREVIEW"
  }
}

# Create a cluster with CU autoscaling enabled from the start
resource "zillizcloud_cluster" "autoscaling_cluster" {
  cluster_name = "Cluster-05"
  region_id    = "aws-us-east-2"
  plan         = "Enterprise"
  cu_type      = "Performance-optimized"
  project_id   = data.zillizcloud_project.default.id
  cu_settings = {
    dynamic_scaling = {
      min = 2
      max = 8
    }
  }
}

# Create a cluster with both CU and replica autoscaling
resource "zillizcloud_cluster" "full_autoscaling_cluster" {
  cluster_name = "Cluster-06"
  region_id    = "aws-us-east-2"
  plan         = "Enterprise"
  cu_type      = "Performance-optimized"
  project_id   = data.zillizcloud_project.default.id
  cu_settings = {
    dynamic_scaling = {
      min = 2
      max = 8
    }
  }
  replica_settings = {
    dynamic_scaling = {
      min = 1
      max = 3
    }
  }
}

# Create a dedicated cluster and disable its public address.
# NOTE: disabling the public address requires a private link (Enterprise plan or
# higher). Private link setup is asynchronous: after registering a
# zillizcloud_private_endpoint, wait until the cluster's private_link_address is
# populated before setting public_address_enabled = false, otherwise the apply
# will fail with a clear error and you can simply re-apply a few minutes later.
resource "zillizcloud_cluster" "private_only_cluster" {
  cluster_name           = "Cluster-06"
  region_id              = "aws-us-east-2"
  plan                   = "Enterprise"
  cu_size                = 1
  cu_type                = "Performance-optimized"
  project_id             = data.zillizcloud_project.default.id
  public_address_enabled = false
}

# Use an AVAILABLE Azure CMEK integration registered in the target project and region.
# Its key_identifier must be a versionless URL: https://<vault>.vault.azure.net/keys/<key>.
variable "azure_cmek_integration_id" {
  type        = string
  description = "ID of an existing Azure CMEK integration."
}

variable "azure_cmek_cluster_version" {
  type = object({
    milvus_version = string
    channel        = string
  })
  description = "A Milvus version and channel supporting CMEK in the integration's region."
}

data "zillizcloud_customer_managed_encryption_key" "azure" {
  id = var.azure_cmek_integration_id

  lifecycle {
    postcondition {
      condition     = self.status == "AVAILABLE"
      error_message = "The Azure CMEK integration must be AVAILABLE before creating the cluster."
    }
  }
}

resource "zillizcloud_cluster" "azure_cmek_cluster" {
  cluster_name   = "Azure-CMEK-cluster"
  project_id     = data.zillizcloud_customer_managed_encryption_key.azure.project_id
  region_id      = data.zillizcloud_customer_managed_encryption_key.azure.region_id
  key_identifier = data.zillizcloud_customer_managed_encryption_key.azure.key_identifier
  plan           = "Enterprise"
  cu_size        = 1
  cu_type        = "Performance-optimized"
  version        = var.azure_cmek_cluster_version
}
