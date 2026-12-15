package monitor

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework-jsontypes/jsontypes"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/uptimerobot/terraform-provider-uptimerobot/internal/client"
)

func (r *monitorResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state monitorResourceModel
	diags := req.State.Get(ctx, &state)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	id, err := strconv.ParseInt(state.ID.ValueString(), 10, 64)
	if err != nil {
		resp.Diagnostics.AddError(
			"Error parsing monitor ID",
			"Could not parse monitor ID, unexpected error: "+err.Error(),
		)
		return
	}

	monitor, err := r.getManagedMonitor(ctx, id, state.Type.ValueString())
	if client.IsNotFound(err) {
		// Indicates that there is no resource on the server. Remove from state so TF can recreate.
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		resp.Diagnostics.AddError(
			"Error reading monitor",
			"Could not read monitor ID "+state.ID.ValueString()+": "+err.Error(),
		)
		return
	}

	isImport := readIsImport(state)
	monitor, err = r.stabilizeMonitorReadSnapshot(ctx, id, state, monitor, isImport)
	if err != nil {
		resp.Diagnostics.AddError("Unexpected monitor returned during refresh", err.Error())
		return
	}

	state.Type = types.StringValue(monitor.Type)
	state.Interval = types.Int64Value(int64(monitor.Interval))

	readApplyTypeTiming(&state, monitor)
	readApplyOptionalDefaults(&state, monitor, isImport)
	readApplyHTTPBody(&state)
	readApplyKeywordAndPort(&state, monitor, isImport)
	readApplyIdentity(&state, monitor)
	readApplyPausedState(&state, monitor, isImport)
	readApplyRegionalData(ctx, resp, &state, monitor, isImport)
	resp.Diagnostics.Append(readApplyThresholdMode(&state, monitor)...)
	readApplyTagsHeadersAC(ctx, resp, &state, monitor, isImport)
	readApplyCustomFields(ctx, resp, &state, monitor, isImport)
	readApplySuccessCodes(ctx, resp, &state, monitor)
	readApplyBooleans(&state, monitor, isImport)
	readApplyMWIDs(ctx, resp, &state, monitor, isImport)
	readApplyConfig(ctx, resp, &state, monitor, isImport)

	diags = resp.State.Set(ctx, &state)
	resp.Diagnostics.Append(diags...)
}

// Helpers

func readIsImport(s monitorResourceModel) bool {
	return s.Name.IsNull() && s.URL.IsNull() && s.Type.IsNull() && s.Interval.IsNull()
}

func readApplyTypeTiming(state *monitorResourceModel, m *client.Monitor) {
	t := strings.ToUpper(state.Type.ValueString())
	switch t {
	case MonitorTypeHEARTBEAT:
		state.Timeout = types.Int64Null()
		state.GracePeriod = types.Int64Value(int64(m.GracePeriod))
	case MonitorTypeDNS:
		if state.Timeout.IsNull() || state.Timeout.IsUnknown() {
			state.Timeout = types.Int64Null()
		}
		if state.GracePeriod.IsNull() || state.GracePeriod.IsUnknown() {
			state.GracePeriod = types.Int64Null()
		}
	default:
		state.GracePeriod = types.Int64Null()
		state.Timeout = types.Int64Value(int64(m.Timeout))
	}
}

func readApplyOptionalDefaults(state *monitorResourceModel, m *client.Monitor, isImport bool) {
	if isImport || !state.FollowRedirections.IsNull() {
		state.FollowRedirections = types.BoolValue(m.FollowRedirections)
	}
	if isImport || !state.AuthType.IsNull() {
		if m.AuthType != "" {
			state.AuthType = types.StringValue(m.AuthType)
		} else {
			state.AuthType = types.StringNull()
		}
	}
	state.HTTPUsername = httpUsernameForState(state.HTTPUsername, m.HTTPUsername)

	if isImport || state.HTTPMethodType.IsNull() || state.HTTPMethodType.IsUnknown() {
		if m.HTTPMethodType != "" {
			state.HTTPMethodType = types.StringValue(strings.ToUpper(m.HTTPMethodType))
		} else {
			state.HTTPMethodType = types.StringNull()
		}
	}

	// Response time threshold. Set only when it is managed or imported
	if isImport {
		if m.ResponseTimeThreshold > 0 {
			state.ResponseTimeThreshold = types.Int64Value(int64(m.ResponseTimeThreshold))
		} else {
			state.ResponseTimeThreshold = types.Int64Null()
		}
		state.GroupID = types.Int64Value(m.GroupID)
	} else if state.ResponseTimeThreshold.IsNull() || state.ResponseTimeThreshold.IsUnknown() {
		if m.ResponseTimeThreshold > 0 {
			state.ResponseTimeThreshold = types.Int64Value(int64(m.ResponseTimeThreshold))
		} else {
			state.ResponseTimeThreshold = types.Int64Null()
		}
	}

	if !isImport {
		if !state.GroupID.IsNull() && !state.GroupID.IsUnknown() {
			state.GroupID = types.Int64Value(m.GroupID)
		}
	}
}

