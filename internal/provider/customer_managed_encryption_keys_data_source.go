package provider

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	zilliz "github.com/zilliztech/terraform-provider-zillizcloud/client"
)

var _ datasource.DataSourceWithConfigure = &CustomerManagedEncryptionKeysDataSource{}

type CustomerManagedEncryptionKeysDataSource struct {
	client *zilliz.Client
}

func NewCustomerManagedEncryptionKeysDataSource() datasource.DataSource {
	return &CustomerManagedEncryptionKeysDataSource{}
}

type cmekListModel struct {
	ProjectID types.String `tfsdk:"project_id"`
	RegionID  types.String `tfsdk:"region_id"`
	Count     types.Int64  `tfsdk:"total"`
	Keys      types.List   `tfsdk:"customer_managed_encryption_keys"`
}

func (d *CustomerManagedEncryptionKeysDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_customer_managed_encryption_keys"
}

func (d *CustomerManagedEncryptionKeysDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Lists accessible customer-managed encryption key registrations, including unavailable keys. " +
			"Fetches all pages internally. Deleted registrations are excluded.",
		Attributes: map[string]schema.Attribute{
			"project_id": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "Zilliz Cloud project ID.",
				Validators: []validator.String{
					stringvalidator.LengthBetween(1, 128),
				},
			},
			"region_id": schema.StringAttribute{
				Optional:            true,
				MarkdownDescription: "Optional Zilliz Cloud region filter.",
				Validators: []validator.String{
					stringvalidator.LengthBetween(1, 128),
				},
			},
			"total": schema.Int64Attribute{
				Computed:            true,
				MarkdownDescription: "Number of matching registrations (REST count).",
			},
			"customer_managed_encryption_keys": schema.ListNestedAttribute{
				Computed:            true,
				MarkdownDescription: "Matching registrations across all pages.",
				NestedObject: schema.NestedAttributeObject{
					Attributes: cmekDataSummary(),
				},
			},
		},
	}
}

func (d *CustomerManagedEncryptionKeysDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	var ok bool
	d.client, ok = req.ProviderData.(*zilliz.Client)
	if !ok {
		resp.Diagnostics.AddError("Unexpected provider type", fmt.Sprintf("Expected *zilliz.Client, got %T", req.ProviderData))
	}
}

func (d *CustomerManagedEncryptionKeysDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var data cmekListModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}

	items := []attr.Value{}
	seen := map[string]bool{}
	total := -1

	for pageNumber := 1; ; pageNumber++ {
		page, err := d.client.ListCustomerManagedEncryptionKeys(ctx, data.ProjectID.ValueString(), data.RegionID.ValueString(), pageNumber, 100)
		if err != nil {
			resp.Diagnostics.AddError("Failed to list customer-managed encryption keys", err.Error())
			return
		}
		if total < 0 {
			total = page.Count
		}
		if page.Count != total ||
			total < 0 ||
			page.CurrentPage != pageNumber ||
			page.PageSize != 100 ||
			(len(page.CustomerManagedEncryptionKeys) == 0 && len(items) < total) {
			resp.Diagnostics.AddError("Inconsistent CMEK pagination", "The API returned an incomplete or changing result. Run the query again.")
			return
		}

		for _, key := range page.CustomerManagedEncryptionKeys {
			if key.IntegrationID == "" || key.RegionID == "" || key.KeyIdentifier == "" || key.ExternalCred == nil || seen[key.IntegrationID] {
				resp.Diagnostics.AddError("Invalid CMEK list response", "The API returned an incomplete or duplicate registration.")
				return
			}
			seen[key.IntegrationID] = true

			credential, diags := cmekCredentialValue(key.ExternalCred)
			resp.Diagnostics.Append(diags...)

			item, diags := types.ObjectValue(cmekListItemTypes, map[string]attr.Value{
				"integration_id": types.StringValue(key.IntegrationID),
				"region_id":      types.StringValue(key.RegionID),
				"key_identifier": types.StringValue(key.KeyIdentifier),
				"external_cred":  credential,
				"status":         types.StringValue(key.Status),
				"message":        types.StringValue(key.Message),
				"create_time":    cmekOptionalString(key.CreateTime),
			})
			resp.Diagnostics.Append(diags...)
			items = append(items, item)
		}

		if len(items) > total {
			resp.Diagnostics.AddError("Inconsistent CMEK count", "The API returned more registrations than count.")
			return
		}
		if len(items) == total {
			break
		}
	}

	value, diags := types.ListValue(types.ObjectType{AttrTypes: cmekListItemTypes}, items)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	data.Keys = value
	data.Count = types.Int64Value(int64(total))
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}
