package monitor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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

func (r *monitorResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state monitorResourceModel

	if diags := req.Plan.Get(ctx, &plan); diags.HasError() {
		resp.Diagnostics.Append(diags...)
		return
	}
	if diags := req.State.Get(ctx, &state); diags.HasError() {
		resp.Diagnostics.Append(diags...)
		return
	}
	var configVal basetypes.ObjectValue
	if diags := req.Config.GetAttribute(ctx, path.Root("config"), &configVal); diags.HasError() {
		resp.Diagnostics.Append(diags...)
		return
	}
	configOmitted := configVal.IsNull() || configVal.IsUnknown()
	applicationErrorRetriesOmitted := configAttributeOmitted(configVal, "application_error_retries")
	clearIPVersion, diags := shouldClearIPVersionOnUpdate(ctx, configVal, plan.Config)
	if diags.HasError() {
		resp.Diagnostics.Append(diags...)
		return
	}

	var configHTTPMethodType types.String
	if diags := req.Config.GetAttribute(ctx, path.Root("http_method_type"), &configHTTPMethodType); diags.HasError() {
		resp.Diagnostics.Append(diags...)
		return
	}
	httpMethodTypeOmitted := configHTTPMethodType.IsNull() || configHTTPMethodType.IsUnknown()

	id, err := strconv.ParseInt(plan.ID.ValueString(), 10, 64)
	if err != nil {
		resp.Diagnostics.AddError("Error parsing monitor ID", "Could not parse monitor ID: "+err.Error())
		return
	}
	if !state.ID.Equal(plan.ID) || !state.Type.Equal(plan.Type) {
		resp.Diagnostics.AddError("Monitor identity changed", "The planned monitor ID and type must match the existing state for an update.")
		return
	}

	if !validateUpdateHighLevel(plan, httpMethodTypeOmitted, resp) {
		return
	}
	validateMaterialAPIAssertions(ctx, plan, state, stringOrEmpty(plan.Type), false, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}

	var configUsername, configPassword types.String
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("http_username"), &configUsername)...)
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("http_password"), &configPassword)...)
	if resp.Diagnostics.HasError() {
		return
	}
	requestPlan := plan
	requestPlan.HTTPUsername = httpCredentialForUpdate(plan.HTTPUsername, configUsername, state.HTTPUsername)
	requestPlan.HTTPPassword = httpCredentialForUpdate(plan.HTTPPassword, configPassword, state.HTTPPassword)
	updateReq, effMethod := buildUpdateRequest(ctx, requestPlan, state, configOmitted, applicationErrorRetriesOmitted, httpMethodTypeOmitted, clearIPVersion, resp)
	if resp.Diagnostics.HasError() {
		return
	}
	configSent := updateReq.Config != nil

	clearRegionThresholds, d := shouldClearRegionDataThresholds(ctx, plan, state)
	resp.Diagnostics.Append(d...)
	if resp.Diagnostics.HasError() {
		return
	}
	if _, err := r.getManagedMonitor(ctx, id, state.Type.ValueString()); err != nil {
		resp.Diagnostics.AddError("Could not verify monitor before update", err.Error())
		return
	}
	if clearRegionThresholds {
		clearReq := cloneUpdateRequestForRegionThresholdClear(updateReq)
		if _, err := r.updateMonitorWithRetry(ctx, id, clearReq); err != nil {
			resp.Diagnostics.AddError("Error clearing regional thresholds", "Could not clear monitor regional thresholds before update: "+err.Error())
			return
		}
	}

	initialUpdated, err := r.updateMonitorWithRetry(ctx, id, updateReq)
	if err != nil {
		resp.Diagnostics.AddError("Error updating monitor", "Could not update monitor: "+err.Error())
		return
	}

	want := wantFromUpdateReq(updateReq)
	got := buildComparableFromAPI(initialUpdated)
	trustedEcho := trustedMonitorUpdateEchoFields(want, got)
	settleWant := wantWithoutTrustedUpdateEchoFields(want, trustedEcho)

	updated := initialUpdated
	settleTimeout := 120 * time.Second
	if strings.ToUpper(plan.Type.ValueString()) == MonitorTypeKEYWORD ||
		settleWant.DNSRecords != nil ||
		settleWant.APIAssertions != nil ||
		settleWant.AssignedAlertContacts != nil ||
		settleWant.MaintenanceWindowIDs != nil ||
		settleWant.RegionData != nil ||
		settleWant.RegionalData != nil {
		settleTimeout = 240 * time.Second
	}

	// Always settle after update to avoid stale read-after-write API snapshots.
	needSettle := true

	if needSettle {
		if updated, err = r.waitMonitorSettled(ctx, id, settleWant, settleTimeout); err != nil {
			if errors.Is(err, errMonitorIdentity) {
				resp.Diagnostics.AddError("Unexpected monitor returned after update", err.Error())
				return
			}
			if updated != nil {
				got = buildComparableFromAPI(updated)
			}
			resp.Diagnostics.AddError(
				"Update did not settle in time",
				fmt.Sprintf("%v\nStill differing fields: %v", err, fieldsStillDifferent(settleWant, got)),
			)
			return
		}
	}

	if !plan.IsPaused.IsNull() && !plan.IsPaused.IsUnknown() {
		wantPaused := plan.IsPaused.ValueBool()
		if updated == nil || isMonitorPausedStatus(updated.Status) != wantPaused {
			updatedAfterStateChange, stateErr := r.ensureMonitorPausedState(ctx, id, plan.Type.ValueString(), wantPaused)
			if stateErr != nil {
				resp.Diagnostics.AddError(
					"Error setting monitor paused state",
					"Could not set monitor paused state after update: "+stateErr.Error(),
				)
				return
			}
			if updatedAfterStateChange != nil {
				updated = updatedAfterStateChange
			}
		}
	}
	updated = applyTrustedMonitorUpdateEcho(updated, initialUpdated, updateReq, trustedEcho)

	newState := applyUpdatedMonitorToState(ctx, plan, state, updated, effMethod, configSent, resp)
	if resp.Diagnostics.HasError() {
		return
	}

	if diags := resp.State.Set(ctx, newState); diags.HasError() {
		resp.Diagnostics.Append(diags...)
		return
	}
	addModeNotReportedWarning(&resp.Diagnostics, plan.Name.ValueString(), thresholdModeForRequest(plan.ResponseTimeThresholdMode), updated)
	// Only when the monitor just entered auto: an unrelated edit during the learning week must not warn again.
	if state.ResponseTimeThresholdMode.ValueString() != responseTimeThresholdModeAuto {
		addLearningRegionsWarning(&resp.Diagnostics, plan.Name.ValueString(), updated)
	}
}

