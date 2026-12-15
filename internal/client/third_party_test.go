package client

import (
	"fmt"
	"io"
	"net/http"
	"strings"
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
	group, ungroup := int64(21), int64(0)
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
		{"create in group", http.MethodPost, `{"type":"THIRD_PARTY_SERVICE","groupId":21,"config":{"thirdPartyService":{"providerId":7,"createOnly":true}}}`, ThirdPartyChanges{GroupID: &group}},
		{"create in default group", http.MethodPost, `{"type":"THIRD_PARTY_SERVICE","groupId":0,"config":{"thirdPartyService":{"providerId":7,"createOnly":true}}}`, ThirdPartyChanges{GroupID: &ungroup}},
		{"move", http.MethodPatch, `{"groupId":21}`, ThirdPartyChanges{GroupID: &group}},
		{"ungroup", http.MethodPatch, `{"groupId":0}`, ThirdPartyChanges{GroupID: &ungroup}},
		{"ungroup and clear components", http.MethodPatch, `{"groupId":0,"config":{"thirdPartyService":{"trackedComponentIds":[]}}}`, ThirdPartyChanges{GroupID: &ungroup, ComponentIDs: &components}},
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

func TestListThirdPartyProviders(t *testing.T) {
	c := NewClient("test")
	var requests int
	c.httpClient.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		requests++
		require.Equal(t, http.MethodGet, r.Method)
		require.Equal(t, "/v3/third-party-providers/catalog", r.URL.Path)
		require.Equal(t, "100", r.URL.Query().Get("limit"))
		require.False(t, r.URL.Query().Has("search"))
		switch requests {
		case 1:
			require.False(t, r.URL.Query().Has("cursor"))
			return jsonResponse(http.StatusOK, `{"data":[{"id":7,"name":"First","isTracked":true}],"nextCursorId":8}`), nil
		case 2:
			require.Equal(t, "8", r.URL.Query().Get("cursor"))
			return jsonResponse(http.StatusOK, `{"data":[],"nextCursorId":10}`), nil
		default:
			require.Equal(t, 3, requests)
			require.Equal(t, "10", r.URL.Query().Get("cursor"))
			return jsonResponse(http.StatusOK, `{"data":[{"id":11,"name":"Last","isTracked":false}],"nextCursorId":null}`), nil
		}
	})
	results, err := c.ListThirdPartyProviders(t.Context())
	require.NoError(t, err)
	require.Len(t, results, 2)
	require.Equal(t, int64(7), results[0].ID)
	require.Equal(t, int64(11), results[1].ID)
}

func TestCatalogRejectsIncompleteResults(t *testing.T) {
	rows := make([]string, catalogPageSize+1)
	for i := range rows {
		rows[i] = fmt.Sprintf(`{"id":%d,"name":"Next","isTracked":true}`, 8+i)
	}
	for _, tc := range []struct{ name, reply string }{
		{"missing data", `{"nextCursorId":null}`},
		{"missing end marker", `{"data":[]}`},
		{"oversized page", `{"data":[` + strings.Join(rows, ",") + `],"nextCursorId":null}`},
		{"invalid page", `{"data":null,"nextCursorId":null}`},
		{"non-numeric cursor", `{"data":[],"nextCursorId":"12"}`},
		{"non-advancing cursor", `{"data":[],"nextCursorId":7}`},
		{"backward cursor", `{"data":[],"nextCursorId":6}`},
		{"cursor behind provider", `{"data":[{"id":9,"name":"Next","isTracked":false}],"nextCursorId":8}`},
		{"duplicate provider", `{"data":[{"id":7,"name":"First","isTracked":true}],"nextCursorId":null}`},
		{"unsorted providers", `{"data":[{"id":9,"name":"Second","isTracked":true},{"id":8,"name":"First","isTracked":true}],"nextCursorId":null}`},
		{"blank name", `{"data":[{"id":9,"name":"  ","isTracked":true}],"nextCursorId":null}`},
		{"missing tracking flag", `{"data":[{"id":9,"name":"Next"}],"nextCursorId":null}`},
		{"unsafe id", `{"data":[{"id":9007199254740992,"name":"Next","isTracked":true}],"nextCursorId":null}`},
		{"invalid JSON", `{"data":`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := NewClient("test")
			var requests int
			c.httpClient.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
				requests++
				if requests == 1 {
					return jsonResponse(http.StatusOK, `{"data":[{"id":7,"name":"First","isTracked":true}],"nextCursorId":7}`), nil
				}
				require.Equal(t, 2, requests)
				return jsonResponse(http.StatusOK, tc.reply), nil
			})
			results, err := c.ListThirdPartyProviders(t.Context())
			require.Error(t, err)
			require.Nil(t, results)
			require.Equal(t, 2, requests)
		})
	}
}

func TestCatalogFailsOnLaterRequestError(t *testing.T) {
	c := NewClient("test")
	c.httpClient.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if !r.URL.Query().Has("cursor") {
			return jsonResponse(http.StatusOK, `{"data":[{"id":7,"name":"First","isTracked":true}],"nextCursorId":7}`), nil
		}
		return jsonResponse(http.StatusForbidden, `{"message":"Forbidden"}`), nil
	})
	results, err := c.ListThirdPartyProviders(t.Context())
	require.Error(t, err)
	require.Nil(t, results)
}

func TestCatalogPageBound(t *testing.T) {
	c := NewClient("test")
	var requests int
	c.httpClient.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		requests++
		require.LessOrEqual(t, requests, maxCatalogPages)
		return jsonResponse(http.StatusOK, fmt.Sprintf(`{"data":[],"nextCursorId":%d}`, requests)), nil
	})
	results, err := c.ListThirdPartyProviders(t.Context())
	require.ErrorContains(t, err, "pages")
	require.Nil(t, results)
}

func TestCatalogEmpty(t *testing.T) {
	c := NewClient("test")
	c.httpClient.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		return jsonResponse(http.StatusOK, `{"data":[],"nextCursorId":null}`), nil
	})
	results, err := c.ListThirdPartyProviders(t.Context())
	require.NoError(t, err)
	require.NotNil(t, results)
	require.Empty(t, results)
}
