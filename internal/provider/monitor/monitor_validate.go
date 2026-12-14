package monitor

import (
	"context"
	"fmt"
	"maps"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/resourcevalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"
)

const heartbeatMonitorIntervalMax int64 = 31 * 24 * 60 * 60

func warnMonitorURL(monitorType string, value types.String, diagnostics *diag.Diagnostics) {
	if value.IsNull() || value.IsUnknown() {
		return
	}
	raw := strings.TrimSpace(value.ValueString())
	if usesHostTarget(monitorType) {
		if target, _ := monitorHostTarget(raw); target != raw {
			diagnostics.AddAttributeWarning(
				path.Root("url"),
				"Only the monitor host is checked",
				"PING, PORT and UDP monitors ignore the scheme, path, query and fragment. "+
					"Use a bare hostname or IP address in url and set port separately for PORT and UDP. "+
					"The provider preserves your configured URL in state.",
			)
		}
		return
	}
	normalized := normalizeMonitorURLCase(raw)
	if normalized == raw {
		return
	}
	parts := monitorURLParts.FindStringSubmatch(normalized)
	storedForm := ""
	// Keep the comparison split identical to the API, but do not display a
	// malformed bracketed host that has swallowed path, query, or userinfo text.
	if _, err := url.Parse(raw); err == nil && !strings.ContainsAny(parts[3], "/?#\\@") {
		storedForm = " (" + parts[1] + parts[3] + ")"
	}
	diagnostics.AddAttributeWarning(
		path.Root("url"),
		"URL scheme and host are stored in lowercase",
		fmt.Sprintf("UptimeRobot stores the URL scheme and ASCII host characters in lowercase%s. "+
			"The provider treats this as equivalent and preserves your configured spelling in state. "+
			"Use lowercase scheme and ASCII host characters in the configuration to avoid this warning.", storedForm),
	)
}

func (r *monitorResource) ConfigValidators(ctx context.Context) []resource.ConfigValidator {
	return []resource.ConfigValidator{
		resourcevalidator.Conflicting(
			path.MatchRoot("timeout"),
			path.MatchRoot("grace_period"),
		),
		resourcevalidator.Conflicting(
			path.MatchRoot("post_value_data"),
			path.MatchRoot("post_value_kv"),
		),
		resourcevalidator.Conflicting(
			path.MatchRoot("regional_data"),
			path.MatchRoot("region_data"),
		),
	}
}

func (r *monitorResource) ValidateConfig(
	ctx context.Context,
	req resource.ValidateConfigRequest,
	resp *resource.ValidateConfigResponse,
) {
	var data monitorResourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}

	validateNoHTMLEntities(path.Root("name"), data.Name, resp)
	validateNoHTMLEntities(path.Root("url"), data.URL, resp)
	if resp.Diagnostics.HasError() {
		return
	}

	if data.Type.IsUnknown() || data.Type.IsNull() {
		return
	}

	t := strings.ToUpper(data.Type.ValueString())

	validateHeartbeatInterval(t, data.Interval, &resp.Diagnostics)
	validateURL(ctx, t, &data, resp)
	validateGracePeriodAndTimeout(ctx, t, &data, resp)
	validateMethodVsBody(ctx, &data, resp)
	validateAPIHTTPMethodType(t, data.HTTPMethodType, &resp.Diagnostics)
	validateAssignedAlertContacts(ctx, &data, resp)
	validateConfig(ctx, t, &data, resp)
	validateRegionData(ctx, &data, resp)
	validateResponseTimeThresholdMode(ctx, &data, resp)
	validateHeadersCasingDuplication(ctx, &data, resp)
	validatePortMonitor(ctx, t, &data, resp)
	validateKeywordMonitor(ctx, t, &data, resp)
	validateHTTPPasswordWithoutUserName(ctx, &data, resp)

}

func validateHeartbeatInterval(
	monitorType string,
	interval types.Int64,
	diagnostics *diag.Diagnostics,
) {
	if monitorType != MonitorTypeHEARTBEAT || interval.IsNull() || interval.IsUnknown() {
		return
	}
	if interval.ValueInt64() <= heartbeatMonitorIntervalMax {
		return
	}

	diagnostics.AddAttributeError(
		path.Root("interval"),
		"Heartbeat interval exceeds maximum",
		fmt.Sprintf(
			"HEARTBEAT monitors support intervals up to %d seconds (31 days).",
			heartbeatMonitorIntervalMax,
		),
	)
}