// Helpers

func (r *monitorResource) updateMonitorWithRetry(ctx context.Context, id int64, req *client.UpdateMonitorRequest) (*client.Monitor, error) {
	backoffs := []time.Duration{
		500 * time.Millisecond,
		1 * time.Second,
		2 * time.Second,
		3 * time.Second,
		5 * time.Second,
	}
	maxAttempts := len(backoffs) + 1

	var updated *client.Monitor
	var err error
	for attempt := 0; attempt < maxAttempts; attempt++ {
		updated, err = r.client.UpdateMonitor(ctx, id, req)
		if err == nil {
			if err := verifyMonitorIdentity(id, string(req.Type), updated); err != nil {
				return nil, err
			}
			return updated, nil
		}
		if !shouldRetryUpdateMonitor(err, attempt, maxAttempts) {
			return nil, err
		}

		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(backoffs[attempt]):
		}
	}

	return nil, err
}

func shouldRetryUpdateMonitor(err error, attempt, maxAttempts int) bool {
	return err != nil && apiretry.IsTempServerErr(err) && attempt < maxAttempts-1
}

type trustedMonitorUpdateEcho struct {
	ResponseTimeThreshold bool
	AssignedAlertContacts bool
}

// Some monitor fields are accepted by PATCH but can lag or be omitted on
// immediate GET reads. Only trust fields whose PATCH response did not
// contradict the requested value; everything else still goes through settle.
func trustedMonitorUpdateEchoFields(want, initialGot monComparable) trustedMonitorUpdateEcho {
	trusted := trustedMonitorUpdateEcho{}

	if want.ResponseTimeThreshold != nil {
		trusted.ResponseTimeThreshold = initialGot.ResponseTimeThreshold == nil ||
			*want.ResponseTimeThreshold == *initialGot.ResponseTimeThreshold
	}

	if want.AssignedAlertContacts != nil {
		trusted.AssignedAlertContacts = equalAlertContacts(want.AssignedAlertContacts, initialGot.AssignedAlertContacts)
	}

	return trusted
}

func wantWithoutTrustedUpdateEchoFields(want monComparable, trusted trustedMonitorUpdateEcho) monComparable {
	if trusted.ResponseTimeThreshold {
		want.ResponseTimeThreshold = nil
	}
	if trusted.AssignedAlertContacts {
		want.AssignedAlertContacts = nil
	}
	return want
}

func applyTrustedMonitorUpdateEcho(
	latest *client.Monitor,
	initial *client.Monitor,
	req *client.UpdateMonitorRequest,
	trusted trustedMonitorUpdateEcho,
) *client.Monitor {
	if latest == nil {
		latest = initial
	}
	if latest == nil {
		return nil
	}

	out := *latest
	if trusted.ResponseTimeThreshold && req.ResponseTimeThreshold != nil {
		out.ResponseTimeThreshold = *req.ResponseTimeThreshold
	}
	if trusted.AssignedAlertContacts && initial != nil {
		out.AssignedAlertContacts = append([]client.AlertContact(nil), initial.AssignedAlertContacts...)
	}
	return &out
}

func validateUpdateHighLevel(plan monitorResourceModel, httpMethodTypeOmitted bool, resp *resource.UpdateResponse) bool {
	t := strings.ToUpper(plan.Type.ValueString())

	// ValidateConfig must allow unknown values during planning. Recheck the
	// resolved value at apply time before building or sending the update request.
	validateHeartbeatInterval(t, plan.Interval, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return false
	}

	if !httpMethodTypeOmitted {
		validateAPIHTTPMethodType(t, plan.HTTPMethodType, &resp.Diagnostics)
		if resp.Diagnostics.HasError() {
			return false
		}
	}

	// PORT/UDP requires port to be set
	if (t == MonitorTypePORT || t == MonitorTypeUDP) && (plan.Port.IsNull() || plan.Port.IsUnknown()) {
		resp.Diagnostics.AddError(
			"Port required for PORT/UDP monitor",
			"Port must be specified and known for PORT and UDP monitor types",
		)
		return false
	}

	// KEYWORD requires keyword_type & keyword_value to be set
	if t == MonitorTypeKEYWORD {
		if plan.KeywordType.IsNull() || plan.KeywordType.IsUnknown() {
			resp.Diagnostics.AddError("KeywordType required for KEYWORD monitor",
				"KeywordType must be ALERT_EXISTS or ALERT_NOT_EXISTS")
			return false
		}
		if plan.KeywordCaseType.IsNull() || plan.KeywordCaseType.IsUnknown() {
			resp.Diagnostics.AddError("KeywordCaseType required for KEYWORD monitor",
				"KeywordCaseType must be CaseSensitive or CaseInsensitive")
			return false
		}
		if plan.KeywordValue.IsNull() || plan.KeywordValue.IsUnknown() {
			resp.Diagnostics.AddError("KeywordValue required for KEYWORD monitor",
				"KeywordValue must be specified for KEYWORD monitor type")
			return false
		}
	}
	return true
}