func readApplyHTTPBody(state *monitorResourceModel) {
	if state.PostValueData.IsUnknown() {
		state.PostValueData = jsontypes.NewNormalizedNull()
	}
	if state.PostValueKV.IsUnknown() {
		state.PostValueKV = types.MapNull(types.StringType)
	}

	meth := strings.ToUpper(stringOrEmpty(state.HTTPMethodType))
	if meth == "GET" || meth == "HEAD" {
		state.PostValueType = types.StringNull()
		state.PostValueData = jsontypes.NewNormalizedNull()
		state.PostValueKV = types.MapNull(types.StringType)
		return
	}
	// Non-GET/HEAD: write-only body. Set type only if empty in state
	if state.PostValueType.IsNull() || state.PostValueType.IsUnknown() {
		if !state.PostValueData.IsNull() {
			state.PostValueType = types.StringValue(PostTypeRawJSON)
		} else if !state.PostValueKV.IsNull() {
			state.PostValueType = types.StringValue(PostTypeKeyValue)
		} else {
			state.PostValueType = types.StringNull()
		}
	}
}

func readApplyKeywordAndPort(state *monitorResourceModel, m *client.Monitor, isImport bool) {
	// port
	if m.Port != nil {
		state.Port = types.Int64Value(int64(*m.Port))
	} else {
		state.Port = types.Int64Null()
	}

	t := strings.ToUpper(state.Type.ValueString())

	if t == MonitorTypePORT {
		if m.PortAlertCondition != nil && *m.PortAlertCondition != "" {
			state.PortAlertCondition = types.StringValue(*m.PortAlertCondition)
		} else {
			state.PortAlertCondition = types.StringValue(PortAlertConditionClosed)
		}
	} else {
		state.PortAlertCondition = types.StringNull()
	}

	if t != MonitorTypeKEYWORD {
		state.KeywordValue = types.StringNull()
		state.KeywordType = types.StringNull()
		state.KeywordCaseType = types.StringNull()
		return
	}

	// keyword value/type
	if m.KeywordValue != "" {
		state.KeywordValue = types.StringValue(m.KeywordValue)
	} else {
		state.KeywordValue = types.StringNull()
	}
	if m.KeywordType != nil {
		state.KeywordType = types.StringValue(*m.KeywordType)
	} else {
		state.KeywordType = types.StringNull()
	}

	// keyword_case_type — should be kept as user set.
	// API value should only be reflected on import or when attr is absent
	managedKeyword := !state.KeywordCaseType.IsNull() && !state.KeywordCaseType.IsUnknown()

	switch {
	case isImport:
		switch m.KeywordCaseType {
		case 0:
			state.KeywordCaseType = types.StringValue("CaseSensitive")
		case 1:
			state.KeywordCaseType = types.StringValue("CaseInsensitive")
		default:
			state.KeywordCaseType = types.StringNull()
		}
	case managedKeyword:
		// keep state as-is to avoid situations when API normalizes back to default
	default:
		state.KeywordCaseType = types.StringNull()
	}
}

func readApplyIdentity(state *monitorResourceModel, m *client.Monitor) {
	state.Name = types.StringValue(unescapeHTML(m.Name))
	state.URL = monitorURLForState(state.Type.ValueString(), state.URL, m.URL)
	state.ID = types.StringValue(strconv.FormatInt(m.ID, 10))
	state.Status = types.StringValue(m.Status)
}

