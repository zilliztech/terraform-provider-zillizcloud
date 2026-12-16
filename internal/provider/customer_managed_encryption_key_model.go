package provider

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/types"
	zilliz "github.com/zilliztech/terraform-provider-zillizcloud/client"
)

var (
	cmekAWSAccountPattern = regexp.MustCompile(`^[0-9]{12}$`)
	cmekAWSKeyPartPattern = regexp.MustCompile(`^key/[A-Za-z0-9-]{1,64}$`)
	cmekAWSRoleARNPattern = regexp.MustCompile(`^arn:(aws|aws-cn|aws-us-gov):iam::[0-9]{12}:role/[A-Za-z0-9+=,.@_/-]+$`)
	cmekGCPKeyPattern     = regexp.MustCompile(`^projects/[a-zA-Z0-9_-]+/locations/([a-z]+-[a-z]+[0-9]+)/keyRings/[a-zA-Z0-9_-]+/cryptoKeys/[a-zA-Z0-9_-]+$`)
	cmekAzureKeyPattern   = regexp.MustCompile(`^https://[a-zA-Z][a-zA-Z0-9-]{1,22}[a-zA-Z0-9]\.vault\.azure\.net/keys/[a-zA-Z0-9-]{1,127}(/[a-fA-F0-9]{32})?$`)
	cmekAzureUUIDPattern  = regexp.MustCompile(`^[a-fA-F0-9]{8}-[a-fA-F0-9]{4}-[a-fA-F0-9]{4}-[a-fA-F0-9]{4}-[a-fA-F0-9]{12}$`)
)

var cmekCredentialTypes = map[string]attr.Type{
	"role_arn":              types.StringType,
	"external_id":           types.StringType,
	"gcp_project_id":        types.StringType,
	"service_account_email": types.StringType,
	"client_id":             types.StringType,
	"tenant_id":             types.StringType,
}

var cmekClusterType = types.ObjectType{
	AttrTypes: map[string]attr.Type{
		"cluster_id":   types.StringType,
		"cluster_name": types.StringType,
	},
}

var cmekListItemTypes = map[string]attr.Type{
	"integration_id": types.StringType,
	"region_id":      types.StringType,
	"key_identifier": types.StringType,
	"external_cred":  types.ObjectType{AttrTypes: cmekCredentialTypes},
	"status":         types.StringType,
	"message":        types.StringType,
	"create_time":    types.StringType,
}

type customerManagedEncryptionKeyModel struct {
	ID              types.String `tfsdk:"id"`
	ProjectID       types.String `tfsdk:"project_id"`
	RegionID        types.String `tfsdk:"region_id"`
	KeyIdentifier   types.String `tfsdk:"key_identifier"`
	ExternalCred    types.Object `tfsdk:"external_cred"`
	Status          types.String `tfsdk:"status"`
	Message         types.String `tfsdk:"message"`
	CreateTime      types.String `tfsdk:"create_time"`
	RelatedClusters types.List   `tfsdk:"related_clusters"`
}

func cmekOptionalString(value string) types.String {
	if value == "" {
		return types.StringNull()
	}
	return types.StringValue(value)
}

func cmekCredentialValue(value *zilliz.CustomerManagedEncryptionKeyCredential) (types.Object, diag.Diagnostics) {
	if value == nil {
		return types.ObjectNull(cmekCredentialTypes), nil
	}
	return types.ObjectValue(cmekCredentialTypes, map[string]attr.Value{
		"role_arn":              cmekOptionalString(value.RoleARN),
		"external_id":           cmekOptionalString(value.ExternalID),
		"gcp_project_id":        cmekOptionalString(value.GCPProjectID),
		"service_account_email": cmekOptionalString(value.ServiceAccountEmail),
		"client_id":             cmekOptionalString(value.ClientID),
		"tenant_id":             cmekOptionalString(value.TenantID),
	})
}

func cmekCredentialRequest(value types.Object) (*zilliz.CustomerManagedEncryptionKeyCredential, error) {
	if value.IsNull() {
		return nil, nil
	}
	if value.IsUnknown() {
		return nil, fmt.Errorf("external_cred must be known before applying")
	}

	fields := map[string]string{}
	for name, attrVal := range value.Attributes() {
		str, ok := attrVal.(types.String)
		if !ok {
			return nil, fmt.Errorf("external_cred.%s must be a string", name)
		}
		if str.IsUnknown() && name != "external_id" {
			return nil, fmt.Errorf("external_cred.%s must be known before applying", name)
		}
		fields[name] = str.ValueString()
	}

	return &zilliz.CustomerManagedEncryptionKeyCredential{
		RoleARN:             fields["role_arn"],
		ExternalID:          fields["external_id"],
		GCPProjectID:        fields["gcp_project_id"],
		ServiceAccountEmail: fields["service_account_email"],
		ClientID:            fields["client_id"],
		TenantID:            fields["tenant_id"],
	}, nil
}

