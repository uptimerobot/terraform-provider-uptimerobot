---
page_title: "uptimerobot_monitor Resource - uptimerobot"
subcategory: ""
description: |-
  Manages an UptimeRobot monitor.
---

# uptimerobot_monitor (Resource)

Manages an UptimeRobot monitor.

## Example Usage

### Basic HTTP Monitor

```terraform
resource "uptimerobot_monitor" "website" {
  name     = "My Website"
  type     = "HTTP"
  url      = "https://example.com"
  interval = 300

  # Optional: SSL certificate expiration monitoring
  ssl_expiration_reminder = true

  # Optional: to send reminder on selected days (0...365)
  config = {
    ssl_expiration_period_days = [20, 30, 44, 52, 67]
  }

  # Optional: SSL check errors
  check_ssl_errors = true

  # Optional: Follow HTTP redirects
  follow_redirections = true

  # Optional: Custom timeout (default is 30 seconds)
  timeout = 30

  # Optional: Tags for organization
  tags = ["production", "web"]
}
```

### Pause or Start a Monitor

```terraform
resource "uptimerobot_monitor" "start_stop" {
  name      = "Start Stop Monitor"
  type      = "HTTP"
  url       = "https://example.com/health"
  interval  = 300
  timeout   = 30
  is_paused = true
}
```

### HTTP Monitor with Keyword Checking

```terraform
resource "uptimerobot_monitor" "api_health" {
  name     = "API Health Check"
  type     = "KEYWORD"
  url      = "https://api.example.com/health"
  interval = 60

  # Look for "healthy" in the response
  keyword_type  = "ALERT_EXISTS"
  keyword_value = "healthy"

  # Case insensitive search (default)
  keyword_case_type = "CaseInsensitive"

  # Custom HTTP method
  http_method_type = "GET"

  # Expected HTTP response codes
  success_http_response_codes = ["200", "201"]

  # Custom headers
  custom_http_headers = {
    "Authorization" = "Bearer ${var.api_token}"
    "User-Agent"    = "UptimeRobot-Monitor"
  }

  tags = ["api", "critical"]
}

variable "api_token" {
  description = "API token for some system"
  type        = string
  sensitive   = true
}
```

### HTTP Monitor with Authentication

```terraform
resource "uptimerobot_monitor" "protected_api" {
  name     = "Protected API Endpoint"
  type     = "HTTP"
  url      = "https://api.example.com/protected"
  interval = 300
  timeout  = 30

  # HTTP Basic Authentication
  auth_type     = "HTTP_BASIC"
  http_username = "monitor_user"
  http_password = var.monitor_password

  # Custom HTTP method
  http_method_type = "POST"

  # POST data
  post_value_data = jsonencode({
    action = "health_check"
    source = "uptime_monitor"
  })

  # Custom headers
  custom_http_headers = {
    "Content-Type" = "application/json"
    "X-API-Key"    = var.api_key
  }

  # Expect specific response codes
  success_http_response_codes = ["200", "202"]

  tags = ["api", "authenticated"]
}

variable "monitor_password" {
  description = "Password for monitor authentication"
  type        = string
  sensitive   = true
}

variable "api_key" {
  description = "API key for monitoring"
  type        = string
  sensitive   = true
}
```

Omitting `http_username` or `http_password`, or setting either to `null`, preserves that credential on an existing monitor. This also applies when removing a previously configured credential. Set an explicit empty string to clear a credential.

To disable authentication and clear both stored credentials, update the existing resource with:

```hcl
auth_type     = "NONE"
http_username = ""
http_password = ""
```

Keep `auth_type = "NONE"` to keep authentication disabled: omitting `auth_type` uses the existing default, `HTTP_BASIC`. Setting `NONE` alone preserves stored credentials. After clearing credentials, the empty strings may remain in configuration without causing further changes. Omitting the attributes leaves future external changes unmanaged.

The provider reads usernames from the API to detect drift. Passwords are sensitive and retained in Terraform state after configuration, but are never read back from the API, including during import. Omitting a previously configured password preserves its last known state value; changing a password outside Terraform is not detected. Use `lifecycle.ignore_changes` for externally managed credentials that remain in configuration.

### Port Monitor