func validateNoHTMLEntities(p path.Path, v interface {
	IsNull() bool
	IsUnknown() bool
	ValueString() string
}, resp *resource.ValidateConfigResponse) {
	if v.IsNull() || v.IsUnknown() {
		return
	}

	raw := v.ValueString()
	if unescapeHTML(raw) == raw {
		return
	}
	resp.Diagnostics.AddAttributeError(
		p,
		"HTML entities are not supported",
		"Write the value as plain text (e.g. use `&` instead of `&amp;`). "+
			"The UptimeRobot API may return escaped values; the provider normalizes them to plain text on read/import.",
	)
}

func validateURL(
	_ context.Context,
	monitorType string,
	data *monitorResourceModel,
	resp *resource.ValidateConfigResponse,
) {
	if data.URL.IsUnknown() {
		return
	}

	if monitorType == MonitorTypeHEARTBEAT {
		if !data.URL.IsNull() {
			resp.Diagnostics.AddAttributeError(
				path.Root("url"),
				"url must be omitted for HEARTBEAT monitors",
				"HEARTBEAT monitors use a server-generated URL. Remove url from the configuration; "+
					"the generated URL is available as a read-only attribute after creation.",
			)
		}
		return
	}

	if data.URL.IsNull() || strings.TrimSpace(data.URL.ValueString()) == "" {
		resp.Diagnostics.AddAttributeError(
			path.Root("url"),
			"url is required for this monitor type",
			"url must be specified for HTTP, KEYWORD, PING, PORT, DNS, API, and UDP monitors. "+
				"Only HEARTBEAT monitors may omit url (it is generated by UptimeRobot).",
		)
		return
	}

	raw := strings.TrimSpace(data.URL.ValueString())

	switch monitorType {
	case MonitorTypeHTTP, MonitorTypeKEYWORD, MonitorTypeAPI:
		u, err := url.Parse(raw)
		if err != nil || u.Scheme == "" || u.Host == "" {
			resp.Diagnostics.AddAttributeError(
				path.Root("url"),
				"Invalid URL",
				"When type is HTTP, KEYWORD, or API, url must be a valid http(s) URL (e.g., https://example.com/health).",
			)
			return
		}
		s := strings.ToLower(u.Scheme)
		if s != "http" && s != "https" {
			resp.Diagnostics.AddAttributeError(
				path.Root("url"),
				"Invalid URL scheme",
				"When type is HTTP, KEYWORD, or API, url must start with http:// or https://.",
			)
		}
	}
}

func validateGracePeriodAndTimeout(
	_ context.Context,
	monitorType string,
	data *monitorResourceModel,
	resp *resource.ValidateConfigResponse,
) {

	switch monitorType {
	case MonitorTypeHEARTBEAT:
		// heartbeat MUST use grace_period and MUST NOT use timeout
		// Do not treat unknown as missing: for_each/count instances aren't
		// expanded yet during ValidateConfig, so a per-instance grace_period
		// is legitimately unknown at this point, not absent.
		if data.GracePeriod.IsNull() {
			resp.Diagnostics.AddAttributeError(
				path.Root("grace_period"),
				"Missing grace_period for heartbeat monitor",
				"When type is HEARTBEAT, you must set grace_period and omit timeout.",
			)
		}
		if !data.Timeout.IsNull() && !data.Timeout.IsUnknown() {
			resp.Diagnostics.AddAttributeError(
				path.Root("timeout"),
				"timeout not allowed for heartbeat monitor",
				"When type is HEARTBEAT, omit timeout and use grace_period instead.",
			)
		}

	case MonitorTypeDNS:

		// do not require a timeout
		if !data.Timeout.IsNull() && !data.Timeout.IsUnknown() {
			resp.Diagnostics.AddAttributeWarning(
				path.Root("timeout"),
				"timeout is ignored for DNS monitors",
				"The UptimeRobot API does not use timeout for DNS monitors. "+
					"The provider will omit it when calling the API. You can remove it from the config.",
			)
		}
		if !data.GracePeriod.IsNull() && !data.GracePeriod.IsUnknown() {
			resp.Diagnostics.AddAttributeWarning(
				path.Root("grace_period"),
				"grace_period is ignored for DNS monitors",
				"The API does not use grace_period for DNS. The provider will omit it.",
			)
		}
	default: // HTTP, KEYWORD, PING, PORT, API, UDP

		if !data.GracePeriod.IsNull() && !data.GracePeriod.IsUnknown() {
			resp.Diagnostics.AddAttributeError(
				path.Root("grace_period"),
				"grace_period not allowed for non-heartbeat monitor",
				"When type is not HEARTBEAT, omit grace_period.",
			)
		}
	}
}