func readApplyPausedState(state *monitorResourceModel, m *client.Monitor, isImport bool) {
	if isImport {
		// Keep is_paused unmanaged on import to avoid immediate drift
		// (false -> null) when configuration omits it.
		state.IsPaused = types.BoolNull()
		return
	}
	if state.IsPaused.IsNull() || state.IsPaused.IsUnknown() {
		state.IsPaused = types.BoolNull()
		return
	}
	state.IsPaused = types.BoolValue(isMonitorPausedStatus(m.Status))
}

func readApplyRegionalData(ctx context.Context, resp *resource.ReadResponse, state *monitorResourceModel, m *client.Monitor, isImport bool) {
	if isImport {
		if apiRegionData, ok := normalizeRegionDataFromAPI(m.RegionalData); ok {
			// Auto derives these thresholds, so a config that sets none would show a diff against them.
			includeThresholds := len(apiRegionData.Thresholds) > 0 && m.ResponseTimeThresholdMode != responseTimeThresholdModeAuto
			includeAutoSelect := apiRegionData.AutoSelect != nil && *apiRegionData.AutoSelect
			includeRegions := !includeAutoSelect || includeThresholds
			// The API reports every monitor created without region settings as
			// auto-selected on the default carrier region (REGION=["na"],
			// MANUAL_SELECTED=false). That shape is the server default, manual or
			// not, so it imports as unmanaged; anything else is region_data.
			defaultRegionOnly := len(apiRegionData.Regions) == 1 && isDefaultRegion(apiRegionData.Regions[0])
			useRegionData := includeThresholds || !defaultRegionOnly
			if useRegionData {
				regionState, d := regionDataObjectValue(apiRegionData, includeRegions, includeThresholds, includeAutoSelect)
				resp.Diagnostics.Append(d...)
				if !resp.Diagnostics.HasError() {
					state.RegionData = regionState
					state.RegionalData = types.StringNull()
				}
				return
			}
		}
		state.RegionalData = types.StringNull()
		state.RegionData = types.ObjectNull(regionDataObjectType().AttrTypes)
		return
	}
	if !state.RegionData.IsNull() && !state.RegionData.IsUnknown() {
		includeRegions := regionDataRegionsManaged(ctx, state.RegionData)
		includeThresholds := regionDataThresholdsManaged(ctx, state.RegionData)
		autoSelect := regionDataAutoSelectValue(ctx, state.RegionData)
		regionState, d := flattenRegionDataToStateWithManagedFields(m.RegionalData, includeRegions, includeThresholds, autoSelect)
		resp.Diagnostics.Append(d...)
		if !resp.Diagnostics.HasError() && !regionState.IsNull() && !regionState.IsUnknown() {
			state.RegionData = regionState
		}
		state.RegionalData = types.StringNull()
		return
	}
	state.RegionData = types.ObjectNull(regionDataObjectType().AttrTypes)

	if state.RegionalData.IsNull() || state.RegionalData.IsUnknown() {
		// user did not manage this field and it should be kept as null
		return
	}
	if m.RegionalData != nil {
		if region, ok := coerceRegion(m.RegionalData); ok && !isDefaultRegion(region) {
			state.RegionalData = types.StringValue(region)
		}
		// if API returns default or empty values user intent will be kept
	}
}

func isDefaultRegion(region string) bool {
	return strings.EqualFold(strings.TrimSpace(region), "na") || strings.TrimSpace(region) == ""
}