```terraform
resource "uptimerobot_monitor" "database_port" {
  name     = "Database Port Check"
  type     = "PORT"
  url      = "db.example.com"
  port     = 5432
  interval = 300

  # Port monitoring timeout
  timeout = 10

  tags = ["database", "infrastructure"]
}

resource "uptimerobot_monitor" "redis_port" {
  name     = "Redis Port Check"
  type     = "PORT"
  url      = "redis.example.com"
  port     = 6379
  interval = 60

  tags = ["redis", "cache"]
}

resource "uptimerobot_monitor" "ssh_port" {
  name     = "SSH Port Check"
  type     = "PORT"
  url      = "server.example.com"
  port     = 22
  interval = 900
  timeout  = 30

  tags = ["ssh", "server"]
}

resource "uptimerobot_monitor" "maintenance_port" {
  name     = "Maintenance Port Watch"
  type     = "PORT"
  url      = "server.example.com"
  port     = 8080
  interval = 300

  # Alert when this port becomes reachable instead of the default
  # behaviour of alerting when it becomes unreachable.
  port_alert_condition = "OPEN"

  tags = ["maintenance"]
}
```

### Ping Monitor

```terraform
resource "uptimerobot_monitor" "server_ping" {
  name     = "Server Ping Check"
  type     = "PING"
  url      = "server.example.com"
  interval = 300

  tags = ["ping", "server", "network"]
}

resource "uptimerobot_monitor" "gateway_ping" {
  name     = "Gateway Ping"
  type     = "PING"
  url      = "gateway.example.com"
  interval = 60

  tags = ["gateway", "critical", "network"]
}
```

### Multi-region Monitor

```terraform
# Requires an account with monitor-location-settings support.
# Accounts without that feature cannot use region_data.
resource "uptimerobot_monitor" "multi_region" {
  name     = "Multi-region Website"
  type     = "HTTP"
  url      = "https://example.com"
  interval = 300
  timeout  = 30

  region_data = {
    regions = ["na", "eu", "as"]

    # For automatic selection, replace this region_data object with:
    # region_data = {
    #   auto_select = true
    # }

    thresholds = {
      na = 3000
      eu = 4000
      as = 6000
    }
  }
}
```

### Monitor Custom Fields

```terraform
resource "uptimerobot_monitor" "metadata" {
  name     = "API health with metadata"
  type     = "HTTP"
  url      = "https://example.com/health"
  interval = 300
  timeout  = 30

  custom_fields = {
    environment = "production"
    team        = "platform"
  }
}
```

### UDP Monitor

```terraform
resource "uptimerobot_monitor" "udp_service" {
  name     = "UDP Service Check"
  type     = "UDP"
  url      = "dns.google"
  port     = 53
  interval = 300

  config = {
    ip_version = "ipv4Only"

    udp = {
      payload               = "ping"
      packet_loss_threshold = 50
    }
  }

  tags = ["udp", "network", "critical"]
}
```

### API Monitor with Assertions

```terraform
resource "uptimerobot_monitor" "api_assertions" {
  name     = "API assertions"
  type     = "API"
  url      = "https://example.com/api/health"
  interval = 300
  timeout  = 30

  config = {
    # API monitors can also force IP family now.
    ip_version = "ipv4Only"

    api_assertions = {
      logic = "AND"
      checks = [
        {
          # jsonencode is decoded once by the provider and sent as a native
          # JSON array. Array order and nested JSON types remain significant.
          property   = "$.expected_items"
          comparison = "equals"
          target = jsonencode([
            {
              status  = "active"
              enabled = true
            },
            "complete",
            null,
          ])
        },
        {
          # An object selected from the response contains this recursive
          # object subset. Nested arrays, when present, still compare exactly.
          property   = "$.metadata"
          comparison = "contains"
          target = jsonencode({
            region = "eu"
            flags = {
              healthy = true
            }
          })
        },
        {
          # An array contains an object only when one element is exactly equal
          # to the target object; this is not object-subset matching.
          property   = "$.items"
          comparison = "contains"
          target = jsonencode({
            status  = "active"
            enabled = true
          })
        },
        {
          property   = "$.items"
          comparison = "length_greater_than"
          target     = jsonencode(0)
        },
        {
          property   = "$.metadata"
          comparison = "is_not_empty"
        },
      ]
    }
  }
}
```

### API Monitor with Null Checks

```terraform
resource "uptimerobot_monitor" "api_assertions_null_checks" {
  name     = "API assertions null checks"
  type     = "API"
  url      = "https://example.com/api/status"
  interval = 300
  timeout  = 30

  config = {
    ip_version = "ipv6Only"

    api_assertions = {
      logic = "AND"
      checks = [
        {
          property   = "$.result.value"
          comparison = "is_not_null"
          # Omit target for no-target comparisons. jsonencode(null) is also valid.
        },
        {
          property   = "$.result.error"
          comparison = "is_null"
          target     = jsonencode(null)
        },
      ]
    }
  }
}
```

## API Assertions v2

`config.api_assertions.checks` is a duplicate-preserving, order-insensitive collection. Reordering checks does not change the monitor, but adding or removing a duplicate does. Between one and five checks are required.