func buildUpdateRequest(
	ctx context.Context,
	plan monitorResourceModel,
	state monitorResourceModel,
	configOmitted bool,
	applicationErrorRetriesOmitted bool,
	httpMethodTypeOmitted bool,
	clearIPVersion bool,
	resp *resource.UpdateResponse,
) (*client.UpdateMonitorRequest, string) {
	req := &client.UpdateMonitorRequest{
		Type:     client.MonitorType(plan.Type.ValueString()),
		Interval: int(plan.Interval.ValueInt64()),
		Name:     unescapeHTML(plan.Name.ValueString()),
	}

	// HEARTBEAT URLs are server-generated and must never be echoed back on update.
	if strings.ToUpper(plan.Type.ValueString()) != MonitorTypeHEARTBEAT && !plan.URL.IsNull() && !plan.URL.IsUnknown() {
		req.URL = unescapeHTML(plan.URL.ValueString())
	}

	// timeout, grace, config for monitor type
	setTimeoutAndGraceOnUpdate(ctx, plan, req)

	// method and body
	hasJSON := !plan.PostValueData.IsUnknown() && !plan.PostValueData.IsNull()
	hasKV := !plan.PostValueKV.IsUnknown() && !plan.PostValueKV.IsNull()
	effMethod := inferEffectiveMethod(plan.HTTPMethodType, plan.Type, hasJSON, hasKV)
	stateMethod := stateHTTPMethodTypeOnUpdate(plan.Type, plan.HTTPMethodType, effMethod, httpMethodTypeOmitted, hasJSON, hasKV)
	if isMethodHTTPLike(plan.Type) {
		if shouldSendHTTPMethodTypeOnUpdate(plan.Type, effMethod, httpMethodTypeOmitted, hasJSON, hasKV) {
			req.HTTPMethodType = effMethod
		}
		setBodyOnUpdate(ctx, plan, effMethod, req, resp)
	}

	// auth and creds send only if known
	if !plan.HTTPUsername.IsNull() && !plan.HTTPUsername.IsUnknown() {
		username := plan.HTTPUsername.ValueString()
		req.HTTPUsername = &username
	}
	if !plan.HTTPPassword.IsNull() && !plan.HTTPPassword.IsUnknown() {
		password := plan.HTTPPassword.ValueString()
		req.HTTPPassword = &password
	}
	if !plan.AuthType.IsNull() && !plan.AuthType.IsUnknown() {
		req.HTTPAuthType = plan.AuthType.ValueString()
	}

	if !plan.Port.IsNull() {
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
		if !plan.KeywordCaseType.IsNull() && !plan.KeywordCaseType.IsUnknown() {
			if kct := keywordCaseTypeToPtrFromString(plan.KeywordCaseType); kct != nil {
				req.KeywordCaseType = kct
			}
		}
	}

	// succes_http_status_codes
	setSuccessCodesOnUpdate(ctx, plan, req, resp)
	if resp.Diagnostics.HasError() {
		return nil, ""
	}

	// headers
	setHeadersOnUpdate(ctx, plan, state, req, resp)
	if resp.Diagnostics.HasError() {
		return nil, ""
	}

	// maintenance windows
	setMaintenanceWindowsOnUpdate(ctx, plan, req, resp)
	if resp.Diagnostics.HasError() {
		return nil, ""
	}

	// tags
	setTagsOnUpdate(ctx, plan, req, resp)
	if resp.Diagnostics.HasError() {
		return nil, ""
	}

	// custom fields
	setCustomFieldsOnUpdate(ctx, plan, req, resp)
	if resp.Diagnostics.HasError() {
		return nil, ""
	}

	// alert contacts
	setAlertContactsOnUpdate(ctx, plan, req, resp)
	if resp.Diagnostics.HasError() {
		return nil, ""
	}

	req.SSLExpirationReminder = plan.SSLExpirationReminder.ValueBool()
	req.DomainExpirationReminder = plan.DomainExpirationReminder.ValueBool()
	req.FollowRedirections = plan.FollowRedirections.ValueBool()

	if !plan.ResponseTimeThreshold.IsNull() && !plan.ResponseTimeThreshold.IsUnknown() {
		v := int(plan.ResponseTimeThreshold.ValueInt64())
		req.ResponseTimeThreshold = &v
	}
	if mode := thresholdModeForRequest(plan.ResponseTimeThresholdMode); mode != "" {
		req.ResponseTimeThresholdMode = &mode
	}
	fallbackRegions, _, d := regionDataRegionsValue(ctx, state.RegionData)
	resp.Diagnostics.Append(d...)
	if resp.Diagnostics.HasError() {
		return nil, ""
	}
	if len(fallbackRegions) == 0 && !state.RegionalData.IsNull() && !state.RegionalData.IsUnknown() {
		fallbackRegions = []string{state.RegionalData.ValueString()}
	}
	if regionData, ok, d := expandRegionDataToAPIWithFallback(ctx, plan.RegionData, fallbackRegions); d.HasError() {
		resp.Diagnostics.Append(d...)
		return nil, ""
	} else if ok {
		req.RegionData = regionData
	} else if !plan.RegionalData.IsNull() && !plan.RegionalData.IsUnknown() {
		v := plan.RegionalData.ValueString()
		req.RegionalData = &v
	}
	if !plan.GroupID.IsNull() && !plan.GroupID.IsUnknown() {
		v := int(plan.GroupID.ValueInt64())
		req.GroupID = &v
	}
	if !plan.CheckSSLErrors.IsNull() && !plan.CheckSSLErrors.IsUnknown() {
		v := plan.CheckSSLErrors.ValueBool()
		req.CheckSSLErrors = &v
	}

	// Config
	expandOrClearConfigOnUpdate(ctx, plan, configOmitted, applicationErrorRetriesOmitted, clearIPVersion, req, resp)

	return req, stateMethod
}

