package client

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

// MonitorType represents the type of monitor.
type MonitorType string

const (
	MonitorTypeHTTP              MonitorType = "HTTP"
	MonitorTypeKeyword           MonitorType = "KEYWORD"
	MonitorTypePing              MonitorType = "PING"
	MonitorTypePort              MonitorType = "PORT"
	MonitorTypeHeartbeat         MonitorType = "HEARTBEAT"
	MonitorTypeDNS               MonitorType = "DNS"
	MonitorTypeAPI               MonitorType = "API"
	MonitorTypeUDP               MonitorType = "UDP"
	MonitorTypeThirdPartyService MonitorType = "THIRD_PARTY_SERVICE"
)

// CreateMonitorRequest represents the request to create a new monitor.
type CreateMonitorRequest struct {
	Name                      string                `json:"friendlyName"`
	URL                       string                `json:"url,omitempty"`
	Type                      MonitorType           `json:"type"`
	Interval                  int                   `json:"interval"`
	Timeout                   *int                  `json:"timeout,omitempty"`
	HTTPAuthType              string                `json:"authType,omitempty"`
	HTTPMethodType            string                `json:"httpMethodType,omitempty"`
	HTTPUsername              string                `json:"httpUsername,omitempty"`
	HTTPPassword              string                `json:"httpPassword,omitempty"`
	Port                      int                   `json:"port,omitempty"`
	PortAlertCondition        string                `json:"portAlertCondition,omitempty"`
	KeywordType               string                `json:"keywordType,omitempty"`
	KeywordValue              string                `json:"keywordValue,omitempty"`
	KeywordCaseType           *int                  `json:"keywordCaseType,omitempty"`
	AssignedAlertContacts     []AlertContactRequest `json:"assignedAlertContacts,omitempty"`
	CheckSSLErrors            *bool                 `json:"checkSSLErrors,omitempty"`
	SSLCheckEnabled           bool                  `json:"sslCheckEnabled,omitempty"`
	CustomHTTPHeaders         map[string]string     `json:"customHttpHeaders,omitempty"`
	CustomFields              map[string]string     `json:"customFields,omitempty"`
	SuccessHTTPResponseCodes  []string              `json:"successHttpResponseCodes,omitempty"`
	MaintenanceWindowIDs      []int64               `json:"maintenanceWindowsIds,omitempty"`
	Tags                      []string              `json:"tagNames"`
	GracePeriod               *int                  `json:"gracePeriod,omitempty"`
	PostValueType             string                `json:"postValueType,omitempty"`
	PostValueData             interface{}           `json:"postValueData,omitempty"`
	SSLExpirationReminder     bool                  `json:"sslExpirationReminder"`
	DomainExpirationReminder  bool                  `json:"domainExpirationReminder"`
	FollowRedirections        bool                  `json:"followRedirections"`
	ResponseTimeThreshold     int                   `json:"responseTimeThreshold,omitempty"`
	ResponseTimeThresholdMode string                `json:"responseTimeThresholdMode,omitempty"`
	RegionalData              string                `json:"regionalData,omitempty"`
	RegionData                *RegionDataRequest    `json:"regionData,omitempty"`
	Config                    *MonitorConfig        `json:"config,omitempty"`
	GroupID                   *int                  `json:"groupId,omitempty"`
}

