package monitor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework-jsontypes/jsontypes"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"
	"github.com/uptimerobot/terraform-provider-uptimerobot/internal/client"
	"github.com/uptimerobot/terraform-provider-uptimerobot/internal/provider/apiretry"
)

var monitorCreateRecoveryBackoffs = []time.Duration{
	250 * time.Millisecond,
	500 * time.Millisecond,
	1 * time.Second,
	2 * time.Second,
}

func (r *monitorResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan monitorResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if err := verifyManagedMonitorType(plan.Type.ValueString()); err != nil {
		resp.Diagnostics.AddError("Unsupported monitor type", err.Error())
		return
	}
	if !validateCreateHighLevel(ctx, plan, resp) {
		return
	}
	validateMaterialAPIAssertions(ctx, plan, monitorResourceModel{}, stringOrEmpty(plan.Type), true, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}

	// Build API request from plan
	createReq, effMethod := r.buildCreateRequest(ctx, plan, resp)
	if resp.Diagnostics.HasError() {
		return
	}

	// Create
	created, err := r.client.CreateMonitor(ctx, createReq)
	adopted := false
	if err != nil {
		created = r.recoverMonitorCreatedDespiteError(ctx, createReq, err, &resp.Diagnostics)
		if created == nil {
			resp.Diagnostics.AddError("Error creating monitor", "Could not create monitor, unexpected error: "+err.Error())
			return
		}
		adopted = true
	}

	if err := verifyMonitorIdentity(created.ID, plan.Type.ValueString(), created); err != nil {
		resp.Diagnostics.AddError("Unexpected monitor returned on creation", err.Error())
		return
	}

	// Wait to apply in the API
	plan.ID = types.StringValue(strconv.FormatInt(created.ID, 10))
	want := wantFromCreateReq(createReq)
	settleTimeout := 60 * time.Second
	if strings.ToUpper(plan.Type.ValueString()) == MonitorTypeKEYWORD || want.DNSRecords != nil || want.APIAssertions != nil || want.AssignedAlertContacts != nil || want.RegionData != nil || want.RegionalData != nil {
		settleTimeout = 180 * time.Second
	}
	api, err := r.waitMonitorSettled(ctx, created.ID, want, settleTimeout)
	if err != nil {
		if errors.Is(err, errMonitorIdentity) {
			resp.Diagnostics.AddError("Unexpected monitor returned after creation", err.Error())
			return
		}
		if adopted {
			// An adopted monitor's config can't be trusted the way a normal
			// create can; if it doesn't settle to match what was requested,
			// fail loudly instead of writing a possibly-mismatched monitor
			// into state.
			resp.Diagnostics.AddError(
				"Adopted monitor does not match requested configuration",
				fmt.Sprintf(
					"Monitor %d was adopted after an ambiguous create error, but it did not settle to match the requested configuration: %s. "+
						"It was not written to state; inspect the monitor in UptimeRobot (and import it manually once it matches) before re-applying.",
					created.ID, err.Error(),
				),
			)
			return
		}
		resp.Diagnostics.AddWarning("Create settled slowly", "Backend took longer to reflect changes; proceeding.")
		if api == nil {
			api = created
		}
	}

	// Optionally control run state via start/pause endpoints.
	if !plan.IsPaused.IsNull() && !plan.IsPaused.IsUnknown() {
		wantPaused := plan.IsPaused.ValueBool()
		apiAfterStateChange, stateErr := r.ensureMonitorPausedState(ctx, created.ID, plan.Type.ValueString(), wantPaused)
		if stateErr != nil {
			resp.Diagnostics.AddError(
				"Error setting monitor paused state",
				"Could not set monitor paused state after create: "+stateErr.Error(),
			)
			return
		}
		if apiAfterStateChange != nil {
			api = apiAfterStateChange
		}
	}

	// Build final state from API response
	final := r.buildStateAfterCreate(ctx, plan, api, effMethod, resp)
	if resp.Diagnostics.HasError() {
		return
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, final)...)
	addLearningRegionsWarning(&resp.Diagnostics, plan.Name.ValueString(), api)
	addModeNotReportedWarning(&resp.Diagnostics, plan.Name.ValueString(), thresholdModeForRequest(plan.ResponseTimeThresholdMode), api)
}

