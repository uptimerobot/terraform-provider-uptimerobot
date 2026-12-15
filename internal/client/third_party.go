package client

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// ThirdPartyProvider is a catalog entry, identified independently of monitor IDs.
type ThirdPartyProvider struct {
	ID               int64                 `json:"id"`
	Name             string                `json:"name"`
	StatusPageURL    string                `json:"statusPageUrl"`
	State            string                `json:"state"`
	IsTracked        *bool                 `json:"isTracked"`
	MatchedComponent *ThirdPartyComponent  `json:"matchedComponent"`
	Components       []ThirdPartyComponent `json:"components"`
}

type ThirdPartyComponent struct {
	ID     int64  `json:"id"`
	Name   string `json:"name"`
	Status string `json:"status"`
	Global bool   `json:"global"`
	Region *struct {
		Code string `json:"code"`
		Name string `json:"name"`
	} `json:"region"`
	Children []ThirdPartyComponent `json:"children"`
}

func (c *Client) SearchThirdPartyProviders(ctx context.Context, search string) ([]ThirdPartyProvider, error) {
	body, err := c.doRequest(ctx, http.MethodGet, "/third-party-providers?search="+url.QueryEscape(search), nil)
	if err != nil {
		return nil, err
	}
	var response struct {
		Data []ThirdPartyProvider `json:"data"`
	}
	if err := json.Unmarshal(body, &response); err != nil {
		return nil, err
	}
	if response.Data == nil {
		return nil, fmt.Errorf("missing third-party provider search results")
	}
	for _, p := range response.Data {
		if p.ID <= 0 || p.Name == "" || p.IsTracked == nil {
			return nil, fmt.Errorf("invalid third-party provider search result")
		}
		if c := p.MatchedComponent; c != nil && (c.ID <= 0 || c.Name == "") {
			return nil, fmt.Errorf("invalid component match for third-party provider %d", p.ID)
		}
	}
	return response.Data, nil
}

const (
	// A broken upstream may keep issuing new cursors even after the last result.
	maxCatalogPages = 1000
	catalogPageSize = 100
	maxCatalogID    = 1<<53 - 1
)

// ListThirdPartyProviders reads the catalog in ID order, without fetching each service's component tree.
func (c *Client) ListThirdPartyProviders(ctx context.Context) ([]ThirdPartyProvider, error) {
	results := []ThirdPartyProvider{}
	var cursor int64
	for range maxCatalogPages {
		query := url.Values{"limit": {strconv.Itoa(catalogPageSize)}}
		if cursor > 0 {
			query.Set("cursor", strconv.FormatInt(cursor, 10))
		}
		body, err := c.doRequest(ctx, http.MethodGet, "/third-party-providers/catalog?"+query.Encode(), nil)
		if err != nil {
			return nil, err
		}
		rows, next, err := decodeCatalogPage(body, cursor)
		if err != nil {
			return nil, fmt.Errorf("invalid third-party catalog page after %d: %w", cursor, err)
		}
		results = append(results, rows...)
		if next == nil {
			return results, nil
		}
		cursor = *next
	}
	return nil, fmt.Errorf("third-party service catalog exceeded %d pages", maxCatalogPages)
}

func decodeCatalogPage(body []byte, cursor int64) ([]ThirdPartyProvider, *int64, error) {
	var page struct {
		Data         []ThirdPartyProvider `json:"data"`
		NextCursorID json.RawMessage      `json:"nextCursorId"`
	}
	if err := json.Unmarshal(body, &page); err != nil {
		return nil, nil, err
	}
	if page.Data == nil || len(page.Data) > catalogPageSize {
		return nil, nil, fmt.Errorf("expected a data array of at most %d providers", catalogPageSize)
	}
	last := cursor
	for _, p := range page.Data {
		if p.ID <= last || p.ID > maxCatalogID || strings.TrimSpace(p.Name) == "" || p.IsTracked == nil {
			return nil, nil, fmt.Errorf("invalid or out-of-order provider %d", p.ID)
		}
		last = p.ID
	}
	// Only explicit null ends the catalog. Hidden entries may advance the
	// cursor past the last visible provider, even on an empty page.
	var next *int64
	if err := json.Unmarshal(page.NextCursorID, &next); err != nil {
		return nil, nil, fmt.Errorf("missing or invalid nextCursorId: %w", err)
	}
	if next != nil && (*next <= cursor || *next < last || *next > maxCatalogID) {
		return nil, nil, fmt.Errorf("invalid nextCursorId %d", *next)
	}
	return page.Data, next, nil
}

func (c *Client) GetThirdPartyProvider(ctx context.Context, id int64) (*ThirdPartyProvider, error) {
	var p ThirdPartyProvider
	if err := NewBaseCRUDOperations(c, "/third-party-providers").doGet(ctx, id, &p); err != nil {
		return nil, err
	}
	if p.ID != id || p.Name == "" || p.Components == nil {
		return nil, fmt.Errorf("invalid catalog response for third-party provider %d", id)
	}
	return &p, nil
}