// UpdateMonitorRequest represents the request to update an existing monitor.
type UpdateMonitorRequest struct {
	Name                      string                 `json:"friendlyName"`
	URL                       string                 `json:"url,omitempty"`
	Type                      MonitorType            `json:"type"`
	Interval                  int                    `json:"interval"`
	Timeout                   *int                   `json:"timeout,omitempty"`
	HTTPAuthType              string                 `json:"authType,omitempty"`
	HTTPMethodType            string                 `json:"httpMethodType,omitempty"`
	HTTPUsername              *string                `json:"httpUsername,omitempty"`
	HTTPPassword              *string                `json:"httpPassword,omitempty"`
	Port                      int                    `json:"port,omitempty"`
	PortAlertCondition        string                 `json:"portAlertCondition,omitempty"`
	KeywordType               string                 `json:"keywordType,omitempty"`
	KeywordValue              string                 `json:"keywordValue,omitempty"`
	KeywordCaseType           *int                   `json:"keywordCaseType,omitempty"`
	AssignedAlertContacts     *[]AlertContactRequest `json:"assignedAlertContacts,omitempty"`
	CheckSSLErrors            *bool                  `json:"checkSSLErrors,omitempty"`
	SSLCheckEnabled           bool                   `json:"sslCheckEnabled,omitempty"`
	CustomHTTPHeaders         *map[string]string     `json:"customHttpHeaders,omitempty"`
	CustomFields              *map[string]string     `json:"customFields,omitempty"`
	SuccessHTTPResponseCodes  *[]string              `json:"successHttpResponseCodes,omitempty"`
	MaintenanceWindowIDs      *[]int64               `json:"maintenanceWindowsIds,omitempty"`
	Tags                      *[]string              `json:"tagNames,omitempty"`
	GracePeriod               *int                   `json:"gracePeriod,omitempty"`
	PostValueType             string                 `json:"postValueType,omitempty"`
	PostValueData             interface{}            `json:"postValueData,omitempty"`
	SSLExpirationReminder     bool                   `json:"sslExpirationReminder"`
	DomainExpirationReminder  bool                   `json:"domainExpirationReminder"`
	FollowRedirections        bool                   `json:"followRedirections"`
	ResponseTimeThreshold     *int                   `json:"responseTimeThreshold,omitempty"`
	ResponseTimeThresholdMode *string                `json:"responseTimeThresholdMode,omitempty"`
	RegionalData              *string                `json:"regionalData,omitempty"`
	RegionData                *RegionDataRequest     `json:"regionData,omitempty"`
	Config                    *MonitorConfig         `json:"config,omitempty"`
	GroupID                   *int                   `json:"groupId,omitempty"`
}

// Monitor represents a monitor.
type Monitor struct {
	Type                     string              `json:"type"`
	Interval                 int                 `json:"interval"`
	SSLBrand                 *string             `json:"sslBrand"`
	SSLExpiryDateTime        *string             `json:"sslExpiryDateTime"`
	DomainExpireDate         *string             `json:"domainExpireDate"`
	CheckSSLErrors           bool                `json:"checkSSLErrors"`
	SSLExpirationReminder    bool                `json:"sslExpirationReminder"`
	DomainExpirationReminder bool                `json:"domainExpirationReminder"`
	FollowRedirections       bool                `json:"followRedirections"`
	AuthType                 string              `json:"authType"`
	HTTPUsername             string              `json:"httpUsername"`
	HTTPPassword             string              `json:"httpPassword"`
	CustomHTTPHeaders        map[string]string   `json:"customHttpHeaders"`
	CustomFields             map[string]string   `json:"customFields"`
	HTTPMethodType           string              `json:"httpMethodType"`
	SuccessHTTPResponseCodes []string            `json:"successHttpResponseCodes"`
	Timeout                  int                 `json:"timeout"`
	PostValueType            *string             `json:"postValueType"`
	PostValueData            json.RawMessage     `json:"postValueData"`
	Port                     *int                `json:"port"`
	PortAlertCondition       *string             `json:"portAlertCondition"`
	GracePeriod              int                 `json:"gracePeriod"`
	KeywordValue             string              `json:"keywordValue"`
	KeywordCaseType          int                 `json:"keywordCaseType"`
	KeywordType              *string             `json:"keywordType"`
	MaintenanceWindows       []MaintenanceWindow `json:"maintenanceWindows"`
	PSPs                     []PSP               `json:"psps"`
	ID                       int64               `json:"id"`
	Name                     string              `json:"friendlyName"`
	Status                   string              `json:"status"`
	URL                      string              `json:"url"`
	CurrentStateDuration     int                 `json:"currentStateDuration"`
	LastIncidentID           StringOrNumberID    `json:"lastIncidentId"`
	UserID                   int64               `json:"userId"`
	Tags                     []Tag               `json:"tags"`
	AssignedAlertContacts    []AlertContact      `json:"assignedAlertContacts"`
	LastIncident             *Incident           `json:"lastIncident"`
	LastDayUptimes           *UptimeStats        `json:"lastDayUptimes"`
	CreateDateTime           string              `json:"createDateTime"`
	APIKey                   string              `json:"apiKey"`
	GroupID                  int64               `json:"groupId"`
	RegionalData             interface{}         `json:"regionalData"`
	ResponseTimeThreshold    int                 `json:"responseTimeThreshold"`
	// ResponseTimeThresholdMode and AutoThresholds are absent from responses that predate automatic thresholds.
	ResponseTimeThresholdMode string                   `json:"responseTimeThresholdMode"`
	AutoThresholds            map[string]AutoThreshold `json:"autoThresholds"`
	Config                    *MonitorConfig           `json:"config"`
}