func shouldSendHTTPMethodTypeOnUpdate(monType types.String, effMethod string, httpMethodTypeOmitted bool, hasJSON, hasKV bool) bool {
	if strings.ToUpper(stringOrEmpty(monType)) == MonitorTypeAPI && httpMethodTypeOmitted && !hasJSON && !hasKV {
		return false
	}
	return effMethod != ""
}

func stateHTTPMethodTypeOnUpdate(
	monType types.String,
	method types.String,
	effMethod string,
	httpMethodTypeOmitted bool,
	hasJSON bool,
	hasKV bool,
) string {
	if strings.ToUpper(stringOrEmpty(monType)) == MonitorTypeAPI &&
		httpMethodTypeOmitted &&
		!hasJSON &&
		!hasKV &&
		strings.TrimSpace(stringOrEmpty(method)) == "" {
		return ""
	}
	return effMethod
}

func configAttributeOmitted(config basetypes.ObjectValue, name string) bool {
	if config.IsNull() || config.IsUnknown() {
		return true
	}
	_, ok := config.Attributes()[name]
	return !ok
}

func setTimeoutAndGraceOnUpdate(_ context.Context, plan monitorResourceModel, req *client.UpdateMonitorRequest) {
	zero := 0

	switch strings.ToUpper(plan.Type.ValueString()) {
	case MonitorTypeHEARTBEAT:
		// heartbeat: send grace and omit timeout
		if !plan.GracePeriod.IsNull() && !plan.GracePeriod.IsUnknown() {
			v := int(plan.GracePeriod.ValueInt64())
			req.GracePeriod = &v
		} else {
			req.GracePeriod = nil
		}
		req.Timeout = nil

	case MonitorTypeDNS:
		req.GracePeriod = &zero
		req.Timeout = &zero

	default: // HTTP, KEYWORD, PING, PORT, API, UDP
		if !plan.Timeout.IsNull() && !plan.Timeout.IsUnknown() {
			v := int(plan.Timeout.ValueInt64())
			req.Timeout = &v
		}
		req.GracePeriod = &zero
	}
}

func inferEffectiveMethod(method types.String, monType types.String, hasJSON, hasKV bool) string {
	if !isMethodHTTPLike(monType) {
		return ""
	}
	if !method.IsNull() && !method.IsUnknown() {
		m := strings.ToUpper(strings.TrimSpace(method.ValueString()))
		if m != "" {
			return m
		}
	}
	if hasJSON || hasKV {
		return "POST"
	}
	return "GET"
}

func setBodyOnUpdate(
	ctx context.Context,
	plan monitorResourceModel,
	effMethod string,
	req *client.UpdateMonitorRequest,
	resp *resource.UpdateResponse,
) {
	switch strings.ToUpper(effMethod) {
	case "GET", "HEAD":
		req.PostValueType = ""
		req.PostValueData = ""
	default:
		if !plan.PostValueData.IsUnknown() && !plan.PostValueData.IsNull() {
			b := []byte(plan.PostValueData.ValueString())
			req.PostValueType = PostTypeRawJSON
			req.PostValueData = json.RawMessage(b)
		} else if !plan.PostValueKV.IsUnknown() && !plan.PostValueKV.IsNull() {
			var kv map[string]string
			resp.Diagnostics.Append(plan.PostValueKV.ElementsAs(ctx, &kv, false)...)
			if resp.Diagnostics.HasError() {
				return
			}
			req.PostValueType = PostTypeKeyValue
			req.PostValueData = kv
		}
	}
}

func keywordCaseTypeToPtrFromString(s types.String) *int {
	if s.IsNull() || s.IsUnknown() {
		return nil
	}
	switch s.ValueString() {
	case "CaseSensitive":
		v := 0
		return &v
	case "CaseInsensitive":
		v := 1
		return &v
	default:
		return nil
	}
}