// recoverMonitorCreatedDespiteError handles create calls that fail with the
// one known-ambiguous API response: HTTP 404 "Monitor not found" (code
// 000-004). POST /monitors can persist the monitor and still answer with
// that error, which would otherwise orphan the monitor outside of state and
// make the next apply fail on the duplicate. Look the monitor up by its
// exact name (plus type, and URL when one was requested) and adopt it only
// if there is exactly one match.
//
// Any other error status (including other 5xx responses) is treated as a
// genuine create failure: the API is known to sometimes persist a monitor
// with invalid settings (e.g. an out-of-range interval) alongside a 500, and
// that monitor is not safe to adopt automatically. In that case, if exactly
// one candidate monitor is found, its ID is surfaced as an import hint only
// - the create still fails.
func (r *monitorResource) recoverMonitorCreatedDespiteError(
	ctx context.Context,
	createReq *client.CreateMonitorRequest,
	createErr error,
	diags *diag.Diagnostics,
) *client.Monitor {
	apiErr, ok := client.AsAPIError(createErr)
	if !ok {
		return nil
	}
	isAmbiguous404 := apiErr.StatusCode == http.StatusNotFound && apiErr.Code == "000-004"
	if !isAmbiguous404 && apiErr.StatusCode < 500 {
		return nil
	}

	var matches []client.Monitor
	var err error
	if isAmbiguous404 {
		matches, err = r.findCandidateMonitorsWithRetry(ctx, createReq)
	} else {
		matches, err = r.findCandidateMonitors(ctx, createReq)
	}
	if err != nil || len(matches) != 1 {
		return nil
	}
	candidate := matches[0]

	if !isAmbiguous404 {
		diags.AddWarning(
			"A monitor matching this create request was found but not adopted",
			fmt.Sprintf(
				"The create request for %q failed (%s). A monitor with the same name and type (and URL, if one was requested) already exists (id %d) and may be the one this request attempted to create. "+
					"It was not adopted automatically because this isn't the known-ambiguous 404 (code 000-004) case, and its settings can't be trusted to match what was requested. "+
					"If you confirm it matches, import it manually.",
				createReq.Name, createErr.Error(), candidate.ID,
			),
		)
		return nil
	}

	diags.AddWarning(
		"Monitor create reported an error but the monitor was created",
		fmt.Sprintf(
			"The API answered the create request for %q with an error (%s) but the monitor was created anyway (id %d); adopting it into state.",
			createReq.Name, createErr.Error(), candidate.ID,
		),
	)
	return &candidate
}

// findCandidateMonitors looks up monitors that could match createReq by
// exact name (the API's name filter matches substrings), type, configured port
// and URL (when the request had one).
func (r *monitorResource) findCandidateMonitors(ctx context.Context, createReq *client.CreateMonitorRequest) ([]client.Monitor, error) {
	monitors, err := r.client.GetMonitorsByName(ctx, createReq.Name)
	if err != nil {
		return nil, err
	}

	requestedName := unescapeHTML(createReq.Name)
	requestedURL := unescapeHTML(createReq.URL)
	var matches []client.Monitor
	for _, m := range monitors {
		if unescapeHTML(m.Name) != requestedName {
			continue
		}
		if !strings.EqualFold(m.Type, string(createReq.Type)) {
			continue
		}
		// Different services on the same host can have equivalent URLs.
		if createReq.Port > 0 && (m.Port == nil || *m.Port != createReq.Port) {
			continue
		}
		if requestedURL != "" &&
			!monitorURLsEquivalentForState(
				string(createReq.Type),
				requestedURL,
				unescapeHTML(m.URL),
			) {
			continue
		}
		matches = append(matches, m)
	}
	return matches, nil
}

// findCandidateMonitorsWithRetry allows the list read path to catch up after
// the create endpoint's own read-after-write lookup returned the known
// ambiguous 404. It never retries the POST.
func (r *monitorResource) findCandidateMonitorsWithRetry(
	ctx context.Context,
	createReq *client.CreateMonitorRequest,
) ([]client.Monitor, error) {
	for attempt := 0; ; attempt++ {
		matches, err := r.findCandidateMonitors(ctx, createReq)
		if err == nil && len(matches) > 0 {
			return matches, nil
		}
		if err != nil && !apiretry.IsTempServerErr(err) {
			return nil, err
		}
		if attempt >= len(monitorCreateRecoveryBackoffs) {
			return matches, err
		}

		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(monitorCreateRecoveryBackoffs[attempt]):
		}
	}
}

// High level validate create plan

