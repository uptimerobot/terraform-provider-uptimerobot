//go:build acceptance

package thirdparty_test

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/uptimerobot/terraform-provider-uptimerobot/internal/provider/acctest"
)

const monitorAddress = "uptimerobot_third_party_monitor.example"

const (
	defaultAlerts = `[{"alertContactId":19,"threshold":0,"recurrence":0}]`
	chosenAlerts  = `[{"alertContactId":"42","threshold":2,"recurrence":0}]`
	notifyAll     = `{"severity":"all","incrementalUpdates":false}`
	notifyMajor   = `{"severity":"major","incrementalUpdates":true}`
)

// Use an independent wire fixture so unexpected PATCH fields fail the test.
func monitorJSON(id, provider int, components, alerts, notify string) string {
	return fmt.Sprintf(`{"id":%d,"type":"THIRD_PARTY_SERVICE","friendlyName":"Example","url":"https://status.example.com",
 "assignedAlertContacts":%s,"config":{"thirdPartyService":{"providerId":%d,"trackedComponentIds":%s,"notify":%s,
 "maintenanceNotificationsEnabled":true,"needsReview":false,"currentState":"operational"}}}`, id, alerts, provider, components, notify)
}

type change struct{ method, path, body, result string }

type catalogAPI struct {
	t              *testing.T
	mu             sync.Mutex
	writes         []change
	current, stale string
	pending        bool
}

func (api *catalogAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	api.mu.Lock()
	defer api.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	var body string
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/v3/third-party-providers":
		assert.Equal(api.t, "Example & Inc", r.URL.Query().Get("search"))
		body = `{"data":[{"id":7,"name":"Example","statusPageUrl":"https://status.example.com","state":"operational",
   "isTracked":false,"matchedComponent":{"id":12,"name":"Compute"}},
   {"id":9,"name":"Other","isTracked":true,"matchedComponent":null,"state":"operational","statusPageUrl":""}]}`
	case r.Method == http.MethodGet && r.URL.Path == "/v3/third-party-providers/7":
		body = `{"id":7,"name":"Example","statusPageUrl":"https://status.example.com","state":"operational","components":[
   {"id":11,"name":"Platform","global":true,"status":"operational","region":null,"children":[
    {"id":12,"name":"Compute","global":false,"status":"operational","region":{"code":"eu","name":"Europe"}}]}]}`
	case r.Method == http.MethodGet && (r.URL.Path == "/v3/monitors/81" || r.URL.Path == "/v3/monitors/82"):
		body = api.current
		// The first GET after create returns 404, after patch the old version.
		if api.pending {
			body = api.stale
			api.pending = false
		}
		if body == "" {
			w.WriteHeader(http.StatusNotFound)
			body = `{"code":"000-004","message":"Monitor not found"}`
		}
	default:
		if len(api.writes) == 0 || api.writes[0].method != r.Method || api.writes[0].path != r.URL.Path {
			api.t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			http.Error(w, "unexpected request", http.StatusBadRequest)
			return
		}
		expected := api.writes[0]
		api.writes = api.writes[1:]
		raw, err := io.ReadAll(r.Body)
		assert.NoError(api.t, err)
		if expected.body != "" {
			assert.JSONEq(api.t, expected.body, string(raw))
		}
		api.stale, api.current, api.pending = api.current, expected.result, true
		body = api.current
		if r.Method == http.MethodPost {
			body = `{"created":true,` + body[1:]
		}
		if r.Method == http.MethodDelete {
			w.WriteHeader(http.StatusNoContent)
			return
		}
	}
	_, _ = io.WriteString(w, body)
}

