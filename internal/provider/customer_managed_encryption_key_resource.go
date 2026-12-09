package provider

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/objectplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	zilliz "github.com/zilliztech/terraform-provider-zillizcloud/client"
)

var _ resource.ResourceWithConfigure = &CustomerManagedEncryptionKeyResource{}
var _ resource.ResourceWithValidateConfig = &CustomerManagedEncryptionKeyResource{}
var _ resource.ResourceWithImportState = &CustomerManagedEncryptionKeyResource{}

type CustomerManagedEncryptionKeyResource struct {
	client *zilliz.Client
}

func NewCustomerManagedEncryptionKeyResource() resource.Resource {
	return &CustomerManagedEncryptionKeyResource{}
}

func (r *CustomerManagedEncryptionKeyResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_customer_managed_encryption_key"
}

func cmekImmutableString(description string, required bool, maxLength int) schema.StringAttribute {
	return schema.StringAttribute{
		Required:            required,
		Optional:            !required,
		MarkdownDescription: description,
		PlanModifiers: []planmodifier.String{
			stringplanmodifier.RequiresReplace(),
		},
		Validators: []validator.String{
			stringvalidator.LengthBetween(1, maxLength),
		},
	}
}

func cmekResourceCredential(preparation bool) schema.SingleNestedAttribute {
	externalIDDescription := "AWS role trust External ID. When omitted on registration, the API uses the project's External ID. " +
		"Removing a previously configured value preserves the existing state value unless the resource is replaced."
	if preparation {
		externalIDDescription = "Optional AWS role trust External ID to embed in the generated trust policy."
	}

	attributes := map[string]schema.Attribute{
		"role_arn": cmekImmutableString("AWS IAM role ARN.", false, 2048),
		"external_id": schema.StringAttribute{
			Optional:            true,
			Computed:            !preparation,
			MarkdownDescription: externalIDDescription,
			PlanModifiers: []planmodifier.String{
				stringplanmodifier.RequiresReplace(),
			},
			Validators: []validator.String{
				stringvalidator.LengthBetween(1, 1224),
			},
		},
		"gcp_project_id":        cmekImmutableString("GCP project containing the prepared service account.", false, 128),
		"service_account_email": cmekImmutableString("Prepared GCP service account email returned by authorization materials.", false, 254),
		"client_id":             cmekImmutableString("Azure application client ID.", false, 36),
		"tenant_id":             cmekImmutableString("Azure tenant ID.", false, 36),
	}

	return schema.SingleNestedAttribute{
		Required:   !preparation,
		Optional:   preparation,
		Attributes: attributes,
		PlanModifiers: []planmodifier.Object{
			objectplanmodifier.RequiresReplace(),
		},
		MarkdownDescription: "Cloud identity. AWS uses role_arn and optional external_id; " +
			"GCP uses gcp_project_id and service_account_email; " +
			"Azure uses client_id and tenant_id. Configure fields for one cloud only.",
	}
}

func (r *CustomerManagedEncryptionKeyResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Registers a customer-managed encryption key using the customerManagedEncryptionKeys REST API. " +
			"Changes to the project, region, key or identity replace the registration. " +
			"This resource does not create or delete the cloud KMS key, IAM role or application. " +
			"Remove cluster associations before destroying a registration. Import uses the integration ID.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed: true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
				MarkdownDescription: "CMEK integration ID.",
			},
			"project_id": cmekImmutableString("Owning Zilliz Cloud project ID.", true, 128),
			"region_id": cmekImmutableString(
				"Zilliz Cloud region ID: aws-..., gcp-... or az-.... The same API supports SaaS and BYOC projects subject to server-side availability and permissions.",
				true,
				128,
			),
			"key_identifier": cmekImmutableString(
				"AWS KMS key ARN, GCP CryptoKey resource name or versionless Azure Key Vault key URL (https://<vault-name>.vault.azure.net/keys/<key-name>).",
				true,
				1024,
			),
			"external_cred": cmekResourceCredential(false),
			"status": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "Key availability: AVAILABLE, UNAVAILABLE or UNKNOWN. An unavailable key remains managed.",
			},
			"message": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "Availability explanation; empty when available.",
			},
			"create_time": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "Creation time in UTC ISO 8601 format, when returned by the API.",
			},
			"related_clusters": schema.ListNestedAttribute{
				Computed:            true,
				MarkdownDescription: "Clusters associated with the registration.",
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"cluster_id": schema.StringAttribute{
							Computed:            true,
							MarkdownDescription: "Cluster ID.",
						},
						"cluster_name": schema.StringAttribute{
							Computed:            true,
							MarkdownDescription: "Cluster name.",
						},
					},
				},
			},
		},
	}
}

func (r *CustomerManagedEncryptionKeyResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	var ok bool
	r.client, ok = req.ProviderData.(*zilliz.Client)
	if !ok {
		resp.Diagnostics.AddError("Unexpected provider type", fmt.Sprintf("Expected *zilliz.Client, got %T", req.ProviderData))
	}
}

func (r *CustomerManagedEncryptionKeyResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var data customerManagedEncryptionKeyModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}
	validateCmekConfiguration(data.RegionID, data.KeyIdentifier, data.ExternalCred, false, &resp.Diagnostics)
}

func (r *CustomerManagedEncryptionKeyResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var data customerManagedEncryptionKeyModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}

	validateCmekConfiguration(data.RegionID, data.KeyIdentifier, data.ExternalCred, false, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}

	credential, err := cmekCredentialRequest(data.ExternalCred)
	if err != nil {
		resp.Diagnostics.AddError("Invalid CMEK identity", err.Error())
		return
	}

	result, err := r.client.CreateCustomerManagedEncryptionKey(ctx, &zilliz.CustomerManagedEncryptionKeyRequest{
		ProjectID:     data.ProjectID.ValueString(),
		RegionID:      data.RegionID.ValueString(),
		KeyIdentifier: data.KeyIdentifier.ValueString(),
		ExternalCred:  credential,
	})
	if err != nil {
		resp.Diagnostics.AddError("Failed to register customer-managed encryption key", err.Error())
		return
	}

	// Persist the successful registration before a follow-up read can fail.
	data.ID = types.StringValue(result.IntegrationID)
	value, credentialDiagnostics := cmekCredentialValue(credential)
	data.ExternalCred = value
	resp.Diagnostics.Append(credentialDiagnostics...)
	data.Status = types.StringNull()
	data.Message = types.StringNull()
	data.CreateTime = types.StringNull()
	data.RelatedClusters = types.ListNull(cmekClusterType)
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}

	key, err := r.client.GetCustomerManagedEncryptionKey(ctx, result.IntegrationID)
	if err != nil {
		// Emit a warning rather than an error so Terraform does not mark the
		// successfully created registration as tainted and replace it on the next plan.
		resp.Diagnostics.AddWarning(
			"Key registered but refresh failed",
			fmt.Sprintf("Integration %s was created and retained in state. Run a refresh after resolving the read error: %s", result.IntegrationID, err),
		)
		return
	}

	resp.Diagnostics.Append(data.populate(key)...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

func (r *CustomerManagedEncryptionKeyResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var data customerManagedEncryptionKeyModel
	resp.Diagnostics.Append(req.State.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}

	key, err := r.client.GetCustomerManagedEncryptionKey(ctx, data.ID.ValueString())
	if zilliz.IsCustomerManagedEncryptionKeyNotFound(err) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Failed to read customer-managed encryption key", err.Error())
		return
	}

	resp.Diagnostics.Append(data.populate(key)...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

func (r *CustomerManagedEncryptionKeyResource) Update(_ context.Context, _ resource.UpdateRequest, resp *resource.UpdateResponse) {
	resp.Diagnostics.AddError("CMEK registration cannot be updated", "Changes require replacing this registration.")
}

func (r *CustomerManagedEncryptionKeyResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var data customerManagedEncryptionKeyModel
	resp.Diagnostics.Append(req.State.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if err := r.client.DeleteCustomerManagedEncryptionKey(ctx, data.ID.ValueString()); err != nil && !zilliz.IsCustomerManagedEncryptionKeyNotFound(err) {
		resp.Diagnostics.AddError("Failed to delete customer-managed encryption key", err.Error())
	}
}

func (r *CustomerManagedEncryptionKeyResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}