// AutoThreshold is the state of one region's automatic threshold.
type AutoThreshold struct {
	Status        string `json:"status"`
	ThresholdMs   *int   `json:"thresholdMs"`
	UsualMs       *int   `json:"usualMs"`
	DaysCollected int    `json:"daysCollected"`
}

type Tag struct {
	ID       int64     `json:"id"`
	Name     string    `json:"name"`
	Color    string    `json:"color"`
	Monitors []Monitor `json:"monitors,omitempty"`
}

// AlertContactRequest used in requests and should support omitted values.
type AlertContactRequest struct {
	AlertContactID string `json:"alertContactId"`
	Threshold      *int64 `json:"threshold,omitempty"`
	Recurrence     *int64 `json:"recurrence,omitempty"`
}

type AlertContact struct {
	AlertContactID StringOrNumberID `json:"alertContactId"`
	Threshold      int64            `json:"threshold"`
	Recurrence     int64            `json:"recurrence"`
}

type RegionDataRequest struct {
	Regions        []string        `json:"REGION"`
	RegionsManaged bool            `json:"-"`
	ManualSelected *bool           `json:"MANUAL_SELECTED,omitempty"`
	Thresholds     *map[string]int `json:"THRESHOLD,omitempty"`
}

type MonitorConfig struct {
	SSLExpirationPeriodDays *[]int64              `json:"sslExpirationPeriodDays,omitempty"`
	DNSRecords              *DNSRecords           `json:"dnsRecords,omitempty"`
	APIAssertions           *APIMonitorAssertions `json:"apiAssertions,omitempty"`
	UDP                     *UDPMonitorConfig     `json:"udp,omitempty"`
	IPVersion               *string               `json:"ipVersion,omitempty"`
	ApplicationErrorRetries json.RawMessage       `json:"applicationErrorRetries,omitempty"`
	ClearIPVersion          bool                  `json:"-"`
}

// MarshalJSON sends ipVersion as an explicit null when ClearIPVersion is set.
func (c MonitorConfig) MarshalJSON() ([]byte, error) {
	type monitorConfig MonitorConfig
	if !c.ClearIPVersion || c.IPVersion != nil {
		return json.Marshal(monitorConfig(c))
	}
	return json.Marshal(struct {
		monitorConfig
		IPVersion *string `json:"ipVersion"`
	}{monitorConfig: monitorConfig(c)})
}

type UDPMonitorConfig struct {
	Payload             *string `json:"payload,omitempty"`
	PacketLossThreshold *int64  `json:"packetLossThreshold,omitempty"`
}

type APIMonitorAssertions struct {
	Logic  string                     `json:"logic,omitempty"`
	Checks []APIMonitorAssertionCheck `json:"checks,omitempty"`
}

type APIMonitorAssertionCheck struct {
	Property   string      `json:"property"`
	Comparison string      `json:"comparison"`
	Target     interface{} `json:"-"`

	// TargetPresent preserves the API contract's distinction between an
	// omitted target and an explicit JSON null target.
	TargetPresent bool `json:"-"`
}

// HasTarget reports whether target was present on the wire. Programmatic
// callers that set a non-nil Target remain backwards compatible.
func (c APIMonitorAssertionCheck) HasTarget() bool {
	return c.TargetPresent || c.Target != nil
}

// MarshalJSON keeps omitted target distinct from explicit JSON null.
func (c APIMonitorAssertionCheck) MarshalJSON() ([]byte, error) {
	type checkWithoutTarget struct {
		Property   string `json:"property"`
		Comparison string `json:"comparison"`
	}
	if !c.HasTarget() {
		return json.Marshal(checkWithoutTarget{
			Property:   c.Property,
			Comparison: c.Comparison,
		})
	}

	type checkWithTarget struct {
		Property   string      `json:"property"`
		Comparison string      `json:"comparison"`
		Target     interface{} `json:"target"`
	}
	return json.Marshal(checkWithTarget{
		Property:   c.Property,
		Comparison: c.Comparison,
		Target:     c.Target,
	})
}