func validateCreateHighLevel(ctx context.Context, plan monitorResourceModel, resp *resource.CreateResponse) bool {
	t := strings.ToUpper(plan.Type.ValueString())

	// ValidateConfig must allow unknown values during planning. Recheck the
	// resolved value at apply time before building or sending the create request.
	validateHeartbeatInterval(t, plan.Interval, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return false
	}

	validateAPIHTTPMethodType(t, plan.HTTPMethodType, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return false
	}

	if (t == MonitorTypePORT || t == MonitorTypeUDP) && (plan.Port.IsNull() || plan.Port.IsUnknown()) {
		resp.Diagnostics.AddError(
			"Port required for PORT/UDP monitor",
			"Port must be specified and known for PORT and UDP monitor types.",
		)
		return false
	}

	if t == MonitorTypeKEYWORD {
		if plan.KeywordType.IsNull() || plan.KeywordType.IsUnknown() {
			resp.Diagnostics.AddError(
				"KeywordType required for KEYWORD monitor",
				"KeywordType must be ALERT_EXISTS or ALERT_NOT_EXISTS.",
			)
			return false
		}
		if plan.KeywordCaseType.IsNull() || plan.KeywordCaseType.IsUnknown() {
			resp.Diagnostics.AddError(
				"KeywordCaseType required for KEYWORD monitor",
				"KeywordCaseType must be CaseSensitive or CaseInsensitive.",
			)
			return false
		}
		if plan.KeywordValue.IsNull() || plan.KeywordValue.IsUnknown() {
			resp.Diagnostics.AddError(
				"KeywordValue required for KEYWORD monitor",
				"KeywordValue must be specified and known for KEYWORD monitor type.",
			)
			return false
		}
	}

	if t == MonitorTypeAPI {
		if plan.Config.IsNull() || plan.Config.IsUnknown() {
			resp.Diagnostics.AddError(
				"Config required for API monitor",
				"API monitors require config.api_assertions on create.",
			)
			return false
		}
		var cfg configTF
		resp.Diagnostics.Append(plan.Config.As(ctx, &cfg, basetypes.ObjectAsOptions{UnhandledNullAsEmpty: true})...)
		if resp.Diagnostics.HasError() {
			return false
		}
		if cfg.APIAssertions.IsNull() || cfg.APIAssertions.IsUnknown() {
			resp.Diagnostics.AddError(
				"api_assertions required for API monitor",
				"Set config.api_assertions with logic and checks.",
			)
			return false
		}
	}

	if t == MonitorTypeUDP {
		if plan.Config.IsNull() || plan.Config.IsUnknown() {
			resp.Diagnostics.AddError(
				"Config required for UDP monitor",
				"UDP monitors require config.udp.packet_loss_threshold on create.",
			)
			return false
		}
		var cfg configTF
		resp.Diagnostics.Append(plan.Config.As(ctx, &cfg, basetypes.ObjectAsOptions{UnhandledNullAsEmpty: true})...)
		if resp.Diagnostics.HasError() {
			return false
		}
		if cfg.UDP.IsNull() || cfg.UDP.IsUnknown() {
			resp.Diagnostics.AddError(
				"udp required for UDP monitor",
				"Set config.udp.packet_loss_threshold for UDP monitors.",
			)
			return false
		}
		var udp udpTF
		resp.Diagnostics.Append(cfg.UDP.As(ctx, &udp, basetypes.ObjectAsOptions{UnhandledNullAsEmpty: true})...)
		if resp.Diagnostics.HasError() {
			return false
		}
		if udp.PacketLossThreshold.IsNull() || udp.PacketLossThreshold.IsUnknown() {
			resp.Diagnostics.AddError(
				"packet_loss_threshold required for UDP monitor",
				"Set config.udp.packet_loss_threshold for UDP monitors.",
			)
			return false
		}
	}

	return true
}

// Build request