func readApplyTagsHeadersAC(ctx context.Context, resp *resource.ReadResponse, state *monitorResourceModel, m *client.Monitor, isImport bool) {
	state.Tags = tagsReadSet(state.Tags, m.Tags, isImport)

	if isImport {
		if headers := headersFromAPIForState(m.CustomHTTPHeaders); len(headers) > 0 {
			v, d := attrFromMap(ctx, headers)
			resp.Diagnostics.Append(d...)
			state.CustomHTTPHeaders = v
		} else {
			state.CustomHTTPHeaders = types.MapNull(types.StringType)
		}
	} else if state.CustomHTTPHeaders.IsNull() || state.CustomHTTPHeaders.IsUnknown() {
		// Keeping cleared and unmanaged headers as null on normal reads.
		// This avoids stale API replicas repopulating headers right after clear.
		state.CustomHTTPHeaders = types.MapNull(types.StringType)
	}

	acSet, d := alertContactsFromAPI(ctx, m.AssignedAlertContacts)
	resp.Diagnostics.Append(d...)
	if isImport {
		if len(m.AssignedAlertContacts) == 0 {
			state.AssignedAlertContacts = types.SetNull(alertContactObjectType())
		} else {
			// On import, populate real alert contacts from the API so they appear in state.
			state.AssignedAlertContacts = acSet
		}
	} else if state.AssignedAlertContacts.IsNull() {
		state.AssignedAlertContacts = types.SetNull(alertContactObjectType())
	} else {
		state.AssignedAlertContacts = acSet
	}
}

func readApplyCustomFields(ctx context.Context, resp *resource.ReadResponse, state *monitorResourceModel, m *client.Monitor, isImport bool) {
	customFields, d := customFieldsState(ctx, state.CustomFields, m.CustomFields, isImport)
	resp.Diagnostics.Append(d...)
	if !resp.Diagnostics.HasError() {
		state.CustomFields = customFields
	}
}

func (r *monitorResource) stabilizeMonitorReadSnapshot(
	ctx context.Context,
	id int64,
	state monitorResourceModel,
	monitor *client.Monitor,
	isImport bool,
) (*client.Monitor, error) {
	if isImport || monitor == nil {
		return monitor, nil
	}

	var expectedPaused *bool
	if !state.IsPaused.IsNull() && !state.IsPaused.IsUnknown() {
		v := state.IsPaused.ValueBool()
		expectedPaused = &v
	}
	if expectedPaused != nil && isMonitorPausedStatus(monitor.Status) != *expectedPaused {
		settled, err := r.waitMonitorPauseState(ctx, id, state.Type.ValueString(), *expectedPaused, 60*time.Second)
		if errors.Is(err, errMonitorIdentity) {
			return nil, err
		}
		if err == nil && settled != nil {
			monitor = settled
		} else if settled != nil && isMonitorPausedStatus(settled.Status) == *expectedPaused {
			monitor = settled
		}
	}

	want := monitorReadStabilizationWant(ctx, state)
	if !hasMonitorReadStabilizationAssertions(want) {
		return monitor, nil
	}

	got := buildComparableFromAPI(monitor)
	if equalComparable(want, got) {
		return monitor, nil
	}

	want.Type = state.Type.ValueStringPointer()
	settled, err := r.waitMonitorSettled(ctx, id, want, 60*time.Second)
	if errors.Is(err, errMonitorIdentity) {
		return nil, err
	}
	if settled != nil {
		return settled, nil
	}
	return monitor, nil
}