// UnmarshalJSON preserves target presence and decodes numbers as json.Number
// so refreshes do not lose their wire representation through float64.
func (c *APIMonitorAssertionCheck) UnmarshalJSON(data []byte) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}

	*c = APIMonitorAssertionCheck{}
	if raw, ok := fields["property"]; ok {
		if err := json.Unmarshal(raw, &c.Property); err != nil {
			return err
		}
	}
	if raw, ok := fields["comparison"]; ok {
		if err := json.Unmarshal(raw, &c.Comparison); err != nil {
			return err
		}
	}
	if raw, ok := fields["target"]; ok {
		c.TargetPresent = true
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.UseNumber()
		if err := decoder.Decode(&c.Target); err != nil {
			return err
		}
	}

	return nil
}

type DNSRecords struct {
	CNAME  *[]string `json:"CNAME,omitempty"`
	MX     *[]string `json:"MX,omitempty"`
	NS     *[]string `json:"NS,omitempty"`
	A      *[]string `json:"A,omitempty"`
	AAAA   *[]string `json:"AAAA,omitempty"`
	TXT    *[]string `json:"TXT,omitempty"`
	SRV    *[]string `json:"SRV,omitempty"`
	PTR    *[]string `json:"PTR,omitempty"`
	SOA    *[]string `json:"SOA,omitempty"`
	SPF    *[]string `json:"SPF,omitempty"`
	DNSKEY *[]string `json:"DNSKEY,omitempty"`
	DS     *[]string `json:"DS,omitempty"`
	NSEC   *[]string `json:"NSEC,omitempty"`
	NSEC3  *[]string `json:"NSEC3,omitempty"`
}

type Incident struct {
	ID        string      `json:"id"`
	Status    interface{} `json:"status"`
	Cause     int         `json:"cause"`
	Reason    string      `json:"reason"`
	StartedAt interface{} `json:"startedAt"`
	Duration  *int        `json:"duration,omitempty"`
}

type UptimeStats struct {
	BucketSize int            `json:"bucketSize"`
	Histogram  []UptimeRecord `json:"histogram"`
}

type UptimeRecord struct {
	Timestamp int     `json:"timestamp"`
	Uptime    float64 `json:"uptime"`
}

// MonitorListResponse represents a paginated monitor list response.
type MonitorListResponse struct {
	Data         []Monitor `json:"data"`
	Monitors     []Monitor `json:"monitors"`
	NextCursorID *int64    `json:"nextCursorId"`
	NextLink     *string   `json:"nextLink"`
}

// MonitorListFilters contains stable filters supported by GET /monitors.
type MonitorListFilters struct {
	Name         string
	URL          string
	Tags         []string
	GroupID      *int64
	CustomFields map[string]string
}

// CreateMonitor creates a new monitor.
func (c *Client) CreateMonitor(ctx context.Context, req *CreateMonitorRequest) (*Monitor, error) {
	base := NewBaseCRUDOperations(c, "/monitors")
	var monitor Monitor
	if err := base.doCreate(ctx, req, &monitor); err != nil {
		return nil, fmt.Errorf("failed to create monitor: %w", err)
	}
	return &monitor, nil
}

// GetMonitor retrieves a monitor by ID.
func (c *Client) GetMonitor(ctx context.Context, id int64) (*Monitor, error) {
	base := NewBaseCRUDOperations(c, "/monitors")
	var monitor Monitor
	if err := base.doGet(ctx, id, &monitor); err != nil {
		// Some legacy monitors can intermittently fail on single-resource endpoint
		// with 5xx while still being returned by list endpoint.
		if status, ok := StatusCode(err); ok && status >= 500 {
			monitors, listErr := c.GetMonitors(ctx)
			if listErr == nil {
				for i := range monitors {
					if monitors[i].ID == id {
						m := monitors[i]
						return &m, nil
					}
				}
				return nil, fmt.Errorf(
					"failed to get monitor: %w (fallback /monitors list succeeded but monitor id %d was not found among %d listed monitors)",
					err,
					id,
					len(monitors),
				)
			}
			return nil, fmt.Errorf(
				"failed to get monitor: %w (fallback /monitors list request also failed: %v)",
				err,
				listErr,
			)
		}
		return nil, fmt.Errorf("failed to get monitor: %w", err)
	}
	return &monitor, nil
}

// ListMonitors lists monitors. If cursorID is nil, the first page is returned.
func (c *Client) ListMonitors(ctx context.Context, cursorID *int64) (*MonitorListResponse, error) {
	return c.ListMonitorsFiltered(ctx, MonitorListFilters{}, cursorID)
}

