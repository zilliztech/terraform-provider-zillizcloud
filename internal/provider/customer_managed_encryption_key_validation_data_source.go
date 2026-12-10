package provider

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	zilliz "github.com/zilliztech/terraform-provider-zillizcloud/client"
)

var _ datasource.DataSourceWithConfigure = &CustomerManagedEncryptionKeyValidationDataSource{}
var _ datasource.DataSourceWithValidateConfig = &CustomerManagedEncryptionKeyValidationDataSource{}

type CustomerManagedEncryptionKeyValidationDataSource struct {
	client *zilliz.Client
}

func NewCustomerManagedEncryptionKeyValidationDataSource() datasource.DataSource {
	return &CustomerManagedEncryptionKeyValidationDataSource{}
}

type cmekValidationModel struct {
	ProjectID     types.String `tfsdk:"project_id"`
	RegionID      types.String `tfsdk:"region_id"`
	KeyIdentifier types.String `tfsdk:"key_identifier"`
	ExternalCred  types.Object `tfsdk:"external_cred"`
	Success       types.Bool   `tfsdk:"success"`
	Message       types.String `tfsdk:"message"`
}

func (d *CustomerManagedEncryptionKeyValidationDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_customer_managed_encryption_key_validation"
}

func (d *CustomerManagedEncryptionKeyValidationDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Validates an existing cloud key and identity without registering them. " +
			"A completed negative validation returns success=false and a message. " +
			"API request failures produce Terraform diagnostics. " +
			"Use a lifecycle postcondition to require a successful result.",
		Attributes: map[string]schema.Attribute{
			"project_id": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "Zilliz Cloud project ID.",
				Validators: []validator.String{
					stringvalidator.LengthBetween(1, 128),
				},
			},
			"region_id": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "Zilliz Cloud region ID: aws-..., gcp-... or az-....",
				Validators: []validator.String{
					stringvalidator.LengthBetween(1, 128),
				},
			},
			"key_identifier": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "AWS KMS key ARN, GCP CryptoKey resource name or versionless Azure Key Vault key URL (https://<vault-name>.vault.azure.net/keys/<key-name>).",
				Validators: []validator.String{
					stringvalidator.LengthBetween(1, 1024),
				},
			},
			"external_cred": cmekDataCredential(false),
			"success": schema.BoolAttribute{
				Computed:            true,
				MarkdownDescription: "Whether validation succeeded.",
			},
			"message": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "Validation explanation; empty on success.",
			},
		},
	}
}

func (d *CustomerManagedEncryptionKeyValidationDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	var ok bool
	d.client, ok = req.ProviderData.(*zilliz.Client)
	if !ok {
		resp.Diagnostics.AddError("Unexpected provider type", fmt.Sprintf("Expected *zilliz.Client, got %T", req.ProviderData))
	}
}

func (d *CustomerManagedEncryptionKeyValidationDataSource) ValidateConfig(ctx context.Context, req datasource.ValidateConfigRequest, resp *datasource.ValidateConfigResponse) {
	var data cmekValidationModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}
	validateCmekConfiguration(data.RegionID, data.KeyIdentifier, data.ExternalCred, false, &resp.Diagnostics)
}

func (d *CustomerManagedEncryptionKeyValidationDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var data cmekValidationModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &data)...)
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

	result, err := d.client.ValidateCustomerManagedEncryptionKey(ctx, &zilliz.CustomerManagedEncryptionKeyRequest{
		ProjectID:     data.ProjectID.ValueString(),
		RegionID:      data.RegionID.ValueString(),
		KeyIdentifier: data.KeyIdentifier.ValueString(),
		ExternalCred:  credential,
	})
	if err != nil {
		resp.Diagnostics.AddError("Failed to validate customer-managed encryption key", err.Error())
		return
	}

	data.Success = types.BoolValue(result.Success)
	data.Message = types.StringValue(result.Message)
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}