func validateMethodVsBody(
	_ context.Context,
	data *monitorResourceModel,
	resp *resource.ValidateConfigResponse,
) {
	m := strings.ToUpper(stringOrEmpty(data.HTTPMethodType))
	if m == http.MethodGet || m == http.MethodHead {
		if (!data.PostValueData.IsNull() && !data.PostValueData.IsUnknown()) ||
			(!data.PostValueKV.IsNull() && !data.PostValueKV.IsUnknown()) {
			resp.Diagnostics.AddAttributeError(
				path.Root("http_method_type"),
				"Request body not allowed for GET/HEAD",
				"Remove post_value_data/post_value_kv or change method.",
			)
		}
	}
}

func validateAPIHTTPMethodType(monitorType string, method types.String, diagnostics *diag.Diagnostics) {
	if !isAPIHeadHTTPMethod(monitorType, method) {
		return
	}

	diagnostics.AddAttributeError(
		path.Root("http_method_type"),
		"HEAD is not supported for API monitors",
		"API monitors evaluate response bodies with config.api_assertions. "+
			"Use GET, POST, PUT, PATCH, DELETE, OPTIONS, or QUERY for API monitors, "+
			"or use type = HTTP for status/header-only HEAD checks.",
	)
}

func isAPIHeadHTTPMethod(monitorType string, method types.String) bool {
	if strings.ToUpper(strings.TrimSpace(monitorType)) != MonitorTypeAPI {
		return false
	}
	if method.IsNull() || method.IsUnknown() {
		return false
	}
	return strings.EqualFold(strings.TrimSpace(method.ValueString()), http.MethodHead)
}

func validateAssignedAlertContacts(
	ctx context.Context,
	data *monitorResourceModel,
	resp *resource.ValidateConfigResponse,
) {
	if !data.AssignedAlertContacts.IsNull() && !data.AssignedAlertContacts.IsUnknown() {
		var acs []alertContactTF
		resp.Diagnostics.Append(data.AssignedAlertContacts.ElementsAs(ctx, &acs, false)...)
		if resp.Diagnostics.HasError() {
			return
		}

		seen := map[string]struct{}{}
		for i, ac := range acs {
			// Do not check unknown to allow usage of variables in config, which is not known on validate step
			if ac.AlertContactID.IsUnknown() {
				continue
			}
			if ac.AlertContactID.IsNull() {
				resp.Diagnostics.AddAttributeError(
					path.Root("assigned_alert_contacts").AtListIndex(i).AtName("alert_contact_id"),
					"Missing alert_contact_id",
					"Each element must set alert_contact_id.",
				)
				continue
			}
			id := ac.AlertContactID.ValueString()
			if _, dup := seen[id]; dup {
				resp.Diagnostics.AddAttributeError(
					path.Root("assigned_alert_contacts").AtListIndex(i).AtName("alert_contact_id"),
					"Duplicate alert_contact_id",
					fmt.Sprintf("Alert contact %s is specified more than once. Assign each contact at most once.", id),
				)
			}
			seen[id] = struct{}{}
		}
	}
}

