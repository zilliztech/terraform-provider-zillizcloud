package cluster

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework-timeouts/resource/timeouts"
	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/resourcevalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/mapdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/objectplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/setdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-log/tflog"
	zilliz "github.com/zilliztech/terraform-provider-zillizcloud/client"
	util "github.com/zilliztech/terraform-provider-zillizcloud/client/retry"
	customvalidator "github.com/zilliztech/terraform-provider-zillizcloud/internal/validator"
)

const (
	defaultClusterCreateTimeout time.Duration = 45 * time.Minute
	defaultClusterUpdateTimeout time.Duration = 30 * time.Minute

	FreePlan             string = "Free"
	ServerlessPlan       string = "Serverless"
	StandardPlan         string = "Standard"
	EnterprisePlan       string = "Enterprise"
	BusinessCriticalPlan string = "BusinessCritical"
)

// Ensure provider defined types fully satisfy framework interfaces.
var (
	_ resource.Resource                   = &ClusterResource{}
	_ resource.ResourceWithConfigure      = &ClusterResource{}
	_ resource.ResourceWithImportState    = &ClusterResource{}
	_ resource.ResourceWithModifyPlan     = &ClusterResource{}
	_ resource.ResourceWithValidateConfig = &ClusterResource{}
	_ resource.ResourceWithUpgradeState   = &ClusterResource{}
)

func NewClusterResource() resource.Resource {
	return &ClusterResource{}
}

// ClusterResource defines the resource implementation.
type ClusterResource struct {
	client  *zilliz.Client
	store   ClusterStore
	timeout func() time.Duration
}

func (r *ClusterResource) ConfigValidators(ctx context.Context) []resource.ConfigValidator {
	return []resource.ConfigValidator{
		resourcevalidator.Conflicting(
			path.MatchRoot("cu_size"),
			path.MatchRoot("cu_settings"),
		),
		resourcevalidator.Conflicting(
			path.MatchRoot("replica"),
			path.MatchRoot("replica_settings"),
		),
	}
}

func (r *ClusterResource) Metadata(ctx context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_cluster"
}