// ListMonitorsByName lists monitors matching the API name filter. If cursorID is nil, the first page is returned.
func (c *Client) ListMonitorsByName(ctx context.Context, name string, cursorID *int64) (*MonitorListResponse, error) {
	return c.ListMonitorsFiltered(ctx, MonitorListFilters{Name: name}, cursorID)
}

// ListMonitorsFiltered lists monitors matching API-side filters. If cursorID is nil, the first page is returned.
func (c *Client) ListMonitorsFiltered(ctx context.Context, filters MonitorListFilters, cursorID *int64) (*MonitorListResponse, error) {
	path := "/monitors"
	query := url.Values{}
	if cursorID != nil {
		query.Set("cursor", strconv.FormatInt(*cursorID, 10))
	}
	if name := strings.TrimSpace(filters.Name); name != "" {
		query.Set("name", name)
	}
	if urlValue := strings.TrimSpace(filters.URL); urlValue != "" {
		query.Set("url", urlValue)
	}
	if tags := normalizedQueryStrings(filters.Tags); len(tags) > 0 {
		query.Set("tags", strings.Join(tags, ","))
	}
	if filters.GroupID != nil {
		query.Set("groupId", strconv.FormatInt(*filters.GroupID, 10))
	}
	for _, field := range normalizedCustomFieldQuery(filters.CustomFields) {
		query.Add("customField", field)
	}
	if len(query) > 0 {
		path += "?" + query.Encode()
	}

	resp, err := c.doRequest(ctx, "GET", path, nil)
	if err != nil {
		return nil, err
	}

	var response MonitorListResponse
	if err := json.Unmarshal(resp, &response); err != nil {
		return nil, fmt.Errorf("failed to unmarshal monitors response: %v", err)
	}
	if len(response.Data) == 0 && len(response.Monitors) > 0 {
		response.Data = response.Monitors
	}

	return &response, nil
}

// GetMonitors retrieves all monitors.
func (c *Client) GetMonitors(ctx context.Context) ([]Monitor, error) {
	return c.GetMonitorsFiltered(ctx, MonitorListFilters{})
}

// GetMonitorsByName retrieves all monitors matching the API name filter.
func (c *Client) GetMonitorsByName(ctx context.Context, name string) ([]Monitor, error) {
	return c.GetMonitorsFiltered(ctx, MonitorListFilters{Name: name})
}

// GetMonitorsFiltered retrieves all monitors matching API-side filters.
func (c *Client) GetMonitorsFiltered(ctx context.Context, filters MonitorListFilters) ([]Monitor, error) {
	return c.getMonitorPages(ctx, func(ctx context.Context, cursorID *int64) (*MonitorListResponse, error) {
		return c.ListMonitorsFiltered(ctx, filters, cursorID)
	})
}

func normalizedQueryStrings(values []string) []string {
	out := make([]string, 0, len(values))
	seen := make(map[string]struct{}, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		out = append(out, value)
	}
	sort.Strings(out)
	return out
}

func normalizedCustomFieldQuery(fields map[string]string) []string {
	if len(fields) == 0 {
		return nil
	}

	keys := make([]string, 0, len(fields))
	for key := range fields {
		if strings.TrimSpace(key) == "" {
			continue
		}
		keys = append(keys, key)
	}
	sort.Strings(keys)

	out := make([]string, 0, len(keys))
	for _, key := range keys {
		out = append(out, key+":"+fields[key])
	}
	return out
}

func (c *Client) getMonitorPages(ctx context.Context, listPage func(context.Context, *int64) (*MonitorListResponse, error)) ([]Monitor, error) {
	var out []Monitor
	var cursorID *int64
	seenCursors := make(map[int64]struct{})

	const maxPages = 1000
	for page := 0; page < maxPages; page++ {
		resp, err := listPage(ctx, cursorID)
		if err != nil {
			return nil, err
		}

		out = append(out, resp.Data...)

		nextCursorID, err := monitorCursorFromListResponse(resp)
		if err != nil {
			return nil, err
		}
		if nextCursorID == nil {
			return out, nil
		}
		if _, seen := seenCursors[*nextCursorID]; seen {
			return nil, fmt.Errorf("monitors pagination cursor repeated (%d)", *nextCursorID)
		}
		seenCursors[*nextCursorID] = struct{}{}
		cursorID = nextCursorID
	}

	return nil, fmt.Errorf("monitors pagination exceeded %d pages", maxPages)
}

func monitorCursorFromListResponse(resp *MonitorListResponse) (*int64, error) {
	if resp == nil {
		return nil, nil
	}
	if resp.NextCursorID != nil {
		return resp.NextCursorID, nil
	}
	return monitorCursorFromNextLink(resp.NextLink)
}