func validateConfig(
	ctx context.Context,
	monitorType string,
	data *monitorResourceModel,
	resp *resource.ValidateConfigResponse,
) {
	var cfg configTF
	if !data.Config.IsNull() && !data.Config.IsUnknown() {
		resp.Diagnostics.Append(data.Config.As(ctx, &cfg, basetypes.ObjectAsOptions{UnhandledNullAsEmpty: true})...)
		if resp.Diagnostics.HasError() {
			return
		}
	}

	// Check that user set any SSL related settings
	sslRemTouched := !data.SSLExpirationReminder.IsNull() &&
		!data.SSLExpirationReminder.IsUnknown() &&
		data.SSLExpirationReminder.ValueBool()

	sslDaysTouched := !cfg.SSLExpirationPeriodDays.IsNull() &&
		!cfg.SSLExpirationPeriodDays.IsUnknown()

	sslCheckErrTouched := !data.CheckSSLErrors.IsNull() &&
		!data.CheckSSLErrors.IsUnknown() &&
		data.CheckSSLErrors.ValueBool()

	sslHTTPFlagsTouched := sslRemTouched || sslCheckErrTouched

	apiAssertionsTouched := !cfg.APIAssertions.IsNull() && !cfg.APIAssertions.IsUnknown()
	udpTouched := !cfg.UDP.IsNull() && !cfg.UDP.IsUnknown()

	// ssl_expiration_period_days is accepted by API on HTTP/KEYWORD/API monitor configs.
	if sslDaysTouched && monitorType != MonitorTypeHTTP && monitorType != MonitorTypeKEYWORD && monitorType != MonitorTypeAPI {
		resp.Diagnostics.AddAttributeError(
			path.Root("config").AtName("ssl_expiration_period_days"),
			"SSL reminder days not allowed for this monitor type",
			"ssl_expiration_period_days is only supported for HTTP, KEYWORD, and API monitors.",
		)
	}

	// api_assertions is accepted only for API monitors.
	if apiAssertionsTouched && monitorType != MonitorTypeAPI {
		resp.Diagnostics.AddAttributeError(
			path.Root("config").AtName("api_assertions"),
			"api_assertions only allowed for API monitors",
			"Set type = API or remove config.api_assertions.",
		)
	}

	if udpTouched && monitorType != MonitorTypeUDP {
		resp.Diagnostics.AddAttributeError(
			path.Root("config").AtName("udp"),
			"udp only allowed for UDP monitors",
			"Set type = UDP or remove config.udp.",
		)
	}

	// Top-level SSL flags apply only to HTTP/KEYWORD/API monitors.
	if sslHTTPFlagsTouched && monitorType != MonitorTypeHTTP && monitorType != MonitorTypeKEYWORD && monitorType != MonitorTypeAPI {
		if sslRemTouched {
			resp.Diagnostics.AddAttributeError(
				path.Root("ssl_expiration_reminder"),
				"SSL reminder not allowed for this monitor type",
				"ssl_expiration_reminder is only supported for HTTP/KEYWORD/API monitors.",
			)
		}
		if sslCheckErrTouched {
			resp.Diagnostics.AddAttributeError(
				path.Root("check_ssl_errors"),
				"Check SSL errors not allowed for this monitor type",
				"check_ssl_errors is only supported for HTTP/KEYWORD/API monitors.",
			)
		}
		return
	}

	// For HTTP/KEYWORD/API monitors, top-level SSL flags require HTTPS URL.
	if sslHTTPFlagsTouched && (monitorType == MonitorTypeHTTP || monitorType == MonitorTypeKEYWORD || monitorType == MonitorTypeAPI) &&
		!data.URL.IsNull() && !data.URL.IsUnknown() &&
		!strings.HasPrefix(strings.ToLower(data.URL.ValueString()), "https://") {

		if sslRemTouched {
			resp.Diagnostics.AddAttributeError(
				path.Root("ssl_expiration_reminder"),
				"SSL reminders require an HTTPS URL",
				"Set an https:// URL or remove ssl_expiration_reminder.",
			)
		}
		if sslCheckErrTouched {
			resp.Diagnostics.AddAttributeError(
				path.Root("check_ssl_errors"),
				"SSL checks require an HTTPS URL",
				"Set an https:// URL or remove check_ssl_errors.",
			)
		}
		return
	}

	// dns validation

	if !cfg.DNSRecords.IsNull() && !cfg.DNSRecords.IsUnknown() && monitorType != MonitorTypeDNS {
		resp.Diagnostics.AddAttributeError(
			path.Root("config").AtName("dns_records"),
			"dns_records only allowed for DNS monitors",
			"Set type = DNS or remove config.dns_records.",
		)
	}

	if !cfg.IPVersion.IsNull() && !cfg.IPVersion.IsUnknown() {
		validateConfigIPVersion(monitorType, data.URL, cfg.IPVersion, resp)
	}

	if !cfg.ApplicationErrorRetries.IsNull() && !cfg.ApplicationErrorRetries.IsUnknown() {
		validateConfigApplicationErrorRetries(monitorType, resp)
	}

	// Omitting the whole config block preserves/clears remote.
	// If DNS config block is present but has no managed fields, warn.
	if monitorType == MonitorTypeDNS &&
		!data.Config.IsNull() && !data.Config.IsUnknown() &&
		(cfg.DNSRecords.IsNull() || cfg.DNSRecords.IsUnknown()) {
		resp.Diagnostics.AddAttributeWarning(
			path.Root("config"),
			"DNS config has no managed fields",
			"You added a config block for a DNS monitor, but set neither "+
				"config.dns_records. "+
				"Omit the config block to preserve remote values, or set config.dns_records to manage DNS config. "+
				"If this is the initial create for a DNS monitor, config = {} is acceptable and this warning is informational.",
		)
	}

	if monitorType == MonitorTypeAPI && !data.Config.IsNull() && !data.Config.IsUnknown() {
		if cfg.APIAssertions.IsUnknown() {
			return
		}
		if cfg.APIAssertions.IsNull() {
			resp.Diagnostics.AddAttributeError(
				path.Root("config").AtName("api_assertions"),
				"API monitor requires api_assertions",
				"Set config.api_assertions with logic and checks.",
			)
			return
		}

		var assertions apiAssertionsTF
		resp.Diagnostics.Append(cfg.APIAssertions.As(ctx, &assertions, basetypes.ObjectAsOptions{UnhandledNullAsEmpty: true})...)
		if resp.Diagnostics.HasError() {
			return
		}

		if assertions.Logic.IsUnknown() || assertions.Checks.IsUnknown() {
			return
		}

		if assertions.Logic.IsNull() {
			resp.Diagnostics.AddAttributeError(
				path.Root("config").AtName("api_assertions").AtName("logic"),
				"Missing API assertions logic",
				"Set logic to AND or OR.",
			)
		}

		if assertions.Checks.IsNull() {
			resp.Diagnostics.AddAttributeError(
				path.Root("config").AtName("api_assertions").AtName("checks"),
				"Missing API assertions checks",
				"Set 1 to 5 checks in config.api_assertions.checks.",
			)
			return
		}

		var checks []apiAssertionCheckTF
		resp.Diagnostics.Append(assertions.Checks.ElementsAs(ctx, &checks, false)...)
		if resp.Diagnostics.HasError() {
			return
		}
		if len(checks) < apiAssertionMinimumChecks || len(checks) > apiAssertionMaximumChecks {
			resp.Diagnostics.AddAttributeError(
				path.Root("config").AtName("api_assertions").AtName("checks"),
				"Invalid number of checks",
				fmt.Sprintf("API assertions checks must contain %d to %d items.", apiAssertionMinimumChecks, apiAssertionMaximumChecks),
			)
			return
		}

	}

	if monitorType == MonitorTypeUDP && !data.Config.IsNull() && !data.Config.IsUnknown() {
		if cfg.UDP.IsUnknown() {
			return
		}
		if cfg.UDP.IsNull() {
			resp.Diagnostics.AddAttributeError(
				path.Root("config").AtName("udp"),
				"UDP monitor requires udp config",
				"Set config.udp.packet_loss_threshold for UDP monitors.",
			)
			return
		}

		var udp udpTF
		resp.Diagnostics.Append(cfg.UDP.As(ctx, &udp, basetypes.ObjectAsOptions{UnhandledNullAsEmpty: true})...)
		if resp.Diagnostics.HasError() {
			return
		}

		if udp.PacketLossThreshold.IsUnknown() {
			return
		}
		if udp.PacketLossThreshold.IsNull() {
			resp.Diagnostics.AddAttributeError(
				path.Root("config").AtName("udp").AtName("packet_loss_threshold"),
				"Missing packet_loss_threshold",
				"UDP monitors require config.udp.packet_loss_threshold.",
			)
		}
	}
}

