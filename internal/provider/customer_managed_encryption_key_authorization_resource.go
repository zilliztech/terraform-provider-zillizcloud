package provider

import (
	"context"
	"fmt"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
	zilliz "github.com/zilliztech/terraform-provider-zillizcloud/client"
)

var _ resource.ResourceWithConfigure = &CustomerManagedEncryptionKeyAuthorizationResource{}
var _ resource.ResourceWithValidateConfig = &CustomerManagedEncryptionKeyAuthorizationResource{}

type CustomerManagedEncryptionKeyAuthorizationResource struct {
	client *zilliz.Client
}

func NewCustomerManagedEncryptionKeyAuthorizationResource() resource.Resource {
	return &CustomerManagedEncryptionKeyAuthorizationResource{}
}

func (r *CustomerManagedEncryptionKeyAuthorizationResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_customer_managed_encryption_key_authorization_materials"
}

var cmekAzureCredentialTypes = map[string]attr.Type{
	"cluster_issuer_url":   types.StringType,
	"namespace":            types.StringType,
	"service_account_name": types.StringType,
}

type cmekAuthorizationModel struct {
	ID                        types.String `tfsdk:"id"`
	ProjectID                 types.String `tfsdk:"project_id"`
	RegionID                  types.String `tfsdk:"region_id"`
	KeyIdentifier             types.String `tfsdk:"key_identifier"`
	ExternalCred              types.Object `tfsdk:"external_cred"`
	IAMPolicy                 types.String `tfsdk:"iam_policy"`
	TrustPolicy               types.String `tfsdk:"trust_policy"`
	ZillizAccount             types.String `tfsdk:"zilliz_account"`
	ExternalID                types.String `tfsdk:"external_id"`
	Permission                types.List   `tfsdk:"permission"`
	RecommendedRoles          types.List   `tfsdk:"recommended_roles"`
	GoogleCloudServiceAccount types.String `tfsdk:"google_cloud_service_account"`
	GCPProjectID              types.String `tfsdk:"gcp_project_id"`
	Credential                types.Object `tfsdk:"credential"`
}

func (r *CustomerManagedEncryptionKeyAuthorizationResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Prepares CMEK authorization materials at apply time. GCP may create or reuse a shared service account. " +
			"Plan and refresh preserve the saved materials without calling the preparation API. " +
			"Configure the returned trust policies, GCP recommended roles or Azure federation in your cloud before registering the key. " +
			"Destroy only removes Terraform state and does not revoke cloud permissions or delete the shared service account. " +
			"To regenerate materials after platform identity changes, use terraform apply -replace. " +
			"Import is unavailable because the API has no materials lookup endpoint.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed: true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
				MarkdownDescription: "Local material scope: project ID / region ID.",
			},
			"project_id": cmekImmutableString("Zilliz Cloud project ID.", true, 128),
			"region_id":  cmekImmutableString("Zilliz Cloud region ID: aws-..., gcp-... or az-....", true, 128),
			"key_identifier": cmekImmutableString(
				"Optional cloud key identifier (versionless URL for Azure). Supply it on AWS to receive a key-scoped IAM policy.",
				false,
				1024,
			),
			"external_cred": cmekResourceCredential(true),
			"iam_policy": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "AWS IAM policy JSON, returned when key_identifier is supplied.",
			},
			"trust_policy": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "AWS role trust policy JSON.",
			},
			"zilliz_account": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "AWS Zilliz account ID or IAM principal ARN.",
			},
			"external_id": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "AWS role trust External ID.",
			},
			"permission": schema.ListAttribute{
				Computed:            true,
				ElementType:         types.StringType,
				MarkdownDescription: "Deprecated GCP permission snapshot retained for compatibility. Null for newly prepared materials. Use recommended_roles instead.",
				DeprecationMessage:  "Use recommended_roles instead. Fine-grained permissions are no longer returned by the API; saved permission snapshots are preserved.",
			},
			"recommended_roles": schema.ListAttribute{
				Computed:            true,
				ElementType:         types.StringType,
				MarkdownDescription: "Recommended GCP IAM roles returned by the API. Grant them to google_cloud_service_account on the target CryptoKey. Null for AWS/Azure and older saved materials; replace the materials resource to retrieve current guidance.",
			},
			"google_cloud_service_account": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "Prepared GCP service account email.",
			},
			"gcp_project_id": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "GCP project containing the prepared service account.",
			},
			"credential": schema.SingleNestedAttribute{
				Computed:            true,
				MarkdownDescription: "Azure workload identity federation settings.",
				Attributes: map[string]schema.Attribute{
					"cluster_issuer_url": schema.StringAttribute{
						Computed:            true,
						MarkdownDescription: "OIDC issuer URL.",
					},
					"namespace": schema.StringAttribute{
						Computed:            true,
						MarkdownDescription: "Kubernetes namespace.",
					},
					"service_account_name": schema.StringAttribute{
						Computed:            true,
						MarkdownDescription: "Kubernetes service account name.",
					},
				},
			},
		},
	}
}