func TestAccThirdPartyMonitorLocal(t *testing.T) {
	initial := monitorJSON(81, 7, "[12]", chosenAlerts, notifyAll)
	disabled := strings.Replace(initial, `"maintenanceNotificationsEnabled":true`, `"maintenanceNotificationsEnabled":false`, 1)
	updated := monitorJSON(81, 7, "[12]", chosenAlerts, notifyMajor)
	cleared := monitorJSON(81, 7, "null", "[]", notifyMajor)
	replacement := monitorJSON(82, 9, "null", defaultAlerts, notifyAll)
	api := &catalogAPI{t: t, writes: []change{
		{"POST", "/v3/monitors", `{"type":"THIRD_PARTY_SERVICE","config":{"thirdPartyService":{"providerId":7,"createOnly":true,"trackedComponentIds":[12]}},"assignedAlertContacts":` + chosenAlerts + `}`, initial},
		{"PATCH", "/v3/monitors/81", `{"config":{"thirdPartyService":{"maintenanceNotificationsEnabled":false}}}`, disabled},
		{"PATCH", "/v3/monitors/81", `{"config":{"thirdPartyService":{"maintenanceNotificationsEnabled":true,"notify":` + notifyMajor + `}}}`, updated},
		{"PATCH", "/v3/monitors/81", `{"config":{"thirdPartyService":{"trackedComponentIds":[12]}}}`, updated},
		{"PATCH", "/v3/monitors/81", `{"config":{"thirdPartyService":{"trackedComponentIds":[]}},"assignedAlertContacts":[]}`, cleared},
		{"DELETE", "/v3/monitors/81", "", ""},
		{"POST", "/v3/monitors", `{"type":"THIRD_PARTY_SERVICE","config":{"thirdPartyService":{"providerId":9,"createOnly":true}}}`, replacement},
		{"DELETE", "/v3/monitors/82", "", ""},
	}}
	srv := httptest.NewServer(api)
	defer srv.Close()
	t.Setenv("UPTIMEROBOT_API_KEY", "local-test")
	t.Setenv("UPTIMEROBOT_API_URL", srv.URL+"/v3")
	config := acctest.ProviderConfig() + `
data "uptimerobot_third_party_services" "search" {
  search = "Example & Inc"
}
data "uptimerobot_third_party_service" "vendor" {
  provider_id = one([for item in data.uptimerobot_third_party_services.search.services : item.provider_id if item.name == "Example"])
}
resource "terraform_data" "selection" {
  input = [for c in data.uptimerobot_third_party_service.vendor.components : c.component_id if c.region_code == "eu"]
}
`
	serviceConfig := func(attrs string) string {
		return config + `
resource "uptimerobot_third_party_monitor" "example" {
  provider_id = data.uptimerobot_third_party_service.vendor.provider_id
` + attrs + "\n}\n"
	}
	selected := `
  component_ids = terraform_data.selection.output
  assigned_alert_contacts = [{ alert_contact_id = "42", threshold = 2, recurrence = 0 }]
`
	ignored := `
  maintenance_notifications_enabled = true
  component_ids = [11]
  lifecycle { ignore_changes = [component_ids] }
`
	notify := `
  notify = { severity = "major", incremental_updates = true }
`
	emptySelection := serviceConfig(`
  component_ids = []
  assigned_alert_contacts = []
`)
	const services = "data.uptimerobot_third_party_services.search"
	const vendor = "data.uptimerobot_third_party_service.vendor"
	check := func(k, v string) resource.TestCheckFunc { return resource.TestCheckResourceAttr(monitorAddress, k, v) }
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.ProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: serviceConfig(selected + "  maintenance_notifications_enabled = false\n"), Check: resource.ComposeTestCheckFunc(
				resource.TestCheckResourceAttr(services, "services.#", "2"),
				resource.TestCheckResourceAttr(services, "services.0.matched_component_id", "12"),
				resource.TestCheckResourceAttr(services, "services.0.state", "operational"),
				resource.TestCheckResourceAttr(services, "services.0.status_page_url", "https://status.example.com"),
				resource.TestCheckResourceAttr(services, "services.1.is_tracked", "true"),
				resource.TestCheckResourceAttr(vendor, "components.#", "2"),
				resource.TestCheckResourceAttr(vendor, "components.1.parent_id", "11"),
				resource.TestCheckResourceAttr(vendor, "components.1.region_name", "Europe"),
				check("id", "81"), check("provider_id", "7"), check("component_ids.0", "12"),
				check("assigned_alert_contacts.0.alert_contact_id", "42"),
				check("notify.severity", "all"), check("notify.incremental_updates", "false"),
				check("needs_review", "false"), check("maintenance_notifications_enabled", "false"),
				check("current_state", "operational"), check("name", "Example"),
			)},
			{ResourceName: monitorAddress, ImportState: true, ImportStateVerify: true},
			{Config: serviceConfig(ignored + notify), Check: resource.ComposeTestCheckFunc(
				check("maintenance_notifications_enabled", "true"), check("notify.incremental_updates", "true"), check("component_ids.0", "12"), check("assigned_alert_contacts.0.threshold", "2"),
			)},
			{PreConfig: func() {
				api.mu.Lock()
				defer api.mu.Unlock()
				api.current = monitorJSON(81, 7, "[11]", chosenAlerts, notifyMajor)
			}, Config: serviceConfig(selected + notify), Check: check("component_ids.0", "12")},
			{Config: emptySelection, Check: resource.ComposeTestCheckFunc(check("component_ids.#", "0"), check("assigned_alert_contacts.#", "0"), check("notify.severity", "major"))},
			{Config: emptySelection, PlanOnly: true},
			{Config: acctest.ProviderConfig() + `
resource "uptimerobot_third_party_monitor" "example" {
  provider_id = 9
}`, Check: resource.ComposeTestCheckFunc(check("id", "82"), check("provider_id", "9"), check("assigned_alert_contacts.0.alert_contact_id", "19"))},
		},
	})
	api.mu.Lock()
	defer api.mu.Unlock()
	require.Empty(t, api.current)
	require.Empty(t, api.writes)
}