func (r *monitorResource) buildCreateRequest(
	ctx context.Context,
	plan monitorResourceModel,
	resp *resource.CreateResponse,
) (*client.CreateMonitorRequest, string) {
	req := &client.CreateMonitorRequest{
		Type:     client.MonitorType(plan.Type.ValueString()),
		Name:     unescapeHTML(plan.Name.ValueString()),
		Interval: int(plan.Interval.ValueInt64()),
	}
	// HEARTBEAT URLs are server-generated and must never be sent on create.
	if strings.ToUpper(plan.Type.ValueString()) != MonitorTypeHEARTBEAT && !plan.URL.IsNull() && !plan.URL.IsUnknown() {
		req.URL = unescapeHTML(plan.URL.ValueString())
	}

	if !plan.AuthType.IsNull() && !plan.AuthType.IsUnknown() {
		req.HTTPAuthType = plan.AuthType.ValueString()
	}

	if !plan.HTTPUsername.IsNull() && !plan.HTTPUsername.IsUnknown() {
		req.HTTPUsername = plan.HTTPUsername.ValueString()
	}
	if !plan.HTTPPassword.IsNull() && !plan.HTTPPassword.IsUnknown() {
		req.HTTPPassword = plan.HTTPPassword.ValueString()
	}

	if !plan.Port.IsNull() && !plan.Port.IsUnknown() {
		req.Port = int(plan.Port.ValueInt64())
	}

	if strings.ToUpper(plan.Type.ValueString()) == MonitorTypePORT &&
		!plan.PortAlertCondition.IsNull() && !plan.PortAlertCondition.IsUnknown() {
		req.PortAlertCondition = plan.PortAlertCondition.ValueString()
	}

	// keyword fields are only supported for KEYWORD monitors
	if strings.ToUpper(plan.Type.ValueString()) == MonitorTypeKEYWORD {
		if !plan.KeywordValue.IsNull() && !plan.KeywordValue.IsUnknown() {
			req.KeywordValue = plan.KeywordValue.ValueString()
		}
		if !plan.KeywordType.IsNull() && !plan.KeywordType.IsUnknown() {
			req.KeywordType = plan.KeywordType.ValueString()
		}
		// keyword_case_type. From string to numeric.
		if !plan.KeywordCaseType.IsNull() && !plan.KeywordCaseType.IsUnknown() {
			switch plan.KeywordCaseType.ValueString() {
			case "CaseSensitive":
				v := 0
				req.KeywordCaseType = &v
			case "CaseInsensitive":
				v := 1
				req.KeywordCaseType = &v
			}
		}
	}

	// Optional fields
	if !plan.ResponseTimeThreshold.IsNull() && !plan.ResponseTimeThreshold.IsUnknown() {
		req.ResponseTimeThreshold = int(plan.ResponseTimeThreshold.ValueInt64())
	}
	req.ResponseTimeThresholdMode = thresholdModeForRequest(plan.ResponseTimeThresholdMode)
	if regionData, ok, d := expandRegionDataToAPI(ctx, plan.RegionData); d.HasError() {
		resp.Diagnostics.Append(d...)
		return nil, ""
	} else if ok {
		req.RegionData = regionData
	} else if !plan.RegionalData.IsNull() && !plan.RegionalData.IsUnknown() {
		req.RegionalData = plan.RegionalData.ValueString()
	}
	if !plan.GroupID.IsNull() && !plan.GroupID.IsUnknown() {
		v := int(plan.GroupID.ValueInt64())
		req.GroupID = &v
	}

	// Timeout and Grace period by type
	r.applyTimeoutAndGrace(&plan, req)

	// Effective method. HTTP like types
	hasJSON := !plan.PostValueData.IsUnknown() && !plan.PostValueData.IsNull()
	hasKV := !plan.PostValueKV.IsUnknown() && !plan.PostValueKV.IsNull()
	effMethod := ""
	if isMethodHTTPLike(plan.Type) {
		if !plan.HTTPMethodType.IsNull() && !plan.HTTPMethodType.IsUnknown() {
			if m := strings.ToUpper(strings.TrimSpace(plan.HTTPMethodType.ValueString())); m != "" {
				effMethod = m
			}
		}
		if effMethod == "" {
			if hasJSON || hasKV {
				effMethod = "POST"
			} else {
				effMethod = "GET"
			}
		}
		req.HTTPMethodType = effMethod
	}

	// Body from plan
	r.applyBodyFromPlan(ctx, &plan, effMethod, req, resp)
	if resp.Diagnostics.HasError() {
		return nil, ""
	}

	// Headers
	r.applyHeadersFromPlan(ctx, &plan, req, resp)
	// HTTP Success codes
	r.applySuccessCodesFromPlan(ctx, &plan, req, resp)
	// Maintenance windows
	r.applyMWIDsFromPlan(ctx, &plan, req, resp)
	// Tags
	r.applyTagsFromPlan(ctx, &plan, req, resp)
	// Custom fields
	r.applyCustomFieldsFromPlan(ctx, &plan, req, resp)
	// Assigned alert contacts
	r.applyAlertContactsFromPlan(ctx, &plan, req, resp)
	// Flags ssl/domain/follow/check
	r.applyFlagsFromPlan(&plan, req)
	// Config
	r.applyConfigFromPlan(ctx, plan.Config, req, resp)
	if strings.ToUpper(plan.Type.ValueString()) == MonitorTypeDNS &&
		!plan.Config.IsNull() && !plan.Config.IsUnknown() &&
		req.Config == nil {
		// DNS create requires config to be present; explicit empty object is valid.
		req.Config = &client.MonitorConfig{}
	}

	return req, effMethod
}