| Property source | Supported comparisons |
| --- | --- |
| JSON body (`$...`) | `equals`, `not_equals`, `contains`, `not_contains`, `greater_than`, `less_than`, `is_null`, `is_not_null`, `is_string`, `is_number`, `is_boolean`, `is_array`, `is_object`, `exists`, `not_exists`, `is_empty`, `is_not_empty`, `length_equals`, `length_not_equals`, `length_greater_than`, `length_less_than` |
| Header (`headers.<name>`) | `equals`, `not_equals`, `contains`, `not_contains`, `is_string`, `exists`, `not_exists` |
| Status (`status_code`) | `equals`, `not_equals`, `greater_than`, `less_than`, `is_number` |
| Raw body (`body`) | `equals`, `not_equals`, `contains`, `not_contains`, `is_string` |

`equals`, `not_equals`, `contains`, `not_contains`, `greater_than`, `less_than`, and the four `length_*` comparisons require a target. Other comparisons require no concrete target; omit it or use `jsonencode(null)`. Parsed JSON-body equality and containment accept non-null scalar, array, and object targets. Structured equality is recursive and type-strict, object key order is ignored, and array order is significant. `is_empty` and `is_not_empty` apply to arrays and objects; `length_*` comparisons count array elements or object keys and require a non-negative safe integer target. Header and raw-body containment remain string-only, and numeric comparisons require numbers.

JSONPath is the documented safe RFC 9535-compatible subset enforced by API Internal, not full RFC 9535. The provider validates the source shape, source/comparison/target matrix, and known limits without parsing or evaluating JSONPath. API errors remain authoritative for selector grammar and the 16-selector depth limit.

Assertion targets are marked sensitive and are redacted in Terraform plans where Terraform supports nested sensitivity. They are still stored in Terraform state. The nested collection can expose its shape, and `property` remains visible for useful diffs; JSONPath filter literals inside `property` are therefore also visible in configuration, plans, and state. Do not put secrets in assertion targets or selectors unless the state backend and all readers are trusted.

The provider does not expose assertion semantics versions, internal check identifiers, or diagnostics in configuration or state. API Internal assigns and preserves semantics versions. Existing legacy configurations and imported API monitors keep their stored semantics when assertions are unchanged; a material assertion edit is validated as v2.

### Alert Contacts Example

```terraform
# Alert Contacts
resource "uptimerobot_monitor" "website_with_contacts" {
  name     = "My Website"
  type     = "HTTP"
  url      = "https://example.com"
  interval = 300
  timeout  = 30

  # Set exact contacts and their semantics
  assigned_alert_contacts = [
    {
      alert_contact_id = "123",
      threshold        = 0,
      recurrence       = 0
    }, # immediate, no repeats
    {
      alert_contact_id = "456",
      threshold        = 3,
      recurrence       = 15
    }, # after 3m, repeat every 15m
  ]
}


# You can also remove alert contacts by omitting the field
# or setting it to null
resource "uptimerobot_monitor" "website_no_contacts" {
  name     = "My Website"
  type     = "HTTP"
  url      = "https://example.com"
  interval = 300
  timeout  = 30

  # No assigned_alert_contacts field = remove all alert contacts
}
```

### Integration Notifications Example

Integrations such as PagerDuty, Slack, webhook, Telegram, Discord, and similar channels are assigned with the same `assigned_alert_contacts` block used for other monitor notification contacts. Use the integration ID as `alert_contact_id`; `threshold` is the delay in minutes before the first notification after the monitor is DOWN, and `recurrence` is the repeat interval in minutes while the incident remains open.

```terraform
data "uptimerobot_integration" "pagerduty" {
  name = "Production PagerDuty"
  type = "pagerduty"
}

resource "uptimerobot_monitor" "website_with_pagerduty" {
  name     = "Example Website"
  type     = "HTTP"
  url      = "https://example.com"
  interval = 300
  timeout  = 30

  assigned_alert_contacts = [
    {
      alert_contact_id = data.uptimerobot_integration.pagerduty.id
      threshold        = 5
      recurrence       = 30
    }
  ]
}
```

### Heartbeat Example

```terraform
resource "uptimerobot_monitor" "heartbeat" {
  name         = "My Service Heartbeat"
  type         = "HEARTBEAT"
  interval     = 300
  grace_period = 900

  # Optional: Tags for organization
  tags = ["production", "web"]
}
# The heartbeat URL is generated by UptimeRobot and available as:
# uptimerobot_monitor.heartbeat.url
```

For `HEARTBEAT` monitors, omit `url`. UptimeRobot generates the heartbeat URL and the provider stores it in state after create or import. Do not set an arbitrary URL, full heartbeat URL, or heartbeat key in configuration.

