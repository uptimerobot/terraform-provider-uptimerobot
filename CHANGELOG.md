## Unreleased

## 1.16.1 — 2026-12-21

### Changed

- Updated Go to 1.27.5 and refreshed `golang.org/x/net`, `golang.org/x/crypto`, `golang.org/x/sys`, and `golang.org/x/text`. The update fixes a connection reuse issue that could expose HTTPS requests to a proxy under specific conditions ([GO-2026-7049](https://pkg.go.dev/vuln/GO-2026-7049)). It also limits excessive resource use when decoding malformed JSON ([GO-2026-7038](https://pkg.go.dev/vuln/GO-2026-7038)) and processing invalid hostnames ([GO-2026-7051](https://pkg.go.dev/vuln/GO-2026-7051)).

### Upgrade notes

- Upgrade the provider to receive the fixes. No configuration changes, state migration, or resource replacement are required.

## 1.16.0 — 2026-12-16

### Added

- Added `uptimerobot_third_party_monitor` to create or import third-party service monitors and manage their group, component selection, alert contacts, incident notifications and maintenance notifications. Set `group_id` to move a monitor in place or use `0` to return it to the default group. Creation requires API v3 support for `createOnly`. If the service is already tracked, import the existing monitor by monitor ID.
- Added `uptimerobot_third_party_services` to search by service or component name. Omit `search` to list the full catalog. Use `uptimerobot_third_party_service` to look up available components by provider ID.

### Fixed

- `uptimerobot_monitor` now rejects third-party service monitors during import and refresh. It also checks the remote monitor ID and type before updates and deletion, even when refresh is disabled.

### Upgrade notes

- If you previously imported a third-party service monitor as `uptimerobot_monitor`, [remove only that instance](docs/resources/monitor.md#remove-a-previous-third-party-import) from configuration and state to keep the monitor running. Preserve other instances and preview the full address, including any module paths and instance keys, with `terraform state rm -dry-run`. Then [import the monitor](docs/resources/third_party_monitor.md#import) under `uptimerobot_third_party_monitor` by its existing monitor ID before applying changes.

## 1.15.2 — 2026-12-14

### Fixed

- PING, PORT and UDP monitors now compare `url` using the host and any inline port that UptimeRobot stores. A scheme, path, query or fragment no longer causes inconsistent results after creation, update timeouts or recurring plan changes. Terraform keeps the configured URL in state and warns at plan time when parts of it are ignored.
- Monitor data source URL filters use the same comparison. If several monitors share a target, add a name or ID to the single-monitor lookup. Recovery after an ambiguous create also checks the configured `port` before adopting a monitor.

## 1.15.1 — 2026-12-09

### Fixed

- Webhook integrations now send an explicit `false` for `send_as_query_string` and `send_as_post_parameters` on create and update. This lets Terraform turn off either option when the API preserves omitted settings. The provider omits unconfigured flags from requests. Once a flag is null in state, refresh keeps it null.

### Upgrade notes

- Import reads both flags from the API and defaults a missing flag to `false`. If state contains a value for an unconfigured flag after import or upgrade, the first plan can show that value changing to `null`. Applying the plan drops the value from Terraform state. On API versions that reset omitted flags, set the flag explicitly to `true` to keep it enabled.

## 1.15.0 — 2026-11-25

### Added

- Added `uptimerobot_monitor.response_time_threshold_mode` (`off`, `manual` or `auto`). In `auto`, UptimeRobot derives a response time threshold for each region from that region's own history. The attribute is optional and computed: configurations that omit it leave the mode unmanaged. The monitor keeps its mode, except that a positive `response_time_threshold` or `region_data.thresholds` value switches a monitor in `auto` to `manual`.
- Added the computed `uptimerobot_monitor.auto_thresholds`, keyed by region, with each region's `status` (`learning`, `ready` or `stale`), `threshold_ms`, `usual_ms` and `days_collected`.
- Apply warns when a monitor enters `auto` while a region is still learning, because no slow response alerts are sent from that region yet.

### Fixed

- Reject regional threshold keys with uppercase letters or surrounding whitespace during configuration validation. Use the exact region codes `na`, `eu`, `as`, and `oc`; API normalization of other spellings would otherwise produce state that differs from the configured keys.

### Changed

- Configuration validation now refuses `response_time_threshold_mode = "auto"` together with `response_time_threshold` or `region_data.thresholds`, `"off"` together with a positive threshold, `"manual"` without a positive threshold, `"auto"` or `"manual"` on HEARTBEAT, DNS and VISUAL_COMPARISON monitors, and a switch from `"auto"` to `"manual"` that leaves a selected region without a threshold in `region_data.thresholds`. Configurations that omit the attribute are affected only for a monitor that is in `auto`: an implicit switch to `manual` must also cover every selected region, and a `response_time_threshold` of `0` or a `region_data.thresholds` map without a positive value, including an empty one, is refused because the monitor would stay in `auto`.

### Documentation

- Documented the new attributes and added an example.
- Clarified that switching from Auto to Manual with automatically selected regions requires omitting `region_data.thresholds` when using the scalar threshold. An explicitly empty map is rejected once the values are known because the API fills a threshold for every region.

### Tests/CI

- Wait for API response caches to expire before acceptance tests refresh monitors with externally changed HTTP credentials. Keep strict drift checks and report mismatched field names without exposing credential values.
- Allow 90 minutes for each acceptance job so all serial test packages can finish; retain the 60-minute Go timeout per package.

### Upgrade notes

- Monitor state stays at schema version 7. No state migration, re-import or resource replacement is required, and existing monitors show no change on the next plan. Because the mode is computed, a plan that changes something else on a monitor lists `response_time_threshold_mode` and `auto_thresholds` as known after apply.
- Automatic thresholds require slow response alert access and the feature enabled for the account. Upgrading the provider does not enable Auto; requesting it on an account without access fails at apply. Existing configurations that do not select Auto retain their current behavior.

## 1.14.0 — 2026-11-23

### Added

- Publish public status page announcements immediately by setting `status = "published"` and omitting `start_date` or setting it to `null`. The API-assigned start date is recorded in Terraform state without a recurring plan difference.

### Documentation

- Document immediate publication, scheduling ownership, updates, and the existing default `pending` status; add a publish-now example.

### Tests/CI

- Cover optional dates in requests, validation, create, update, refresh, data-source reads, import, and clean plans with unit and live acceptance tests.
- Wait for API response caches to expire before the HTTP-credentials acceptance test imports its recently updated monitor. Exclude changing runtime health status from equality checks while retaining credential and configuration verification.

### Upgrade notes

- Existing announcements with an explicit `start_date` retain their scheduling behavior. No state migration, re-import, or replacement is required. Omitting an existing date leaves its value managed by the API.

## 1.13.3 — 2026-11-21

### Fixed

- Allow monitor HTTP usernames and passwords to be cleared independently with an explicit empty string. Clearing credentials now sends empty values to API v3, verifies username clearing, and preserves empty values during refresh so subsequent plans remain stable (#329).
- Preserve remote credentials when `http_username` or `http_password` is omitted or null, including removal from an existing configuration. Unrelated updates no longer resend unmanaged or unchanged credentials, including attributes covered by `lifecycle.ignore_changes`.
- Retry stale username and authentication-mode reads for HTTP, Keyword, and API monitors, while retaining drift detection for persistent remote changes.

### Documentation

- Document credential preservation, explicit clearing, and disabling authentication with `auth_type = "NONE"`. The existing `HTTP_BASIC` default is unchanged. Configured passwords remain sensitive in Terraform state and are not read back from the API.

### Tests/CI

- Cover credential serialization, independent clearing, omission, unknown values, state normalization, ignored changes, stale reads, and an API that fails to clear the username.
- Add Terraform/OpenTofu acceptance lifecycles for HTTP, Keyword, and API monitors, including external drift, deferred expressions, import, stable monitor IDs, empty subsequent plans, and upgrading from v1.13.2.

### Upgrade notes

- No state migration, re-import, or monitor replacement is required. To remove stored credentials, set `http_username = ""` and `http_password = ""`; removing those attributes preserves their remote values.

## 1.13.2 — 2026-11-19

### Fixed

- Treat the API's scheme and ASCII host case normalization as equivalent during monitor create, update, refresh, and create recovery. Case-only differences no longer cause settle timeouts or inconsistent results, and Terraform state preserves the configured spelling. Path, query, userinfo, and non-ASCII host characters retain their existing comparisons; bare hostnames remain unchanged.
- Apply the same URL equivalence to the single-monitor and monitor-list data sources. URL matching runs locally so API filtering cannot exclude legacy casing or equivalent PING/PORT targets. The single-monitor data source preserves a configured URL's spelling without altering query strings or existing ID-only reads. Whitespace-only URL filters are rejected before lookup.

### Changed

- Updated Go to 1.27.4 and refreshed indirect Go dependencies (`golang.org/x/crypto`, `golang.org/x/mod`, `golang.org/x/text`, `golang.org/x/exp`, `genproto`, and `go-diff`). Go 1.27.4 includes the `net/http` fix for GO-2026-6859, which `govulncheck` reported for the provider on Go 1.27.3. The flaw is in the HTTP/1 server, which the provider does not run, so no user action is needed.

### Documentation

- Document the API's URL case normalization and warn at plan time when a configured scheme or ASCII host will be lowercased. The warning shows the normalized scheme and host without repeating credentials or query values; malformed host details are omitted. Use lowercase scheme and ASCII host characters to suppress it.

### Tests/CI

- Add regression coverage for normalization boundaries, significant URL differences, IPv6 and Unicode, state preservation, settling, create recovery, plan warnings, and data-source lookup and query preservation.
- Add a Terraform/OpenTofu acceptance lifecycle for uppercase creation, case-only URL edits, other-field updates, URL data sources, stable monitor IDs, and empty subsequent plans.
- Scope the release workflow's write permission to the release job.

### Upgrade notes

- No state migration, re-import, or monitor replacement is required. Existing mixed-case URLs remain valid, and the provider continues sending configured URLs unchanged.
- Changing only scheme or host case in configuration still produces a Terraform update; the API target remains equivalent.

## 1.13.1 — 2026-11-11

### Changed

- Updated Go to 1.27.3 and refreshed Go dependencies, including gRPC, go-cty, and the Terraform CLI wrapper used by acceptance tests. Go 1.27.3 fixes the `crypto/x509` vulnerability GO-2026-6809, which the provider reaches when verifying the API's TLS certificate.
- Limited the UDP monitor's `config.udp.payload` to 1000 characters, matching the API. Longer payloads now fail at `terraform plan` instead of at apply. The limit counts characters, not bytes.

### Fixed

- The UDP monitor's `config.udp.payload` is now sent exactly as configured. The provider used to trim leading and trailing whitespace, so a payload such as `"ping\n"` lost its newline and `" 0x41"` was sent as the hex value `0x41` instead of as text.
- Confirm UDP payload updates using the exact configured value, including whitespace. Cached API responses that differ only by whitespace no longer count as settled or overwrite the planned payload in state.

### Documentation

- Documented the hex form of the UDP monitor's `config.udp.payload`: a value that starts with `0x` followed by an even number of hex digits is sent as raw bytes (for example, `0x33444333` sends `33 44 43 33`), and any other value is sent as text. The provider passes the value to the API unchanged. The attribute reference also states the 1000-character limit.

### Tests/CI

- Added schema tests for the UDP payload limit at and over 1000 characters, including multi-byte characters.
- Added a regression test that UDP payloads keep their leading and trailing whitespace.
- Added resource-update regression coverage for cached API responses during newline, hex-to-text, and whitespace-only payload changes, plus a fresh-response case.
- Raised acceptance job timeouts to 65 minutes so the 60-minute test command has time for setup and cleanup.
- Grouped Dependabot updates and added cooldowns for version updates.

### Upgrade notes

- Existing UDP configurations with leading or trailing payload whitespace may show a one-time update to send the value exactly as written. Remove that whitespace explicitly from the configuration if the previously trimmed payload was intended.
- No state migration, re-import, or resource replacement is required.

### Known issues

- The API counts supplementary Unicode characters, such as emoji, as two UTF-16 code units, while the provider's length validator counts each as one character. Some payloads containing these characters can pass plan-time validation and exceed the API's 1000-character limit at apply.

## 1.13.0 — 2026-10-30

### Added

- Added `custom_settings.page.show_monitor_groups` to the `uptimerobot_psp` resource and data source, matching the dashboard's **Show monitors under their groups** option. Explicit `true` enables grouping and `false` disables it; omitting the setting or using `null` preserves the remote value without managing it in Terraform.

### Fixed

- Preserved `custom_settings.page` during PSP import, including an explicitly disabled monitor-group display setting. Import now reads the existing page settings instead of dropping them because the initial import state contains only the PSP ID.
- Wait for the configured monitor-group display value to settle after create or update, preventing stale API reads from producing an inconsistent result. If confirmation times out, report an error while retaining the resource ID and latest API state for recovery.
- Retry PSP data-source name lookups when the list endpoint has not yet exposed a newly created or renamed status page. Retries are bounded and respect cancellation; missing and ambiguous names still produce errors.

### Documentation

- Added a monitor-group status-page example and documented enable/disable, omission/null, data-source, and import behavior. Clarified that the display setting does not change monitor selection or group membership.

### Tests/CI

- Added regression coverage for boolean request encoding, resource and data-source reads, unmanaged settings, external drift, import of both boolean values, legacy state upgrades, delayed API responses, and timeout recovery for create and update.
- Added PSP name-lookup regressions for delayed list visibility, exhausted retries, cancellation, ambiguous names, API errors, and direct ID lookups.
- Wait past the API's 60-second response-cache lifetime after acceptance-test writes and deliberate external drift before subsequent checks. Verify data-source lookups by ID and name for both boolean values in separate steps after writes have settled.
- Added a live PSP lifecycle acceptance test covering create, updates, data-source lookup by ID and name, drift repair, omission/null, removal of the settings block, import, and clean subsequent plans. Verified it with Terraform and OpenTofu, plus built-provider manual checks and an upgrade from v1.12.2 state.

### Upgrade notes

- PSP state remains at schema version 1. No state upgrader, re-import, or resource replacement is required; existing configurations that omit the new setting preserve the remote value.
- The new setting requires a UptimeRobot API deployment that supports `customSettings.page.showMonitorsUnderGroups`.

## 1.12.2 — 2026-10-27

### Fixed

- Kept omitted or null `uptimerobot_monitor.maintenance_window_ids` unmanaged when maintenance windows are assigned through `uptimerobot_maintenance_window.monitor_ids` or outside Terraform. Updating a monitor no longer fails with an unexpected null-to-set state change. Explicit IDs still manage assignments, `[]` still clears them, and import still reads existing assignments.

### Documentation

- Added Dependabot guidance for ignoring the removed `2.0.0` release alongside the existing provider version constraints and Renovate guidance.

### Tests/CI

- Added maintenance-window regression coverage for omitted IDs, updates from populated state, explicit assignments, clearing, drift detection, automatic windows, and import, plus a live lifecycle test covering assignment ownership and clean subsequent plans.
- Updated the GoReleaser GitHub Action from 7.2.3 to 7.3.0.

### Upgrade notes

- Monitor state remains at schema version 7. No state migration, re-import, or resource replacement is required; existing populated state converges on the next apply when `maintenance_window_ids` is omitted. Remote assignments are preserved.

## 1.12.1 — 2026-10-17

### Changed

- Updated Go to 1.27.2 and refreshed Go dependencies.

### Fixed

- Allowed `config.ip_version` on UDP monitors, which the UptimeRobot API supports. Validation previously rejected it with "ip_version only allowed for HTTP/KEYWORD/PING/PORT/API monitors", so the published UDP monitor examples failed `terraform validate`.
- Stopped importing the API's default region settings as `region_data`. The API now reports monitors created without region settings as auto-selected on the default `na` region, which import turned into `region_data { auto_select = true }` and the next plan then removed. That default now imports as unset, like a manually selected `na` region; other regions, multiple regions and thresholds still import as `region_data`.
- Re-read `uptimerobot_maintenance_window.auto_add_monitors` and PORT monitor `port_alert_condition` on refresh when the API returns a value that differs from state, the way interval, days and other monitor fields already are. A stale read right after an update no longer lands in state and shows a diff that reverts the change. `monitor_ids` stays out of this check because auto-added monitors change it on the server.
- Made `ip_version = ""` clear the IP version on the server for all monitor types that support it, including when the `config` block was previously omitted. Updates omitted `ipVersion`, so the API kept the old value and apply failed with "Update did not settle in time". Refresh now waits for the API to report the value as unset instead of restoring it from a stale read.
- Preserved the remote IP version when `ip_version` is omitted or `lifecycle.ignore_changes` keeps its planned value. A previous explicit clear no longer causes later updates to clear a value set in the dashboard; a clear-only update also leaves other remote config fields unchanged.

### Documentation

- Declared the `pagerduty_integration_key` variable in the PagerDuty integration example so it validates on its own.
- Corrected the `config` semantics for `ip_version`: omitting it preserves the remote value, and only `ip_version = ""` clears it.

### Tests/CI

- Replaced the acceptance test that expected UDP `ip_version` to be rejected with one that creates API and UDP monitors with `ip_version` and swaps the IP family on both.
- Covered the API's default auto-selected region, auto-select on a non-default region, and auto-select with a threshold in the import region tests, and added an import step to the multi-region acceptance test so explicit regions and thresholds still round-trip.
- Added refresh stabilization tests for a stale `auto_add_monitors` and a stale `port_alert_condition` read, and for skipping the re-read when the value is unmanaged or already current.
- Added steps that clear `ip_version` on HTTP, API, and UDP monitors, a plan check that omitting it changes nothing, and an update/refresh check that an omitted IP version remains unchanged.
- Added unit coverage for explicit IP-version clears, previously omitted config, prior clear state, `ignore_changes`, and preservation of unrelated remote config fields.

## 1.12.0 — 2026-09-29

### Added

- Added optional `uptimerobot_monitor.port_alert_condition` for PORT monitors: `CLOSED` alerts when the port becomes unreachable, and `OPEN` alerts when it becomes reachable. Other monitor types, including UDP, reject this attribute.
- Added create, update, refresh, and drift detection for port alert conditions. New PORT monitors default to `CLOSED` when the attribute is omitted; existing monitors retain their current condition when it is not managed in configuration.

### Fixed

- Preserved version-5 monitor state upgrades for both PORT and non-PORT monitors, and added automatic version-6 state migration for the new attribute. Existing PORT state gains the `CLOSED` default before refresh; other monitor types keep the attribute null.
- Preserved explicitly configured, apply-time `port_alert_condition` values and deferred condition normalization when creating a monitor whose type is unknown at plan time.
- Normalized omitted API port alert conditions to `CLOSED` so default conditions do not cause perpetual diffs or confirmation timeouts.
- Retried missing or under-reported PSP monitor counts during create, update, refresh, and import with bounded backoff. Healthy counts return immediately; delayed counts are retried for up to seven minutes, subject to cancellation. Persistent API inconsistencies produce a warning while retaining the PSP and latest API values in state, and missing counts remain null instead of becoming zero.
- Preserved API totals that include monitors selected through tags, groups, or automatic selection. Explicit monitor IDs provide a minimum count, not an exact total; stale over-counts cannot be reliably identified without additional API information.
- Retained the latest PSP response when membership settling times out and correctly reflected explicit empty monitor selections during refresh.

### Documentation

- Added a PORT monitor example that alerts when a port becomes reachable and documented the new attribute in the monitor resource reference.

### Tests/CI

- Added port alert condition lifecycle, validation, state-upgrade, and planning regression coverage.
- Separated invalid non-PORT configuration tests from the PORT lifecycle test so validation errors do not prevent post-test cleanup.
- Added PSP count retry, cancellation, state-retention, and dynamic-selection regression coverage. The monitor-count acceptance test now adds, removes, and re-adds membership while keeping the monitor itself alive, and verifies the count after refresh once the API has finished processing removal.

### Upgrade notes

- To use `port_alert_condition`, select provider version `>= 1.12.0, < 2.0.0`, run `terraform init -upgrade` (or `tofu init -upgrade`), review the plan, and commit the updated `.terraform.lock.hcl`. Existing monitor state upgrades automatically; no manual state edits or re-imports are required.
- Monitor state advances to schema version 7. Older provider releases cannot read the upgraded monitor state.
- `port_alert_condition` requires an API endpoint that accepts `portAlertCondition` and returns configured non-default values such as `OPEN`; an omitted or empty `portAlertCondition` in a PORT monitor response is treated as `CLOSED`. Deploy corresponding API support before upgrading clients that use a custom `api_url`; the provider sends this field for PORT monitors even when it is omitted from configuration.
- Removing `port_alert_condition` from an existing configuration preserves the remote condition. Set it explicitly to `CLOSED` to restore alerting when the port becomes unreachable.

### Known issues

- Replacing an existing non-PORT monitor with a PORT monitor can produce an invalid plan when `type` is unknown until apply and `port_alert_condition` is explicitly configured. Use a type known during planning, such as `type = "PORT"`, for this transition.

## 1.11.1 — 2026-09-29

### Changed

- Updated the build toolchain to Go 1.27.1 and refreshed Go dependencies, including gRPC, HCL, and documentation tooling.

### Documentation

- Updated general client examples to allow supported `1.x` provider releases while excluding `2.x`, with lock-file and Renovate guidance.

### Tests/CI

- Pinned GitHub Actions to immutable commit SHAs.

### Upgrade notes

- This maintenance release contains no provider resource implementation or state-schema changes relative to `1.11.0`. PORT alert conditions require `1.12.0` or later.
- To remain on the `1.11.x` release line, use `version = "~> 1.11.1"`, run `terraform init -upgrade` (or `tofu init -upgrade`), and commit the updated `.terraform.lock.hcl`.

## 1.11.0 — 2026-09-01

### Added

- Added API Assertions v2 source families (`headers.<name>`, `status_code`, and `body`) and type/existence comparisons to `uptimerobot_monitor.config.api_assertions`.
- Added frozen-contract validation for the v2 source/comparison/target/length matrix, scalar target types, interoperable number range, and one-to-five check limit.
- Added lifecycle acceptance coverage for API assertion create, refresh, import, order-only changes, update, duplicate removal, and destroy.
- Added native JSON array/object assertion targets for body-JSON equality and containment, plus structured empty and length comparisons, with frozen depth, size, duplicate-key, and binary64 number rules.
- Added structured-target lifecycle coverage for create, refresh, import, update, check removal, no-drift planning, and destroy.

### Changed

- Made API assertion checks duplicate-preserving and order-insensitive for planning and API settle comparison.
- Marked assertion targets sensitive in Terraform plans and documented unavoidable state, nested collection, and selector exposure.
- Preserved omitted targets separately from explicit JSON null and kept API Internal-owned semantics metadata and diagnostics out of Terraform configuration and state.

### Fixed

- Preserved unchanged legacy API assertion configurations and imported monitors without forcing v2 validation or creating order/casing drift.
- Prevented API-valid empty strings, secret-like strings, and decoded scalar values with Terraform JSON escaping from being rejected by provider-only heuristics.

### Documentation

- Added API Assertions v2 examples, source/comparison matrix, upgrade behavior, state-sensitivity caveats, and release-order requirements.

## 1.10.0 — 2026-07-22

### Added

- `http_method_type` now accepts `QUERY` on monitor resources.

## 1.9.3 — 2026-07-21

### Fixed

- Recovered newly created `uptimerobot_monitor` resources into state when the API returns an ambiguous not-found response after persisting the monitor, preventing orphaned monitors and duplicate retries.
- Rejected `uptimerobot_monitor` HEARTBEAT intervals above the API's 2678400-second (31-day) maximum during planning and apply.

## 1.9.2 — 2026-07-18

### Fixed

- Fixed `uptimerobot_monitor` incorrectly rejecting a HEARTBEAT monitor's `grace_period` as missing when its value comes from a `for_each`/`count` instance (e.g. `grace_period = each.value.grace_period`) and is legitimately unknown at `ValidateConfig` time, not absent.
- Reconciled integration notification settings after create when the API initially returns defaults, preventing persistent `enable_notifications_for` drift.
- Made `ssl_expiration_reminder = false` explicit in integration API payloads and authoritative during refresh.

### Documentation

- Added contributor guidance for keeping public repository activity free of private references and sensitive data.

## 1.9.1 — 2026-07-01

### Changed

- Updated the Go toolchain directive to 1.26.4.

### Fixed

- Fixed MS Teams integration creation by correcting the `type` API payload from `"MS Teams"` to `"MSTeams"`.
- Fixed Google Chat integration create/update requests to use the API v3 enum key expected by UptimeRobot.
- Fixed `uptimerobot_maintenance_window.monitor_ids` validation when IDs reference monitors created in the same Terraform run.
- Fixed PING and PORT monitor URL state consistency when UptimeRobot returns host-only targets.

### Documentation

- Updated README and provider examples to use the 1.9.1 provider version constraint.
- Aligned contributor documentation and manual Terraform examples with the current Go toolchain, acceptance-test commands, and provider schema.

## 1.9.0 — 2026-06-19

### Added

- Added `uptimerobot_monitors` data source for listing existing monitors with stable filters and sorted IDs.
- Added `uptimerobot_alert_contact` resource for managing personal email and mobile app push alert contacts through API v3.
- Added `is_active` support to `uptimerobot_alert_contact` for pausing and reactivating alert contacts.
- Added `tag_ids` support to `uptimerobot_psp` for tag-based public status page monitor selection.
- Added `auto_add_monitors` support to `uptimerobot_psp` for automatically including all current and future monitors.
- Added `monitor_ids` support to `uptimerobot_maintenance_window` for assigning maintenance windows to specific monitors.

### Changed

- Enhanced `uptimerobot_monitor` data source with `url`, `tags`, `group_id`, and `custom_fields` filters plus `custom_fields` output.

### Documentation

- Added examples showing `uptimerobot_monitors.ids` reused for public status page and maintenance window `monitor_ids`.

## 1.8.1 — 2026-06-16

### Changed

- Updated Go dependencies.

### Fixed

- Fixed `uptimerobot_monitor` updates to preserve unchanged `custom_http_headers`.
- Made `custom_http_headers` update comparison deterministic when header names differ only by case.

## 1.8.0 — 2026-06-02

### Added

- Added `uptimerobot_maintenance_window` data source for looking up existing maintenance windows by ID or exact name.
- Added `uptimerobot_monitor` data source for looking up existing monitors by ID or exact name, including non-secret metadata such as tags and group ID.
- Added `uptimerobot_monitor_group` data source for looking up existing monitor groups by ID or exact name.
- Added `uptimerobot_psp` data source for looking up existing public status pages by ID or exact name, including readable PSP metadata and custom settings.
- Added `uptimerobot_psp_announcement` data source for looking up existing public status page announcements by PSP ID plus announcement ID or exact title.

### Fixed

- Hardened data source lookups to reject non-positive IDs and fail fast on repeated pagination cursors.

## 1.7.1 — 2026-05-18

### Changed

- Clarified documentation for assigning integrations to monitors through `uptimerobot_monitor.assigned_alert_contacts`.

## 1.7.0 — 2026-05-18

### Added

- Added `uptimerobot_psp_announcement` resource for creating, updating, importing, and archiving public status page announcements.
- Added `is_pinned` support to `uptimerobot_psp_announcement` for declarative PSP announcement pin and unpin management.
- Added `monitor_sort` support to `uptimerobot_psp` for managing public status page monitor ordering.

## 1.6.0 — 2026-05-16

### Added

- Added `uptimerobot_ip_ranges` data source for UptimeRobot monitoring IP allow-lists, with region, service, and IP version filters plus deterministic IPv4, IPv6, and combined CIDR outputs.
- Added `uptimerobot_integration` data source for looking up existing integrations by ID or exact name and type without exposing integration secrets.
- Added `uptimerobot_alert_contact`, `uptimerobot_alert_contacts`, and `uptimerobot_all_alert_contacts` data sources for discovering alert contact IDs, including mobile app and organization contacts, without managing contact settings.
- Added `uptimerobot_current_user`, `uptimerobot_tag`, and `uptimerobot_tags` data sources for account metadata and read-only monitor tag discovery.

### Fixed

- Wait for webhook integration `custom_headers` to settle during create, update, and refresh operations to reduce false read-after-write drift.

## 1.5.0 — 2026-05-12

### Added

- Added `uptimerobot_monitor_group` resource for creating, updating, importing, and deleting monitor groups, including `monitors_new_group_id` support to move monitors to another group on deletion.
- Added `custom_fields` support for `uptimerobot_monitor` metadata, including create, update, import, clear, validation, docs, and examples.
- Added `custom_headers` support for webhook `uptimerobot_integration` resources, including create, update, import, and clear handling.
- Added `homepage_link` management for `uptimerobot_psp` resources.
- Added `subscription` management for `uptimerobot_psp` resources.
- Added structured `region_data` support for `uptimerobot_monitor`, including multi-region `regions` and optional per-region response-time `thresholds`.
- Added `config.application_error_retries` support for `uptimerobot_monitor` HTTP, KEYWORD, and API monitors, including `0..3` validation, import/read/update round-tripping, and explicit `null` clearing to restore the API default.

### Changed

- Deprecated legacy single-region `regional_data` in favor of `region_data`; the two attributes conflict to support a safe migration path.

### Fixed

- Hardened read-after-write stabilization for monitor group renames, PSP `homepage_link`/`subscription`, maintenance-window `auto_add_monitors`, monitor `timeout`, and monitor `config.ip_version` to reduce false drift immediately after apply.

## 1.4.7 — 2026-05-03

### Fixed

- Added shared API rate-limit handling that honors `Retry-After`/`X-RateLimit-Reset`, delays subsequent requests after quota exhaustion, and retries explicit `429 Too Many Requests` responses for JSON and multipart create/update requests.

## 1.4.6 — 2026-05-02

### Fixed

- Serialized concurrent `uptimerobot_integration` creates with the same integration type and value inside one Terraform apply, avoiding non-transactional API duplicate races that could create mixed duplicate/409 results.

## 1.4.5 — 2026-05-01

### Fixed

- Stabilized monitor updates that include `response_time_threshold` and `assigned_alert_contacts` by trusting non-conflicting PATCH response data instead of requiring later GET replicas to echo those laggy fields before apply can finish.
- Stabilized monitor refreshes for managed boolean flags and `assigned_alert_contacts`, and now compare alert-contact `threshold`/`recurrence` values during settle instead of only contact IDs.
- Hardened alert-contact settling by preserving duplicate contact objects during comparison and skipping comparisons for incomplete alert-contact values.
- Populated `assigned_alert_contacts` from the API during `uptimerobot_monitor` import, preventing spurious plans for imported monitors that already have alert contacts.
- Clarified `assigned_alert_contacts` documentation that each notification method, including mobile push, must be assigned with its own alert-contact id.

### Documentation

- Clarified that HEARTBEAT monitor URLs are generated by UptimeRobot and must be omitted from configuration.
- Added import command examples for integration, maintenance window, and public status page resources.
- Clarified that existing resources created in the UptimeRobot UI or API can be imported by numeric resource ID.

## 1.4.4 — 2026-04-29

### Fixed

- Fixed heartbeat monitor planning when `url = ""` is configured by returning a validation error instead of producing an invalid Terraform plan. HEARTBEAT monitor URLs must be omitted because they are generated by UptimeRobot.

## 1.4.3 — 2026-04-29

### Fixed

- Preserved server-generated heartbeat monitor URLs by omitting heartbeat `url` values from provider create/update requests.
- Fixed webhook integration refresh to parse `postValue` whether the API returns it as a JSON object or a JSON-encoded string.
- Preserved webhook send options and post value during refresh when the API omits webhook config fields, preventing false `send_as_json` drift.
- Stabilized monitor update settling for `response_time_threshold` when the API accepts the update but omits the threshold from the immediate read response.

## 1.4.2 — 2026-04-09

### Fixed
- Fixed `uptimerobot_monitor` heartbeat URL handling so `type = "HEARTBEAT"` uses the server-generated URL consistently.
- Stopped sending the computed heartbeat URL back on update, preventing drift and preserving the API-generated heartbeat endpoint behavior.

## 1.4.1 — 2026-02-26

### Changed
- Aligned `uptimerobot_monitor` timing semantics with current API v3 behavior:
  - `timeout` is now treated as ignored only for `type = "DNS"` (not `PING`).
  - `grace_period` remains heartbeat-only; for DNS it is warning-only and omitted from API writes.
- Aligned monitor SSL config semantics with current API v3:
  - `config.ssl_expiration_period_days` is now supported for `HTTP`/`KEYWORD`/`API` monitors.
  - `config.ssl_expiration_period_days` is now rejected for `DNS` monitors.
- Updated monitor schema/docs text to reflect current type-specific support for timeout and SSL-days config.

### Fixed
- Fixed PING monitor timeout handling in create/update/read/compare paths so provider state matches API behavior and avoids false drift.
- Corrected DNS config warning text/logic to refer to DNS-managed fields only.

### Tests/CI
- Added/updated monitor validation tests for:
  - `PING` timeout acceptance.
  - `config.ssl_expiration_period_days` allow-list (`HTTP`/`API`) and reject-list (`DNS`).
- Updated acceptance tests for SSL-days semantics under HTTP monitors.
- Added acceptance regression coverage for API monitor `config.ip_version` set/update behavior.

## 1.4.0 — 2026-02-23

### Added
- Monitor `group_id` support (`groupId` in API) for create, update, read/import, and state comparison/wait logic.
- Added `type = "API"` monitor support in `uptimerobot_monitor`.
- Added `type = "UDP"` monitor support in `uptimerobot_monitor`, including `config.udp` (`packet_loss_threshold`, optional `payload`) handling.
- Added `config.api_assertions` support with create/update/read transforms and API payload mapping to `config.apiAssertions`.
- Added monitor run-state management via `is_paused` in `uptimerobot_monitor`, backed by API v3 monitor `pause`/`start` endpoints.

### Changed
- Monitor schema constraints were aligned to API v3 for currently supported monitor types:
  - `interval` minimum is now `30`.
  - `name` max length is now `250`.
  - `http_username` and `http_password` max length is now `255`.
  - `response_time_threshold` range is now `0..60000`.
  - `port` range now allows `0..65535` (type-specific validation still applies).
  - `auth_type` validation now allows `NONE`, `HTTP_BASIC`, `DIGEST`, `BEARER`.
- Monitor docs were updated accordingly, including `group_id` and config-branch notes for API v3.
- Extended monitor URL validation and HTTP-like method handling to include API monitors.
- Acceptance test execution strategy was adjusted:
  - Pull Requests now run a reduced acceptance matrix (`terraform latest`, `opentofu latest`) for faster feedback.
  - `main`/manual runs execute an extended acceptance matrix (4 lanes) for broader compatibility coverage.
- `uptimerobot_psp` now uploads `logo` and `icon` via multipart/form-data using local filesystem paths in `logo` and `icon` attributes. Set empty string to clear.
- PSP docs/examples were updated to use local file-path uploads for branding images.

### Fixed
- DNS config validation warning now correctly treats both `config.dns_records` and `config.ssl_expiration_period_days` as managed DNS config fields.
- Stopped sending JSON string values for PSP `logo`/`icon` writes, aligning provider behavior with API v3 binary-file validation.
- Stabilized monitor/maintenance-window/PSP eventual-consistency waits by requiring consecutive matching reads before treating updates as settled.
- Fixed monitor alert-contact settle comparison for explicit clears (`assigned_alert_contacts = []`).
- Fixed monitor refresh drift after maintenance-window updates by stabilizing read snapshots against managed `maintenance_window_ids`.
- Fixed maintenance window update/read stale-snapshot regressions (e.g. daily omit-days transition flipping back to weekly with residual days) by using settled snapshots and read-time stabilization.
- Fixed PagerDuty integration refresh drift for `location` and `auto_resolve` by making read mapping resilient to stale replica responses.
- Fixed `uptimerobot_monitor` inconsistent-result-after-apply when `config = {}` is managed for non-DNS monitors and API returns `config: null` (provider now preserves managed config block shape on read/update).

### Tests/CI
- Acceptance tests now use unique randomized names in key monitor/PSP/maintenance-window cases to reduce cross-test collisions.
- Removed acceptance `t.Parallel()` usage for account-shared monitor config scenarios to improve deterministic results.
- Added unit tests for PagerDuty integration read parsing/sticky behavior (`location`/`auto_resolve`).
- Added a dedicated CI `unit` job that runs only non-acceptance tests; acceptance jobs now run only `TestAcc*`.
- Consolidated monitor unit tests into thematic files with explicit section separators to reduce test-file fragmentation.
- Added acceptance coverage for monitor pause/start management via `is_paused`.
- Added acceptance coverage for API monitor assertions round-trip and API-specific validation cases.
- Added unit coverage for API assertions config transform/compare/marshal behavior.
- Added client unit tests for multipart requests and PSP file upload operations.
- Updated PSP acceptance coverage to exercise image upload via local file paths.

## 1.3.9 — 2025-12-24

### Fixed
- Prevented `config.dns_records` from showing as `(known after apply)` when `http_method_type` is GET/HEAD on HTTP/KEYWORD monitors.

## 1.3.8 — 2025-12-24

### Fixed
- Surface integration creation conflicts (already exists) as diagnostics with API message details instead of raw 409 errors.
- Surface PSP creation access-denied errors (403) with API message details instead of raw HTTP errors.

## 1.3.7 — 2025-12-24

### Fixed
- Normalized monitor `name` and `url` when the API returns HTML-escaped values, avoiding drift and import/update issues.
- Import now correctly handles percent-encoded monitor `name`/`url` values.

### Changed
- Documentation clarifies that `name` and `url` should be written as plain text (no HTML entities).

### Tests
- Added acceptance coverage for importing monitors with encoded `name`/`url`.
- Adjusted monitor acceptance expectations and added unit tests for monitor `name`/`url` normalization.

## 1.3.6 — 2025-12-20

### Fixed
- Stabilized `uptimerobot_psp` attribute handling (including `custom_settings`) to prevent inconsistent API responses causing perpetual diffs.
- Provider now validates `monitor_ids` consistency after apply to prevent drift.
- Various inconsistencies related to `uptimerobot_psp` resource.

### Tests
- Added acceptance coverage for PSP attribute consistency and `custom_settings` stability.

## 1.3.5 — 2025-12-17

### Changed
- **BREAKING:** `keyword_value`, `keyword_type`, and `keyword_case_type` are now only allowed for `type = KEYWORD` monitors. Non-KEYWORD monitors no longer send or retain these fields to prevent drift.
- **BREAKING:** `type = KEYWORD` monitors now require explicitly setting `keyword_case_type` (no implicit defaulting).

### Fixed
- Added `keyword_value` max length validation (≤ 500 characters) to match API constraints.
- Create/update plan validation now requires `keyword_type`, `keyword_case_type`, and `keyword_value` to be set and known for `type = KEYWORD`.
- Port monitor validation behavior was adjusted.
- Validate `url` format for `type = HTTP/KEYWORD` to require an `http://` or `https://` URL, avoiding API-side "Wrong URL or IP" errors for bare hosts.

### Tests
- Consolidated monitor port/validation tests into `monitor_validate_test.go` and removed the dedicated CRUD port-guard test file.
- Added coverage for PORT high-level plan validation and KEYWORD validation edge cases.

## 1.3.4 — 2025-12-16

### Fixed
- State upgrader for `config` block now includes `dns_records` attribute when upgrading from V3/V4 state, fixing "Value Conversion Error" when using `config` with only `ssl_expiration_period_days`
- Plan modifier normalizes partial `config` objects to include all expected attributes

### Tests
- Added unit tests for V3/V4 config state upgrades

## 1.3.3 — 2025-12-11

### Fixed
- Changed field types of `Incident.ID` and `Monitor.LastIncidentID` to string

## 1.3.2 — 2025-12-09

### Added
- DNS configuration comparison and wait logic plus keyword/region checks to reduce drift on monitor updates.
- Maintenance window normalization and day sync to align plans with API behavior.
- PSP handling for API eventual consistency, including waits and monitor ID cleanup.

### Changed
- Increased monitor settle timeouts and added conditional settle logic during updates.
- Adjusted integration name uniqueness and region handling along with broader normalization updates.
- Documentation refreshed (contribution/issue-claiming guidance, monitor count note).

### Fixed
- Validation gaps: unique URL, GA code, `lastincidentid`, and inner config fields.
- PSP monitor ID state handling and computed schema usage; monitor ID eventual-consistency fixes.
- DNS configuration fixes and other minor cleanups.

### Tests/CI
- Hardened monitor acceptance tests (name normalization wrapper, config tweaks, flake mitigations) and validation test adjustments.
- Added gitignore entries for cache/temp Terraform files; toolchain now ignores `.terraformrc`.
- Dependency and CI bumps (`terraform-plugin-log`, `actions/checkout`).

## 1.3.1 — 2025-11-22

### Fixed
- Alert contacts usage on update.
- Grace period checks for non-heartbeat monitors.

### Tests/CI
- Added coverage for alert contacts with missing values.

## 1.3.0 — 2025-11-05

### Added
- Request debug output (enable with `UPTIMEROBOT_DEBUG=1`)
- User-Agent now includes Terraform/OpenTofu version
- DNS monitor configuration
- Client package for API interactions - error handling and retry logic
- Integrations implementation

### Changed
- Wait semantics on **delete** and **update** for PSP and monitors. Automation is now more predictable
- Recreate behavior when **monitor type** changes
- **BREAKING:** Alert contacts validation - `threshold` and `recurrence` are now **required** with no hidden defaults.
- Internal helpers and attribute handling refactor
- Refactored and split whole monitor resource

### Fixed
- Upgrader logic for `config` to avoid false diffs
- Client error handling paths
- Various minor inconsistencies and bugs

### Tests/CI
- Increased test coverage for monitor resource
- Improved test structure and execution

## 1.0.0
Initial release