func validateConfigIPVersion(
	monitorType string,
	urlValue types.String,
	ipVersion types.String,
	resp *resource.ValidateConfigResponse,
) {
	if monitorType != MonitorTypeHTTP &&
		monitorType != MonitorTypeKEYWORD &&
		monitorType != MonitorTypePING &&
		monitorType != MonitorTypePORT &&
		monitorType != MonitorTypeAPI &&
		monitorType != MonitorTypeUDP {
		resp.Diagnostics.AddAttributeError(
			path.Root("config").AtName("ip_version"),
			"ip_version only allowed for HTTP/KEYWORD/PING/PORT/API/UDP monitors",
			"Set type = HTTP, KEYWORD, PING, PORT, API, or UDP to manage config.ip_version, or remove config.ip_version for this monitor type.",
		)
		return
	}

	validateIPVersionURLLiteralCompatibility(urlValue, ipVersion, resp)
}

func validateConfigApplicationErrorRetries(
	monitorType string,
	resp *resource.ValidateConfigResponse,
) {
	if monitorType != MonitorTypeHTTP &&
		monitorType != MonitorTypeKEYWORD &&
		monitorType != MonitorTypeAPI {
		resp.Diagnostics.AddAttributeError(
			path.Root("config").AtName("application_error_retries"),
			"application_error_retries only allowed for HTTP/KEYWORD/API monitors",
			"Set type = HTTP, KEYWORD, or API to manage config.application_error_retries, or remove it for this monitor type.",
		)
	}
}