### Config Example

```terraform
# Set specific days for SSL expiration period days
resource "uptimerobot_monitor" "set_days" {
  name     = "HTTP SSL set days"
  type     = "HTTP"
  url      = "https://example.com"
  interval = 300

  config = {
    ssl_expiration_period_days = [3, 5, 30, 69] # max 10 items in range 0..365
  }
}

# Preserve remote values but manage the block. Nothing will be sent
resource "uptimerobot_monitor" "preserve" {
  name     = "DNS preserve"
  type     = "DNS"
  url      = "example.com"
  interval = 300

  # Empty block present - provider will read current remote values into state
  # but does NOT update the server
  config = {}
}

# Clear days on server - send an explicit empty list
resource "uptimerobot_monitor" "clear" {
  name     = "HTTP SSL clear"
  type     = "HTTP"
  url      = "https://example.com"
  interval = 300

  config = {
    ssl_expiration_period_days = [] # empty list means clear on server
  }
}

# UI-managed SSL days. Ignore drift if management is preferred via dashboard
resource "uptimerobot_monitor" "ui_driven_ssl" {
  name     = "UI-driven HTTP SSL days"
  type     = "HTTP"
  url      = "https://example.com"
  interval = 300

  lifecycle {
    ignore_changes = [config]
  }

  # Optional to keep an empty block so Terraform will mirror current remote values
  # into state without changing them
  config = {}
}

# HTTP monitor with forced IPv4
resource "uptimerobot_monitor" "ipv4_only" {
  name     = "HTTP IPv4 only"
  type     = "HTTP"
  url      = "https://example.com/health"
  interval = 300

  config = {
    ip_version = "ipv4Only"
  }
}

# KEYWORD monitor with forced IPv6
resource "uptimerobot_monitor" "ipv6_only_keyword" {
  name              = "Keyword IPv6 only"
  type              = "KEYWORD"
  url               = "https://example.com/status"
  interval          = 300
  keyword_type      = "ALERT_EXISTS"
  keyword_case_type = "CaseInsensitive"
  keyword_value     = "ok"

  config = {
    ip_version = "ipv6Only"
  }
}

# PING monitor with forced IPv4
resource "uptimerobot_monitor" "ipv4_only_ping" {
  name     = "Ping IPv4 only"
  type     = "PING"
  url      = "example.com"
  interval = 300

  config = {
    ip_version = "ipv4Only"
  }
}

# PORT monitor with forced IPv6
resource "uptimerobot_monitor" "ipv6_only_port" {
  name     = "Port IPv6 only"
  type     = "PORT"
  url      = "example.com"
  port     = 443
  interval = 300

  config = {
    ip_version = "ipv6Only"
  }
}

# HTTP monitor with explicit application-error retry budget (0..3). Set to null to clear.
resource "uptimerobot_monitor" "tight_app_retry" {
  name     = "Strict app-error retries"
  type     = "HTTP"
  url      = "https://example.com/health"
  interval = 300

  config = {
    application_error_retries = 0
  }
}

# DNS monitor - manage DNS record lists. Only for type=DNS.
resource "uptimerobot_monitor" "dns_records" {
  name     = "example.org DNS"
  type     = "DNS"
  url      = "example.org"
  interval = 300

  config = {
    dns_records = {
      # Provide only record lists you want to manage.
      # Omit an attribute to preserve it on the server; set [] to clear it.
      a     = ["93.184.216.34"]
      cname = [] # clear on server
    }
  }
}

# DNS on CREATE - config is required, even when using defaults
resource "uptimerobot_monitor" "dns" {
  name     = "example.org DNS (create)"
  type     = "DNS"
  url      = "example.org"
  interval = 300

  config = {}
}

# DNS on UPDATE - to preserve server values, omit the config block entirely
resource "uptimerobot_monitor" "dns_preserve" {
  name     = "example.org DNS (preserve)"
  type     = "DNS"
  url      = "example.org"
  interval = 300

  # No config block - provider will preserves server-side DNS records
}

# API monitor with assertions
resource "uptimerobot_monitor" "api_assertions" {
  name     = "API assertions"
  type     = "API"
  url      = "https://example.com/api/health"
  interval = 300
  timeout  = 30

  config = {
    ip_version = "ipv4Only"

    api_assertions = {
      logic = "AND"
      checks = [
        {
          property   = "$.status"
          comparison = "equals"
          target     = jsonencode("ok")
        },
        {
          property   = "$.count"
          comparison = "greater_than"
          target     = jsonencode(0)
        },
      ]
    }
  }
}

# API monitor with null checks (target omitted for is_null/is_not_null)
resource "uptimerobot_monitor" "api_assertions_null_checks" {
  name     = "API assertions null checks"
  type     = "API"
  url      = "https://example.com/api/status"
  interval = 300
  timeout  = 30

  config = {
    ip_version = "ipv6Only"

    api_assertions = {
      logic = "AND"
      checks = [
        {
          property   = "$.result.value"
          comparison = "is_not_null"
        },
        {
          property   = "$.result.error"
          comparison = "is_null"
        },
      ]
    }
  }
}

# UDP monitor with config.udp
resource "uptimerobot_monitor" "udp_monitor" {
  name     = "UDP monitor"
  type     = "UDP"
  url      = "example.com"
  port     = 53
  interval = 300

  config = {
    ip_version = "ipv4Only"

    udp = {
      payload               = "ping"
      packet_loss_threshold = 50
    }
  }
}
```