func setSuccessCodesOnUpdate(ctx context.Context, plan monitorResourceModel, req *client.UpdateMonitorRequest, resp *resource.UpdateResponse) {
	if plan.SuccessHTTPResponseCodes.IsNull() || plan.SuccessHTTPResponseCodes.IsUnknown() {
		req.SuccessHTTPResponseCodes = nil
		return
	}
	var codes []string
	resp.Diagnostics.Append(plan.SuccessHTTPResponseCodes.ElementsAs(ctx, &codes, false)...)
	if resp.Diagnostics.HasError() {
		return
	}
	codes = normalizeStringSet(codes)
	if len(codes) == 0 {
		empty := []string{}
		req.SuccessHTTPResponseCodes = &empty
	} else {
		req.SuccessHTTPResponseCodes = &codes
	}
}

func setHeadersOnUpdate(ctx context.Context, plan, state monitorResourceModel, req *client.UpdateMonitorRequest, resp *resource.UpdateResponse) {
	if plan.CustomHTTPHeaders.IsUnknown() {
		return // omit and preserve on server
	}
	if plan.CustomHTTPHeaders.IsNull() {
		if state.CustomHTTPHeaders.IsNull() || state.CustomHTTPHeaders.IsUnknown() {
			return // omitted and previously unmanaged: preserve remote
		}
		empty := map[string]string{}
		req.CustomHTTPHeaders = &empty // clear
		return
	}
	m, d := stringMapFromAttrPreserveEmpty(ctx, plan.CustomHTTPHeaders)
	resp.Diagnostics.Append(d...)
	if resp.Diagnostics.HasError() {
		return
	}
	if !state.CustomHTTPHeaders.IsNull() && !state.CustomHTTPHeaders.IsUnknown() {
		prior, d := stringMapFromAttrPreserveEmpty(ctx, state.CustomHTTPHeaders)
		resp.Diagnostics.Append(d...)
		if resp.Diagnostics.HasError() {
			return
		}
		if equalStringMap(
			normalizeHeadersForUpdateDecision(m),
			normalizeHeadersForUpdateDecision(prior),
		) {
			return // unchanged: omit and preserve remote, including ignore_changes cases
		}
	}
	req.CustomHTTPHeaders = &m
}

func setMaintenanceWindowsOnUpdate(ctx context.Context, plan monitorResourceModel, req *client.UpdateMonitorRequest, resp *resource.UpdateResponse) {
	switch {
	case plan.MaintenanceWindowIDs.IsUnknown():
		req.MaintenanceWindowIDs = nil
	case plan.MaintenanceWindowIDs.IsNull():
		req.MaintenanceWindowIDs = nil
	default:
		var ids []int64
		resp.Diagnostics.Append(plan.MaintenanceWindowIDs.ElementsAs(ctx, &ids, false)...)
		if resp.Diagnostics.HasError() {
			return
		}
		ids = normalizeInt64Set(ids)
		if len(ids) == 0 {
			empty := []int64{}
			req.MaintenanceWindowIDs = &empty
		} else {
			req.MaintenanceWindowIDs = &ids
		}
	}
}

func setTagsOnUpdate(ctx context.Context, plan monitorResourceModel, req *client.UpdateMonitorRequest, resp *resource.UpdateResponse) {
	if plan.Tags.IsUnknown() {
		req.Tags = nil
		return
	}
	if plan.Tags.IsNull() {
		req.Tags = nil // preserve remote
		return
	}
	var tags []string
	resp.Diagnostics.Append(plan.Tags.ElementsAs(ctx, &tags, false)...)
	if resp.Diagnostics.HasError() {
		return
	}
	tags = normalizeTagSet(tags)
	if len(tags) == 0 {
		empty := []string{}
		req.Tags = &empty
	} else {
		req.Tags = &tags
	}
}

func setCustomFieldsOnUpdate(
	ctx context.Context,
	plan monitorResourceModel,
	req *client.UpdateMonitorRequest,
	resp *resource.UpdateResponse,
) {
	switch {
	case plan.CustomFields.IsUnknown():
		return
	case plan.CustomFields.IsNull():
		// Omitted/null means unmanaged: preserve remote custom fields.
		return
	default:
		m, d := stringMapFromAttrPreserveEmpty(ctx, plan.CustomFields)
		resp.Diagnostics.Append(d...)
		if resp.Diagnostics.HasError() {
			return
		}
		req.CustomFields = &m
	}
}

func setAlertContactsOnUpdate(
	ctx context.Context,
	plan monitorResourceModel,
	req *client.UpdateMonitorRequest,
	resp *resource.UpdateResponse,
) {
	switch {
	case plan.AssignedAlertContacts.IsUnknown():
		// Unknown will preserve remote
		return

	case plan.AssignedAlertContacts.IsNull():
		// Null will be omitted and preserver remote
		return

	default:
		var acs []alertContactTF
		resp.Diagnostics.Append(plan.AssignedAlertContacts.ElementsAs(ctx, &acs, false)...)
		if resp.Diagnostics.HasError() {
			return
		}

		if len(acs) == 0 {
			empty := make([]client.AlertContactRequest, 0)
			req.AssignedAlertContacts = &empty
			return
		}

		out := make([]client.AlertContactRequest, 0, len(acs))
		for i, ac := range acs {
			if ac.AlertContactID.IsNull() || ac.AlertContactID.IsUnknown() || ac.AlertContactID.ValueString() == "" {
				resp.Diagnostics.AddAttributeError(
					path.Root("assigned_alert_contacts").AtListIndex(i).AtName("alert_contact_id"),
					"Missing alert_contact_id",
					"Each element must set alert_contact_id.",
				)
				return
			}
			if ac.Threshold.IsNull() || ac.Threshold.IsUnknown() {
				resp.Diagnostics.AddAttributeError(
					path.Root("assigned_alert_contacts").AtListIndex(i).AtName("threshold"),
					"Missing threshold",
					"threshold is required by the API and must be set.",
				)
				return
			}
			if ac.Recurrence.IsNull() || ac.Recurrence.IsUnknown() {
				resp.Diagnostics.AddAttributeError(
					path.Root("assigned_alert_contacts").AtListIndex(i).AtName("recurrence"),
					"Missing recurrence",
					"recurrence is required by the API and must be set.",
				)
				return
			}

			t := ac.Threshold.ValueInt64()
			r := ac.Recurrence.ValueInt64()
			out = append(out, client.AlertContactRequest{
				AlertContactID: ac.AlertContactID.ValueString(),
				Threshold:      &t,
				Recurrence:     &r,
			})
		}

		req.AssignedAlertContacts = &out
	}
}