func monitorCursorFromNextLink(nextLink *string) (*int64, error) {
	if nextLink == nil || strings.TrimSpace(*nextLink) == "" {
		return nil, nil
	}

	parsed, err := url.Parse(*nextLink)
	if err != nil {
		return nil, fmt.Errorf("parse monitors nextLink %q: %w", *nextLink, err)
	}

	rawCursor := parsed.Query().Get("cursor")
	if rawCursor == "" {
		return nil, fmt.Errorf("monitors nextLink %q does not contain a cursor query parameter", *nextLink)
	}

	cursorID, err := strconv.ParseInt(rawCursor, 10, 64)
	if err != nil {
		return nil, fmt.Errorf("parse monitors cursor %q: %w", rawCursor, err)
	}

	return &cursorID, nil
}

// UpdateMonitor updates an existing monitor.
func (c *Client) UpdateMonitor(ctx context.Context, id int64, req *UpdateMonitorRequest) (*Monitor, error) {
	base := NewBaseCRUDOperations(c, "/monitors")
	var monitor Monitor
	if err := base.doUpdate(ctx, id, req, &monitor); err != nil {
		return nil, fmt.Errorf("failed to update monitor: %v", err)
	}
	return &monitor, nil
}

// DeleteMonitor deletes a monitor.
func (c *Client) DeleteMonitor(ctx context.Context, id int64) error {
	return NewBaseCRUDOperations(c, "/monitors").doDelete(ctx, id)
}

// WaitMonitorDeleted waits until GET /monitors/{id} returns 404 or 410.
func (c *Client) WaitMonitorDeleted(ctx context.Context, id int64, timeout time.Duration) error {
	return NewBaseCRUDOperations(c, "/monitors").waitDeleted(ctx, id, timeout)
}

// ResetMonitor resets monitor statistics.
func (c *Client) ResetMonitor(ctx context.Context, id int64) error {
	_, err := c.doRequest(ctx, "POST", fmt.Sprintf("/monitors/%d/reset", id), nil)
	return err
}

// PauseMonitor pauses a monitor by ID.
func (c *Client) PauseMonitor(ctx context.Context, id int64) (*Monitor, error) {
	resp, err := c.doRequest(ctx, "POST", fmt.Sprintf("/monitors/%d/pause", id), map[string]any{})
	if err != nil {
		return nil, fmt.Errorf("failed to pause monitor: %v", err)
	}

	var monitor Monitor
	if err := json.Unmarshal(resp, &monitor); err != nil {
		return nil, fmt.Errorf("failed to unmarshal paused monitor response: %v", err)
	}

	return &monitor, nil
}

// StartMonitor starts a monitor by ID.
func (c *Client) StartMonitor(ctx context.Context, id int64) (*Monitor, error) {
	resp, err := c.doRequest(ctx, "POST", fmt.Sprintf("/monitors/%d/start", id), map[string]any{})
	if err != nil {
		return nil, fmt.Errorf("failed to start monitor: %v", err)
	}

	var monitor Monitor
	if err := json.Unmarshal(resp, &monitor); err != nil {
		return nil, fmt.Errorf("failed to unmarshal started monitor response: %v", err)
	}

	return &monitor, nil
}

// FindExistingMonitorByNameAndURL searches for a monitor with matching name and URL.
func (c *Client) FindExistingMonitorByNameAndURL(ctx context.Context, name, url string) (*Monitor, error) {
	monitors, err := c.GetMonitors(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get monitors: %v", err)
	}

	for _, monitor := range monitors {
		if monitor.Name == name && monitor.URL == url {
			return &monitor, nil
		}
	}

	return nil, nil
}

type StringOrNumberID string

func (s *StringOrNumberID) UnmarshalJSON(b []byte) error {
	b = bytes.TrimSpace(b)
	if len(b) == 0 || bytes.Equal(b, []byte("null")) {
		*s = ""
		return nil
	}
	// if it is a JSON string - "1234"
	if b[0] == '"' {
		var v string
		if err := json.Unmarshal(b, &v); err != nil {
			return err
		}
		*s = StringOrNumberID(v)
		return nil
	}
	// else treat it as a number and stringify
	var n json.Number
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	if err := dec.Decode(&n); err != nil {
		return err
	}
	*s = StringOrNumberID(n.String())
	return nil
}