func validateIPVersionURLLiteralCompatibility(urlValue, ipVersion types.String, resp *resource.ValidateConfigResponse) {
	if urlValue.IsNull() || urlValue.IsUnknown() || ipVersion.IsNull() || ipVersion.IsUnknown() {
		return
	}

	ipSelection := strings.TrimSpace(ipVersion.ValueString())
	if ipSelection == "" {
		return
	}

	rawURL := strings.TrimSpace(urlValue.ValueString())
	if rawURL == "" {
		return
	}

	literal := ipLiteralFromMonitorURL(rawURL)
	if literal == nil {
		return
	}

	if literal.To4() != nil && ipSelection == IPVersionIPv6Only {
		resp.Diagnostics.AddAttributeError(
			path.Root("config").AtName("ip_version"),
			"Incompatible ip_version for URL literal",
			"Cannot use ipv6Only with an IPv4 address literal.",
		)
	}
	if literal.To4() == nil && ipSelection == IPVersionIPv4Only {
		resp.Diagnostics.AddAttributeError(
			path.Root("config").AtName("ip_version"),
			"Incompatible ip_version for URL literal",
			"Cannot use ipv4Only with an IPv6 address literal.",
		)
	}
}

func ipLiteralFromMonitorURL(raw string) net.IP {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil
	}

	if ip := net.ParseIP(strings.Trim(trimmed, "[]")); ip != nil {
		return ip
	}

	if host, _, err := net.SplitHostPort(trimmed); err == nil {
		if ip := net.ParseIP(strings.Trim(host, "[]")); ip != nil {
			return ip
		}
	}

	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Host == "" {
		return nil
	}

	return net.ParseIP(parsed.Hostname())
}

func validateHeadersCasingDuplication(
	ctx context.Context,
	data *monitorResourceModel,
	resp *resource.ValidateConfigResponse,
) {
	if !data.CustomHTTPHeaders.IsNull() && !data.CustomHTTPHeaders.IsUnknown() {
		headersFromPlan, d := mapFromAttr(ctx, data.CustomHTTPHeaders)
		resp.Diagnostics.Append(d...)
		if !resp.Diagnostics.HasError() {
			seen := map[string]string{}
			for k := range headersFromPlan {
				kl := strings.ToLower(strings.TrimSpace(k))
				if prev, ok := seen[kl]; ok && prev != k {
					resp.Diagnostics.AddAttributeError(
						path.Root("custom_http_headers"),
						"Duplicate header name (case-insensitive)",
						fmt.Sprintf("Headers %q and %q conflict. Use a single canonical casing.", prev, k),
					)
					break
				}
				seen[kl] = k
			}
		}
	}
}

func validatePortMonitor(
	_ context.Context,
	monitorType string,
	data *monitorResourceModel,
	resp *resource.ValidateConfigResponse,
) {
	if !data.Port.IsNull() && !data.Port.IsUnknown() && monitorType != MonitorTypePORT && monitorType != MonitorTypeUDP {
		resp.Diagnostics.AddAttributeError(
			path.Root("port"),
			"port not allowed for this monitor type",
			"When type is not PORT or UDP, omit port.",
		)
		return
	}

	if (monitorType == MonitorTypePORT || monitorType == MonitorTypeUDP) && data.Port.IsNull() {
		resp.Diagnostics.AddAttributeError(
			path.Root("port"),
			"Port required for PORT/UDP monitor",
			"When type is PORT or UDP, you must set port.",
		)
	}

	if !data.PortAlertCondition.IsNull() && !data.PortAlertCondition.IsUnknown() && monitorType != MonitorTypePORT {
		resp.Diagnostics.AddAttributeError(
			path.Root("port_alert_condition"),
			"port_alert_condition not allowed for this monitor type",
			"port_alert_condition is only valid when type is PORT.",
		)
	}
}