func monitorReadStabilizationWant(ctx context.Context, state monitorResourceModel) monComparable {
	want := monComparable{skipMWIDsCompare: true}
	if isMethodHTTPLike(state.Type) && !state.HTTPUsername.IsNull() && !state.HTTPUsername.IsUnknown() {
		username := state.HTTPUsername.ValueString()
		want.HTTPUsername = &username
	}
	if isMethodHTTPLike(state.Type) && !state.AuthType.IsNull() && !state.AuthType.IsUnknown() {
		authType := state.AuthType.ValueString()
		want.HTTPAuthType = &authType
	}

	if !state.Name.IsNull() && !state.Name.IsUnknown() {
		v := unescapeHTML(state.Name.ValueString())
		want.Name = &v
	}
	if !state.URL.IsNull() && !state.URL.IsUnknown() {
		v := unescapeHTML(state.URL.ValueString())
		want.URL = &v
	}

	monitorType := strings.ToUpper(strings.TrimSpace(state.Type.ValueString()))
	switch monitorType {
	case MonitorTypeHEARTBEAT:
		if !state.GracePeriod.IsNull() && !state.GracePeriod.IsUnknown() {
			v := int(state.GracePeriod.ValueInt64())
			want.GracePeriod = &v
		}
	case MonitorTypeDNS:
		// The API ignores timeout and grace_period for DNS monitors.
	default:
		if !state.Timeout.IsNull() && !state.Timeout.IsUnknown() {
			v := int(state.Timeout.ValueInt64())
			want.Timeout = &v
		}
	}

	if monitorType == MonitorTypePORT && !state.PortAlertCondition.IsNull() && !state.PortAlertCondition.IsUnknown() {
		v := strings.ToUpper(strings.TrimSpace(state.PortAlertCondition.ValueString()))
		want.PortAlertCondition = &v
	}

	if !state.MaintenanceWindowIDs.IsNull() && !state.MaintenanceWindowIDs.IsUnknown() {
		var ids []int64
		if diags := state.MaintenanceWindowIDs.ElementsAs(ctx, &ids, false); !diags.HasError() {
			want.MaintenanceWindowIDs = normalizeInt64Set(ids)
			want.skipMWIDsCompare = false
		}
	}

	if !state.Config.IsNull() && !state.Config.IsUnknown() {
		if ipVersion, ok := state.Config.Attributes()["ip_version"].(types.String); ok &&
			!ipVersion.IsNull() && !ipVersion.IsUnknown() && strings.TrimSpace(ipVersion.ValueString()) == "" {
			want.ExpectIPVersionUnset = true
		}
		if cfg, touched, diags := expandConfigToAPI(ctx, state.Config); touched && !diags.HasError() && cfg != nil {
			if cfg.DNSRecords != nil {
				want.DNSRecords = normalizeDNSRecords(cfg.DNSRecords)
			}
			if cfg.SSLExpirationPeriodDays != nil {
				days := *cfg.SSLExpirationPeriodDays
				if len(days) == 0 {
					want.SSLExpirationPeriodDays = []int64{}
				} else {
					want.SSLExpirationPeriodDays = normalizeInt64Set(days)
				}
			}
			if cfg.APIAssertions != nil {
				want.APIAssertions = normalizeAPIAssertions(cfg.APIAssertions)
			}
			if cfg.IPVersion != nil {
				if normalized, keep := normalizeIPVersionForAPI(*cfg.IPVersion); keep {
					want.IPVersion = &normalized
				}
			}
			applyApplicationErrorRetriesExpectation(&want, cfg.ApplicationErrorRetries)
		}
	}

	if !state.FollowRedirections.IsNull() && !state.FollowRedirections.IsUnknown() {
		v := state.FollowRedirections.ValueBool()
		want.FollowRedirections = &v
	}
	if !state.SSLExpirationReminder.IsNull() && !state.SSLExpirationReminder.IsUnknown() {
		v := state.SSLExpirationReminder.ValueBool()
		want.SSLExpirationReminder = &v
	}
	if !state.DomainExpirationReminder.IsNull() && !state.DomainExpirationReminder.IsUnknown() {
		v := state.DomainExpirationReminder.ValueBool()
		want.DomainExpirationReminder = &v
	}
	if !state.CheckSSLErrors.IsNull() && !state.CheckSSLErrors.IsUnknown() {
		v := state.CheckSSLErrors.ValueBool()
		want.CheckSSLErrors = &v
	}

	if !state.AssignedAlertContacts.IsNull() && !state.AssignedAlertContacts.IsUnknown() {
		if contacts, diags := planAlertContactsComparable(ctx, state.AssignedAlertContacts); !diags.HasError() {
			want.AssignedAlertContacts = contacts
		}
	}
	if !state.CustomFields.IsNull() && !state.CustomFields.IsUnknown() {
		if fields, diags := stringMapFromAttrPreserveEmpty(ctx, state.CustomFields); !diags.HasError() {
			want.CustomFields = normalizeCustomFieldsForCompare(fields)
		}
	}

	if !state.RegionData.IsNull() && !state.RegionData.IsUnknown() {
		if regionData, ok, diags := regionDataFromTF(ctx, state.RegionData); ok && !diags.HasError() {
			want.RegionData = regionData
		}
	} else if !state.RegionalData.IsNull() && !state.RegionalData.IsUnknown() {
		region := strings.ToLower(strings.TrimSpace(state.RegionalData.ValueString()))
		want.RegionalData = &region
	}

	return want
}