func validateCmekKeyIdentifier(cloud, region string, keyIdentifier types.String, diagnostics *diag.Diagnostics) {
	if keyIdentifier.IsUnknown() || keyIdentifier.IsNull() {
		return
	}

	key := keyIdentifier.ValueString()
	if strings.TrimSpace(key) == "" {
		diagnostics.AddAttributeError(
			path.Root("key_identifier"),
			"Invalid CMEK key identifier",
			"key_identifier must not be blank.",
		)
		return
	}

	switch cloud {
	case "aws":
		partition := "aws"
		if strings.HasPrefix(region, "aws-cn-") {
			partition = "aws-cn"
		} else if strings.HasPrefix(region, "aws-us-gov-") {
			partition = "aws-us-gov"
		}
		awsRegion := strings.TrimPrefix(region, "aws-")
		parts := strings.SplitN(key, ":", 6)
		if len(parts) != 6 ||
			parts[0] != "arn" ||
			parts[1] != partition ||
			parts[2] != "kms" ||
			parts[3] != awsRegion ||
			!cmekAWSAccountPattern.MatchString(parts[4]) ||
			!cmekAWSKeyPartPattern.MatchString(parts[5]) {
			diagnostics.AddAttributeError(
				path.Root("key_identifier"),
				"Invalid AWS KMS key identifier",
				fmt.Sprintf("key_identifier must be an AWS KMS key ARN in partition %s and region %s (arn:%s:kms:%s:<account-id>:key/<key-id>).", partition, awsRegion, partition, awsRegion),
			)
		}
	case "gcp":
		matches := cmekGCPKeyPattern.FindStringSubmatch(key)
		if matches == nil || "gcp-"+matches[1] != region {
			diagnostics.AddAttributeError(
				path.Root("key_identifier"),
				"Invalid GCP KMS key identifier",
				fmt.Sprintf("key_identifier must be a GCP CryptoKey resource name in region %s (projects/<project>/locations/%s/keyRings/<ring>/cryptoKeys/<key>).", region, strings.TrimPrefix(region, "gcp-")),
			)
		}
	case "az":
		matches := cmekAzureKeyPattern.FindStringSubmatch(key)
		if matches == nil {
			diagnostics.AddAttributeError(
				path.Root("key_identifier"),
				"Invalid Azure Key Vault key identifier",
				"key_identifier must be a versionless Azure Key Vault key URL (https://<vault-name>.vault.azure.net/keys/<key-name>).",
			)
			return
		}
		if matches[1] != "" {
			diagnostics.AddAttributeError(
				path.Root("key_identifier"),
				"Versioned Azure Key Vault key identifier not supported",
				"Azure CMEK does not accept a key_identifier with a version. Use "+strings.TrimSuffix(key, matches[1])+".",
			)
		}
	}
}