type ThirdPartyNotify struct {
	Severity           string `json:"severity"`
	IncrementalUpdates bool   `json:"incrementalUpdates"`
}

type ThirdPartyMonitor struct {
	ID                    int64       `json:"id"`
	GroupID               *int64      `json:"groupId"`
	Type                  MonitorType `json:"type"`
	Created               bool        `json:"created"`
	Name                  string      `json:"friendlyName"`
	URL                   string      `json:"url"`
	AssignedAlertContacts []struct {
		AlertContactID StringOrNumberID `json:"alertContactId"`
		Threshold      *int64           `json:"threshold"`
		Recurrence     *int64           `json:"recurrence"`
	} `json:"assignedAlertContacts"`
	Config struct {
		Service struct {
			ProviderID   int64   `json:"providerId"`
			ComponentIDs []int64 `json:"trackedComponentIds"`
			Notify       struct {
				Severity           string `json:"severity"`
				IncrementalUpdates *bool  `json:"incrementalUpdates"`
			} `json:"notify"`
			MaintenanceNotificationsEnabled *bool  `json:"maintenanceNotificationsEnabled"`
			CurrentState                    string `json:"currentState"`
			NeedsReview                     *bool  `json:"needsReview"`
		} `json:"thirdPartyService"`
	} `json:"config"`
}

// ThirdPartyChanges distinguishes an omitted setting from an explicit clear.
type ThirdPartyChanges struct {
	GroupID                         *int64
	MaintenanceNotificationsEnabled *bool
	ComponentIDs                    *[]int64
	Notify                          *ThirdPartyNotify
	AssignedAlertContacts           *[]AlertContactRequest
}

type thirdPartySettings struct {
	MaintenanceNotificationsEnabled *bool             `json:"maintenanceNotificationsEnabled,omitempty"`
	ProviderID                      int64             `json:"providerId,omitempty"`
	CreateOnly                      bool              `json:"createOnly,omitempty"`
	ComponentIDs                    *[]int64          `json:"trackedComponentIds,omitempty"`
	Notify                          *ThirdPartyNotify `json:"notify,omitempty"`
}

type thirdPartyConfig struct {
	Service thirdPartySettings `json:"thirdPartyService"`
}

type thirdPartyRequest struct {
	GroupID               *int64                 `json:"groupId,omitempty"`
	Type                  MonitorType            `json:"type,omitempty"`
	Config                *thirdPartyConfig      `json:"config,omitempty"`
	AssignedAlertContacts *[]AlertContactRequest `json:"assignedAlertContacts,omitempty"`
}

func (c *Client) CreateThirdPartyMonitor(ctx context.Context, providerID int64, changes ThirdPartyChanges) (*ThirdPartyMonitor, error) {
	req := thirdPartyRequest{
		Type:    MonitorTypeThirdPartyService,
		GroupID: changes.GroupID,
		Config: &thirdPartyConfig{Service: thirdPartySettings{
			ProviderID: providerID, CreateOnly: true, ComponentIDs: changes.ComponentIDs, Notify: changes.Notify,
		}},
		AssignedAlertContacts: changes.AssignedAlertContacts,
	}
	var result ThirdPartyMonitor
	if err := NewBaseCRUDOperations(c, "/monitors").doCreate(ctx, req, &result); err != nil {
		return nil, err
	}
	if !result.Created {
		return nil, fmt.Errorf("the API did not confirm a new third-party monitor for provider %d (returned monitor ID %d). Check API compatibility and inspect the account before importing or retrying", providerID, result.ID)
	}
	return &result, nil
}

func (c *Client) GetThirdPartyMonitor(ctx context.Context, id int64) (*ThirdPartyMonitor, error) {
	var result ThirdPartyMonitor
	if err := NewBaseCRUDOperations(c, "/monitors").doGet(ctx, id, &result); err != nil {
		return nil, err
	}
	return &result, nil
}

func (c *Client) UpdateThirdPartyMonitor(ctx context.Context, id int64, changes ThirdPartyChanges) (*ThirdPartyMonitor, error) {
	req := thirdPartyRequest{GroupID: changes.GroupID, AssignedAlertContacts: changes.AssignedAlertContacts}
	if changes.ComponentIDs != nil || changes.Notify != nil || changes.MaintenanceNotificationsEnabled != nil {
		req.Config = &thirdPartyConfig{Service: thirdPartySettings{
			ComponentIDs:                    changes.ComponentIDs,
			Notify:                          changes.Notify,
			MaintenanceNotificationsEnabled: changes.MaintenanceNotificationsEnabled,
		}}
	}
	var result ThirdPartyMonitor
	if err := NewBaseCRUDOperations(c, "/monitors").doUpdate(ctx, id, req, &result); err != nil {
		return nil, err
	}
	return &result, nil
}