func (r *monitorResource) applyTimeoutAndGrace(plan *monitorResourceModel, req *client.CreateMonitorRequest) {
	zero := 0
	defaultTimeout := 30
	switch strings.ToUpper(plan.Type.ValueString()) {
	case MonitorTypeHEARTBEAT:
		// heartbeat uses grace, never timeout
		if !plan.GracePeriod.IsNull() && !plan.GracePeriod.IsUnknown() {
			v := int(plan.GracePeriod.ValueInt64())
			req.GracePeriod = &v
		} else {
			req.GracePeriod = nil
		}
		req.Timeout = nil
	case MonitorTypeDNS:
		// currently no timeout or grace, send zeros
		req.GracePeriod = &zero
		req.Timeout = &zero

	default: // HTTP, KEYWORD, PING, PORT, API, UDP
		if !plan.Timeout.IsNull() && !plan.Timeout.IsUnknown() {
			v := int(plan.Timeout.ValueInt64())
			req.Timeout = &v
		} else {
			req.Timeout = &defaultTimeout // provider default when omitted
		}
		req.GracePeriod = &zero
	}
}

func (r *monitorResource) applyBodyFromPlan(
	ctx context.Context,
	plan *monitorResourceModel,
	effMethod string,
	req *client.CreateMonitorRequest,
	resp *resource.CreateResponse,
) {
	// GET or HEAD leads to no body
	switch strings.ToUpper(effMethod) {
	case "GET", "HEAD":
		return
	}

	// Prefer RAW_JSON when post_value_data is set, else KEY_VALUE
	if !plan.PostValueData.IsUnknown() && !plan.PostValueData.IsNull() {
		b := []byte(plan.PostValueData.ValueString())
		req.PostValueType = PostTypeRawJSON
		req.PostValueData = json.RawMessage(b)
		return
	}
	if !plan.PostValueKV.IsUnknown() && !plan.PostValueKV.IsNull() {
		var kv map[string]string
		resp.Diagnostics.Append(plan.PostValueKV.ElementsAs(ctx, &kv, false)...)
		if resp.Diagnostics.HasError() {
			return
		}
		req.PostValueType = PostTypeKeyValue
		req.PostValueData = kv
	}
}

func (r *monitorResource) applyHeadersFromPlan(
	ctx context.Context,
	plan *monitorResourceModel,
	req *client.CreateMonitorRequest,
	resp *resource.CreateResponse,
) {
	if plan.CustomHTTPHeaders.IsNull() || plan.CustomHTTPHeaders.IsUnknown() {
		return
	}
	m, d := mapFromAttr(ctx, plan.CustomHTTPHeaders)
	resp.Diagnostics.Append(d...)
	if !resp.Diagnostics.HasError() {
		req.CustomHTTPHeaders = m
	}
}

func (r *monitorResource) applySuccessCodesFromPlan(
	ctx context.Context,
	plan *monitorResourceModel,
	req *client.CreateMonitorRequest,
	resp *resource.CreateResponse,
) {
	if plan.SuccessHTTPResponseCodes.IsNull() || plan.SuccessHTTPResponseCodes.IsUnknown() {
		return
	}
	var codes []string
	resp.Diagnostics.Append(plan.SuccessHTTPResponseCodes.ElementsAs(ctx, &codes, false)...)
	if resp.Diagnostics.HasError() {
		return
	}
	codes = normalizeStringSet(codes)
	if len(codes) > 0 {
		req.SuccessHTTPResponseCodes = codes
	}
}

func (r *monitorResource) applyMWIDsFromPlan(
	ctx context.Context,
	plan *monitorResourceModel,
	req *client.CreateMonitorRequest,
	resp *resource.CreateResponse,
) {
	if plan.MaintenanceWindowIDs.IsNull() || plan.MaintenanceWindowIDs.IsUnknown() {
		return
	}
	var ids []int64
	resp.Diagnostics.Append(plan.MaintenanceWindowIDs.ElementsAs(ctx, &ids, false)...)
	if !resp.Diagnostics.HasError() {
		req.MaintenanceWindowIDs = ids
	}
}

func (r *monitorResource) applyTagsFromPlan(
	ctx context.Context,
	plan *monitorResourceModel,
	req *client.CreateMonitorRequest,
	resp *resource.CreateResponse,
) {
	if plan.Tags.IsNull() || plan.Tags.IsUnknown() {
		return
	}
	var tags []string
	resp.Diagnostics.Append(plan.Tags.ElementsAs(ctx, &tags, false)...)
	if resp.Diagnostics.HasError() {
		return
	}
	tags = normalizeTagSet(tags)
	if len(tags) > 0 {
		req.Tags = tags
	}
}