// validateCmekConfiguration checks cloud-specific key_identifier and credential
// fields against the region_id cloud prefix (aws-..., gcp-..., or az-...).
// Unknown references are skipped during validate/plan and re-checked once resolved at apply.
func validateCmekConfiguration(region, keyIdentifier types.String, credential types.Object, preparation bool, diagnostics *diag.Diagnostics) {
	if region.IsUnknown() {
		return
	}

	// Zilliz Cloud region IDs use the cloud prefix aws-, gcp-, or az-.
	regionValue := region.ValueString()
	cloud := strings.SplitN(regionValue, "-", 2)[0]
	if cloud != "aws" && cloud != "gcp" && cloud != "az" {
		diagnostics.AddAttributeError(
			path.Root("region_id"),
			"Unsupported CMEK region",
			"Use an AWS, GCP or Azure region ID (aws-..., gcp-... or az-...).",
		)
		return
	}

	validateCmekKeyIdentifier(cloud, regionValue, keyIdentifier, diagnostics)

	if credential.IsUnknown() {
		return
	}
	if credential.IsNull() {
		if !preparation {
			diagnostics.AddAttributeError(
				path.Root("external_cred"),
				"Missing CMEK identity",
				"external_cred is required for key registration and validation.",
			)
		}
		return
	}

	allowed := map[string]bool{}
	required := []string{}
	switch cloud {
	case "aws":
		allowed["role_arn"] = true
		allowed["external_id"] = true
		if !preparation {
			required = []string{"role_arn"}
		}
	case "gcp":
		allowed["gcp_project_id"] = true
		allowed["service_account_email"] = true
		if !preparation {
			required = []string{"gcp_project_id", "service_account_email"}
		} else {
			attrs := credential.Attributes()
			a, aOK := attrs["gcp_project_id"].(types.String)
			b, bOK := attrs["service_account_email"].(types.String)
			if !aOK || !bOK {
				diagnostics.AddError("Invalid CMEK identity", "GCP identity fields must be strings")
			} else if !a.IsUnknown() && !b.IsUnknown() {
				if !a.IsNull() || !b.IsNull() {
					required = []string{"gcp_project_id", "service_account_email"}
				}
			} else {
				for _, pair := range []struct {
					name string
					val  types.String
				}{
					{"gcp_project_id", a},
					{"service_account_email", b},
				} {
					if !pair.val.IsNull() && !pair.val.IsUnknown() && strings.TrimSpace(pair.val.ValueString()) == "" {
						diagnostics.AddAttributeError(
							path.Root("external_cred").AtName(pair.name),
							"Missing cloud identity field",
							pair.name+" is required for this cloud.",
						)
					}
				}
			}
		}
	case "az":
		allowed["client_id"] = true
		allowed["tenant_id"] = true
		if !preparation {
			required = []string{"client_id", "tenant_id"}
		}
	}

	for name, value := range credential.Attributes() {
		if !value.IsNull() && !value.IsUnknown() && !allowed[name] {
			diagnostics.AddAttributeError(
				path.Root("external_cred").AtName(name),
				"Mixed cloud credentials",
				"Only identity fields belonging to region_id's cloud may be configured.",
			)
		}
	}

	for _, name := range required {
		v, ok := credential.Attributes()[name].(types.String)
		if !ok {
			diagnostics.AddError("Invalid CMEK identity", name+" must be a string")
			continue
		}
		if v.IsNull() || (!v.IsUnknown() && strings.TrimSpace(v.ValueString()) == "") {
			diagnostics.AddAttributeError(
				path.Root("external_cred").AtName(name),
				"Missing cloud identity field",
				name+" is required for this cloud.",
			)
		}
	}

	switch cloud {
	case "aws":
		if v, ok := credential.Attributes()["role_arn"].(types.String); ok && !v.IsNull() && !v.IsUnknown() && strings.TrimSpace(v.ValueString()) != "" {
			if !cmekAWSRoleARNPattern.MatchString(v.ValueString()) {
				diagnostics.AddAttributeError(
					path.Root("external_cred").AtName("role_arn"),
					"Invalid AWS IAM role ARN",
					"role_arn must be an AWS IAM role ARN (arn:aws:iam::<account-id>:role/<role-name>).",
				)
			}
		}
	case "az":
		for _, name := range []string{"client_id", "tenant_id"} {
			if v, ok := credential.Attributes()[name].(types.String); ok && !v.IsNull() && !v.IsUnknown() && strings.TrimSpace(v.ValueString()) != "" {
				if !cmekAzureUUIDPattern.MatchString(v.ValueString()) {
					diagnostics.AddAttributeError(
						path.Root("external_cred").AtName(name),
						"Invalid Azure identity UUID",
						name+" must be a valid UUID (xxxxxxxx-xxxx-xxxx-xxxx-xxxxxxxxxxxx).",
					)
				}
			}
		}
	}
}

func (data *customerManagedEncryptionKeyModel) populate(key *zilliz.CustomerManagedEncryptionKey) diag.Diagnostics {
	var diagnostics diag.Diagnostics

	data.ID = types.StringValue(key.IntegrationID)
	data.ProjectID = types.StringValue(key.ProjectID)
	data.RegionID = types.StringValue(key.RegionID)
	data.KeyIdentifier = types.StringValue(key.KeyIdentifier)

	var d diag.Diagnostics
	data.ExternalCred, d = cmekCredentialValue(key.ExternalCred)
	diagnostics.Append(d...)

	data.Status = types.StringValue(key.Status)
	data.Message = types.StringValue(key.Message)
	data.CreateTime = cmekOptionalString(key.CreateTime)

	clusters := make([]attr.Value, 0, len(key.RelatedClusters))
	for _, cluster := range key.RelatedClusters {
		value, d := types.ObjectValue(cmekClusterType.AttrTypes, map[string]attr.Value{
			"cluster_id":   types.StringValue(cluster.ClusterID),
			"cluster_name": types.StringValue(cluster.ClusterName),
		})
		diagnostics.Append(d...)
		clusters = append(clusters, value)
	}

	data.RelatedClusters, d = types.ListValue(cmekClusterType, clusters)
	diagnostics.Append(d...)
	return diagnostics
}