func (r *CustomerManagedEncryptionKeyAuthorizationResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	var ok bool
	r.client, ok = req.ProviderData.(*zilliz.Client)
	if !ok {
		resp.Diagnostics.AddError("Unexpected provider type", fmt.Sprintf("Expected *zilliz.Client, got %T", req.ProviderData))
	}
}

func (r *CustomerManagedEncryptionKeyAuthorizationResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var data cmekAuthorizationModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}
	validateCmekConfiguration(data.RegionID, data.KeyIdentifier, data.ExternalCred, true, &resp.Diagnostics)
}

func (r *CustomerManagedEncryptionKeyAuthorizationResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var data cmekAuthorizationModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}

	validateCmekConfiguration(data.RegionID, data.KeyIdentifier, data.ExternalCred, true, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}

	credential, err := cmekCredentialRequest(data.ExternalCred)
	if err != nil {
		resp.Diagnostics.AddError("Invalid CMEK identity", err.Error())
		return
	}

	result, err := r.client.PrepareCustomerManagedEncryptionKeyAuthorization(ctx, &zilliz.CustomerManagedEncryptionKeyAuthorizationRequest{
		ProjectID:     data.ProjectID.ValueString(),
		RegionID:      data.RegionID.ValueString(),
		KeyIdentifier: data.KeyIdentifier.ValueString(),
		ExternalCred:  credential,
	})
	if err != nil {
		resp.Diagnostics.AddError("Failed to prepare CMEK authorization materials", err.Error())
		return
	}

	cloud := strings.SplitN(data.RegionID.ValueString(), "-", 2)[0]
	gcpRolesComplete := len(result.RecommendedRoles) > 0
	for _, role := range result.RecommendedRoles {
		if strings.TrimSpace(role) == "" {
			gcpRolesComplete = false
			break
		}
	}
	if (cloud == "aws" && (result.TrustPolicy == "" || result.ExternalID == "" || result.ZillizAccount == "" || (!data.KeyIdentifier.IsNull() && result.IAMPolicy == ""))) ||
		(cloud == "gcp" && (result.GoogleCloudServiceAccount == "" || result.GCPProjectID == "" || !gcpRolesComplete)) ||
		(cloud == "az" && (result.Credential == nil || result.Credential.ClusterIssuerURL == "" || result.Credential.Namespace == "" || result.Credential.ServiceAccountName == "")) {
		resp.Diagnostics.AddError("Incomplete CMEK authorization materials", "The API omitted required fields for the requested cloud.")
		return
	}

	data.ID = types.StringValue(data.ProjectID.ValueString() + "/" + data.RegionID.ValueString())
	data.IAMPolicy = cmekOptionalString(result.IAMPolicy)
	data.TrustPolicy = cmekOptionalString(result.TrustPolicy)
	data.ZillizAccount = cmekOptionalString(result.ZillizAccount)
	data.ExternalID = cmekOptionalString(result.ExternalID)
	data.GoogleCloudServiceAccount = cmekOptionalString(result.GoogleCloudServiceAccount)
	data.GCPProjectID = cmekOptionalString(result.GCPProjectID)

	data.Permission = types.ListNull(types.StringType)
	data.RecommendedRoles = types.ListNull(types.StringType)
	if cloud == "gcp" {
		value, diags := types.ListValueFrom(ctx, types.StringType, result.RecommendedRoles)
		resp.Diagnostics.Append(diags...)
		data.RecommendedRoles = value
	}

	data.Credential = types.ObjectNull(cmekAzureCredentialTypes)
	if result.Credential != nil {
		value, diags := types.ObjectValue(cmekAzureCredentialTypes, map[string]attr.Value{
			"cluster_issuer_url":   types.StringValue(result.Credential.ClusterIssuerURL),
			"namespace":            types.StringValue(result.Credential.Namespace),
			"service_account_name": types.StringValue(result.Credential.ServiceAccountName),
		})
		resp.Diagnostics.Append(diags...)
		data.Credential = value
	}

	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

// Authorization preparation can create a shared GCP identity. It must never run during refresh.
func (r *CustomerManagedEncryptionKeyAuthorizationResource) Read(_ context.Context, _ resource.ReadRequest, _ *resource.ReadResponse) {
}

func (r *CustomerManagedEncryptionKeyAuthorizationResource) Update(_ context.Context, _ resource.UpdateRequest, resp *resource.UpdateResponse) {
	resp.Diagnostics.AddError("CMEK authorization materials cannot be updated", "Replace the preparation resource to regenerate its materials.")
}

// There is no remote deletion API for shared authorization materials.
func (r *CustomerManagedEncryptionKeyAuthorizationResource) Delete(_ context.Context, _ resource.DeleteRequest, _ *resource.DeleteResponse) {
}