// A conflict or legacy success response must never register ownership.
// In particular, the acceptance harness must not send a cleanup DELETE.
func TestAccThirdPartyMonitorLocalRejectedCreate(t *testing.T) {
	for _, tc := range []struct {
		name        string
		status      int
		reply, want string
	}{
		{"already tracked", http.StatusConflict, `{"code":"026-022","existingMonitorId":81,"message":"Already tracked"}`, "import monitor 81"},
		{"unconfirmed", http.StatusOK, monitorJSON(81, 7, "null", defaultAlerts, notifyAll), "did not confirm"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, http.MethodPost, r.Method)
				assert.Equal(t, "/v3/monitors", r.URL.Path)
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.reply)
			}))
			defer srv.Close()
			t.Setenv("UPTIMEROBOT_API_KEY", "local-test")
			t.Setenv("UPTIMEROBOT_API_URL", srv.URL+"/v3")
			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: acctest.ProtoV6ProviderFactories,
				Steps: []resource.TestStep{{
					Config: acctest.ProviderConfig() + `
resource "uptimerobot_third_party_monitor" "example" {
  provider_id = 7
  maintenance_notifications_enabled = false
}`,
					ExpectError: regexp.MustCompile(tc.want),
				}},
			})
		})
	}
}

// The live lifecycle needs a paid test account with an unused provider.
// Use an endpoint that supports createOnly and any configured group.
func TestAccThirdPartyMonitorLive(t *testing.T) {
	rawID := os.Getenv("UPTIMEROBOT_TEST_THIRD_PARTY_PROVIDER_ID")
	if rawID == "" {
		t.Skip("set UPTIMEROBOT_TEST_THIRD_PARTY_PROVIDER_ID to a dedicated unused service on a paid test account")
	}
	acctest.PreCheck(t)
	id, err := strconv.ParseInt(rawID, 10, 64)
	require.NoError(t, err)
	require.Positive(t, id)
	api := acctest.APIClient()
	service, err := api.GetThirdPartyProvider(t.Context(), id)
	require.NoError(t, err)
	matches, err := api.SearchThirdPartyProviders(t.Context(), service.Name)
	require.NoError(t, err)
	available := false
	for _, match := range matches {
		if match.ID == id {
			available = !*match.IsTracked
			break
		}
	}
	if !available || len(service.Components) == 0 {
		t.Skip("test provider must be untracked and have an available component")
	}
	var assign, ungroup string
	if rawGroupID := os.Getenv("UPTIMEROBOT_TEST_THIRD_PARTY_GROUP_ID"); rawGroupID != "" {
		groupID, err := strconv.ParseInt(rawGroupID, 10, 64)
		require.NoError(t, err)
		require.Positive(t, groupID)
		assign = fmt.Sprintf("group_id = %d", groupID)
		ungroup = "group_id = 0"
	}
	config := func(components, group string) string {
		return acctest.ProviderConfig() + fmt.Sprintf(`
resource "uptimerobot_third_party_monitor" "example" {
  provider_id = %d
  %s
  component_ids = [%s]
  assigned_alert_contacts = []
  notify = { severity = "none", incremental_updates = false }
}`, id, group, components)
	}
	componentID := strconv.FormatInt(service.Components[0].ID, 10)
	selected := config(componentID, assign)
	whole := config("", ungroup)
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.ProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: selected, Check: resource.TestCheckResourceAttr(monitorAddress, "component_ids.0", componentID)},
			{ResourceName: monitorAddress, ImportState: true, ImportStateVerify: true, ImportStateVerifyIgnore: []string{"current_state"}},
			{Config: whole, Check: resource.TestCheckResourceAttr(monitorAddress, "component_ids.#", "0")},
			{Config: whole, PlanOnly: true},
			{Config: selected, Check: resource.TestCheckResourceAttr(monitorAddress, "component_ids.0", componentID)},
			{Config: selected, PlanOnly: true},
		},
		CheckDestroy: func(state *terraform.State) error {
			for _, rs := range state.RootModule().Resources {
				if rs.Type != "uptimerobot_third_party_monitor" {
					continue
				}
				monitorID, err := strconv.ParseInt(rs.Primary.ID, 10, 64)
				if err != nil {
					return err
				}
				if err := api.WaitMonitorDeleted(context.Background(), monitorID, 90*time.Second); err != nil {
					return err
				}
			}
			return nil
		},
	})
}