func validateKeywordMonitor(
	_ context.Context,
	monitorType string,
	data *monitorResourceModel,
	resp *resource.ValidateConfigResponse,
) {
	if monitorType != MonitorTypeKEYWORD {
		if !data.KeywordValue.IsNull() && !data.KeywordValue.IsUnknown() {
			resp.Diagnostics.AddAttributeError(
				path.Root("keyword_value"),
				"keyword_value only allowed for KEYWORD monitors",
				"Set type = KEYWORD to manage keyword_value, or remove keyword_value from non-KEYWORD monitors.",
			)
		}
		if !data.KeywordType.IsNull() && !data.KeywordType.IsUnknown() {
			resp.Diagnostics.AddAttributeError(
				path.Root("keyword_type"),
				"keyword_type only allowed for KEYWORD monitors",
				"Set type = KEYWORD to manage keyword_type, or remove keyword_type from non-KEYWORD monitors.",
			)
		}
		if !data.KeywordCaseType.IsNull() && !data.KeywordCaseType.IsUnknown() {
			resp.Diagnostics.AddAttributeError(
				path.Root("keyword_case_type"),
				"keyword_case_type only allowed for KEYWORD monitors",
				"Set type = KEYWORD to manage keyword_case_type, or remove keyword_case_type from non-KEYWORD monitors.",
			)
		}
		return
	}

	if data.KeywordType.IsNull() {
		resp.Diagnostics.AddAttributeError(
			path.Root("keyword_type"),
			"KeywordType required for KEYWORD monitor",
			"KEYWORD monitors require keyword_type (ALERT_EXISTS or ALERT_NOT_EXISTS).",
		)
	}

	if data.KeywordCaseType.IsNull() {
		resp.Diagnostics.AddAttributeError(
			path.Root("keyword_case_type"),
			"KeywordCaseType required for KEYWORD monitor",
			"KEYWORD monitors require keyword_case_type (CaseSensitive or CaseInsensitive).",
		)
	}

	if data.KeywordValue.IsNull() {
		resp.Diagnostics.AddAttributeError(
			path.Root("keyword_value"),
			"KeywordValue required for KEYWORD monitor",
			"KEYWORD monitors require keyword_value.",
		)
	} else if !data.KeywordValue.IsUnknown() && len(data.KeywordValue.ValueString()) > 500 {
		resp.Diagnostics.AddAttributeError(
			path.Root("keyword_value"),
			"keyword_value too long",
			"keyword_value must be 500 characters or fewer.",
		)
	}
}

func validateHTTPPasswordWithoutUserName(
	_ context.Context,
	data *monitorResourceModel,
	resp *resource.ValidateConfigResponse,
) {
	if !data.HTTPPassword.IsNull() && !data.HTTPPassword.IsUnknown() &&
		data.HTTPPassword.ValueString() != "" && data.HTTPUsername.IsNull() {
		resp.Diagnostics.AddAttributeWarning(
			path.Root("http_username"),
			"Password set without username",
			"Set http_username when creating a monitor with a password. On update, omitting http_username preserves the existing remote username.",
		)
	}
}

