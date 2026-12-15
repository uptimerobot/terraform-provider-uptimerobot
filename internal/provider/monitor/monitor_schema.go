package monitor

import (
	"context"
	"fmt"
	"regexp"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-jsontypes/jsontypes"

	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/listvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/mapvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/setvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/mapplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/setplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"
	"github.com/uptimerobot/terraform-provider-uptimerobot/internal/client"
	"github.com/uptimerobot/terraform-provider-uptimerobot/internal/provider/providerclient"
)

const (
	PostTypeRawJSON  = "RAW_JSON"
	PostTypeKeyValue = "KEY_VALUE"

	MonitorTypeHTTP      = "HTTP"
	MonitorTypeKEYWORD   = "KEYWORD"
	MonitorTypePING      = "PING"
	MonitorTypePORT      = "PORT"
	MonitorTypeHEARTBEAT = "HEARTBEAT"
	MonitorTypeDNS       = "DNS"
	MonitorTypeAPI       = "API"
	MonitorTypeUDP       = "UDP"

	IPVersionIPv4Only = "ipv4Only"
	IPVersionIPv6Only = "ipv6Only"

	PortAlertConditionClosed = "CLOSED"
	PortAlertConditionOpen   = "OPEN"

	customFieldsMaxKeys        = 20
	customFieldsKeyMaxLength   = 64
	customFieldsValueMaxLength = 255

	udpPayloadMaxLength = 1000
)

// Keep configuration validation and remote identity checks on the same set of types.
var managedMonitorTypes = []string{
	MonitorTypeHTTP, MonitorTypeKEYWORD, MonitorTypePING, MonitorTypePORT,
	MonitorTypeHEARTBEAT, MonitorTypeDNS, MonitorTypeAPI, MonitorTypeUDP,
}

// NewResource is a helper function to simplify the provider implementation.
func NewResource() resource.Resource {
	return &monitorResource{}
}

// Ensure the implementation satisfies the expected interfaces.
var (
	_ resource.Resource                     = &monitorResource{}
	_ resource.ResourceWithConfigure        = &monitorResource{}
	_ resource.ResourceWithModifyPlan       = &monitorResource{}
	_ resource.ResourceWithImportState      = &monitorResource{}
	_ resource.ResourceWithUpgradeState     = &monitorResource{}
	_ resource.ResourceWithConfigValidators = &monitorResource{}
	_ resource.ResourceWithValidateConfig   = &monitorResource{}
)

// monitorResource is the resource implementation.
type monitorResource struct {
	client *client.Client
}

// Configure adds the provider configured client to the resource.
func (r *monitorResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = providerclient.FromResourceConfigure(req, resp)
}

// Metadata returns the resource type name.
func (r *monitorResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_monitor"
}

// Schema defines the schema for the resource.
func (r *monitorResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = monitorSchema(7, true, true)
}