func applyUpdatedMonitorToState(
	ctx context.Context,
	plan monitorResourceModel,
	prev monitorResourceModel,
	m *client.Monitor,
	effMethod string,
	configSent bool,
	resp *resource.UpdateResponse,
) monitorResourceModel {
	out := plan
	resolveHTTPCredentials(&out, m)
	out.Name = types.StringValue(unescapeHTML(m.Name))
	out.URL = monitorURLForState(plan.Type.ValueString(), plan.URL, m.URL)
	out.Status = prev.Status
	out.ResponseTimeThresholdMode = thresholdModeToState(plan.ResponseTimeThresholdMode, m)
	autoThresholds, autoDiags := autoThresholdsToState(m)
	resp.Diagnostics.Append(autoDiags...)
	out.AutoThresholds = autoThresholds
	if !plan.IsPaused.IsNull() && !plan.IsPaused.IsUnknown() {
		out.IsPaused = types.BoolValue(isMonitorPausedStatus(m.Status))
	} else {
		out.IsPaused = types.BoolNull()
	}

	methodManaged := !plan.HTTPMethodType.IsNull() && !plan.HTTPMethodType.IsUnknown()

	actualMethod := strings.ToUpper(effMethod)
	if m.HTTPMethodType != "" {
		actualMethod = strings.ToUpper(m.HTTPMethodType)
	}
	methodForState := actualMethod
	if methodManaged && effMethod != "" {
		methodForState = strings.ToUpper(effMethod)
	}

	// keyword case type from API
	if strings.ToUpper(plan.Type.ValueString()) != MonitorTypeKEYWORD {
		out.KeywordCaseType = types.StringNull()
	} else if plan.KeywordCaseType.IsNull() || plan.KeywordCaseType.IsUnknown() {
		out.KeywordCaseType = types.StringNull()
	} else {
		if m.KeywordCaseType == 0 {
			out.KeywordCaseType = types.StringValue("CaseSensitive")
		} else {
			out.KeywordCaseType = types.StringValue("CaseInsensitive")
		}
	}

	// method and body are reflected to the state
	if isMethodHTTPLike(plan.Type) {
		if methodForState != "" {
			out.HTTPMethodType = types.StringValue(methodForState)
		} else {
			out.HTTPMethodType = types.StringNull()
		}
	} else {
		out.HTTPMethodType = types.StringNull()
	}

	// port_alert_condition reflected to state only for PORT
	if strings.ToUpper(plan.Type.ValueString()) == MonitorTypePORT {
		if m.PortAlertCondition != nil && *m.PortAlertCondition != "" {
			out.PortAlertCondition = types.StringValue(*m.PortAlertCondition)
		} else {
			out.PortAlertCondition = types.StringValue(PortAlertConditionClosed)
		}
	} else {
		out.PortAlertCondition = types.StringNull()
	}

	// response_time_threshold set only if managed
	if !plan.ResponseTimeThreshold.IsNull() && !plan.ResponseTimeThreshold.IsUnknown() {
		if m.ResponseTimeThreshold > 0 {
			out.ResponseTimeThreshold = types.Int64Value(int64(m.ResponseTimeThreshold))
		} else {
			out.ResponseTimeThreshold = types.Int64Value(plan.ResponseTimeThreshold.ValueInt64())
		}
	} else {
		out.ResponseTimeThreshold = types.Int64Null()
	}

	// region_data set only if managed
	if !plan.RegionData.IsNull() && !plan.RegionData.IsUnknown() {
		includeRegions := regionDataRegionsManaged(ctx, plan.RegionData)
		includeThresholds := regionDataThresholdsManaged(ctx, plan.RegionData)
		autoSelect := regionDataAutoSelectValue(ctx, plan.RegionData)
		regionState, d := flattenRegionDataToStateWithManagedFields(m.RegionalData, includeRegions, includeThresholds, autoSelect)
		resp.Diagnostics.Append(d...)
		if !resp.Diagnostics.HasError() && !regionState.IsNull() && !regionState.IsUnknown() {
			out.RegionData = regionState
		} else {
			out.RegionData = plan.RegionData
		}
		out.RegionalData = types.StringNull()
	} else {
		out.RegionData = types.ObjectNull(regionDataObjectType().AttrTypes)
	}

	// regional_data set only if managed
	if out.RegionData.IsNull() && !plan.RegionalData.IsNull() && !plan.RegionalData.IsUnknown() {
		if m.RegionalData != nil {
			if region, ok := coerceRegion(m.RegionalData); ok {
				out.RegionalData = types.StringValue(region)
			} else {
				out.RegionalData = types.StringNull()
			}
		} else {
			out.RegionalData = types.StringNull()
		}
	} else {
		out.RegionalData = types.StringNull()
	}

	// group_id set only if managed
	if !plan.GroupID.IsNull() && !plan.GroupID.IsUnknown() {
		out.GroupID = types.Int64Value(m.GroupID)
	} else {
		out.GroupID = types.Int64Null()
	}

	// tags
	if plan.Tags.IsNull() || plan.Tags.IsUnknown() {
		out.Tags = types.SetNull(types.StringType)
	} else {
		out.Tags = tagsSetFromAPI(ctx, m.Tags)
	}

	// headers. Keep user’s shape
	if plan.CustomHTTPHeaders.IsNull() || plan.CustomHTTPHeaders.IsUnknown() {
		out.CustomHTTPHeaders = types.MapNull(types.StringType)
	} else {
		out.CustomHTTPHeaders = plan.CustomHTTPHeaders
	}
	customFields, d := customFieldsState(ctx, plan.CustomFields, m.CustomFields, false)
	resp.Diagnostics.Append(d...)
	if !resp.Diagnostics.HasError() {
		out.CustomFields = customFields
	}

	// Maintenance windows
	{
		var apiIDs []int64
		for _, mw := range m.MaintenanceWindows {
			if !mw.AutoAddMonitors {
				apiIDs = append(apiIDs, mw.ID)
			}
		}
		v, d := mwSetFromAPIRespectingShape(ctx, apiIDs, plan.MaintenanceWindowIDs, false)
		resp.Diagnostics.Append(d...)
		out.MaintenanceWindowIDs = v
	}

	// Alert Contacts and validation of missing or uncleared cases
	var wantIDs, gotIDs []string
	if !plan.AssignedAlertContacts.IsNull() && !plan.AssignedAlertContacts.IsUnknown() {
		var d diag.Diagnostics
		wantIDs, d = planAlertIDs(ctx, plan.AssignedAlertContacts)
		resp.Diagnostics.Append(d...)
		gotIDs = alertIDsFromAPI(m.AssignedAlertContacts)

		// If user requested clear and API still has contacts
		if len(wantIDs) == 0 && len(gotIDs) > 0 {
			resp.Diagnostics.AddAttributeError(
				path.Root("assigned_alert_contacts"),
				"Alert contacts were not cleared",
				fmt.Sprintf("Requested to clear all alert contacts, but the API returned: %v", gotIDs),
			)
			return out
		}

		// If user requested specific IDs and some are missing
		if miss := missingAlertIDs(wantIDs, gotIDs); len(miss) > 0 {
			resp.Diagnostics.AddAttributeError(
				path.Root("assigned_alert_contacts"),
				"Some alert contacts were not applied",
				fmt.Sprintf("Requested IDs: %v\nApplied IDs: %v\nMissing IDs: %v\nHint: a missing contact is often not in your team or you lack access.",
					wantIDs, gotIDs, miss),
			)
			return out
		}
	}

	acSet, d := alertContactsFromAPI(ctx, m.AssignedAlertContacts)
	resp.Diagnostics.Append(d...)
	if plan.AssignedAlertContacts.IsNull() || plan.AssignedAlertContacts.IsUnknown() {
		out.AssignedAlertContacts = types.SetNull(alertContactObjectType())
	} else {
		if len(wantIDs) == 0 {
			empty := types.SetValueMust(alertContactObjectType(), []attr.Value{})
			out.AssignedAlertContacts = empty
		} else {
			out.AssignedAlertContacts = acSet
		}
	}

	// timeout and grace per monitor type
	switch strings.ToUpper(plan.Type.ValueString()) {
	case MonitorTypeHEARTBEAT:
		out.Timeout = types.Int64Null()
		out.GracePeriod = types.Int64Value(int64(m.GracePeriod))
	case MonitorTypeDNS:
		if !plan.Timeout.IsNull() && !plan.Timeout.IsUnknown() {
			out.Timeout = types.Int64Value(plan.Timeout.ValueInt64())
		} else {
			out.Timeout = types.Int64Null()
		}
		if !plan.GracePeriod.IsNull() && !plan.GracePeriod.IsUnknown() {
			out.GracePeriod = types.Int64Value(plan.GracePeriod.ValueInt64())
		} else {
			out.GracePeriod = types.Int64Null()
		}
	default: // HTTP, KEYWORD, PING, PORT, API, UDP
		out.GracePeriod = types.Int64Null()
		if m.Timeout > 0 {
			out.Timeout = types.Int64Value(int64(m.Timeout))
		} else if !prev.Timeout.IsNull() && !prev.Timeout.IsUnknown() {
			out.Timeout = prev.Timeout
		} else {
			out.Timeout = types.Int64Value(30)
		}
	}

	// body in state
	switch strings.ToUpper(methodForState) {
	case "GET", "HEAD":
		out.PostValueType = types.StringNull()
		out.PostValueData = jsontypes.NewNormalizedNull()
		out.PostValueKV = types.MapNull(types.StringType)
	default:
		switch {
		case !plan.PostValueData.IsNull():
			out.PostValueType = types.StringValue(PostTypeRawJSON)
			out.PostValueData = plan.PostValueData
			out.PostValueKV = types.MapNull(types.StringType)
		case !plan.PostValueKV.IsNull():
			out.PostValueType = types.StringValue(PostTypeKeyValue)
			out.PostValueData = jsontypes.NewNormalizedNull()
			out.PostValueKV = plan.PostValueKV
		default:
			out.PostValueType = types.StringNull()
			out.PostValueData = jsontypes.NewNormalizedNull()
			out.PostValueKV = types.MapNull(types.StringType)
		}
	}

	// Config in state
	haveBlockConfig := !plan.Config.IsNull() && !plan.Config.IsUnknown()
	switch {
	case haveBlockConfig:
		cfgState, d := flattenConfigToState(ctx, haveBlockConfig, plan.Config, m.Config)
		resp.Diagnostics.Append(d...)
		if !resp.Diagnostics.HasError() {
			out.Config = cfgState
		}
	case !configSent && strings.ToUpper(plan.Type.ValueString()) != MonitorTypeDNS:
		out.Config = types.ObjectNull(configObjectType().AttrTypes)
	default:
		out.Config = types.ObjectNull(configObjectType().AttrTypes)
	}

	// success_http_response_codes
	switch {
	case plan.SuccessHTTPResponseCodes.IsNull() || plan.SuccessHTTPResponseCodes.IsUnknown():
		out.SuccessHTTPResponseCodes = types.SetNull(types.StringType)
	default:
		var codes []string
		resp.Diagnostics.Append(plan.SuccessHTTPResponseCodes.ElementsAs(ctx, &codes, false)...)
		if resp.Diagnostics.HasError() {
			return out
		}
		if len(codes) == 0 {
			empty, _ := types.SetValue(types.StringType, []attr.Value{})
			out.SuccessHTTPResponseCodes = empty
		} else {
			var vals []attr.Value
			if m.SuccessHTTPResponseCodes != nil {
				for _, c := range normalizeStringSet(m.SuccessHTTPResponseCodes) {
					vals = append(vals, types.StringValue(c))
				}
			}
			out.SuccessHTTPResponseCodes = types.SetValueMust(types.StringType, vals)
		}
	}

	return out
}