// The server does not store the mode: it derives it, Auto when the monitor has automatic thresholds, else Manual when
// any threshold is positive, else Off. So Auto and Off cannot be sent together with values, and Manual means nothing
// without one (the server would report Off, and the monitor would never settle to the planned mode). The configuration
// is refused here, naming what to change, instead of failing at apply.
func validateResponseTimeThresholdMode(ctx context.Context, data *monitorResourceModel, resp *resource.ValidateConfigResponse) {
	if data.ResponseTimeThresholdMode.IsNull() || data.ResponseTimeThresholdMode.IsUnknown() {
		return
	}
	mode := data.ResponseTimeThresholdMode.ValueString()
	if mode != responseTimeThresholdModeAuto && mode != responseTimeThresholdModeOff && mode != responseTimeThresholdModeManual {
		return
	}

	// These types have no slow response alert: the server drops their thresholds and reports "off", so "auto" is
	// refused and "manual" would never settle to the planned mode.
	if mode != responseTimeThresholdModeOff && !data.Type.IsNull() && !data.Type.IsUnknown() {
		switch strings.ToUpper(data.Type.ValueString()) {
		case MonitorTypeHEARTBEAT, MonitorTypeDNS, monitorTypeVisualComparison:
			resp.Diagnostics.AddAttributeError(
				path.Root("response_time_threshold_mode"),
				"Response time thresholds are not available for this monitor type",
				fmt.Sprintf("%s monitors have no slow response alert, so response_time_threshold_mode cannot be %q.", strings.ToUpper(data.Type.ValueString()), mode),
			)
		}
	}

	singleValueSet := !data.ResponseTimeThreshold.IsNull() && !data.ResponseTimeThreshold.IsUnknown()
	singleValuePositive := singleValueSet && data.ResponseTimeThreshold.ValueInt64() > 0
	if singleValueSet && mode != responseTimeThresholdModeManual && (mode == responseTimeThresholdModeAuto || singleValuePositive) {
		resp.Diagnostics.AddAttributeError(
			path.Root("response_time_threshold"),
			"Response time threshold conflicts with response_time_threshold_mode",
			fmt.Sprintf("response_time_threshold must not be set to a positive value, or at all in auto, when response_time_threshold_mode is %q. Remove it, or set response_time_threshold_mode to \"manual\".", mode),
		)
	}

	regionValuePositive := false
	regionValuesUnknown := false
	if !data.RegionData.IsNull() && !data.RegionData.IsUnknown() {
		var regionData regionDataTF
		resp.Diagnostics.Append(data.RegionData.As(ctx, &regionData, basetypes.ObjectAsOptions{UnhandledNullAsEmpty: true})...)
		if resp.Diagnostics.HasError() {
			return
		}
		if regionData.Thresholds.IsUnknown() {
			regionValuesUnknown = true
		} else if anyUnknown(slices.Collect(maps.Values(regionData.Thresholds.Elements()))) {
			regionValuesUnknown = true
			entries := len(regionData.Thresholds.Elements())
			if mode == responseTimeThresholdModeAuto || (mode == responseTimeThresholdModeOff && entries > 0) {
				regionValuePositive = true
			}
		} else if !regionData.Thresholds.IsNull() {
			var thresholds map[string]int64
			resp.Diagnostics.Append(regionData.Thresholds.ElementsAs(ctx, &thresholds, false)...)
			if resp.Diagnostics.HasError() {
				return
			}
			for _, value := range thresholds {
				if value > 0 {
					regionValuePositive = true
					break
				}
			}
			// In auto the server derives every region's threshold, so even an empty map is a managed attribute that
			// the API would contradict on the next read. In off it drops every entry, zero values included, and
			// reports an empty map.
			if mode == responseTimeThresholdModeAuto || (mode == responseTimeThresholdModeOff && len(thresholds) > 0) {
				regionValuePositive = true
			}
		}
	} else if data.RegionData.IsUnknown() {
		regionValuesUnknown = true
	}

	if mode == responseTimeThresholdModeManual {
		valuesUnknown := data.ResponseTimeThreshold.IsUnknown() || regionValuesUnknown
		if !singleValuePositive && !regionValuePositive && !valuesUnknown {
			resp.Diagnostics.AddAttributeError(
				path.Root("response_time_threshold_mode"),
				"Manual mode needs a threshold",
				"response_time_threshold_mode \"manual\" needs a positive response_time_threshold or a positive value in region_data.thresholds. Without one the monitor has no threshold and is reported as \"off\". Set a threshold, or use \"off\" or \"auto\".",
			)
		}
		return
	}

	if regionValuePositive {
		resp.Diagnostics.AddAttributeError(
			path.Root("region_data").AtName("thresholds"),
			"Region thresholds conflict with response_time_threshold_mode",
			fmt.Sprintf("region_data.thresholds cannot be set when response_time_threshold_mode is %q. Remove it, or set response_time_threshold_mode to \"manual\".", mode),
		)
	}
}