## Monitor Types

- `HTTP` — HTTP(s) monitoring
- `KEYWORD` — Keyword monitoring (searches for specific text)
- `PING` — Ping monitoring
- `PORT` — Port monitoring
- `HEARTBEAT` — Heartbeat monitoring
- `DNS` — DNS record monitoring
- `API` — API assertions monitoring
- `UDP` — UDP packet monitoring

## Intervals

Common monitoring intervals:
- `60` - Every minute
- `300` - Every 5 minutes (recommended)
- `600` - Every 10 minutes
- `900` - Every 15 minutes
- `1800` - Every 30 minutes
- `3600` - Every hour

## Import

Before running `terraform import`, add an `uptimerobot_monitor` resource block at the address you want to use. Import the monitor by its numeric ID, then adjust the block to match its settings and run `terraform plan` to review any differences.

Use `uptimerobot_third_party_monitor` for third-party service monitors. If you imported one with an earlier provider version, see [Remove a previous third-party import](#remove-a-previous-third-party-import).

For a resource block named `example`, use the following command.

```bash
terraform import uptimerobot_monitor.example 800123456
```

If your monitor resource uses `for_each`, import with the keyed address.

```bash
terraform import 'uptimerobot_monitor.monitors["www_production"]' 800123456
```

## Remove a previous third-party import

To leave the remote monitor running, remove only its Terraform binding.

1. Verify the monitor ID in UptimeRobot. In the correct workspace, use `terraform state list -id=800123456` with that ID to find the full instance address. Include every module path, key and index.
2. Update the configuration to exclude only this instance. For `for_each`, remove just its key from the collection. For a shared module, adjust the inputs for the affected module instance. For `count`, preserve the addresses of the remaining monitors or explicitly map any index changes. Remove a resource block only if it manages this monitor alone.
3. Preview the state change using the exact address. For example, the following command targets one monitor inside one module instance.

```bash
terraform state rm -dry-run 'module.status["prod"].uptimerobot_monitor.monitors["vendor"]'
```

Confirm that the preview selects only the intended monitor. Then repeat the command without `-dry-run`. To manage the same monitor in Terraform, add an `uptimerobot_third_party_monitor` block with its catalog `provider_id`, then import its existing monitor ID at the new address.

```bash
terraform import uptimerobot_third_party_monitor.example 800123456
```

Run `terraform plan` after the import or after removing the old binding if you want to leave the monitor unmanaged. Check that Terraform will neither recreate the third-party monitor nor replace or destroy other monitors before applying any changes.

<!-- schema generated by tfplugindocs -->
## Schema

### Required

- `interval` (Number) Interval for the monitoring check (in seconds). HEARTBEAT monitors support at most 2678400 seconds (31 days).
- `name` (String) Tip: Write names as plain text (do not use HTML entities like `&amp;`). UptimeRobot may return HTML-escaped values; the provider normalizes them to plain text on read/import.
- `type` (String) Type of the monitor (HTTP, KEYWORD, PING, PORT, HEARTBEAT, DNS, API, UDP)

### Optional

- `assigned_alert_contacts` (Attributes Set) Alert contacts and integrations assigned to this monitor.

**Semantics**
- Terraform sends exactly what you specify; the provider does not inject hidden defaults.
- Each notification method has its own alert-contact id. For example, email and iOS mobile push are separate ids; include every id returned by `GET /user/alert-contacts` that should be checked for the monitor.
- Integrations such as PagerDuty, Slack, webhook, Telegram, Discord, and similar channels are assigned here too. Use the integration ID as `alert_contact_id`; `threshold` is the delay in minutes before the first notification after the monitor is DOWN, and `recurrence` is the repeat interval in minutes while the incident remains open.
- **Free plan**: set `threshold = 0`, `recurrence = 0`.
- **Paid plans**: any non-negative minutes for both fields. (see [below for nested schema](#nestedatt--assigned_alert_contacts))
- `auth_type` (String) Authentication type. Allowed: NONE, HTTP_BASIC, DIGEST, BEARER.
- `check_ssl_errors` (Boolean) If true, monitor checks SSL certificate errors (hostname mismatch, invalid chain, etc.).
- `config` (Attributes) Advanced monitor configuration.

**Semantics**
- **Omit** the block → **preserve** remote values (no change). *(Exception: DNS/API on create require `config`.)*
- `config = {}` (empty block) → treat as **managed but keep** current remote values.
- `ssl_expiration_period_days = []` → **clear** days on the server; non-empty list sets exactly those days (max 10).
- Omit `ip_version` to preserve the remote value; set `ip_version = ""` to clear it and return to the API default dual-stack behavior.
- Omit `application_error_retries` to preserve the remote value; set `application_error_retries = null` to clear the remote override so the API applies its own default. Connection errors always retry (this setting only governs application/content failures).

**Validation**
- For `type = "DNS"` on create, `config` is required (use `config = {}` for defaults).
- For `type = "API"` on create, set `config.api_assertions` with `logic` and 1-5 `checks`.
- `dns_records` is only valid for DNS monitors.
- `config.ssl_expiration_period_days` is only valid for HTTP/KEYWORD/API monitors.
- `ip_version` is only valid for HTTP/KEYWORD/PING/PORT/API/UDP monitors.
- `config.api_assertions` is only valid for API monitors.
- `config.udp` is only valid for UDP monitors.
- `config.application_error_retries` is only valid for HTTP/KEYWORD/API monitors and must be 0..3.
- Top-level `ssl_expiration_reminder` and `check_ssl_errors` are valid for HTTPS URLs on HTTP/KEYWORD/API monitors. (see [below for nested schema](#nestedatt--config))
- `custom_fields` (Map of String) Custom key-value metadata for the monitor.

- Max 20 keys.
- Keys may contain letters, numbers, underscores, and hyphens, up to 64 characters.
- Values may be up to 255 characters.
- Omit the attribute to leave custom fields unmanaged. Set `{}` to clear managed custom fields.
- `custom_http_headers` (Map of String) Custom HTTP headers as key:value. **Keys are case-insensitive.** The provider normalizes keys to **lower-case** on read and during planning to avoid false diffs. Tip: add keys in lower-case (e.g., `"content-type" = "application/json"`).
- `domain_expiration_reminder` (Boolean) Whether to enable domain expiration reminders
- `follow_redirections` (Boolean) Whether to follow redirections
- `grace_period` (Number) The grace period (in seconds). Only for HEARTBEAT monitors
- `group_id` (Number) Monitor group ID to assign monitor to. Use 0 for default group.
- `http_method_type` (String) The HTTP method type (HEAD, GET, POST, PUT, PATCH, DELETE, OPTIONS, QUERY). HEAD is not supported for API monitors; use HTTP monitors for status/header-only HEAD checks.
- `http_password` (String, Sensitive) The password for HTTP authentication. Omit or set null to preserve the remote password; set an empty string to clear it. The provider retains configured passwords in state but does not read passwords from the API.
- `http_username` (String) The username for HTTP authentication. Omit or set null to preserve the remote username; set an empty string to clear it.
- `is_paused` (Boolean) Controls monitor run state. Set true to pause, false to start. Omit to preserve remote state (unmanaged).
- `keyword_case_type` (String) Case sensitivity for keyword. One of: CaseSensitive, CaseInsensitive. Omit to leave server as-is.
- `keyword_type` (String) The type of keyword check (ALERT_EXISTS, ALERT_NOT_EXISTS)
- `keyword_value` (String) The keyword to search for
- `maintenance_window_ids` (Set of Number) Omit maintenance_window_ids or set it to null to preserve existing maintenance windows on update.
					To clear maintenance windows, set maintenance_window_ids = []. To manage them, set the exact IDs.
- `port` (Number) The port to monitor
- `port_alert_condition` (String) Condition that triggers an alert for PORT monitors: CLOSED (default) alerts when the port becomes unreachable, OPEN alerts when the port becomes reachable. Only valid when type = "PORT".
- `post_value_data` (String) JSON body (use jsonencode). Mutually exclusive with post_value_kv.
- `post_value_kv` (Map of String) Key/Value body for application/x-www-form-urlencoded. Mutually exclusive with post_value_data.
- `region_data` (Attributes) Multi-region monitor settings. Uses the API v3 `regionData` object.

- `regions` selects the active monitoring regions: `na`, `eu`, `as`, `oc`. Required unless `auto_select` is `true`.
- `auto_select` lets UptimeRobot choose the monitoring region automatically. When `true`, `regions` can be omitted and the provider sends the API-required carrier region without managing it. When omitted or `false`, configured `regions` are used as manually selected regions.
- `thresholds` optionally sets per-region response-time thresholds in milliseconds. Keys must use the exact lowercase codes `na`, `eu`, `as`, or `oc`, without whitespace, and must be selected regions. Values must be between `0` and `60000`. (see [below for nested schema](#nestedatt--region_data))
- `regional_data` (String, Deprecated) Legacy single region for monitoring: na (North America), eu (Europe), as (Asia), oc (Oceania). Use region_data for new multi-region monitor settings.
- `response_time_threshold` (Number) Response time threshold in milliseconds. Response time over this threshold will trigger an incident
- `response_time_threshold_mode` (String) How the response time threshold is set: `off`, `manual` or `auto`.

- `auto` lets UptimeRobot derive a threshold for each region from that region's own response time history and keep it up to date. It requires slow response alert access and automatic thresholds enabled for the account; otherwise the API rejects the apply. Upgrading the provider does not enable this account feature. `response_time_threshold` and `region_data.thresholds` must not be set, and the computed `auto_thresholds` shows the state of each region. A region without enough history yet is still learning and sends no slow response alerts.
- `manual` uses the thresholds you set in `response_time_threshold` or `region_data.thresholds`, and needs at least one positive value. When you switch a monitor from `auto` to `manual`, set a threshold for every selected region: regions without one get a default. For automatically selected regions, omit `region_data.thresholds` and use `response_time_threshold`; an explicitly empty map would conflict with the thresholds the API fills.
- `off` disables slow response alerts. `region_data.thresholds` must then be empty or unset, and zero values are refused too.

`auto` and `manual` are not available for HEARTBEAT, DNS and VISUAL_COMPARISON monitors, which have no slow response alert. With `auto`, `region_data.thresholds` must not be set at all, not even as an empty map. When omitted, the mode is unmanaged: the monitor keeps its mode, except that a positive `response_time_threshold` or `region_data.thresholds` value switches a monitor in `auto` to `manual`, so a configuration that sets `response_time_threshold` on a monitor that was switched to `auto` outside Terraform changes it back to `manual` on the next apply.
- `ssl_expiration_reminder` (Boolean) Whether to enable SSL expiration reminders
- `success_http_response_codes` (Set of String) The expected HTTP response codes. If not set API applies defaults.
- `tags` (Set of String) Tags for the monitor. Must be lowercase. Duplicates are removed by set semantics.
- `timeout` (Number) Timeout for the check (in seconds). Not applicable for HEARTBEAT; ignored for DNS. If omitted, default value 30 is used.
- `url` (String) For **HEARTBEAT**, omit `url` and read the generated URL from state after creation or import. All other monitor types require `url`.

  For **PING**, **PORT** and **UDP**, use a bare hostname or IP address. UptimeRobot ignores the scheme, path, query and fragment. For example, `https://example.com/health` checks only the host `example.com`. The provider warns at plan time when it ignores URL components. An inline port is part of the stored target. Set `port` separately for **PORT** and **UDP** to select the port to check.

  The provider preserves equivalent configured URLs in state. When either URL has a scheme, the provider ignores ASCII host case. Two bare hosts are compared exactly. For **HTTP**, **KEYWORD** and **API**, path, query and userinfo case remains significant. Use a lowercase scheme and ASCII host to avoid a case warning.

  Write `url` as plain text. Use `&` instead of `&amp;`. The provider decodes HTML entities returned by UptimeRobot on read and import.

### Read-Only

- `auto_thresholds` (Attributes Map) The state of each region's automatic threshold, keyed by region code. Empty unless `response_time_threshold_mode` is `auto`. (see [below for nested schema](#nestedatt--auto_thresholds))
- `id` (String) Monitor ID
- `post_value_type` (String) Computed body type used by UptimeRobot when sending the monitor request. Set automatically to RAW_JSON or KEY_VALUE.
- `status` (String) Status of the monitor

<a id="nestedatt--assigned_alert_contacts"></a>
### Nested Schema for `assigned_alert_contacts`

Required:

- `alert_contact_id` (String)
- `recurrence` (Number) Repeat interval (in minutes) for subsequent notifications **while the incident lasts**.

- **Required by the API**
- `0` = no repeat (single notification)
- Any non-negative integer (minutes) on paid plans
- `threshold` (Number) Delay (in minutes) **after the monitor is DOWN** before notifying this contact.

- **Required by the API**
- `0` = notify immediately (Free plan must use `0`)
- Any non-negative integer (minutes) on paid plans


<a id="nestedatt--config"></a>
### Nested Schema for `config`

Optional:

- `api_assertions` (Attributes) API monitor assertion rules. Supported only for type=API. API Internal assigns assertion semantics; the provider never stores internal semantics metadata. (see [below for nested schema](#nestedatt--config--api_assertions))
- `application_error_retries` (Number) Number of additional retries before declaring an application or content failure (response status, body assertion, keyword, etc.) for `HTTP`, `KEYWORD`, and `API` monitors. Connection errors (DNS, TCP, TLS, timeouts) are unaffected and always retry.

- Allowed range: `0..3`.
- Omit the attribute → **preserve** the remote value.
- Set to `null` → **clear** the override; the API applies its own default.
- `dns_records` (Attributes) DNS record lists for DNS monitors. If present on non-DNS types, validation fails. (see [below for nested schema](#nestedatt--config--dns_records))
- `ip_version` (String) IP family selection for HTTP/KEYWORD/PING/PORT/API/UDP monitors. Use ipv4Only or ipv6Only. Set empty string to clear and fall back to API default behavior.
- `ssl_expiration_period_days` (Set of Number) Reminder days before SSL expiry (0..365). Max 10 items.

- Omit the attribute → **preserve** remote values.
- Empty set `[]` → **clear** values on server.
Supported when `type = "HTTP"`, `"KEYWORD"`, or `"API"`.
- `udp` (Attributes) UDP monitor configuration. Supported only for type=UDP. (see [below for nested schema](#nestedatt--config--udp))

<a id="nestedatt--config--api_assertions"></a>
### Nested Schema for `config.api_assertions`

Optional:

- `checks` (Attributes List) Duplicate-preserving, order-insensitive assertion checks. Reordering checks alone has no semantic effect. (see [below for nested schema](#nestedatt--config--api_assertions--checks))
- `logic` (String) How checks are combined. Allowed: AND, OR.

<a id="nestedatt--config--api_assertions--checks"></a>
### Nested Schema for `config.api_assertions.checks`

Required:

- `comparison` (String) Comparison operator. Availability depends on the property source.
- `property` (String) Assertion source and selector: safe Core JSONPath beginning with $, headers.<name>, status_code, or body.

Optional:

- `target` (String, Sensitive) Optional target as JSON. Use jsonencode(...) for strings, numbers, booleans, arrays, objects, or explicit null. Arrays and objects are supported for body-JSON equality and containment. Targets are redacted in plans, but remain stored in Terraform state; selector/property values are not sensitive.



<a id="nestedatt--config--dns_records"></a>
### Nested Schema for `config.dns_records`

Optional:

- `a` (Set of String)
- `aaaa` (Set of String)
- `cname` (Set of String)
- `dnskey` (Set of String)
- `ds` (Set of String)
- `mx` (Set of String)
- `ns` (Set of String)
- `nsec` (Set of String)
- `nsec3` (Set of String)
- `ptr` (Set of String)
- `soa` (Set of String)
- `spf` (Set of String)
- `srv` (Set of String)
- `txt` (Set of String)


<a id="nestedatt--config--udp"></a>
### Nested Schema for `config.udp`

Optional:

- `packet_loss_threshold` (Number) Packet loss threshold percentage.
- `payload` (String) Optional UDP payload to send, up to 1000 characters. A value that starts with `0x` followed by an even number of hex digits (case-insensitive) is sent as raw bytes; for example, `0x33444333` sends the bytes `33 44 43 33`. Any other value, including `0x` with odd-length or non-hex digits, is sent as text.



<a id="nestedatt--region_data"></a>
### Nested Schema for `region_data`

Optional:

- `auto_select` (Boolean) When true, UptimeRobot automatically chooses the monitoring region. Regions can be omitted in this mode. When omitted or false, configured regions are used as manually selected regions.
- `regions` (Set of String) Active monitoring regions: na (North America), eu (Europe), as (Asia), oc (Oceania). Required unless auto_select is true.
- `thresholds` (Map of Number) Optional per-region response-time thresholds in milliseconds. Keys must be exactly na, eu, as, or oc (lowercase, without whitespace) and must be selected regions.


<a id="nestedatt--auto_thresholds"></a>
### Nested Schema for `auto_thresholds`

Read-Only:

- `days_collected` (Number) Days of response time history collected so far, up to the seven needed.
- `status` (String) learning (not enough history yet, no slow response alerts from this region), ready, or stale (the last threshold is kept because no recent data came in).
- `threshold_ms` (Number) The threshold in effect in milliseconds. Null while the region is learning.
- `usual_ms` (Number) The usual response time of the region in milliseconds. Null while the region is learning.
