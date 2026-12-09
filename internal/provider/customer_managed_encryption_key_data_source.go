package provider

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	zilliz "github.com/zilliztech/terraform-provider-zillizcloud/client"
)

var _ datasource.DataSourceWithConfigure = &CustomerManagedEncryptionKeyDataSource{}

type CustomerManagedEncryptionKeyDataSource struct {
	client *zilliz.Client
}

func NewCustomerManagedEncryptionKeyDataSource() datasource.DataSource {
	return &CustomerManagedEncryptionKeyDataSource{}
}

func (d *CustomerManagedEncryptionKeyDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_customer_managed_encryption_key"
}

func cmekDataCredential(computed bool) schema.SingleNestedAttribute {
	stringAttr := func(description string, maxLength int) schema.StringAttribute {
		attr := schema.StringAttribute{
			Computed:            computed,
			Optional:            !computed,
			MarkdownDescription: description,
		}
		if !computed {
			attr.Validators = []validator.String{
				stringvalidator.LengthBetween(1, maxLength),
			}
		}
		return attr
	}

	externalIDDescription := "AWS role trust External ID."
	if !computed {
		externalIDDescription = "AWS role trust External ID; optional for validation."
	}

	return schema.SingleNestedAttribute{
		Computed: computed,
		Required: !computed,
		MarkdownDescription: "Cloud identity. AWS uses role_arn and optional external_id; " +
			"GCP uses gcp_project_id and service_account_email; " +
			"Azure uses client_id and tenant_id.",
		Attributes: map[string]schema.Attribute{
			"role_arn":              stringAttr("AWS IAM role ARN.", 2048),
			"external_id":           stringAttr(externalIDDescription, 1224),
			"gcp_project_id":        stringAttr("GCP project containing the prepared service account.", 128),
			"service_account_email": stringAttr("Prepared GCP service account email.", 254),
			"client_id":             stringAttr("Azure application client ID.", 36),
			"tenant_id":             stringAttr("Azure tenant ID.", 36),
		},
	}
}

func cmekDataSummary() map[string]schema.Attribute {
	return map[string]schema.Attribute{
		"integration_id": schema.StringAttribute{
			Computed:            true,
			MarkdownDescription: "CMEK integration ID.",
		},
		"region_id": schema.StringAttribute{
			Computed:            true,
			MarkdownDescription: "Zilliz Cloud region ID.",
		},
		"key_identifier": schema.StringAttribute{
			Computed:            true,
			MarkdownDescription: "Cloud KMS key identifier.",
		},
		"external_cred": cmekDataCredential(true),
		"status": schema.StringAttribute{
			Computed:            true,
			MarkdownDescription: "Key availability: AVAILABLE, UNAVAILABLE or UNKNOWN.",
		},
		"message": schema.StringAttribute{
			Computed:            true,
			MarkdownDescription: "Availability explanation; empty when available.",
		},
		"create_time": schema.StringAttribute{
			Computed:            true,
			MarkdownDescription: "Creation time in UTC ISO 8601 format, when returned by the API.",
		},
	}
}

func (d *CustomerManagedEncryptionKeyDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	attributes := cmekDataSummary()
	delete(attributes, "integration_id")

	attributes["id"] = schema.StringAttribute{
		Required:            true,
		MarkdownDescription: "CMEK integration ID.",
		Validators: []validator.String{
			stringvalidator.LengthBetween(1, 128),
		},
	}
	attributes["project_id"] = schema.StringAttribute{
		Computed:            true,
		MarkdownDescription: "Owning Zilliz Cloud project ID.",
	}
	attributes["related_clusters"] = schema.ListNestedAttribute{
		Computed:            true,
		MarkdownDescription: "Associated clusters.",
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
	}

	resp.Schema = schema.Schema{
		MarkdownDescription: "Reads a customer-managed encryption key registration by integration ID, including unavailable keys.",
		Attributes:          attributes,
	}
}

func (d *CustomerManagedEncryptionKeyDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	var ok bool
	d.client, ok = req.ProviderData.(*zilliz.Client)
	if !ok {
		resp.Diagnostics.AddError("Unexpected provider type", fmt.Sprintf("Expected *zilliz.Client, got %T", req.ProviderData))
	}
}

func (d *CustomerManagedEncryptionKeyDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var data customerManagedEncryptionKeyModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}

	key, err := d.client.GetCustomerManagedEncryptionKey(ctx, data.ID.ValueString())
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
