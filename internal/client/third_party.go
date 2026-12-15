package client

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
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

// ThirdPartyChanges distinguishes an omitted collection from an explicit clear.
type ThirdPartyChanges struct {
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
	Type                  MonitorType            `json:"type,omitempty"`
	Config                *thirdPartyConfig      `json:"config,omitempty"`
	AssignedAlertContacts *[]AlertContactRequest `json:"assignedAlertContacts,omitempty"`
}

func (c *Client) CreateThirdPartyMonitor(ctx context.Context, providerID int64, changes ThirdPartyChanges) (*ThirdPartyMonitor, error) {
	req := thirdPartyRequest{
		Type: MonitorTypeThirdPartyService,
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
	req := thirdPartyRequest{AssignedAlertContacts: changes.AssignedAlertContacts}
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