func TestAccThirdPartyMonitorLocalGroups(t *testing.T) {
	grouped := func(group int, notify string) string {
		return fmt.Sprintf(`{"groupId":%d,`, group) + monitorJSON(81, 7, "[12]", chosenAlerts, notify)[1:]
	}
	api := &catalogAPI{t: t, writes: []change{
		{"POST", "/v3/monitors", `{"type":"THIRD_PARTY_SERVICE","groupId":21,"config":{"thirdPartyService":{"providerId":7,"createOnly":true,"trackedComponentIds":[12]}},"assignedAlertContacts":` + chosenAlerts + `}`, grouped(21, notifyAll)},
		{"PATCH", "/v3/monitors/81", `{"groupId":22}`, grouped(22, notifyAll)},
		{"PATCH", "/v3/monitors/81", `{"config":{"thirdPartyService":{"notify":` + notifyMajor + `}}}`, grouped(23, notifyMajor)},
		{"PATCH", "/v3/monitors/81", `{"groupId":22}`, grouped(22, notifyMajor)},
		{"PATCH", "/v3/monitors/81", `{"groupId":0}`, grouped(0, notifyMajor)},
		{"DELETE", "/v3/monitors/81", "", ""},
	}}
	srv := httptest.NewServer(api)
	defer srv.Close()
	t.Setenv("UPTIMEROBOT_API_KEY", "local-test")
	t.Setenv("UPTIMEROBOT_API_URL", srv.URL+"/v3")
	config := func(attrs string) string {
		return acctest.ProviderConfig() + `
resource "terraform_data" "group" {
  input = 21
}
resource "uptimerobot_third_party_monitor" "example" {
  provider_id = 7
  component_ids = [12]
  assigned_alert_contacts = [{ alert_contact_id = "42", threshold = 2, recurrence = 0 }]
  ` + attrs + "\n}\n"
	}
	checkGroup := func(id string) resource.TestCheckFunc {
		return resource.ComposeTestCheckFunc(
			resource.TestCheckResourceAttr(monitorAddress, "id", "81"),
			resource.TestCheckResourceAttr(monitorAddress, "group_id", id),
			resource.TestCheckResourceAttr(monitorAddress, "component_ids.0", "12"),
			resource.TestCheckResourceAttr(monitorAddress, "assigned_alert_contacts.0.alert_contact_id", "42"),
		)
	}
	const notify = `notify = { severity = "major", incremental_updates = true }`
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.ProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: config("group_id = -1"), ExpectError: regexp.MustCompile("group_id value must be between")},
			{Config: config("group_id = terraform_data.group.output"), Check: checkGroup("21")},
			{ResourceName: monitorAddress, ImportState: true, ImportStateVerify: true},
			{Config: config("group_id = 22"), Check: checkGroup("22")},
			{PreConfig: func() {
				api.mu.Lock()
				defer api.mu.Unlock()
				api.current = grouped(23, notifyAll)
			}, Config: config(notify), Check: checkGroup("23")},
			{Config: config("group_id = 22\n  lifecycle { ignore_changes = [group_id] }"), Check: checkGroup("23")},
			{Config: config("group_id = 22"), Check: checkGroup("22")},
			{Config: config("group_id = 0"), Check: checkGroup("0")},
			{Config: config("group_id = 0"), PlanOnly: true},
		},
	})
	api.mu.Lock()
	defer api.mu.Unlock()
	require.Empty(t, api.current)
	require.Empty(t, api.writes)
}