func expandOrClearConfigOnUpdate(
	ctx context.Context,
	plan monitorResourceModel,
	configOmitted bool,
	applicationErrorRetriesOmitted bool,
	clearIPVersion bool,
	req *client.UpdateMonitorRequest,
	resp *resource.UpdateResponse,
) {
	switch {
	case configOmitted:
		// User omitted the block - preserve remote
		return
	case plan.Config.IsUnknown():
		// Unknown - preserve remote
		return
	case plan.Config.IsNull():
		// Explicit null - preserve remote
		return
	default:
		configForAPI := plan.Config
		if applicationErrorRetriesOmitted {
			var diags diag.Diagnostics
			configForAPI, diags = configWithApplicationErrorRetriesUnknown(plan.Config)
			resp.Diagnostics.Append(diags...)
			if resp.Diagnostics.HasError() {
				return
			}
		}

		out, touched, diags := expandConfigToAPI(ctx, configForAPI)
		resp.Diagnostics.Append(diags...)
		if resp.Diagnostics.HasError() {
			return
		}
		// Send only if user actually set something or explicitly set empty sets to clear.
		if touched {
			out.ClearIPVersion = clearIPVersion
			req.Config = out
			return
		}
		if clearIPVersion {
			req.Config = &client.MonitorConfig{ClearIPVersion: true}
		}
	}
}