// monitorSchema builds the resource schema. includePortAlertCondition is false for the prior schemas (v6 and older),
// which predate port_alert_condition and also the response_time_threshold_mode and auto_thresholds attributes.
func monitorSchema(version int64, includeApplicationErrorRetries bool, includePortAlertCondition bool) schema.Schema {
	s := schema.Schema{
		Version:     version,
		Description: "Manages an UptimeRobot monitor.",
		Attributes: map[string]schema.Attribute{
			"type": schema.StringAttribute{
				Description: "Type of the monitor (HTTP, KEYWORD, PING, PORT, HEARTBEAT, DNS, API, UDP)",
				Required:    true,
				Validators: []validator.String{
					stringvalidator.OneOf(managedMonitorTypes...),
				},
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
			},
			"interval": schema.Int64Attribute{
				Description: "Interval for the monitoring check (in seconds). HEARTBEAT monitors support at most 2678400 seconds (31 days).",
				Required:    true,
				Validators: []validator.Int64{
					int64validator.AtLeast(30),
				},
			},
			"ssl_expiration_reminder": schema.BoolAttribute{
				Description: "Whether to enable SSL expiration reminders",
				Optional:    true,
				Computed:    true,
				Default:     booldefault.StaticBool(false),
			},
			"domain_expiration_reminder": schema.BoolAttribute{
				Description: "Whether to enable domain expiration reminders",
				Optional:    true,
				Computed:    true,
				Default:     booldefault.StaticBool(false),
			},
			"follow_redirections": schema.BoolAttribute{
				Description: "Whether to follow redirections",
				Optional:    true,
				Computed:    true,
				Default:     booldefault.StaticBool(false),
			},
			"auth_type": schema.StringAttribute{
				Description: "Authentication type. Allowed: NONE, HTTP_BASIC, DIGEST, BEARER.",
				Optional:    true,
				Computed:    true,
				Default:     stringdefault.StaticString("HTTP_BASIC"),
				Validators: []validator.String{
					stringvalidator.OneOf("NONE", "HTTP_BASIC", "DIGEST", "BEARER"),
				},
			},
			"http_username": schema.StringAttribute{
				Description: "The username for HTTP authentication. Omit or set null to preserve the remote username; set an empty string to clear it.",
				Optional:    true,
				Computed:    true,
				Validators: []validator.String{
					stringvalidator.LengthAtMost(255),
				},
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"http_password": schema.StringAttribute{
				Description: "The password for HTTP authentication. Omit or set null to preserve the remote password; set an empty string to clear it. The provider retains configured passwords in state but does not read passwords from the API.",
				Optional:    true,
				Computed:    true,
				Sensitive:   true,
				Validators: []validator.String{
					stringvalidator.LengthAtMost(255),
				},
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"custom_http_headers": schema.MapAttribute{
				Description: "Custom HTTP headers. Header names are case-insensitive and will be normalized to lowercase. Values are preserved verbatim.",
				MarkdownDescription: "Custom HTTP headers as key:value. **Keys are case-insensitive.** " +
					"The provider normalizes keys to **lower-case** on read and during planning to avoid false diffs. " +
					"Tip: add keys in lower-case (e.g., `\"content-type\" = \"application/json\"`).",
				Optional:    true,
				ElementType: types.StringType,
				PlanModifiers: []planmodifier.Map{
					mapplanmodifier.UseStateForUnknown(),
				},
			},
			"custom_fields": schema.MapAttribute{
				Description: "Custom key-value metadata for the monitor. Max 20 keys. Keys may contain letters, numbers, underscores, and hyphens. Values may be up to 255 characters.",
				MarkdownDescription: "Custom key-value metadata for the monitor.\n\n" +
					"- Max 20 keys.\n" +
					"- Keys may contain letters, numbers, underscores, and hyphens, up to 64 characters.\n" +
					"- Values may be up to 255 characters.\n" +
					"- Omit the attribute to leave custom fields unmanaged. Set `{}` to clear managed custom fields.",
				Optional:    true,
				ElementType: types.StringType,
				Validators: []validator.Map{
					mapvalidator.SizeAtMost(customFieldsMaxKeys),
					mapvalidator.KeysAre(
						stringvalidator.LengthAtLeast(1),
						stringvalidator.LengthAtMost(customFieldsKeyMaxLength),
						stringvalidator.RegexMatches(regexp.MustCompile(`^[a-zA-Z0-9_-]+$`), "must contain only letters, numbers, underscores, and hyphens"),
					),
					mapvalidator.ValueStringsAre(
						stringvalidator.LengthAtMost(customFieldsValueMaxLength),
					),
				},
				PlanModifiers: []planmodifier.Map{
					mapplanmodifier.UseStateForUnknown(),
				},
			},
			"http_method_type": schema.StringAttribute{
				Description: "The HTTP method type (HEAD, GET, POST, PUT, PATCH, DELETE, OPTIONS, QUERY). HEAD is not supported for API monitors; use HTTP monitors for status/header-only HEAD checks.",
				Optional:    true,
				Computed:    true,
				Validators: []validator.String{
					stringvalidator.OneOf("HEAD", "GET", "POST", "PUT", "PATCH", "DELETE", "OPTIONS", "QUERY"),
				},
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"success_http_response_codes": schema.SetAttribute{
				Description: "The expected HTTP response codes. If not set API applies defaults.",
				Optional:    true,
				Computed:    true,
				ElementType: types.StringType,
				PlanModifiers: []planmodifier.Set{
					setplanmodifier.UseStateForUnknown(),
				},
			},
			"timeout": schema.Int64Attribute{
				Description: "Timeout for the check (in seconds). Not applicable for HEARTBEAT; ignored for DNS. If omitted, default value 30 is used.",
				Optional:    true,
				Computed:    true,
				Validators: []validator.Int64{
					int64validator.Between(0, 60),
				},
				PlanModifiers: []planmodifier.Int64{
					int64planmodifier.UseStateForUnknown(),
				},
			},
			"post_value_type": schema.StringAttribute{
				Description: "Computed body type used by UptimeRobot when sending the monitor request. Set automatically to RAW_JSON or KEY_VALUE.",
				Computed:    true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"post_value_data": schema.StringAttribute{
				Description: "JSON body (use jsonencode). Mutually exclusive with post_value_kv.",
				Optional:    true,
				CustomType:  jsontypes.NormalizedType{},
			},
			"post_value_kv": schema.MapAttribute{
				Description: "Key/Value body for application/x-www-form-urlencoded. Mutually exclusive with post_value_data.",
				Optional:    true,
				ElementType: types.StringType,
				PlanModifiers: []planmodifier.Map{
					mapplanmodifier.UseStateForUnknown(),
				},
			},
			"port": schema.Int64Attribute{
				Description: "The port to monitor",
				Optional:    true,
				Validators: []validator.Int64{
					int64validator.Between(0, 65535),
				},
			},
			"port_alert_condition": schema.StringAttribute{
				Description: "Condition that triggers an alert for PORT monitors: CLOSED (default) alerts when the port becomes unreachable, OPEN alerts when the port becomes reachable. Only valid when type = \"PORT\".",
				Optional:    true,
				Computed:    true,
				Validators: []validator.String{
					stringvalidator.OneOf(PortAlertConditionClosed, PortAlertConditionOpen),
				},
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"grace_period": schema.Int64Attribute{
				Description: "The grace period (in seconds). Only for HEARTBEAT monitors",
				Optional:    true,
				Validators: []validator.Int64{
					int64validator.Between(0, 86400),
				},
			},
			"keyword_value": schema.StringAttribute{
				Description: "The keyword to search for",
				Optional:    true,
				Validators: []validator.String{
					stringvalidator.LengthAtMost(500),
				},
			},
			"keyword_case_type": schema.StringAttribute{
				Description: "Case sensitivity for keyword. One of: CaseSensitive, CaseInsensitive. Omit to leave server as-is.",
				Optional:    true,
				Validators: []validator.String{
					stringvalidator.OneOf("CaseSensitive", "CaseInsensitive"),
				},
			},
			"keyword_type": schema.StringAttribute{
				Description: "The type of keyword check (ALERT_EXISTS, ALERT_NOT_EXISTS)",
				Optional:    true,
				Validators: []validator.String{
					stringvalidator.OneOf("ALERT_EXISTS", "ALERT_NOT_EXISTS"),
				},
			},
			"maintenance_window_ids": schema.SetAttribute{
				Description: "The maintenance window IDs",
				MarkdownDescription: `
					Omit maintenance_window_ids or set it to null to preserve existing maintenance windows on update.
					To clear maintenance windows, set maintenance_window_ids = []. To manage them, set the exact IDs.
				`,
				Optional:    true,
				ElementType: types.Int64Type,
			},
			"id": schema.StringAttribute{
				Description: "Monitor ID",
				Computed:    true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"name": schema.StringAttribute{
				Description: "Name of the monitor",
				MarkdownDescription: `
				Tip: Write names as plain text (do not use HTML entities like ` + "`&amp;`" + `). UptimeRobot may return HTML-escaped values; the provider normalizes them to plain text on read/import.
				`,
				Required: true,
				Validators: []validator.String{
					stringvalidator.LengthAtMost(250),
				},
			},
			"is_paused": schema.BoolAttribute{
				Description: "Controls monitor run state. Set true to pause, false to start. Omit to preserve remote state (unmanaged).",
				Optional:    true,
			},
			// Status may change its values quickly due to changes on the API side.
			// On create after operation it should be a known value.
			// On update use state's value.
			// On read it will always be set because read is used for after-apply sync as well.
			"status": schema.StringAttribute{
				Description: "Status of the monitor",
				Computed:    true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"url": schema.StringAttribute{
				Description: "URL to monitor. For PING, PORT and UDP, use a bare hostname or IP address. UptimeRobot ignores the scheme, path, query and fragment. The provider preserves equivalent configured URLs in state. Omit this attribute for HEARTBEAT monitors.",
				MarkdownDescription: "For **HEARTBEAT**, omit `url` and read the generated URL from state after creation or import. All other monitor types require `url`.\n\n" +
					"  For **PING**, **PORT** and **UDP**, use a bare hostname or IP address. UptimeRobot ignores the scheme, path, query and fragment. " +
					"For example, `https://example.com/health` checks only the host `example.com`. The provider warns at plan time when it ignores URL components. " +
					"An inline port is part of the stored target. Set `port` separately for **PORT** and **UDP** to select the port to check.\n\n" +
					"  The provider preserves equivalent configured URLs in state. When either URL has a scheme, the provider ignores ASCII host case. " +
					"Two bare hosts are compared exactly. For **HTTP**, **KEYWORD** and **API**, path, query and userinfo case remains significant. " +
					"Use a lowercase scheme and ASCII host to avoid a case warning.\n\n" +
					"  Write `url` as plain text. Use `&` instead of `&amp;`. The provider decodes HTML entities returned by UptimeRobot on read and import.",
				Optional: true,
				Computed: true,
				Validators: []validator.String{
					stringvalidator.LengthAtMost(10000),
				},
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"group_id": schema.Int64Attribute{
				Description: "Monitor group ID to assign monitor to. Use 0 for default group.",
				Optional:    true,
				Computed:    true,
				Validators: []validator.Int64{
					int64validator.AtLeast(0),
				},
				PlanModifiers: []planmodifier.Int64{
					int64planmodifier.UseStateForUnknown(),
				},
			},
			"tags": schema.SetAttribute{
				Description: "Tags for the monitor. Must be lowercase. Duplicates are removed by set semantics.",
				Optional:    true,
				Computed:    true,
				ElementType: types.StringType,
				Validators: []validator.Set{
					setvalidator.ValueStringsAre(
						stringvalidator.LengthAtLeast(1),
						// Allow any chars except A–Z. Adjust if needed a tighter charset.
						stringvalidator.RegexMatches(regexp.MustCompile(`^[^A-Z]+$`), "must be lowercase (ASCII)"),
					),
				},
				PlanModifiers: []planmodifier.Set{
					setplanmodifier.UseStateForUnknown(),
				},
			},
			"assigned_alert_contacts": schema.SetNestedAttribute{
				Description: "Alert contacts or integrations to assign. Each item must include `alert_contact_id`, `threshold`, and `recurrence`." +
					"Free plan have to use 0 for threshold and recurrence",
				MarkdownDescription: `
Alert contacts and integrations assigned to this monitor.

**Semantics**
- Terraform sends exactly what you specify; the provider does not inject hidden defaults.
- Each notification method has its own alert-contact id. For example, email and iOS mobile push are separate ids; include every id returned by ` + "`GET /user/alert-contacts`" + ` that should be checked for the monitor.
- Integrations such as PagerDuty, Slack, webhook, Telegram, Discord, and similar channels are assigned here too. Use the integration ID as ` + "`alert_contact_id`" + `; ` + "`threshold`" + ` is the delay in minutes before the first notification after the monitor is DOWN, and ` + "`recurrence`" + ` is the repeat interval in minutes while the incident remains open.
- **Free plan**: set ` + "`threshold = 0`" + `, ` + "`recurrence = 0`" + `.
- **Paid plans**: any non-negative minutes for both fields.
`,
				Optional: true,
				PlanModifiers: []planmodifier.Set{
					setplanmodifier.UseStateForUnknown(),
				},
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"alert_contact_id": schema.StringAttribute{
							Required: true,
							// IDs are numeric today, but API accepts string-typed. This numeric guard will catch typos
							Validators: []validator.String{
								stringvalidator.RegexMatches(regexp.MustCompile(`^\d+$`), "must be a numeric ID"),
							},
							PlanModifiers: []planmodifier.String{
								stringplanmodifier.UseStateForUnknown(), // keep identity stable
							},
						},
						"threshold": schema.Int64Attribute{
							Required:    true,
							Description: "Delay (minutes) before notifying this contact. Use 0 for immediate notification. Required by the API.",
							MarkdownDescription: "Delay (in minutes) **after the monitor is DOWN** before notifying this contact.\n\n" +
								"- **Required by the API**\n" +
								"- `0` = notify immediately (Free plan must use `0`)\n" +
								"- Any non-negative integer (minutes) on paid plans",
							Validators: []validator.Int64{
								int64validator.AtLeast(0),
							},
						},
						"recurrence": schema.Int64Attribute{
							Required:    true,
							Description: "Repeat interval (minutes) for subsequent notifications. Use 0 to disable repeats. Required by the API.",
							MarkdownDescription: "Repeat interval (in minutes) for subsequent notifications **while the incident lasts**.\n\n" +
								"- **Required by the API**\n" +
								"- `0` = no repeat (single notification)\n" +
								"- Any non-negative integer (minutes) on paid plans",
							Validators: []validator.Int64{
								int64validator.AtLeast(0),
							},
						},
					},
				},
			},
			"response_time_threshold": schema.Int64Attribute{
				Description: "Response time threshold in milliseconds. Response time over this threshold will trigger an incident",
				Optional:    true,
				Validators: []validator.Int64{
					int64validator.Between(0, 60000),
				},
			},
			// No UseStateForUnknown on purpose: the server derives the mode, so planning the old value would be
			// contradicted after apply as soon as a threshold changes. It shows as "known after apply" on any update.
			"response_time_threshold_mode": schema.StringAttribute{
				Description: "How the response time threshold is set: off, manual or auto. In auto, UptimeRobot derives a threshold for each region from that region's own response time history, so response_time_threshold and region_data.thresholds must not be set. When omitted, the mode is unmanaged: the monitor keeps its mode, except that a positive response_time_threshold or region_data.thresholds value switches a monitor in auto to manual.",
				MarkdownDescription: "How the response time threshold is set: `off`, `manual` or `auto`.\n\n" +
					"- `auto` lets UptimeRobot derive a threshold for each region from that region's own response time history and keep it up to date. It requires slow response alert access and automatic thresholds enabled for the account; otherwise the API rejects the apply. Upgrading the provider does not enable this account feature. `response_time_threshold` and `region_data.thresholds` must not be set, and the computed `auto_thresholds` shows the state of each region. A region without enough history yet is still learning and sends no slow response alerts.\n" +
					"- `manual` uses the thresholds you set in `response_time_threshold` or `region_data.thresholds`, and needs at least one positive value. When you switch a monitor from `auto` to `manual`, set a threshold for every selected region: regions without one get a default. For automatically selected regions, omit `region_data.thresholds` and use `response_time_threshold`; an explicitly empty map would conflict with the thresholds the API fills.\n" +
					"- `off` disables slow response alerts. `region_data.thresholds` must then be empty or unset, and zero values are refused too.\n\n" +
					"`auto` and `manual` are not available for HEARTBEAT, DNS and VISUAL_COMPARISON monitors, which have no slow response alert. With `auto`, `region_data.thresholds` must not be set at all, not even as an empty map. When omitted, the mode is unmanaged: the monitor keeps its mode, except that a positive `response_time_threshold` or `region_data.thresholds` value switches a monitor in `auto` to `manual`, so a configuration that sets `response_time_threshold` on a monitor that was switched to `auto` outside Terraform changes it back to `manual` on the next apply.",
				Optional: true,
				Computed: true,
				Validators: []validator.String{
					stringvalidator.OneOf(responseTimeThresholdModeOff, responseTimeThresholdModeManual, responseTimeThresholdModeAuto),
				},
			},
			"auto_thresholds": schema.MapNestedAttribute{
				Description:         "The state of each region's automatic threshold, keyed by region code. Empty unless response_time_threshold_mode is auto.",
				MarkdownDescription: "The state of each region's automatic threshold, keyed by region code. Empty unless `response_time_threshold_mode` is `auto`.",
				Computed:            true,
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"status": schema.StringAttribute{
							Description: "learning (not enough history yet, no slow response alerts from this region), ready, or stale (the last threshold is kept because no recent data came in).",
							Computed:    true,
						},
						"threshold_ms": schema.Int64Attribute{
							Description: "The threshold in effect in milliseconds. Null while the region is learning.",
							Computed:    true,
						},
						"usual_ms": schema.Int64Attribute{
							Description: "The usual response time of the region in milliseconds. Null while the region is learning.",
							Computed:    true,
						},
						"days_collected": schema.Int64Attribute{
							Description: "Days of response time history collected so far, up to the seven needed.",
							Computed:    true,
						},
					},
				},
			},
			"regional_data": schema.StringAttribute{
				Description:        "Legacy single region for monitoring: na (North America), eu (Europe), as (Asia), oc (Oceania). Use region_data for new multi-region monitor settings.",
				DeprecationMessage: "Use region_data instead. regional_data only supports the legacy single-region API shape.",
				Optional:           true,
				Validators: []validator.String{
					stringvalidator.OneOf("na", "eu", "as", "oc"),
				},
			},
			"region_data": schema.SingleNestedAttribute{
				Description: "Multi-region monitor settings. Uses the API v3 regionData object.",
				MarkdownDescription: "Multi-region monitor settings. Uses the API v3 `regionData` object.\n\n" +
					"- `regions` selects the active monitoring regions: `na`, `eu`, `as`, `oc`. Required unless `auto_select` is `true`.\n" +
					"- `auto_select` lets UptimeRobot choose the monitoring region automatically. When `true`, `regions` can be omitted and the provider sends the API-required carrier region without managing it. When omitted or `false`, configured `regions` are used as manually selected regions.\n" +
					"- `thresholds` optionally sets per-region response-time thresholds in milliseconds. Keys must use the exact lowercase codes `na`, `eu`, `as`, or `oc`, without whitespace, and must be selected regions. Values must be between `0` and `60000`.",
				Optional: true,
				Attributes: map[string]schema.Attribute{
					"regions": schema.SetAttribute{
						Description: "Active monitoring regions: na (North America), eu (Europe), as (Asia), oc (Oceania). Required unless auto_select is true.",
						Optional:    true,
						ElementType: types.StringType,
						Validators: []validator.Set{
							setvalidator.SizeAtLeast(1),
							setvalidator.SizeAtMost(4),
							setvalidator.ValueStringsAre(
								stringvalidator.OneOf("na", "eu", "as", "oc"),
							),
						},
					},
					"auto_select": schema.BoolAttribute{
						Description: "When true, UptimeRobot automatically chooses the monitoring region. Regions can be omitted in this mode. When omitted or false, configured regions are used as manually selected regions.",
						Optional:    true,
					},
					"thresholds": schema.MapAttribute{
						Description: "Optional per-region response-time thresholds in milliseconds. Keys must be exactly na, eu, as, or oc (lowercase, without whitespace) and must be selected regions.",
						Optional:    true,
						ElementType: types.Int64Type,
					},
				},
			},
			"check_ssl_errors": schema.BoolAttribute{
				Description: "If true, monitor checks SSL certificate errors (hostname mismatch, invalid chain, etc.).",
				Optional:    true,
				Computed:    true,
				Default:     booldefault.StaticBool(false),
				PlanModifiers: []planmodifier.Bool{
					boolplanmodifier.UseStateForUnknown(),
				},
			},
			"config": schema.SingleNestedAttribute{
				Description: "Advanced monitor configuration. Mirrors the API 'config' object.",
				MarkdownDescription: `
Advanced monitor configuration.

**Semantics**
- **Omit** the block → **preserve** remote values (no change). *(Exception: DNS/API on create require ` + "`config`" + `.)*
- ` + "`config = {}`" + ` (empty block) → treat as **managed but keep** current remote values.
- ` + "`ssl_expiration_period_days = []`" + ` → **clear** days on the server; non-empty list sets exactly those days (max 10).
- Omit ` + "`ip_version`" + ` to preserve the remote value; set ` + "`ip_version = \"\"`" + ` to clear it and return to the API default dual-stack behavior.
- Omit ` + "`application_error_retries`" + ` to preserve the remote value; set ` + "`application_error_retries = null`" + ` to clear the remote override so the API applies its own default. Connection errors always retry (this setting only governs application/content failures).

**Validation**
- For ` + "`type = \"DNS\"`" + ` on create, ` + "`config`" + ` is required (use ` + "`config = {}`" + ` for defaults).
- For ` + "`type = \"API\"`" + ` on create, set ` + "`config.api_assertions`" + ` with ` + "`logic`" + ` and 1-5 ` + "`checks`" + `.
- ` + "`dns_records`" + ` is only valid for DNS monitors.
- ` + "`config.ssl_expiration_period_days`" + ` is only valid for HTTP/KEYWORD/API monitors.
- ` + "`ip_version`" + ` is only valid for HTTP/KEYWORD/PING/PORT/API/UDP monitors.
- ` + "`config.api_assertions`" + ` is only valid for API monitors.
- ` + "`config.udp`" + ` is only valid for UDP monitors.
- ` + "`config.application_error_retries`" + ` is only valid for HTTP/KEYWORD/API monitors and must be 0..3.
- Top-level ` + "`ssl_expiration_reminder`" + ` and ` + "`check_ssl_errors`" + ` are valid for HTTPS URLs on HTTP/KEYWORD/API monitors.
`,

				Optional: true,
				Computed: true,
				PlanModifiers: []planmodifier.Object{
					configNullIfOmitted{},
				},
				Attributes: map[string]schema.Attribute{
					"ssl_expiration_period_days": schema.SetAttribute{
						Description: "Custom reminder days before SSL expiry (0..365). Max 10 items. Supported for HTTP/KEYWORD/API monitor config.",
						MarkdownDescription: "Reminder days before SSL expiry (0..365). Max 10 items.\n\n" +
							"- Omit the attribute → **preserve** remote values.\n" +
							"- Empty set `[]` → **clear** values on server.\n" +
							"Supported when `type = \"HTTP\"`, `\"KEYWORD\"`, or `\"API\"`.",
						Optional:    true,
						Computed:    true,
						ElementType: types.Int64Type,
						Validators: []validator.Set{
							setvalidator.SizeAtMost(10),
							setvalidator.ValueInt64sAre(
								int64validator.Between(0, 365),
							),
						},
					},
					"dns_records": schema.SingleNestedAttribute{
						Description: "DNS record lists for DNS monitors. If present on non-DNS types, validation fails.",
						Optional:    true,
						Computed:    true,
						Attributes: map[string]schema.Attribute{
							"a":      schema.SetAttribute{ElementType: types.StringType, Optional: true, Computed: true, PlanModifiers: []planmodifier.Set{setplanmodifier.UseStateForUnknown()}},
							"aaaa":   schema.SetAttribute{ElementType: types.StringType, Optional: true, Computed: true, PlanModifiers: []planmodifier.Set{setplanmodifier.UseStateForUnknown()}},
							"cname":  schema.SetAttribute{ElementType: types.StringType, Optional: true, Computed: true, PlanModifiers: []planmodifier.Set{setplanmodifier.UseStateForUnknown()}},
							"mx":     schema.SetAttribute{ElementType: types.StringType, Optional: true, Computed: true, PlanModifiers: []planmodifier.Set{setplanmodifier.UseStateForUnknown()}},
							"ns":     schema.SetAttribute{ElementType: types.StringType, Optional: true, Computed: true, PlanModifiers: []planmodifier.Set{setplanmodifier.UseStateForUnknown()}},
							"txt":    schema.SetAttribute{ElementType: types.StringType, Optional: true, Computed: true, PlanModifiers: []planmodifier.Set{setplanmodifier.UseStateForUnknown()}},
							"srv":    schema.SetAttribute{ElementType: types.StringType, Optional: true, Computed: true, PlanModifiers: []planmodifier.Set{setplanmodifier.UseStateForUnknown()}},
							"ptr":    schema.SetAttribute{ElementType: types.StringType, Optional: true, Computed: true, PlanModifiers: []planmodifier.Set{setplanmodifier.UseStateForUnknown()}},
							"soa":    schema.SetAttribute{ElementType: types.StringType, Optional: true, Computed: true, PlanModifiers: []planmodifier.Set{setplanmodifier.UseStateForUnknown()}},
							"spf":    schema.SetAttribute{ElementType: types.StringType, Optional: true, Computed: true, PlanModifiers: []planmodifier.Set{setplanmodifier.UseStateForUnknown()}},
							"dnskey": schema.SetAttribute{ElementType: types.StringType, Optional: true, Computed: true, PlanModifiers: []planmodifier.Set{setplanmodifier.UseStateForUnknown()}},
							"ds":     schema.SetAttribute{ElementType: types.StringType, Optional: true, Computed: true, PlanModifiers: []planmodifier.Set{setplanmodifier.UseStateForUnknown()}},
							"nsec":   schema.SetAttribute{ElementType: types.StringType, Optional: true, Computed: true, PlanModifiers: []planmodifier.Set{setplanmodifier.UseStateForUnknown()}},
							"nsec3":  schema.SetAttribute{ElementType: types.StringType, Optional: true, Computed: true, PlanModifiers: []planmodifier.Set{setplanmodifier.UseStateForUnknown()}},
						},
					},
					"api_assertions": schema.SingleNestedAttribute{
						Description: "API monitor assertion rules. Supported only for type=API. API Internal assigns assertion semantics; the provider never stores internal semantics metadata.",
						Optional:    true,
						Computed:    true,
						Attributes: map[string]schema.Attribute{
							"logic": schema.StringAttribute{
								Description: "How checks are combined. Allowed: AND, OR.",
								Optional:    true,
								Computed:    true,
								Validators: []validator.String{
									stringvalidator.OneOf("AND", "OR"),
								},
							},
							"checks": schema.ListNestedAttribute{
								Description: "Duplicate-preserving, order-insensitive assertion checks. Reordering checks alone has no semantic effect.",
								Optional:    true,
								Computed:    true,
								CustomType:  newAPIAssertionChecksType(),
								PlanModifiers: []planmodifier.List{
									apiAssertionChecksPlanModifier{},
								},
								Validators: []validator.List{
									listvalidator.SizeBetween(apiAssertionMinimumChecks, apiAssertionMaximumChecks),
								},
								NestedObject: schema.NestedAttributeObject{
									Attributes: map[string]schema.Attribute{
										"property": schema.StringAttribute{
											Description: "Assertion source and selector: safe Core JSONPath beginning with $, headers.<name>, status_code, or body.",
											Required:    true,
											Validators: []validator.String{
												stringvalidator.LengthAtLeast(1),
												stringvalidator.LengthAtMost(apiAssertionPropertyCharacters),
											},
										},
										"comparison": schema.StringAttribute{
											Description: "Comparison operator. Availability depends on the property source.",
											Required:    true,
											Validators: []validator.String{
												stringvalidator.OneOf(apiAssertionComparisons...),
											},
										},
										"target": schema.StringAttribute{
											Description: "Optional target as JSON. Use jsonencode(...) for strings, numbers, booleans, arrays, objects, or explicit null. Arrays and objects are supported for body-JSON equality and containment. Targets are redacted in plans, but remain stored in Terraform state; selector/property values are not sensitive.",
											Optional:    true,
											Sensitive:   true,
											CustomType:  jsontypes.NormalizedType{},
										},
									},
								},
							},
						},
					},
					"udp": schema.SingleNestedAttribute{
						Description: "UDP monitor configuration. Supported only for type=UDP.",
						Optional:    true,
						Computed:    true,
						Attributes: map[string]schema.Attribute{
							"payload": schema.StringAttribute{
								Description: fmt.Sprintf("Optional UDP payload to send, up to %d characters. A value that starts with 0x followed by an even number of hex digits (case-insensitive) is sent as raw bytes; for example, 0x33444333 sends the bytes 33 44 43 33. Any other value, including 0x with odd-length or non-hex digits, is sent as text.", udpPayloadMaxLength),
								MarkdownDescription: fmt.Sprintf("Optional UDP payload to send, up to %d characters. "+
									"A value that starts with `0x` followed by an even number of hex digits (case-insensitive) "+
									"is sent as raw bytes; for example, `0x33444333` sends the bytes `33 44 43 33`. "+
									"Any other value, including `0x` with odd-length or non-hex digits, is sent as text.", udpPayloadMaxLength),
								Optional: true,
								Computed: true,
								Validators: []validator.String{
									// Characters, not bytes: the API counts characters, so a
									// non-ASCII payload within its limit must not fail here.
									stringvalidator.UTF8LengthAtMost(udpPayloadMaxLength),
								},
								PlanModifiers: []planmodifier.String{
									stringplanmodifier.UseStateForUnknown(),
								},
							},
							"packet_loss_threshold": schema.Int64Attribute{
								Description: "Packet loss threshold percentage.",
								Optional:    true,
								Computed:    true,
								PlanModifiers: []planmodifier.Int64{
									int64planmodifier.UseStateForUnknown(),
								},
							},
						},
					},
					"ip_version": schema.StringAttribute{
						Description: "IP family selection for HTTP/KEYWORD/PING/PORT/API/UDP monitors. Use ipv4Only or ipv6Only. Set empty string to clear and fall back to API default behavior.",
						Optional:    true,
						Computed:    true,
						Validators: []validator.String{
							stringvalidator.OneOf("", IPVersionIPv4Only, IPVersionIPv6Only),
						},
						PlanModifiers: []planmodifier.String{
							ipVersionPlanModifier{},
						},
					},
					"application_error_retries": schema.Int64Attribute{
						Description: "Number of additional retries (0..3) before declaring an application or content failure for HTTP/KEYWORD/API monitors. Connection errors are unaffected and always retry. Omit to preserve the remote value, or set to null to clear the override and let the API apply its default.",
						MarkdownDescription: "Number of additional retries before declaring an application or content failure (response status, body assertion, keyword, etc.) " +
							"for `HTTP`, `KEYWORD`, and `API` monitors. Connection errors (DNS, TCP, TLS, timeouts) are unaffected and always retry.\n\n" +
							"- Allowed range: `0..3`.\n" +
							"- Omit the attribute → **preserve** the remote value.\n" +
							"- Set to `null` → **clear** the override; the API applies its own default.\n",
						Optional: true,
						Computed: true,
						Validators: []validator.Int64{
							int64validator.Between(0, 3),
						},
						PlanModifiers: []planmodifier.Int64{
							// Keep omitted optional+computed values stable in plans by copying state.
							// buildUpdateRequest -> expandOrClearConfigOnUpdate uses configAttributeOmitted
							// and configWithApplicationErrorRetriesUnknown in monitor_crud_update.go to
							// force omitted values back to Unknown before API expansion.
							int64planmodifier.UseStateForUnknown(),
						},
					},
				},
			},
		},
	}

	if !includeApplicationErrorRetries {
		configAttr, ok := s.Attributes["config"].(schema.SingleNestedAttribute)
		if ok {
			delete(configAttr.Attributes, "application_error_retries")
			s.Attributes["config"] = configAttr
		}
	}

	if !includePortAlertCondition {
		delete(s.Attributes, "port_alert_condition")
		// Prior schemas (v6 and older) predate the threshold mode attributes too. Those were added without a version
		// bump: state written before them simply lacks them and reads back as null.
		delete(s.Attributes, "response_time_threshold_mode")
		delete(s.Attributes, "auto_thresholds")
	}

	return s
}

func (r *monitorResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() {
		return
	}
	defer keepThresholdModeStateWhenNothingChanges(ctx, req, resp)

	// Retrieve values from plan and state
	var plan monitorResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	var state monitorResourceModel
	if !req.State.Raw.IsNull() {
		resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
		if resp.Diagnostics.HasError() {
			return
		}
	}

	var configURL types.String
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("url"), &configURL)...)
	if resp.Diagnostics.HasError() {
		return
	}

	var configMode types.String
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("response_time_threshold_mode"), &configMode)...)
	if resp.Diagnostics.HasError() {
		return
	}

	planType := strings.ToUpper(firstNonEmpty(stringOrEmpty(plan.Type), stringOrEmpty(state.Type)))
	warnMonitorURL(planType, configURL, &resp.Diagnostics)

	if missing, d := missingRegionThresholds(ctx, state.ResponseTimeThresholdMode, configMode, plan.ResponseTimeThreshold, plan.RegionData); d.HasError() {
		resp.Diagnostics.Append(d...)
		return
	} else if len(missing) > 0 {
		resp.Diagnostics.AddAttributeError(
			path.Root("region_data").AtName("thresholds"),
			"Set a threshold for every selected region",
			fmt.Sprintf("Switching response_time_threshold_mode from auto to manual, which a positive threshold also does when the mode is omitted, needs a threshold for every selected region; none is set for %s. UptimeRobot would fill them with a default that this configuration does not describe.", strings.Join(missing, ", ")),
		)
		return
	}

	if zeroThresholdKeptInAuto(ctx, state.ResponseTimeThresholdMode, configMode, plan.ResponseTimeThreshold, plan.RegionData) {
		resp.Diagnostics.AddAttributeError(
			path.Root("response_time_threshold"),
			"Response time threshold cannot be zero while the monitor stays in auto",
			"The monitor is in auto and no positive threshold switches it to manual, so UptimeRobot keeps deriving every region's threshold and does not report response_time_threshold. Remove response_time_threshold, set a positive value to switch to manual, or set response_time_threshold_mode to \"off\" to disable slow response alerts.",
		)
		return
	}

	if !plan.AssignedAlertContacts.IsNull() && !plan.AssignedAlertContacts.IsUnknown() {
		var acs []alertContactTF
		resp.Diagnostics.Append(plan.AssignedAlertContacts.ElementsAs(ctx, &acs, false)...)
		if !resp.Diagnostics.HasError() {
			changed := false
			for i := range acs {
				if acs[i].Threshold.IsNull() {
					acs[i].Threshold = types.Int64Value(0)
					changed = true
				}
				if acs[i].Recurrence.IsNull() {
					acs[i].Recurrence = types.Int64Value(0)
					changed = true
				}
			}
			if changed {
				v, d := types.SetValueFrom(ctx, alertContactObjectType(), acs)
				resp.Diagnostics.Append(d...)
				if !resp.Diagnostics.HasError() {
					resp.Plan.SetAttribute(ctx, path.Root("assigned_alert_contacts"), v)
				}
			}
		}
	}

	// Ensure boolean defaults are consistently applied
	if !plan.SSLExpirationReminder.IsNull() && !state.SSLExpirationReminder.IsNull() {
		// If both values are present and equal, preserve the state value
		if plan.SSLExpirationReminder.ValueBool() == state.SSLExpirationReminder.ValueBool() {
			resp.Plan.SetAttribute(ctx, path.Root("ssl_expiration_reminder"), state.SSLExpirationReminder)
		}
	}

	if !plan.DomainExpirationReminder.IsNull() && !state.DomainExpirationReminder.IsNull() {
		// If both values are present and equal, preserve the state value
		if plan.DomainExpirationReminder.ValueBool() == state.DomainExpirationReminder.ValueBool() {
			resp.Plan.SetAttribute(ctx, path.Root("domain_expiration_reminder"), state.DomainExpirationReminder)
		}
	}

	if !plan.Type.IsNull() && !plan.Type.IsUnknown() {
		switch strings.ToUpper(plan.Type.ValueString()) {
		case "HEARTBEAT":
			if plan.Timeout.IsUnknown() || plan.Timeout.IsNull() {
				resp.Plan.SetAttribute(ctx, path.Root("timeout"), types.Int64Null())
			}
			if !configURL.IsNull() && !configURL.IsUnknown() {
				break
			}
			// URL is always generated by UptimeRobot for HEARTBEAT monitors.
			if req.State.Raw.IsNull() {
				resp.Plan.SetAttribute(ctx, path.Root("url"), types.StringUnknown())
			} else if strings.ToUpper(stringOrEmpty(state.Type)) == MonitorTypeHEARTBEAT && !state.URL.IsNull() && !state.URL.IsUnknown() {
				resp.Plan.SetAttribute(ctx, path.Root("url"), state.URL)
			} else {
				resp.Plan.SetAttribute(ctx, path.Root("url"), types.StringUnknown())
			}
		case "DNS":
			// Only null if user didn’t set a value. Otherwise leave it as is.
			if plan.Timeout.IsUnknown() {
				resp.Plan.SetAttribute(ctx, path.Root("timeout"), types.Int64Null())
			}
			if plan.GracePeriod.IsUnknown() {
				resp.Plan.SetAttribute(ctx, path.Root("grace_period"), types.Int64Null())
			}
		default:
			if plan.GracePeriod.IsUnknown() {
				resp.Plan.SetAttribute(ctx, path.Root("grace_period"), types.Int64Null())
			}
		}
	}

	method := strings.ToUpper(firstNonEmpty(
		stringOrEmpty(plan.HTTPMethodType),
		stringOrEmpty(state.HTTPMethodType),
	))
	if req.State.Raw.IsNull() && method == "" && isMethodHTTPLike(plan.Type) {
		hasJSON := !plan.PostValueData.IsNull() && !plan.PostValueData.IsUnknown()
		hasKV := !plan.PostValueKV.IsNull() && !plan.PostValueKV.IsUnknown()
		if hasJSON || hasKV {
			method = "POST"
		} else {
			method = "GET"
		}
		resp.Plan.SetAttribute(ctx, path.Root("http_method_type"), types.StringValue(method))
	}

	if method == "GET" || method == "HEAD" {
		resp.Plan.SetAttribute(ctx, path.Root("post_value_data"), jsontypes.NewNormalizedNull())
		resp.Plan.SetAttribute(ctx, path.Root("post_value_kv"), types.MapNull(types.StringType))
		resp.Plan.SetAttribute(ctx, path.Root("post_value_type"), types.StringNull())
	} else {
		hasJSON := !plan.PostValueData.IsNull() && !plan.PostValueData.IsUnknown()
		hasKV := !plan.PostValueKV.IsNull() && !plan.PostValueKV.IsUnknown()

		switch {
		case hasJSON:
			resp.Plan.SetAttribute(ctx, path.Root("post_value_type"), types.StringValue(PostTypeRawJSON))
			resp.Plan.SetAttribute(ctx, path.Root("post_value_kv"), types.MapNull(types.StringType))

		case hasKV:
			resp.Plan.SetAttribute(ctx, path.Root("post_value_type"), types.StringValue(PostTypeKeyValue))
			resp.Plan.SetAttribute(ctx, path.Root("post_value_data"), jsontypes.NewNormalizedNull())

		default:
			resp.Plan.SetAttribute(ctx, path.Root("post_value_data"), jsontypes.NewNormalizedNull())
			resp.Plan.SetAttribute(ctx, path.Root("post_value_kv"), types.MapNull(types.StringType))
			resp.Plan.SetAttribute(ctx, path.Root("post_value_type"), types.StringNull())
		}
	}

	if !plan.Config.IsNull() && !plan.Config.IsUnknown() {
		var cfg configTF
		resp.Diagnostics.Append(plan.Config.As(ctx, &cfg, basetypes.ObjectAsOptions{UnhandledNullAsEmpty: true})...)
		if !resp.Diagnostics.HasError() {
			if cfg.SSLExpirationPeriodDays.IsUnknown() {
				_ = resp.Plan.SetAttribute(ctx, path.Root("config").AtName("ssl_expiration_period_days"), types.SetNull(types.Int64Type))
			}
			if cfg.DNSRecords.IsUnknown() {
				_ = resp.Plan.SetAttribute(ctx, path.Root("config").AtName("dns_records"), types.ObjectNull(dnsRecordsObjectType().AttrTypes))
			}
			if cfg.APIAssertions.IsUnknown() && planType != MonitorTypeAPI {
				_ = resp.Plan.SetAttribute(ctx, path.Root("config").AtName("api_assertions"), types.ObjectNull(apiAssertionsObjectType().AttrTypes))
			}
			if cfg.UDP.IsUnknown() {
				_ = resp.Plan.SetAttribute(ctx, path.Root("config").AtName("udp"), types.ObjectNull(udpObjectType().AttrTypes))
			}
		}
	}

	// API Internal owns v1/v2 semantics assignment. At plan time, validate a
	// create or material assertion change against the frozen v2 matrix, while
	// allowing canonically unchanged imported/legacy assertions to round-trip.
	validateMaterialAPIAssertions(ctx, plan, state, planType, req.State.Raw.IsNull(), &resp.Diagnostics)

	if (planType == MonitorTypeDNS || planType == MonitorTypeAPI || planType == MonitorTypeUDP) && req.State.Raw.IsNull() &&
		(plan.Config.IsNull() || plan.Config.IsUnknown()) {
		resp.Diagnostics.AddAttributeError(
			path.Root("config"),
			"`config` is required for DNS/API/UDP monitors on create",
			"For DNS use `config = {}` or set DNS fields. For API set `config.api_assertions` with logic and checks. For UDP set `config.udp.packet_loss_threshold`.",
		)
	}

	var configPortAlertCondition types.String
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("port_alert_condition"), &configPortAlertCondition)...)
	if resp.Diagnostics.HasError() {
		return
	}

	applyPortAlertConditionPlanDefault(ctx, planType, plan, configPortAlertCondition, resp)
}