func TestAccThirdPartyMonitorLocalCatalog(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodGet, r.Method)
		assert.Equal(t, "/v3/third-party-providers/catalog", r.URL.Path)
		assert.Equal(t, "100", r.URL.Query().Get("limit"))
		assert.False(t, r.URL.Query().Has("search"))
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Query().Get("cursor") {
		case "":
			assert.False(t, r.URL.Query().Has("cursor"))
			_, _ = io.WriteString(w, `{"data":[{"id":7,"name":"Example","isTracked":true}],"nextCursorId":7}`)
		case "7":
			_, _ = io.WriteString(w, `{"data":[{"id":9,"name":"Other","isTracked":false}],"nextCursorId":null}`)
		default:
			t.Errorf("unexpected query %s", r.URL.RawQuery)
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer srv.Close()
	t.Setenv("UPTIMEROBOT_API_KEY", "local-test")
	t.Setenv("UPTIMEROBOT_API_URL", srv.URL+"/v3")

	const all = "data.uptimerobot_third_party_services.all"
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.ProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: acctest.ProviderConfig() + `
data "uptimerobot_third_party_services" "all" { search = "  " }
`, ExpectError: regexp.MustCompile("nonblank search term")},
			{Config: catalogConfig(9), Check: resource.ComposeTestCheckFunc(
				resource.TestCheckOutput("found_provider", "9"),
				resource.TestCheckResourceAttr(all, "services.#", "2"),
				resource.TestCheckResourceAttr(all, "services.0.provider_id", "7"),
				resource.TestCheckResourceAttr(all, "services.0.is_tracked", "true"),
				resource.TestCheckResourceAttr(all, "services.1.provider_id", "9"),
				resource.TestCheckResourceAttr(all, "services.1.name", "Other"),
				resource.TestCheckResourceAttr(all, "services.1.is_tracked", "false"),
				resource.TestCheckNoResourceAttr(all, "services.0.matched_component_id"),
				resource.TestCheckNoResourceAttr(all, "services.0.matched_component_name"),
				resource.TestCheckNoResourceAttr(all, "services.0.state"),
				resource.TestCheckNoResourceAttr(all, "services.0.status_page_url"),
			)},
		},
	})
}

func TestAccThirdPartyCatalogLive(t *testing.T) {
	rawID := os.Getenv("UPTIMEROBOT_TEST_THIRD_PARTY_PROVIDER_ID")
	if rawID == "" {
		t.Skip("set UPTIMEROBOT_TEST_THIRD_PARTY_PROVIDER_ID to a service in the public catalog")
	}
	acctest.PreCheck(t)
	id, err := strconv.ParseInt(rawID, 10, 64)
	require.NoError(t, err)
	require.Positive(t, id)
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.ProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: catalogConfig(id),
			Check:  resource.TestCheckOutput("found_provider", strconv.FormatInt(id, 10)),
		}},
	})
}

func catalogConfig(id int64) string {
	return acctest.ProviderConfig() + fmt.Sprintf(`
data "uptimerobot_third_party_services" "all" {}
output "found_provider" {
  value = tostring(one([for service in data.uptimerobot_third_party_services.all.services : service.provider_id if service.provider_id == %d]))
}`, id)
}