func hasMonitorReadStabilizationAssertions(want monComparable) bool {
	if want.Name != nil ||
		want.HTTPUsername != nil ||
		want.HTTPAuthType != nil ||
		want.URL != nil ||
		want.Timeout != nil ||
		want.GracePeriod != nil ||
		want.FollowRedirections != nil ||
		want.SSLExpirationReminder != nil ||
		want.DomainExpirationReminder != nil ||
		want.CheckSSLErrors != nil ||
		want.PortAlertCondition != nil ||
		want.AssignedAlertContacts != nil ||
		want.RegionData != nil ||
		want.RegionalData != nil ||
		want.CustomFields != nil ||
		want.DNSRecords != nil ||
		want.SSLExpirationPeriodDays != nil ||
		want.IPVersion != nil ||
		want.ExpectIPVersionUnset ||
		want.ApplicationErrorRetries != nil ||
		want.ExpectApplicationErrorRetriesUnset ||
		want.APIAssertions != nil {
		return true
	}

	return !want.skipMWIDsCompare
}

func readApplySuccessCodes(ctx context.Context, _ *resource.ReadResponse, state *monitorResourceModel, m *client.Monitor) {
	if !state.SuccessHTTPResponseCodes.IsNull() && !state.SuccessHTTPResponseCodes.IsUnknown() {
		var prior []string
		_ = state.SuccessHTTPResponseCodes.ElementsAs(ctx, &prior, false)
		if len(prior) == 0 {
			empty, _ := types.SetValue(types.StringType, []attr.Value{})
			state.SuccessHTTPResponseCodes = empty
			return
		}

		var vals []attr.Value
		apiCodes := normalizeStringSet(m.SuccessHTTPResponseCodes)
		if len(apiCodes) == len(prior) {
			for _, c := range apiCodes {
				vals = append(vals, types.StringValue(c))
			}
		} else {
			// Preserve prior managed values if API normalized to a different or default set
			for _, c := range normalizeStringSet(prior) {
				vals = append(vals, types.StringValue(c))
			}
		}
		state.SuccessHTTPResponseCodes = types.SetValueMust(types.StringType, vals)
	}
}

func readApplyBooleans(state *monitorResourceModel, m *client.Monitor, isImport bool) {
	if isImport || !state.SSLExpirationReminder.IsNull() {
		state.SSLExpirationReminder = types.BoolValue(m.SSLExpirationReminder)
	}
	if isImport || !state.DomainExpirationReminder.IsNull() {
		state.DomainExpirationReminder = types.BoolValue(m.DomainExpirationReminder)
	}
	if isImport || !state.CheckSSLErrors.IsNull() {
		state.CheckSSLErrors = types.BoolValue(m.CheckSSLErrors)
	}
}

func readApplyMWIDs(ctx context.Context, resp *resource.ReadResponse, state *monitorResourceModel, m *client.Monitor, isImport bool) {
	var apiIDs []int64
	for _, mw := range m.MaintenanceWindows {
		if !mw.AutoAddMonitors {
			apiIDs = append(apiIDs, mw.ID)
		}
	}
	v, d := mwSetFromAPIRespectingShape(ctx, apiIDs, state.MaintenanceWindowIDs, isImport)
	resp.Diagnostics.Append(d...)
	state.MaintenanceWindowIDs = v
}

func readApplyConfig(ctx context.Context, resp *resource.ReadResponse, state *monitorResourceModel, m *client.Monitor, isImport bool) {
	if isImport {
		if m.Config != nil {
			// Import is base entirely on API, with an empty prior object
			cfgState, d := flattenConfigToState(ctx, true /* hadBlock */, types.ObjectNull(configObjectType().AttrTypes), m.Config)
			resp.Diagnostics.Append(d...)
			if !resp.Diagnostics.HasError() {
				state.Config = cfgState
			}
		} else {
			state.Config = types.ObjectNull(configObjectType().AttrTypes)
		}
		return
	}

	haveBlockConfig := !state.Config.IsNull() && !state.Config.IsUnknown()
	switch {
	case haveBlockConfig:
		cfgState, d := flattenConfigToState(ctx, haveBlockConfig, state.Config, m.Config)
		resp.Diagnostics.Append(d...)
		if !resp.Diagnostics.HasError() {
			state.Config = cfgState
		}
	}
}