func (r *monitorResource) applyCustomFieldsFromPlan(
	ctx context.Context,
	plan *monitorResourceModel,
	req *client.CreateMonitorRequest,
	resp *resource.CreateResponse,
) {
	if plan.CustomFields.IsNull() || plan.CustomFields.IsUnknown() {
		return
	}
	m, d := stringMapFromAttrPreserveEmpty(ctx, plan.CustomFields)
	resp.Diagnostics.Append(d...)
	if resp.Diagnostics.HasError() {
		return
	}
	if len(m) > 0 {
		req.CustomFields = m
	}
}

func (r *monitorResource) applyAlertContactsFromPlan(
	ctx context.Context,
	plan *monitorResourceModel,
	req *client.CreateMonitorRequest,
	resp *resource.CreateResponse,
) {
	if plan.AssignedAlertContacts.IsNull() || plan.AssignedAlertContacts.IsUnknown() {
		return
	}
	var acs []alertContactTF
	resp.Diagnostics.Append(plan.AssignedAlertContacts.ElementsAs(ctx, &acs, false)...)
	if resp.Diagnostics.HasError() {
		return
	}

	req.AssignedAlertContacts = make([]client.AlertContactRequest, 0, len(acs))
	for i, ac := range acs {
		item := client.AlertContactRequest{}
		if ac.AlertContactID.IsNull() || ac.AlertContactID.IsUnknown() {
			resp.Diagnostics.AddAttributeError(
				path.Root("assigned_alert_contacts").AtListIndex(i).AtName("alert_contact_id"),
				"Missing alert_contact_id",
				"Each element must set alert_contact_id.",
			)
			return
		}
		item.AlertContactID = ac.AlertContactID.ValueString()

		if ac.Threshold.IsNull() || ac.Threshold.IsUnknown() {
			resp.Diagnostics.AddAttributeError(
				path.Root("assigned_alert_contacts"),
				"Missing threshold",
				"threshold is required by the API and must be set.",
			)
			return
		}
		if ac.Recurrence.IsNull() || ac.Recurrence.IsUnknown() {
			resp.Diagnostics.AddAttributeError(
				path.Root("assigned_alert_contacts"),
				"Missing recurrence",
				"recurrence is required by the API and must be set.",
			)
			return
		}
		t := ac.Threshold.ValueInt64()
		rec := ac.Recurrence.ValueInt64()
		item.Threshold = &t
		item.Recurrence = &rec

		req.AssignedAlertContacts = append(req.AssignedAlertContacts, item)
	}
}

func (r *monitorResource) applyFlagsFromPlan(plan *monitorResourceModel, req *client.CreateMonitorRequest) {
	req.SSLExpirationReminder = plan.SSLExpirationReminder.ValueBool()
	req.DomainExpirationReminder = plan.DomainExpirationReminder.ValueBool()
	req.FollowRedirections = plan.FollowRedirections.ValueBool()
	if !plan.CheckSSLErrors.IsNull() && !plan.CheckSSLErrors.IsUnknown() {
		v := plan.CheckSSLErrors.ValueBool()
		req.CheckSSLErrors = &v
	}
}

func (r *monitorResource) applyConfigFromPlan(
	ctx context.Context,
	cfg types.Object,
	req *client.CreateMonitorRequest,
	resp *resource.CreateResponse,
) {
	if cfg.IsNull() || cfg.IsUnknown() {
		// Null on Create = do not send any config - let server apply defaults if there are any
		return
	}
	out, touched, diags := expandConfigToAPI(ctx, cfg)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	if touched {
		req.Config = out
	}
}

// Build state

