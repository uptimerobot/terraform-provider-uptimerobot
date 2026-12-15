package client

import (
	"io"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestThirdPartyProviderSearch(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		valid      bool
	}{
		{"no matches", `{"data":[]}`, true},
		{"invalid provider", `{"data":[{"name":"Example"}]}`, false},
		{"missing tracked flag", `{"data":[{"id":7,"name":"Example"}]}`, false},
		{"malformed match", `{"data":[{"id":7,"name":"Example","isTracked":true,"matchedComponent":{}}]}`, false},
		{"missing data", `{}`, false},
		{"invalid JSON", `{"data":`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := NewClient("test")
			c.httpClient.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
				require.Equal(t, http.MethodGet, r.Method)
				require.Equal(t, "/v3/third-party-providers", r.URL.Path)
				require.Equal(t, "Query & + / #", r.URL.Query().Get("search"))
				return jsonResponse(http.StatusOK, tc.body), nil
			})
			providers, err := c.SearchThirdPartyProviders(t.Context(), "Query & + / #")
			if tc.valid {
				require.NoError(t, err)
				require.NotNil(t, providers)
				require.Empty(t, providers)
			} else {
				require.Error(t, err)
			}
		})
	}
}

func TestThirdPartyProviderDetail(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		valid      bool
	}{
		{"componentless service", `{"id":7,"name":"Example","components":[]}`, true},
		{"unavailable components", `{"id":7,"name":"Example","components":null}`, false},
		{"wrong ID", `{"id":8,"name":"Example","components":[]}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := NewClient("test")
			c.httpClient.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
				require.Equal(t, "/v3/third-party-providers/7", r.URL.Path)
				return jsonResponse(http.StatusOK, tc.body), nil
			})
			provider, err := c.GetThirdPartyProvider(t.Context(), 7)
			require.Equal(t, tc.valid, err == nil)
			if tc.valid {
				require.NotNil(t, provider.Components)
			}
		})
	}
}

func TestThirdPartyRequestBodies(t *testing.T) {
	contacts := []AlertContactRequest{}
	components := []int64{}
	notify := ThirdPartyNotify{Severity: "none", IncrementalUpdates: false}
	for _, tc := range []struct {
		name, method, want string
		changes            ThirdPartyChanges
	}{
		{"create with explicit settings", http.MethodPost,
			`{"type":"THIRD_PARTY_SERVICE","config":{"thirdPartyService":{"providerId":7,"createOnly":true,"trackedComponentIds":[],"notify":{"severity":"none","incrementalUpdates":false}}},"assignedAlertContacts":[]}`,
			ThirdPartyChanges{ComponentIDs: &components, Notify: &notify, AssignedAlertContacts: &contacts}},
		{"contacts only", http.MethodPatch, `{"assignedAlertContacts":[]}`, ThirdPartyChanges{AssignedAlertContacts: &contacts}},
		{"clear components only", http.MethodPatch, `{"config":{"thirdPartyService":{"trackedComponentIds":[]}}}`, ThirdPartyChanges{ComponentIDs: &components}},
		{"disable alerts only", http.MethodPatch, `{"config":{"thirdPartyService":{"notify":{"severity":"none","incrementalUpdates":false}}}}`, ThirdPartyChanges{Notify: &notify}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := NewClient("test")
			c.httpClient.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
				require.Equal(t, tc.method, r.Method)
				body, err := io.ReadAll(r.Body)
				require.NoError(t, err)
				require.JSONEq(t, tc.want, string(body))
				return jsonResponse(http.StatusOK, `{"created":true,"id":81}`), nil
			})
			var err error
			if tc.method == http.MethodPost {
				_, err = c.CreateThirdPartyMonitor(t.Context(), 7, tc.changes)
			} else {
				_, err = c.UpdateThirdPartyMonitor(t.Context(), 81, tc.changes)
			}
			require.NoError(t, err)
		})
	}
}