// applyPortAlertConditionPlanDefault resolves port_alert_condition at plan
// time: CLOSED for PORT monitors that omit it from configuration (so a config
// that never sets the attribute reads back cleanly without a perpetual diff),
// and null for every other monitor type. A value the configuration sets to an
// apply-time expression is left unknown for Terraform to resolve.
func applyPortAlertConditionPlanDefault(
	ctx context.Context,
	planType string,
	plan monitorResourceModel,
	configPortAlertCondition types.String,
	resp *resource.ModifyPlanResponse,
) {
	// The monitor type can itself be an apply-time expression, leaving the
	// resolved type empty at plan time. Deciding anything here would be a
	// guess: nulling the attribute drops an explicitly configured value and
	// Terraform rejects the plan as inconsistent with the configuration, while
	// defaulting it to CLOSED assumes a PORT monitor the type may not produce.
	// Leave it untouched and let apply resolve it.
	if planType == "" {
		return
	}

	if planType != MonitorTypePORT {
		if !plan.PortAlertCondition.IsNull() {
			resp.Plan.SetAttribute(ctx, path.Root("port_alert_condition"), types.StringNull())
		}
		return
	}

	// A configured unknown resolves at apply time and may resolve to OPEN, so
	// it must not be collapsed into the CLOSED default here. Only an omitted
	// attribute, which is null in configuration, gets the default.
	if configPortAlertCondition.IsUnknown() {
		return
	}

	if plan.PortAlertCondition.IsNull() || plan.PortAlertCondition.IsUnknown() {
		resp.Plan.SetAttribute(ctx, path.Root("port_alert_condition"), types.StringValue(PortAlertConditionClosed))
	}
}