func (r *monitorResource) buildStateAfterCreate(
	ctx context.Context,
	plan monitorResourceModel,
	api *client.Monitor,
	effMethod string,
	resp *resource.CreateResponse,
) monitorResourceModel {
	resolveHTTPCredentials(&plan, api)
	plan.Name = types.StringValue(unescapeHTML(api.Name))
	plan.URL = monitorURLForState(plan.Type.ValueString(), plan.URL, api.URL)
	plan.Status = types.StringValue(api.Status)
	plan.ResponseTimeThresholdMode = thresholdModeToState(plan.ResponseTimeThresholdMode, api)
	autoThresholds, autoDiags := autoThresholdsToState(api)
	resp.Diagnostics.Append(autoDiags...)
	plan.AutoThresholds = autoThresholds
	if !plan.IsPaused.IsNull() && !plan.IsPaused.IsUnknown() {
		plan.IsPaused = types.BoolValue(isMonitorPausedStatus(api.Status))
	} else {
		plan.IsPaused = types.BoolNull()
	}
	if !plan.GroupID.IsNull() && !plan.GroupID.IsUnknown() {
		plan.GroupID = types.Int64Value(api.GroupID)
	} else {
		plan.GroupID = types.Int64Null()
	}

	methodManaged := !plan.HTTPMethodType.IsNull() && !plan.HTTPMethodType.IsUnknown()
	actualMethod := strings.ToUpper(effMethod)
	if api.HTTPMethodType != "" {
		actualMethod = strings.ToUpper(api.HTTPMethodType)
	}
	methodForState := actualMethod
	if methodManaged && effMethod != "" {
		methodForState = strings.ToUpper(effMethod)
	}

	// Headers. Keep null if omitted in plan
	if plan.CustomHTTPHeaders.IsNull() || plan.CustomHTTPHeaders.IsUnknown() {
		plan.CustomHTTPHeaders = types.MapNull(types.StringType)
	}
	customFields, d := customFieldsState(ctx, plan.CustomFields, api.CustomFields, false)
	resp.Diagnostics.Append(d...)
	if !resp.Diagnostics.HasError() {
		plan.CustomFields = customFields
	}

	// Method presence in state only for HTTP/KEYWORD/API
	switch strings.ToUpper(plan.Type.ValueString()) {
	case MonitorTypeHTTP, MonitorTypeKEYWORD, MonitorTypeAPI:
		if methodForState != "" {
			plan.HTTPMethodType = types.StringValue(methodForState)
		} else {
			plan.HTTPMethodType = types.StringNull()
		}
	default:
		plan.HTTPMethodType = types.StringNull()
	}

	// port_alert_condition presence in state only for PORT
	if strings.ToUpper(plan.Type.ValueString()) == MonitorTypePORT {
		if api.PortAlertCondition != nil && *api.PortAlertCondition != "" {
			plan.PortAlertCondition = types.StringValue(*api.PortAlertCondition)
		} else {
			plan.PortAlertCondition = types.StringValue(PortAlertConditionClosed)
		}
	} else {
		plan.PortAlertCondition = types.StringNull()
	}

	// keyword_case_type number transform to string
	if strings.ToUpper(plan.Type.ValueString()) != MonitorTypeKEYWORD {
		plan.KeywordCaseType = types.StringNull()
	} else if plan.KeywordCaseType.IsNull() || plan.KeywordCaseType.IsUnknown() {
		plan.KeywordCaseType = types.StringNull()
	} else {
		if api.KeywordCaseType == 0 {
			plan.KeywordCaseType = types.StringValue("CaseSensitive")
		} else {
			plan.KeywordCaseType = types.StringValue("CaseInsensitive")
		}
	}

	// timeout and grace reflection
	switch strings.ToUpper(plan.Type.ValueString()) {
	case MonitorTypeHEARTBEAT:
		plan.Timeout = types.Int64Null()
		plan.GracePeriod = types.Int64Value(int64(api.GracePeriod))
	case MonitorTypeDNS:
		if !plan.Timeout.IsNull() && !plan.Timeout.IsUnknown() {
			plan.Timeout = types.Int64Value(plan.Timeout.ValueInt64())
		} else {
			plan.Timeout = types.Int64Null()
		}
		if !plan.GracePeriod.IsNull() && !plan.GracePeriod.IsUnknown() {
			plan.GracePeriod = types.Int64Value(plan.GracePeriod.ValueInt64())
		} else {
			plan.GracePeriod = types.Int64Null()
		}
	default: // HTTP, KEYWORD, PING, PORT, API, UDP
		plan.GracePeriod = types.Int64Null()
		if api.Timeout > 0 {
			plan.Timeout = types.Int64Value(int64(api.Timeout))
		} else if !plan.Timeout.IsNull() && !plan.Timeout.IsUnknown() {
			plan.Timeout = types.Int64Value(plan.Timeout.ValueInt64())
		} else {
			plan.Timeout = types.Int64Value(30)
		}
	}

	// Body related state normalization
	switch strings.ToUpper(methodForState) {
	case "GET", "HEAD":
		plan.PostValueType = types.StringNull()
		plan.PostValueData = jsontypes.NewNormalizedNull()
		plan.PostValueKV = types.MapNull(types.StringType)
	default:
		if !plan.PostValueData.IsUnknown() && !plan.PostValueData.IsNull() {
			plan.PostValueType = types.StringValue(PostTypeRawJSON)
			plan.PostValueKV = types.MapNull(types.StringType)
		} else if !plan.PostValueKV.IsUnknown() && !plan.PostValueKV.IsNull() {
			plan.PostValueType = types.StringValue(PostTypeKeyValue)
			plan.PostValueData = jsontypes.NewNormalizedNull()
		} else {
			plan.PostValueType = types.StringNull()
			plan.PostValueData = jsontypes.NewNormalizedNull()
			plan.PostValueKV = types.MapNull(types.StringType)
		}
	}

	// Assigned alert contacts
	if plan.AssignedAlertContacts.IsNull() || plan.AssignedAlertContacts.IsUnknown() {
		plan.AssignedAlertContacts = types.SetNull(alertContactObjectType())
	} else {
		// Verify missing IDs to avoid inconsistent result after apply
		want, d := planAlertIDs(ctx, plan.AssignedAlertContacts)
		resp.Diagnostics.Append(d...)
		got := alertIDsFromAPI(api.AssignedAlertContacts)
		if m := missingAlertIDs(want, got); len(m) > 0 {
			resp.Diagnostics.AddAttributeError(
				path.Root("assigned_alert_contacts"),
				"Some alert contacts were not applied",
				fmt.Sprintf("Requested IDs: %v\nApplied IDs:   %v\nMissing IDs:   %v\nHint: a missing contact is often not in your team or you lack access.", want, got, m),
			)
			return plan
		}
		set, d2 := alertContactsFromAPI(ctx, api.AssignedAlertContacts)
		resp.Diagnostics.Append(d2...)
		if !resp.Diagnostics.HasError() {
			plan.AssignedAlertContacts = set
		}
	}

	// SSL flags
	plan.CheckSSLErrors = types.BoolValue(api.CheckSSLErrors)

	// Config
	haveBlockConfig := !plan.Config.IsNull() && !plan.Config.IsUnknown()
	if haveBlockConfig {
		cfgState, d := flattenConfigToState(ctx, haveBlockConfig, plan.Config, api.Config)
		resp.Diagnostics.Append(d...)
		if !resp.Diagnostics.HasError() {
			plan.Config = cfgState
		}
	}

	// Region data
	if !plan.RegionData.IsNull() && !plan.RegionData.IsUnknown() {
		includeRegions := regionDataRegionsManaged(ctx, plan.RegionData)
		includeThresholds := regionDataThresholdsManaged(ctx, plan.RegionData)
		autoSelect := regionDataAutoSelectValue(ctx, plan.RegionData)
		regionState, d := flattenRegionDataToStateWithManagedFields(api.RegionalData, includeRegions, includeThresholds, autoSelect)
		resp.Diagnostics.Append(d...)
		if !resp.Diagnostics.HasError() && !regionState.IsNull() && !regionState.IsUnknown() {
			plan.RegionData = regionState
		}
		plan.RegionalData = types.StringNull()
	} else {
		plan.RegionData = types.ObjectNull(regionDataObjectType().AttrTypes)
	}
	if !plan.RegionalData.IsNull() && !plan.RegionalData.IsUnknown() {
		if region, ok := coerceRegion(api.RegionalData); ok {
			plan.RegionalData = types.StringValue(region)
		}
	}

	// Maintenance windows
	var apiIDs []int64
	for _, mw := range api.MaintenanceWindows {
		if !mw.AutoAddMonitors {
			apiIDs = append(apiIDs, mw.ID)
		}
	}
	mv, d := mwSetFromAPIRespectingShape(ctx, apiIDs, plan.MaintenanceWindowIDs, false)
	resp.Diagnostics.Append(d...)
	plan.MaintenanceWindowIDs = mv

	// Tags
	if plan.Tags.IsNull() || plan.Tags.IsUnknown() {
		plan.Tags = types.SetNull(types.StringType)
	} else {
		plan.Tags = tagsSetFromAPI(ctx, api.Tags)
	}

	// success_http_response_codes
	switch {
	case plan.SuccessHTTPResponseCodes.IsNull() || plan.SuccessHTTPResponseCodes.IsUnknown():
		plan.SuccessHTTPResponseCodes = types.SetNull(types.StringType)
	default:
		var codes []string
		resp.Diagnostics.Append(plan.SuccessHTTPResponseCodes.ElementsAs(ctx, &codes, false)...)
		if resp.Diagnostics.HasError() {
			return plan
		}
		if len(codes) == 0 {
			empty, _ := types.SetValue(types.StringType, []attr.Value{})
			plan.SuccessHTTPResponseCodes = empty
		} else {
			var vals []attr.Value
			for _, c := range normalizeStringSet(api.SuccessHTTPResponseCodes) {
				vals = append(vals, types.StringValue(c))
			}
			plan.SuccessHTTPResponseCodes = types.SetValueMust(types.StringType, vals)
		}
	}

	return plan
}