func (r *ClusterResource) Schema(ctx context.Context, req resource.SchemaRequest, resp *resource.SchemaResponse) {
	version := versionSelectionSchema("Milvus version selected when creating a Dedicated cluster. Adding, removing, or changing this selection on an existing cluster plans a replacement that can delete cluster data. Keep it unset for existing or imported clusters that should be preserved. Use the cluster upgrade workflow to change their running version.", "GA", "PUBLIC_PREVIEW")
	version.PlanModifiers = []planmodifier.Object{objectplanmodifier.RequiresReplace()}
	resp.Schema = schema.Schema{
		Version:             1,
		MarkdownDescription: "Cluster resource. If 'plan', 'cu_size' and 'cu_type' are not specified, then a free cluster is created.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				MarkdownDescription: "Cluster identifier",
				Computed:            true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"cluster_name": schema.StringAttribute{
				MarkdownDescription: "The name of the cluster to be created. It is a string of no more than 32 characters.",
				Required:            true,
			},
			"project_id": schema.StringAttribute{
				MarkdownDescription: "The ID of the project where the cluster is to be created.",
				Required:            true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
			},
			"plan": schema.StringAttribute{
				MarkdownDescription: "The plan tier of the Zilliz Cloud service. Available options are Serverless, Standard and Enterprise.",
				Optional:            true,
				Computed:            true,
				Validators: []validator.String{
					stringvalidator.OneOf(FreePlan, ServerlessPlan, StandardPlan, EnterprisePlan, BusinessCriticalPlan),
				},
			},
			"cu_size": schema.Int64Attribute{
				MarkdownDescription: "The size of the CU to be used for the created cluster. It is an integer from 1 to 256.",
				Optional:            true,
				Computed:            true,
				PlanModifiers: []planmodifier.Int64{
					int64planmodifier.UseStateForUnknown(),
				},
				Validators: []validator.Int64{
					int64validator.AtLeast(1),
				},
			},
			"cu_type": schema.StringAttribute{
				MarkdownDescription: `The type of the CU used for the Zilliz Cloud cluster to be created. Available options are Performance-optimized, Capacity-optimized and Tiered-storage.`,
				Optional:            true,
				Computed:            true,
				Default:             stringdefault.StaticString("Performance-optimized"),
				Validators: []validator.String{
					stringvalidator.OneOf("Performance-optimized", "Capacity-optimized", "Tiered-storage", "Extended-capacity"),
				},
			},
			"username": schema.StringAttribute{
				MarkdownDescription: "The name of the cluster user generated by default.",
				Computed:            true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"password": schema.StringAttribute{
				MarkdownDescription: "The password of the cluster user generated by default. It will not be displayed again, so note it down and securely store it.",
				Computed:            true,
				Sensitive:           true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"prompt": schema.StringAttribute{
				MarkdownDescription: "The statement indicating that this operation succeeds.",
				Computed:            true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"description": schema.StringAttribute{
				MarkdownDescription: "An optional description about the cluster.",
				Computed:            true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"region_id": schema.StringAttribute{
				MarkdownDescription: "The ID of the region where the cluster is to be created. Required unless region_id is configured in the provider. If omitted, the provider's region_id is used.",
				Optional:            true,
				Computed:            true,
			},
			"version": version,
			"milvus_version": schema.StringAttribute{
				MarkdownDescription: "The Milvus version series currently reported by the cluster.",
				Computed:            true,
			},
			"desired_status": schema.StringAttribute{
				MarkdownDescription: "The desired status of the cluster. Possible values are RUNNING and SUSPENDED. Defaults to RUNNING.",
				Optional:            true,
				Computed:            true,
				Default:             stringdefault.StaticString("RUNNING"),
				Validators: []validator.String{
					stringvalidator.OneOf("RUNNING", "SUSPENDED"),
				},
			},
			"status": schema.StringAttribute{
				MarkdownDescription: "The current status of the cluster. Possible values are RUNNING, SUSPENDING, SUSPENDED, and RESUMING.",
				Computed:            true,
				Optional:            true,
			},
			"connect_address": schema.StringAttribute{
				MarkdownDescription: "The endpoint used to connect to the cluster. For Free, Serverless and Dedicated clusters this is the public endpoint reachable from the internet; for BYOC clusters this is the internal address within your VPC.",
				Computed:            true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"private_link_address": schema.StringAttribute{
				MarkdownDescription: "The private endpoint of the cluster. You can set up a private link to allow your VPS in the same cloud region to access your cluster.",
				Computed:            true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"public_address_enabled": schema.BoolAttribute{
				MarkdownDescription: "Whether the cluster's public address is enabled. When omitted, the provider tracks the current value without managing it — new clusters default to enabled on the API side, and out-of-band changes (e.g. from the console) are preserved. Set it explicitly to manage the value declaratively. Only dedicated (non-BYOC) clusters have a public address; when disabled, the cluster is only reachable via its private link address. Disabling requires an active private link (Enterprise plan or higher); note that private link setup is asynchronous, so a newly registered `zillizcloud_private_endpoint` may take a few minutes before the public address can be disabled. This attribute does not apply to BYOC clusters (they have no public address); configuring it on a BYOC cluster is an error.",
				Optional:            true,
				Computed:            true,
			},
			"create_time": schema.StringAttribute{
				MarkdownDescription: "The time at which the cluster has been created.",
				Computed:            true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"labels": schema.MapAttribute{
				MarkdownDescription: "A map of labels to assign to the cluster. Labels are key-value pairs that can be used to organize and categorize clusters.",
				Optional:            true,
				Computed:            true,
				ElementType:         types.StringType,
				Default: mapdefault.StaticValue(
					types.MapValueMust(types.StringType, map[string]attr.Value{}),
				),
				Validators: []validator.Map{
					customvalidator.K8sLabelMapValidator{},
				},
			},
			"replica": schema.Int64Attribute{
				MarkdownDescription: "The number of replicas for the cluster. If omitted, the API default/current value is used.",
				Optional:            true,
				Computed:            true,
				PlanModifiers: []planmodifier.Int64{
					int64planmodifier.UseStateForUnknown(),
				},
				Validators: []validator.Int64{
					int64validator.AtLeast(1),
					customvalidator.ReplicaCuSizeValidator{},
				},
			},
			"load_balancer_security_groups": schema.SetAttribute{
				MarkdownDescription: "A set of security group IDs to associate with the load balancer of the cluster.",
				Optional:            true,
				Computed:            true,
				ElementType:         types.StringType,
				Default:             setdefault.StaticValue(types.SetNull(types.StringType)),
				DeprecationMessage:  "This field is deprecated. Use the zillizcloud_cluster_load_balancer_security_groups resource instead.",
			},
			"cu_settings": schema.SingleNestedAttribute{
				MarkdownDescription: "Query CU (computing unit) scaling configuration for the cluster. The cu_settings and cu_size cannot be set simultaneously.",
				Optional:            true,
				Attributes: map[string]schema.Attribute{
					"dynamic_scaling": schema.SingleNestedAttribute{
						MarkdownDescription: "Dynamic scaling configuration for query CUs (computing units).",
						Optional:            true,
						Attributes: map[string]schema.Attribute{
							"min": schema.Int64Attribute{
								MarkdownDescription: "Minimum number of query CUs (computing units) for autoscaling. Must be at least 1.",
								Optional:            true,
								Validators: []validator.Int64{
									int64validator.AtLeast(1),
								},
							},
							"max": schema.Int64Attribute{
								MarkdownDescription: "Maximum number of query CUs (computing units) for autoscaling. Must be greater than or equal to min.",
								Optional:            true,
								Validators: []validator.Int64{
									int64validator.AtLeast(1),
								},
							},
						},
					},
					"schedule_scaling": schema.ListNestedAttribute{
						MarkdownDescription: "Scheduled scaling configuration for query CUs (computing units). Allows you to schedule CU scaling at specific times using cron expressions.",
						Optional:            true,
						NestedObject: schema.NestedAttributeObject{
							Attributes: map[string]schema.Attribute{
								"timezone": schema.StringAttribute{
									MarkdownDescription: "The timezone for the cron expression. Defaults to Etc/UTC.",
									Optional:            true,
									Computed:            true,
									Default:             stringdefault.StaticString("Etc/UTC"),
								},
								"cron": schema.StringAttribute{
									MarkdownDescription: "Cron expression defining when the scheduled scaling should occur.",
									Required:            true,
								},
								"target": schema.Int64Attribute{
									MarkdownDescription: "Target number of query CUs (computing units) for the scheduled scaling. Must be at least 1.",
									Required:            true,
									Validators: []validator.Int64{
										int64validator.AtLeast(1),
									},
								},
							},
						},
					},
				},
			},
			"replica_settings": schema.SingleNestedAttribute{
				MarkdownDescription: "Query CU replica scaling configuration for the cluster. The replica_settings and replica cannot be set simultaneously.",
				Optional:            true,
				Attributes: map[string]schema.Attribute{
					"dynamic_scaling": schema.SingleNestedAttribute{
						MarkdownDescription: "Dynamic scaling configuration for query CU replicas.",
						Optional:            true,
						Attributes: map[string]schema.Attribute{
							"min": schema.Int64Attribute{
								MarkdownDescription: "Minimum number of query CU replicas for autoscaling. Must be at least 1.",
								Optional:            true,
								Validators: []validator.Int64{
									int64validator.AtLeast(1),
								},
							},
							"max": schema.Int64Attribute{
								MarkdownDescription: "Maximum number of query CU replicas for autoscaling. Must be greater than or equal to min.",
								Optional:            true,
								Validators: []validator.Int64{
									int64validator.AtLeast(1),
								},
							},
						},
					},
					"schedule_scaling": schema.ListNestedAttribute{
						MarkdownDescription: "Scheduled scaling configuration for query CU replicas. Allows you to schedule replica scaling at specific times using cron expressions.",
						Optional:            true,
						NestedObject: schema.NestedAttributeObject{
							Attributes: map[string]schema.Attribute{
								"timezone": schema.StringAttribute{
									MarkdownDescription: "The timezone for the cron expression. Defaults to Etc/UTC.",
									Optional:            true,
									Computed:            true,
									Default:             stringdefault.StaticString("Etc/UTC"),
								},
								"cron": schema.StringAttribute{
									MarkdownDescription: "Cron expression defining when the scheduled scaling should occur.",
									Required:            true,
								},
								"target": schema.Int64Attribute{
									MarkdownDescription: "Target number of query CU replicas for the scheduled scaling. Must be at least 1.",
									Required:            true,
									Validators: []validator.Int64{
										int64validator.AtLeast(1),
									},
								},
							},
						},
					},
				},
			},
			"key_identifier": schema.StringAttribute{
				MarkdownDescription: "Encryption key identifier for a Dedicated cluster: an AWS KMS key ARN, GCP CryptoKey resource name, or versionless Azure AES Key Vault key URL. The key must be registered as an AVAILABLE CMEK integration in the same project and region. Supported for SaaS and BYOC subject to backend eligibility. Immutable after creation; omit both key fields on an existing cluster to preserve its key during in-place updates. When replacing an encrypted cluster (for example on version or project changes), explicitly set key_identifier (or \"\" to create an unencrypted replacement). The legacy aws_cse_key_arn alias is retained in state with the same value. When importing, the key can only be recovered if the cluster API returns it.",
				Optional:            true,
				Computed:            true,
			},
			"aws_cse_key_arn": schema.StringAttribute{
				MarkdownDescription: "Legacy alias for key_identifier. Existing configurations and state remain supported for all clouds. Prefer key_identifier for new configurations. If both fields are configured they must match; switching field names for the same key does not change the cluster. The effective key is immutable after creation.",
				Optional:            true,
				Computed:            true,
			},
			"bucket_info": schema.SingleNestedAttribute{
				MarkdownDescription: "Bucket information for the cluster. Only used for BYOC clusters.",
				Optional:            true,
				Attributes: map[string]schema.Attribute{
					"bucket_name": schema.StringAttribute{
						Required:            true,
						MarkdownDescription: "The name of the bucket to be used for the cluster.",
					},
					"prefix": schema.StringAttribute{
						Optional:            true,
						MarkdownDescription: "The prefix within the bucket to use for the cluster. If not provided, the cluster will use the bucket's root directory.",
					},
				},
			},
		},
		Blocks: map[string]schema.Block{
			"timeouts": timeouts.Block(ctx,
				timeouts.Opts{
					Create: true,
					CreateDescription: `Timeout defaults to 45 mins. Accepts a string that can be [parsed as a duration](https://pkg.go.dev/time#ParseDuration) ` +
						`consisting of numbers and unit suffixes, such as "30s" or "2h45m". Valid time units are ` +
						`"s" (seconds), "m" (minutes), "h" (hours).`,
					Update: true,
					UpdateDescription: `Timeout defaults to 30 mins. Accepts a string that can be [parsed as a duration](https://pkg.go.dev/time#ParseDuration) ` +
						`consisting of numbers and unit suffixes, such as "30s" or "2h45m". Valid time units are ` +
						`"s" (seconds), "m" (minutes), "h" (hours).`,
				},
			),
		},
	}
}

func (r *ClusterResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() {
		return
	}
	var config ClusterResourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(validateClusterKeyIdentifiers(config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	versionPath := path.Root("version")
	var version types.Object
	var plan types.String
	var planProject types.String
	resp.Diagnostics.Append(req.Plan.GetAttribute(ctx, versionPath, &version)...)
	resp.Diagnostics.Append(req.Plan.GetAttribute(ctx, path.Root("plan"), &plan)...)
	resp.Diagnostics.Append(req.Plan.GetAttribute(ctx, path.Root("project_id"), &planProject)...)
	if resp.Diagnostics.HasError() {
		return
	}

	var state ClusterResourceModel
	if !req.State.Raw.IsNull() {
		resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
		var stateVersion types.Object
		resp.Diagnostics.Append(req.State.GetAttribute(ctx, versionPath, &stateVersion)...)
		if resp.Diagnostics.HasError() {
			return
		}
		// Attribute RequiresReplace modifiers run outside ModifyPlan's response slice,
		// so check the replacement-triggering attributes directly. When replacing an
		// encrypted cluster, Terraform re-plans Create with null state, which would
		// silently drop the CMEK key if both key fields were omitted.
		replacing := len(resp.RequiresReplace) > 0 || !state.ProjectId.Equal(planProject) || !stateVersion.Equal(version)
		stateKey := state.keyIdentifier()
		if replacing && !stateKey.IsNull() && !stateKey.IsUnknown() && stateKey.ValueString() != "" &&
			config.KeyIdentifier.IsNull() && config.AwsCseKeyArn.IsNull() {
			resp.Diagnostics.AddAttributeError(
				path.Root("key_identifier"),
				"Cluster replacement requires explicit encryption key choice",
				"This cluster currently uses a customer-managed encryption key, but neither key_identifier nor aws_cse_key_arn is configured. Replacing the cluster without setting a key would create an unencrypted cluster. Set key_identifier to the key for the replacement cluster, or set key_identifier = \"\" to replace it without a customer-managed encryption key.",
			)
			return
		}
	}
	key := config.keyIdentifier()
	if config.KeyIdentifier.IsUnknown() || config.AwsCseKeyArn.IsUnknown() {
		key = types.StringUnknown()
	}
	if config.KeyIdentifier.IsNull() && config.AwsCseKeyArn.IsNull() {
		key = types.StringNull()
		if !req.State.Raw.IsNull() {
			key = state.keyIdentifier()
		}
	}
	// Key changes cannot be rejected here: project/version changes or an
	// explicit replacement may legitimately create a different cluster. Update
	// rejects in-place key changes before making any remote writes.
	// Never resolve an explicitly unknown input from its alias. Terraform must
	// check both configured values again after their references are resolved.
	canonical, legacy := key, key
	if !config.KeyIdentifier.IsNull() {
		canonical = config.KeyIdentifier
	}
	if !config.AwsCseKeyArn.IsNull() {
		legacy = config.AwsCseKeyArn
	}
	resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("key_identifier"), canonical)...)
	resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("aws_cse_key_arn"), legacy)...)

	if !version.IsNull() && !version.IsUnknown() && (plan.ValueString() == FreePlan || plan.ValueString() == ServerlessPlan) {
		resp.Diagnostics.AddAttributeError(versionPath, "Version selection requires a Dedicated cluster",
			"Choose a Dedicated plan or omit the version.")
	}
}

func (r *ClusterResource) Configure(ctx context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}

	client, ok := req.ProviderData.(*zilliz.Client)

	if !ok {
		resp.Diagnostics.AddError(
			"Unexpected Data Source Configure Type",
			fmt.Sprintf("Expected *http.Client, got: %T. Please report this issue to the provider developers.", req.ProviderData),
		)

		return
	}

	r.client = client
	r.store = &ClusterStoreImpl{client: client}
}

func CloneClient(ctx context.Context, client *zilliz.Client, data *ClusterResourceModel) (*zilliz.Client, error) {
	regionId := client.RegionId

	if data.RegionId.ValueString() != "" {
		regionId = data.RegionId.ValueString()
	}

	ctx = tflog.SetField(ctx, "RegionID", regionId)
	tflog.Info(ctx, "Clone Client...")

	return client.Clone(zilliz.WithCloudRegionId(regionId))
}

func convertTerraformMapToStringMap(terraformMap types.Map) map[string]string {
	labels := make(map[string]string)
	if !terraformMap.IsNull() && !terraformMap.IsUnknown() {
		elements := terraformMap.Elements()
		for k, v := range elements {
			if strValue, ok := v.(types.String); ok {
				labels[k] = strValue.ValueString()
			}
		}
	}
	return labels
}

func shouldConfigureAutoscalingAfterCreate(plan ClusterResourceModel) bool {
	if plan.CuSettings != nil && !plan.CuSettings.IsSchedulesNull() {
		return true
	}
	if plan.ReplicaSettings == nil {
		return false
	}
	return !plan.ReplicaSettings.IsDynamicScalingNull() || !plan.ReplicaSettings.IsSchedulesNull()
}

func validateAutoscalingSettings(plan ClusterResourceModel) diag.Diagnostics {
	var diags diag.Diagnostics
	validateDynamicScaling := func(name string, settings *DynamicScaling) bool {
		if settings == nil {
			return true
		}
		minKnown := !settings.Min.IsNull() && !settings.Min.IsUnknown()
		maxKnown := !settings.Max.IsNull() && !settings.Max.IsUnknown()
		if minKnown != maxKnown {
			diags.AddError("Invalid autoscaling configuration", fmt.Sprintf("%s: dynamic_scaling requires both min and max.", name))
			return false
		}
		if minKnown && settings.Min.ValueInt64() > settings.Max.ValueInt64() {
			diags.AddError("Invalid autoscaling configuration", fmt.Sprintf(
				"%s: min (%d) must be <= max (%d)",
				name, settings.Min.ValueInt64(), settings.Max.ValueInt64()))
			return false
		}
		return true
	}

	if plan.CuSettings != nil && !plan.CuSettings.IsDynamicScalingNull() && !plan.CuSettings.IsSchedulesNull() {
		diags.AddError("Invalid configuration", "cu_settings: cannot set both dynamic_scaling and schedule_scaling at the same time")
		return diags
	}
	if plan.ReplicaSettings != nil && !plan.ReplicaSettings.IsDynamicScalingNull() && !plan.ReplicaSettings.IsSchedulesNull() {
		diags.AddError("Invalid configuration", "replica_settings: cannot set both dynamic_scaling and schedule_scaling at the same time")
		return diags
	}

	if plan.CuSettings != nil && !validateDynamicScaling("cu_settings", plan.CuSettings.DynamicScaling) {
		return diags
	}
	if plan.ReplicaSettings != nil && !validateDynamicScaling("replica_settings", plan.ReplicaSettings.DynamicScaling) {
		return diags
	}

	return diags
}

func validateReplicaPlan(plan ClusterResourceModel) diag.Diagnostics {
	var diags diag.Diagnostics
	if plan.Plan.IsNull() || plan.Plan.IsUnknown() {
		return diags
	}

	planValue := plan.Plan.ValueString()
	if planValue == EnterprisePlan || planValue == BusinessCriticalPlan {
		return diags
	}

	if !plan.Replica.IsNull() && !plan.Replica.IsUnknown() && plan.Replica.ValueInt64() > 1 {
		diags.AddError("Invalid replica configuration", "replica greater than 1 requires Enterprise or BusinessCritical plan.")
		return diags
	}
	if plan.ReplicaSettings != nil && !plan.ReplicaSettings.IsDynamicScalingNull() &&
		plan.ReplicaSettings.DynamicScaling.Max.ValueInt64() > 1 {
		diags.AddError("Invalid replica autoscaling configuration", "replica_settings with max greater than 1 requires Enterprise or BusinessCritical plan.")
		return diags
	}
	if plan.ReplicaSettings != nil && !plan.ReplicaSettings.IsSchedulesNull() {
		for _, schedule := range plan.ReplicaSettings.ScheduleScaling {
			if !schedule.Target.IsNull() && !schedule.Target.IsUnknown() && schedule.Target.ValueInt64() > 1 {
				diags.AddError("Invalid replica autoscaling configuration", "replica_settings schedule target greater than 1 requires Enterprise or BusinessCritical plan.")
				return diags
			}
		}
	}

	return diags
}

func (r *ClusterResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	tflog.Info(ctx, "Create Cluster...")
	tfPlan := ClusterResourceModel{}

	createTimeout, diags := tfPlan.Timeouts.Create(ctx, defaultClusterCreateTimeout)
	if diags.HasError() {
		resp.Diagnostics.Append(diags...)
		return
	}
	ctx, cancel := context.WithTimeout(ctx, createTimeout)
	defer cancel()

	diags = req.Plan.Get(ctx, &tfPlan)
	if diags.HasError() {
		resp.Diagnostics.Append(diags...)
		return
	}
	resp.Diagnostics.Append(validateClusterKeyIdentifiers(tfPlan)...)
	resp.Diagnostics.Append(validateAutoscalingSettings(tfPlan)...)
	resp.Diagnostics.Append(validateReplicaPlan(tfPlan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// If cu_settings.dynamic_scaling is configured but cu_size is not explicitly set,
	// use the min value as the initial cu_size so the cluster starts at the correct size.
	if tfPlan.CuSettings != nil && !tfPlan.CuSettings.IsDynamicScalingNull() &&
		(tfPlan.CuSize.IsNull() || tfPlan.CuSize.IsUnknown()) {
		tfPlan.CuSize = tfPlan.CuSettings.DynamicScaling.Min
	}

	if tfPlan.keyIdentifier().IsUnknown() {
		resp.Diagnostics.AddError("Unknown cluster encryption key", "The effective key_identifier must be known before creating the cluster.")
		return
	}
	tfState := tfPlan
	tfState.KeyIdentifier = tfPlan.keyIdentifier()
	tfState.AwsCseKeyArn = tfState.KeyIdentifier

	tfState.completeForFreeOrServerless(&tfPlan)
	tfState.setUnknown()

	newState, err := r.store.Create(ctx, &tfPlan)
	if err != nil {
		resp.Diagnostics.AddError("Failed to create cluster", err.Error())
		return
	}
	tfState.ClusterId = newState.ClusterId
	tfState.Username = newState.Username
	tfState.Password = newState.Password
	tfState.Prompt = newState.Prompt
	if !tfPlan.CuSize.IsNull() && !tfPlan.CuSize.IsUnknown() {
		tfState.CuSize = tfPlan.CuSize
	} else {
		tfState.CuSize = types.Int64Value(1)
	}
	tfState.completeReplicaAfterCreate(tfPlan)
	tfState.Plan = types.StringValue("unknown")

	// Apply settings not supported by the create API, such as schedules or replica autoscaling.
	if shouldConfigureAutoscalingAfterCreate(tfPlan) {
		asDiags := r.handleAutoscalingUpdate(ctx, tfPlan, tfState)
		for _, d := range asDiags.Errors() {
			resp.Diagnostics.AddWarning(d.Summary(), d.Detail())
		}
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, tfState)...)

	r.tryBestUpdateStatesAfterCreation(ctx, &tfPlan, &tfState, resp)
}

// tryBestUpdateStatesAfterCreation is called after resource already created, so there're just warnings if anything wrong.
func (r *ClusterResource) tryBestUpdateStatesAfterCreation(ctx context.Context, plan, state *ClusterResourceModel, resp *resource.CreateResponse) {
	newState, isRunning := r.getStateAndWaitForRunning(ctx, state.ClusterId.ValueString())
	if !isRunning {
		resp.Diagnostics.AddWarning("Cluster created but not in RUNNING state", "The cluster was created successfully, but it is not in the RUNNING state after waiting for the specified timeout. Please check the Zilliz Cloud console for more details or contact support.")
	}
	// The create response has no running version. Keep a known null until a describe succeeds.
	state.MilvusVersion = types.StringNull()
	if newState != nil {
		state.syncKeyIdentifier(newState)
		state.Status = newState.Status
		state.MilvusVersion = newState.MilvusVersion
		state.ConnectAddress = newState.ConnectAddress
		state.PrivateLinkAddress = newState.PrivateLinkAddress
		state.CreateTime = newState.CreateTime
		state.Description = newState.Description
		state.RegionId = newState.RegionId
		state.Plan = newState.Plan
		if plan.Replica.IsNull() || plan.Replica.IsUnknown() {
			state.Replica = newState.Replica
		}
		// When the attribute is not configured the plan value is unknown; the
		// framework requires a known post-apply state, so adopt the remote value
		// (unconfigured means track, not manage). The remote value may itself be
		// null (BYOC — the toggle does not apply), which is preserved.
		if plan.PublicAddressEnabled.IsNull() || plan.PublicAddressEnabled.IsUnknown() {
			state.PublicAddressEnabled = newState.PublicAddressEnabled
		}
	}

	diags := resp.State.Set(ctx, state)
	if diags.HasError() {
		errorToWarning(resp, diags)
		return
	}

	if len(plan.SecurityGroups.Elements()) != 0 {
		err := r.handleSecurityGroupsUpdate(ctx, *plan, *state)
		if err != nil {
			resp.Diagnostics.AddWarning("Failed to update cluster security groups", err.Error())
			return
		}
		state.SecurityGroups = plan.SecurityGroups
	}

	// The create API cannot disable the public address, so apply it here on a
	// best-effort basis. Disabling requires an existing private link, which a
	// fresh cluster usually does not have yet; surface the API error as a warning.
	// On failure the state keeps the plan's false even though the address is
	// still enabled: the framework requires the post-apply state to match known
	// plan values, so the truth can only be restored by the next refresh, which
	// surfaces it as drift that the update path then rejects with a hard error.
	if !plan.PublicAddressEnabled.IsNull() && !plan.PublicAddressEnabled.IsUnknown() && !plan.PublicAddressEnabled.ValueBool() {
		if err := r.store.UpdatePublicAddressEnabled(ctx, state.ClusterId.ValueString(), false); err != nil {
			resp.Diagnostics.AddWarning("Failed to disable cluster public address",
				err.Error()+" If this cluster type does not support disabling the public address (Free/Serverless/BYOC), remove public_address_enabled from the configuration — keeping it makes every subsequent terraform apply fail, because the configuration keeps requesting a state this cluster cannot have. Otherwise set up a private link first, then run terraform apply again.")
		} else {
			state.PublicAddressEnabled = types.BoolValue(false)
		}
	}

	diags = resp.State.Set(ctx, state)
	if diags.HasError() {
		errorToWarning(resp, diags)
	}
}

func errorToWarning(resp *resource.CreateResponse, diagnostics diag.Diagnostics) {
	for _, diag := range diagnostics.Errors() {
		resp.Diagnostics.AddWarning(diag.Summary(), diag.Detail())
	}
}

func (r *ClusterResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	tflog.Info(ctx, "Read Cluster...")
	var state ClusterResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	cluster, err := r.store.Get(ctx, state.ClusterId.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Failed to get cluster", err.Error())
		return
	}

	state.ClusterId = cluster.ClusterId
	state.MilvusVersion = cluster.MilvusVersion
	state.ClusterName = cluster.ClusterName
	state.ProjectId = cluster.ProjectId
	state.RegionId = cluster.RegionId
	state.Description = cluster.Description
	state.Status = cluster.Status
	state.ConnectAddress = cluster.ConnectAddress
	state.PrivateLinkAddress = cluster.PrivateLinkAddress
	state.PublicAddressEnabled = cluster.PublicAddressEnabled
	state.CreateTime = cluster.CreateTime
	state.Plan = cluster.Plan
	state.Replica = cluster.Replica
	state.CuSize = cluster.CuSize
	state.CuType = cluster.CuType
	state.syncKeyIdentifier(cluster)

	// Sync autoscaling settings from API unconditionally so drift detection
	// works in all directions: console adds, console changes, console removes.
	// store.Get returns nil when the cluster has no autoscaling configured.
	state.CuSettings = cluster.CuSettings
	state.ReplicaSettings = cluster.ReplicaSettings

	if state.DesiredStatus.IsNull() {
		state.DesiredStatus = cluster.Status
	}

	state.completeForFreeOrServerless(cluster)

	labels, err := r.store.GetLabels(ctx, state.ClusterId.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Failed to get cluster labels", err.Error())
		return
	}
	state.Labels = labels

	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *ClusterResource) handleCuSizeUpdate(ctx context.Context, plan, state ClusterResourceModel) diag.Diagnostics {
	var diags diag.Diagnostics

	err := r.store.UpgradeCuSize(ctx, state.ClusterId.ValueString(), int(plan.CuSize.ValueInt64()))
	if err != nil {
		diags.AddError("Failed to modify cluster", err.Error())
		return diags
	}

	err = r.waitForStatus(ctx, r.timeout(), state.ClusterId.ValueString(), "RUNNING")
	if err != nil && !util.IsNetworkGiveUpError(err) {
		diags.AddError("Failed to wait for cluster to enter RUNNING state", err.Error())
	}
	return diags
}

func (r *ClusterResource) handleReplicaUpdate(ctx context.Context, plan, state ClusterResourceModel) diag.Diagnostics {
	var diags diag.Diagnostics

	err := r.store.ModifyReplica(ctx, state.ClusterId.ValueString(), int(plan.Replica.ValueInt64()))
	if err != nil {
		diags.AddError("Failed to modify cluster replica", err.Error())
		return diags
	}

	err = r.waitForStatus(ctx, r.timeout(), state.ClusterId.ValueString(), "RUNNING")
	if err != nil && !util.IsNetworkGiveUpError(err) {
		diags.AddError("Failed to wait for cluster to enter RUNNING state", err.Error())
	}
	return diags
}

func (r *ClusterResource) handleStatusUpdate(ctx context.Context, plan, state ClusterResourceModel) diag.Diagnostics {
	var diags diag.Diagnostics

	if !plan.isStatusChangeRequired(state) {
		return diags
	}

	action := plan.getStatusAction(state)
	var err error
	var targetStatus string

	switch action {
	case StatusActionSuspend:
		err = r.store.SuspendCluster(ctx, state.ClusterId.ValueString())
		targetStatus = "SUSPENDED"
		if err != nil {
			diags.AddError("Failed to suspend cluster", err.Error())
			return diags
		}
	case StatusActionResume:
		err = r.store.ResumeCluster(ctx, state.ClusterId.ValueString())
		targetStatus = "RUNNING"
		if err != nil {
			diags.AddError("Failed to resume cluster", err.Error())
			return diags
		}
	case StatusActionNone:
		return diags
	}

	err = r.waitForStatus(ctx, r.timeout(), state.ClusterId.ValueString(), targetStatus)
	if err != nil && !util.IsNetworkGiveUpError(err) {
		diags.AddError("Failed to wait for cluster to enter desired state", err.Error())
	}
	return diags
}

func (r *ClusterResource) handleLabelsUpdate(ctx context.Context, plan, state ClusterResourceModel) diag.Diagnostics {
	var diags diag.Diagnostics

	labels := convertTerraformMapToStringMap(plan.Labels)

	err := r.store.UpdateLabels(ctx, state.ClusterId.ValueString(), labels)
	if err != nil {
		diags.AddError("Failed to update cluster labels", err.Error())
		return diags
	}

	return diags
}

func (r *ClusterResource) handleClusterNameUpdate(ctx context.Context, plan, state ClusterResourceModel) diag.Diagnostics {
	var diags diag.Diagnostics

	err := r.store.ModifyClusterProperties(ctx, state.ClusterId.ValueString(), plan.ClusterName.ValueString())
	if err != nil {
		diags.AddError("Failed to modify cluster name", err.Error())
		return diags
	}

	return diags
}

func (r *ClusterResource) handleSecurityGroupsUpdate(ctx context.Context, plan, state ClusterResourceModel) error {
	// Convert Terraform set to Go slice
	var securityGroupIds []string
	elements := plan.SecurityGroups.Elements()
	for _, elem := range elements {
		if strValue, ok := elem.(types.String); ok {
			securityGroupIds = append(securityGroupIds, strValue.ValueString())
		}
	}
	err := r.store.UpsertSecurityGroups(ctx, state.ClusterId.ValueString(), securityGroupIds)
	if err != nil {
		return fmt.Errorf("failed to update cluster security groups: %w", err)
	}

	return nil
}

func (r *ClusterResource) handlePublicAddressUpdate(ctx context.Context, plan, state ClusterResourceModel) diag.Diagnostics {
	var diags diag.Diagnostics

	clusterId := state.ClusterId.ValueString()

	// Without a schema default the plan value can be unknown (e.g. a new cluster
	// created without the attribute); bail out defensively rather than panic on
	// ValueBool() in that case.
	if plan.PublicAddressEnabled.IsNull() || plan.PublicAddressEnabled.IsUnknown() {
		return diags
	}

	// A null state means the API omits the field for this cluster — the toggle
	// does not apply (BYOC, which has no public address). Any explicitly
	// configured value against a null state is a misconfiguration: reject it
	// with guidance rather than issuing a call the API would reject anyway.
	if state.PublicAddressEnabled.IsNull() {
		diags.AddError("public_address_enabled does not apply to this cluster",
			"The API reports no public address for this cluster, so the public_address_enabled attribute is not applicable to it (this is the case for BYOC clusters, whose connect address is a VPC-internal address). Remove public_address_enabled from the configuration.")
		return diags
	}

	// Fail fast with actionable guidance instead of surfacing the raw API error:
	// the API rejects disabling the public address when no private link exists.
	// A live Get is deliberate: private link attachment is asynchronous and may
	// have completed after the plan-phase refresh, so state.PrivateLinkAddress
	// can be stale at apply time.
	if !plan.PublicAddressEnabled.ValueBool() {
		cluster, err := r.store.Get(ctx, clusterId)
		if err != nil {
			diags.AddError("Failed to get cluster", err.Error())
			return diags
		}
		if cluster.PrivateLinkAddress.ValueString() == "" {
			diags.AddError("Cannot disable public address",
				"Only dedicated (non-BYOC) clusters with an active private link support disabling the public address, and this cluster has no private link address yet. Private link requires the Enterprise plan or higher. If you have just registered a zillizcloud_private_endpoint, private link setup is asynchronous on the Zilliz Cloud side — wait a few minutes and run terraform apply again. Otherwise configure zillizcloud_private_endpoint (and its whitelist) first, and make sure it is applied before this change (e.g. with depends_on).")
			return diags
		}
	}

	if err := r.store.UpdatePublicAddressEnabled(ctx, clusterId, plan.PublicAddressEnabled.ValueBool()); err != nil {
		diags.AddError("Failed to update cluster public address", err.Error())
		return diags
	}

	// Waiting for RUNNING here is what makes the post-update Get (populate at
	// the end of Update) return the converged publicAddressEnabled, so the
	// final state matches the known plan value and the framework's consistency
	// check passes. The toggle is an async workflow on the server side, but
	// its DAG flips the domain record (and verifies the infra-level change has
	// actually taken effect) strictly before restoring the instance status to
	// RUNNING — so RUNNING means the public address is truly on/off, not just
	// that a status enum changed. This depends on the intermediate status
	// (DISABLE/ENABLE_PUBLIC_DOMAIN) staying visible rather than being
	// display-mapped to RUNNING; if that ever changes, poll
	// publicAddressEnabled itself instead.
	err := r.waitForStatus(ctx, r.timeout(), clusterId, "RUNNING")
	if err != nil && !util.IsNetworkGiveUpError(err) {
		diags.AddError("Failed to wait for cluster to enter RUNNING state", err.Error())
	}
	return diags
}

// handleAutoscalingUpdate sends a single API call with the complete autoscaling state
// (cu + replica) to avoid partial overwrites — the API replaces the entire autoscaling object.
func (r *ClusterResource) handleAutoscalingUpdate(ctx context.Context, plan, state ClusterResourceModel) diag.Diagnostics {
	ptrInt := func(v int64) *int { i := int(v); return &i }

	diags := validateAutoscalingSettings(plan)
	if diags.HasError() {
		return diags
	}

	// Build the combined payload
	params := &zilliz.ModifyAutoscalingCombinedParams{
		Autoscaling: zilliz.AutoscalingConfig{
			CU:      &zilliz.AutoscalingPolicy{},
			Replica: &zilliz.AutoscalingPolicy{},
		},
	}

	if plan.CuSettings != nil && !plan.CuSettings.IsDynamicScalingNull() {
		params.Autoscaling.CU.Min = ptrInt(plan.CuSettings.DynamicScaling.Min.ValueInt64())
		params.Autoscaling.CU.Max = ptrInt(plan.CuSettings.DynamicScaling.Max.ValueInt64())
	}
	if plan.CuSettings != nil && !plan.CuSettings.IsSchedulesNull() {
		schedules := make([]zilliz.ScheduleConfig, len(plan.CuSettings.ScheduleScaling))
		for i, s := range plan.CuSettings.ScheduleScaling {
			schedules[i] = zilliz.ScheduleConfig{Timezone: s.Timezone.ValueString(), Cron: s.Cron.ValueString(), Target: int(s.Target.ValueInt64())}
		}
		params.Autoscaling.CU.Schedules = schedules
	}

	if plan.ReplicaSettings != nil && !plan.ReplicaSettings.IsDynamicScalingNull() {
		params.Autoscaling.Replica.Min = ptrInt(plan.ReplicaSettings.DynamicScaling.Min.ValueInt64())
		params.Autoscaling.Replica.Max = ptrInt(plan.ReplicaSettings.DynamicScaling.Max.ValueInt64())
	}
	if plan.ReplicaSettings != nil && !plan.ReplicaSettings.IsSchedulesNull() {
		schedules := make([]zilliz.ScheduleConfig, len(plan.ReplicaSettings.ScheduleScaling))
		for i, s := range plan.ReplicaSettings.ScheduleScaling {
			schedules[i] = zilliz.ScheduleConfig{Timezone: s.Timezone.ValueString(), Cron: s.Cron.ValueString(), Target: int(s.Target.ValueInt64())}
		}
		params.Autoscaling.Replica.Schedules = schedules
	}

	err := r.store.ModifyAutoscaling(ctx, state.ClusterId.ValueString(), params)
	if err != nil {
		diags.AddError("Failed to modify cluster autoscaling", err.Error())
	}
	return diags
}

func (r *ClusterResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	tflog.Info(ctx, "Update Cluster...")

	var plan ClusterResourceModel
	var state ClusterResourceModel

	updateTimeout, timeoutDiags := plan.Timeouts.Update(ctx, defaultClusterUpdateTimeout)
	resp.Diagnostics.Append(timeoutDiags...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(validateAutoscalingSettings(plan)...)
	resp.Diagnostics.Append(validateReplicaPlan(plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	r.timeout = func() time.Duration {
		return updateTimeout
	}

	// Read Terraform plan data into the model
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// Read Terraform state data into the model
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	resp.Diagnostics.Append(validateClusterKeyIdentifiers(plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if plan.keyIdentifier().IsUnknown() || plan.isKeyIdentifierChanged(state) {
		resp.Diagnostics.AddError("Cannot change cluster encryption key", "The key_identifier (or legacy aws_cse_key_arn alias) is immutable after cluster creation.")
		return
	}
	state.KeyIdentifier = plan.keyIdentifier()
	state.AwsCseKeyArn = state.KeyIdentifier

	cuSizeChanged := plan.isCuSizeChanged(state) && plan.isCuSettingsDisabled()
	replicaChanged := plan.isReplicaChanged(state) && plan.isReplicaSettingsDisabled()

	// Validate that fixed cu_size and fixed replica are not changed at the same time
	if cuSizeChanged && replicaChanged {
		resp.Diagnostics.AddError("Invalid configuration change", "Cannot change cu_size and replica at the same time. Please update them in separate operations.")
		return
	}

	if cuSizeChanged {
		resp.Diagnostics.Append(r.handleCuSizeUpdate(ctx, plan, state)...)
		if resp.Diagnostics.HasError() {
			return
		}
	}

	if replicaChanged {
		resp.Diagnostics.Append(r.handleReplicaUpdate(ctx, plan, state)...)
		if resp.Diagnostics.HasError() {
			return
		}
	}

	resp.Diagnostics.Append(r.handleStatusUpdate(ctx, plan, state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if plan.isLabelsChanged(state) {
		resp.Diagnostics.Append(r.handleLabelsUpdate(ctx, plan, state)...)
		if resp.Diagnostics.HasError() {
			return
		}
		state.Labels = plan.Labels
	}

	if plan.isClusterNameChanged(state) {
		resp.Diagnostics.Append(r.handleClusterNameUpdate(ctx, plan, state)...)
		if resp.Diagnostics.HasError() {
			return
		}
	}

	if plan.isCuSettingsChanged(state) || plan.isReplicaSettingsChanged(state) {
		resp.Diagnostics.Append(r.handleAutoscalingUpdate(ctx, plan, state)...)
		if resp.Diagnostics.HasError() {
			return
		}
	}

	if plan.isPublicAddressEnabledChanged(state) {
		resp.Diagnostics.Append(r.handlePublicAddressUpdate(ctx, plan, state)...)
		if resp.Diagnostics.HasError() {
			return
		}
	}

	if plan.isBucketInfoChanged(state) {
		resp.Diagnostics.AddError("Invalid configuration change", "Cannot change bucket info after cluster is created")
		return
	}

	cluster, err := r.store.Get(ctx, state.ClusterId.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Failed to get cluster", err.Error())
		return
	}

	state.populate(cluster)

	state.CuSettings = plan.CuSettings
	state.ReplicaSettings = plan.ReplicaSettings
	state.Timeouts = plan.Timeouts

	// Save updated data into Terraform state
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *ClusterResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	tflog.Info(ctx, "Delete Cluster...")
	var data ClusterResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}

	err := r.store.Delete(ctx, data.ClusterId.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Failed to drop cluster", err.Error())
		return
	}
}

func (r *ClusterResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	idParts := strings.Split(req.ID, ",")

	if len(idParts) != 2 || idParts[0] == "" || idParts[1] == "" {
		resp.Diagnostics.AddError(
			"Unexpected Import Identifier",
			fmt.Sprintf("Expected import identifier with format: clusterId,regionId. Got: %q", req.ID),
		)
		return
	}

	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), idParts[0])...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("region_id"), idParts[1])...)
}

func (r *ClusterResource) waitForStatus(ctx context.Context, timeout time.Duration, clusterId string, status string) error {
	_, err := util.NetworkResilientPoll(ctx, timeout, func() (*string, *util.Err) {
		cluster, err := r.client.DescribeCluster(clusterId)
		if err != nil {
			// Allow network errors to be retried, other errors are non-retryable
			return nil, &util.Err{Err: err, Halt: false}
		}
		if cluster.Status != status {
			// This is a retryable error
			return nil, &util.Err{
				Err:  fmt.Errorf("cluster not yet in the %s state. Current state: %s", status, cluster.Status),
				Halt: false,
			}
		}
		// Success, no error
		return &cluster.Status, nil
	}, util.DefaultMaxNetworkFailures)

	return err
}

func (r *ClusterResource) getStateAndWaitForRunning(ctx context.Context, clusterId string) (lastState *ClusterResourceModel, isRunning bool) {
	const retryInterval = 10 * time.Second
	for {
		lastRet, isRunning := r.getStateAndCheckRunningOnce(ctx, clusterId)
		if isRunning {
			return lastRet, true
		}
		select {
		case <-ctx.Done():
			return lastRet, false
		case <-time.After(retryInterval):
		}
	}
}

func (r *ClusterResource) getStateAndCheckRunningOnce(ctx context.Context, clusterId string) (lastState *ClusterResourceModel, isRunning bool) {
	ret, err := r.store.Get(ctx, clusterId)
	if err != nil {
		tflog.Warn(ctx, "Failed to get cluster state", map[string]interface{}{
			"cluster_id": clusterId,
			"error":      err.Error(),
		})
		return nil, false
	}
	return ret, ret.Status.ValueString() == "RUNNING"
}