func configWithApplicationErrorRetriesUnknown(cfg types.Object) (types.Object, diag.Diagnostics) {
	var diags diag.Diagnostics
	if cfg.IsNull() || cfg.IsUnknown() {
		return cfg, diags
	}

	want := configObjectType().AttrTypes
	attrs := cfg.Attributes()
	normalized := make(map[string]attr.Value, len(want))
	for name, attrType := range want {
		if name == "application_error_retries" {
			normalized[name] = types.Int64Unknown()
			continue
		}
		if existing, ok := attrs[name]; ok {
			normalized[name] = existing
		} else {
			normalized[name] = nullValueForType(attrType)
		}
	}

	out, d := types.ObjectValue(want, normalized)
	diags.Append(d...)
	return out, diags
}

func shouldClearIPVersionOnUpdate(
	ctx context.Context,
	config types.Object,
	plan types.Object,
) (bool, diag.Diagnostics) {
	configured, diags := ipVersionExplicitlyEmpty(ctx, config)
	if diags.HasError() || !configured {
		return false, diags
	}
	return ipVersionExplicitlyEmpty(ctx, plan)
}

func ipVersionExplicitlyEmpty(ctx context.Context, config types.Object) (bool, diag.Diagnostics) {
	var diags diag.Diagnostics

	if config.IsNull() || config.IsUnknown() {
		return false, diags
	}

	var cfg configTF
	diags.Append(config.As(ctx, &cfg, basetypes.ObjectAsOptions{UnhandledNullAsEmpty: true})...)
	if diags.HasError() || cfg.IPVersion.IsNull() || cfg.IPVersion.IsUnknown() {
		return false, diags
	}
	_, keep := normalizeIPVersionForAPI(cfg.IPVersion.ValueString())
	return !keep, diags
}