// ImportState imports an existing resource into Terraform.
func (r *monitorResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}

// UpgradeState used for migration between schemas.
func (r *monitorResource) UpgradeState(ctx context.Context) map[int64]resource.StateUpgrader {

	priorSchemaV0 := &schema.Schema{
		Attributes: map[string]schema.Attribute{
			"type":                       schema.StringAttribute{Required: true},
			"interval":                   schema.Int64Attribute{Required: true},
			"ssl_expiration_reminder":    schema.BoolAttribute{Optional: true, Computed: true},
			"domain_expiration_reminder": schema.BoolAttribute{Optional: true, Computed: true},
			"follow_redirections":        schema.BoolAttribute{Optional: true, Computed: true},
			"auth_type":                  schema.StringAttribute{Optional: true, Computed: true},
			"http_username":              schema.StringAttribute{Optional: true},
			"http_password":              schema.StringAttribute{Optional: true, Sensitive: true},
			"custom_http_headers":        schema.MapAttribute{Optional: true, ElementType: types.StringType},
			"http_method_type":           schema.StringAttribute{Optional: true, Computed: true},
			"success_http_response_codes": schema.ListAttribute{
				Optional:    true,
				Computed:    true,
				ElementType: types.StringType,
			},
			"timeout":           schema.Int64Attribute{Optional: true, Computed: true},
			"post_value_data":   schema.StringAttribute{Optional: true},
			"post_value_type":   schema.StringAttribute{Optional: true},
			"port":              schema.Int64Attribute{Optional: true},
			"grace_period":      schema.Int64Attribute{Optional: true, Computed: true},
			"keyword_value":     schema.StringAttribute{Optional: true},
			"keyword_case_type": schema.StringAttribute{Optional: true, Computed: true},
			"keyword_type":      schema.StringAttribute{Optional: true},
			"maintenance_window_ids": schema.ListAttribute{
				Optional:    true,
				ElementType: types.Int64Type,
			},
			"id":     schema.StringAttribute{Computed: true},
			"name":   schema.StringAttribute{Required: true},
			"status": schema.StringAttribute{Computed: true},
			"url":    schema.StringAttribute{Required: true},

			// The only difference vs current schema is tags
			"tags": schema.ListAttribute{
				Optional:    true,
				ElementType: types.StringType,
			},

			"assigned_alert_contacts": schema.ListAttribute{
				Optional:    true,
				ElementType: types.StringType,
			},
			"response_time_threshold": schema.Int64Attribute{Optional: true},
			"regional_data":           schema.StringAttribute{Optional: true},
		},
	}

	return map[int64]resource.StateUpgrader{
		0: {
			PriorSchema: priorSchemaV0,
			StateUpgrader: func(ctx context.Context, req resource.UpgradeStateRequest, resp *resource.UpgradeStateResponse) {
				// 1. Read prior state that is decoded using PriorSchema
				var prior monitorV0Model
				resp.Diagnostics.Append(req.State.Get(ctx, &prior)...)
				if resp.Diagnostics.HasError() {
					return
				}

				// 2. Convert tags: list -> set and dedupe as a courtesy
				upgraded, diag := upgradeMonitorFromV0(ctx, prior)
				resp.Diagnostics.Append(diag...)
				if resp.Diagnostics.HasError() {
					return
				}

				// 3. Write upgraded state
				resp.Diagnostics.Append(resp.State.Set(ctx, upgraded)...)

				// NOTE: For a fully correct upgrade ALL attributes in resp.State should be populated.
				// Known values should be set/assign or setted to null value. Terrafrom framework do not copy them.
				// For simple one-attribute changes, only one field may be setted as well.
				// Nice practice and convenience way is to map the whole prior model to the current model and do resp.State.Set(ctx, upgradedModel).
			},
		},
		1: {
			PriorSchema: priorSchemaV1(),
			StateUpgrader: func(ctx context.Context, req resource.UpgradeStateRequest, resp *resource.UpgradeStateResponse) {
				var prior monitorV1Model
				resp.Diagnostics.Append(req.State.Get(ctx, &prior)...)
				if resp.Diagnostics.HasError() {
					return
				}

				upgraded, diags := upgradeMonitorFromV1(ctx, prior)
				resp.Diagnostics.Append(diags...)
				if resp.Diagnostics.HasError() {
					return
				}

				resp.Diagnostics.Append(resp.State.Set(ctx, upgraded)...)
			},
		},
		2: {
			PriorSchema: priorSchemaV2(),
			StateUpgrader: func(ctx context.Context, req resource.UpgradeStateRequest, resp *resource.UpgradeStateResponse) {
				var prior monitorV2Model
				resp.Diagnostics.Append(req.State.Get(ctx, &prior)...)
				if resp.Diagnostics.HasError() {
					return
				}

				upgraded, diags := upgradeMonitorFromV2(ctx, prior)
				resp.Diagnostics.Append(diags...)
				if resp.Diagnostics.HasError() {
					return
				}

				resp.Diagnostics.Append(resp.State.Set(ctx, upgraded)...)
			},
		},
		3: {
			PriorSchema: priorSchemaV3(),
			StateUpgrader: func(ctx context.Context, req resource.UpgradeStateRequest, resp *resource.UpgradeStateResponse) {
				var prior monitorV3Model
				resp.Diagnostics.Append(req.State.Get(ctx, &prior)...)
				if resp.Diagnostics.HasError() {
					return
				}

				upgraded, diags := upgradeMonitorFromV3(ctx, prior)
				resp.Diagnostics.Append(diags...)
				if resp.Diagnostics.HasError() {
					return
				}

				resp.Diagnostics.Append(resp.State.Set(ctx, upgraded)...)
			},
		},
		4: {
			PriorSchema: priorSchemaV4(),
			StateUpgrader: func(ctx context.Context, req resource.UpgradeStateRequest, resp *resource.UpgradeStateResponse) {
				var prior monitorV4Model
				resp.Diagnostics.Append(req.State.Get(ctx, &prior)...)
				if resp.Diagnostics.HasError() {
					return
				}

				upgraded, diags := upgradeMonitorFromV4(ctx, prior)
				resp.Diagnostics.Append(diags...)
				if resp.Diagnostics.HasError() {
					return
				}

				resp.Diagnostics.Append(resp.State.Set(ctx, upgraded)...)
			},
		},
		5: {
			PriorSchema: priorSchemaV5(),
			StateUpgrader: func(ctx context.Context, req resource.UpgradeStateRequest, resp *resource.UpgradeStateResponse) {
				var prior monitorV5Model
				resp.Diagnostics.Append(req.State.Get(ctx, &prior)...)
				if resp.Diagnostics.HasError() {
					return
				}

				upgraded := upgradeMonitorFromV5(prior)

				resp.Diagnostics.Append(resp.State.Set(ctx, upgraded)...)
			},
		},
		6: {
			PriorSchema: priorSchemaV6(),
			StateUpgrader: func(ctx context.Context, req resource.UpgradeStateRequest, resp *resource.UpgradeStateResponse) {
				var prior monitorV6Model
				resp.Diagnostics.Append(req.State.Get(ctx, &prior)...)
				if resp.Diagnostics.HasError() {
					return
				}

				upgraded := upgradeMonitorFromV6(prior)

				resp.Diagnostics.Append(resp.State.Set(ctx, upgraded)...)
			},
		},
	}
}

func isMethodHTTPLike(t types.String) bool {
	if t.IsNull() || t.IsUnknown() {
		return false
	}
	switch strings.ToUpper(t.ValueString()) {
	case MonitorTypeHTTP, MonitorTypeKEYWORD, MonitorTypeAPI:
		return true
	default:
		return false
	}
}
