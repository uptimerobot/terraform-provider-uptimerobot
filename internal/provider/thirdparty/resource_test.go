package thirdparty

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/uptimerobot/terraform-provider-uptimerobot/internal/client"
)

const existing = `{"id":81,"type":"THIRD_PARTY_SERVICE","friendlyName":"Example",
 "assignedAlertContacts":[{"alertContactId":19,"threshold":0,"recurrence":0}],
 "config":{"thirdPartyService":{"providerId":7,"trackedComponentIds":[12],
 "notify":{"severity":"all","incrementalUpdates":false},"currentState":"operational","needsReview":true}}}`

func testResource(t *testing.T, handler http.HandlerFunc) *monitorResource {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	c := client.NewClient("test")
	c.SetBaseURL(srv.URL)
	return &monitorResource{client: c}
}

func testPlan(t *testing.T, model monitorModel) tfsdk.Plan {
	t.Helper()
	var schema resource.SchemaResponse
	(&monitorResource{}).Schema(t.Context(), resource.SchemaRequest{}, &schema)
	plan := tfsdk.Plan{Schema: schema.Schema}
	require.Empty(t, plan.Set(t.Context(), model))
	return plan
}

func testState(t *testing.T) tfsdk.State {
	t.Helper()
	var m client.ThirdPartyMonitor
	require.NoError(t, json.Unmarshal([]byte(existing), &m))
	plan := testPlan(t, stateFromAPI(&m))
	return tfsdk.State(plan)
}

func exampleConfig() monitorModel {
	return monitorModel{
		ProviderID:            types.Int64Value(7),
		ComponentIDs:          types.SetNull(types.Int64Type),
		AssignedAlertContacts: types.SetNull(contactType),
		Notify:                types.ObjectNull(notifyTypes),
	}
}

func TestCreateDoesNotAdopt(t *testing.T) {
	for _, test := range []struct {
		name       string
		status     int
		body, want string
	}{
		{"conflict", 409, `{"code":"026-022","existingMonitorId":81,"message":"Already tracked"}`, "import monitor 81"},
		{"limit", 403, `{"code":"026-010","message":"Third-party monitor allowance reached"}`, "allowance reached"},
		{"legacy", 201, existing, "did not confirm"},
		{"not created", 200, `{"created":false,"id":81}`, "did not confirm"},
		{"different provider", 201, `{"created":true,"id":81,"type":"THIRD_PARTY_SERVICE","config":{"thirdPartyService":{"providerId":8}}}`, "mismatched provider"},
		{"different type", 201, `{"created":true,"id":81,"type":"HTTP"}`, "expected a third-party"},
		{"missing id", 201, `{"created":true,"type":"THIRD_PARTY_SERVICE"}`, "expected a third-party"},
		{"malformed", 201, `{"created":`, "unexpected end"},
	} {
		t.Run(test.name, func(t *testing.T) {
			r := testResource(t, func(w http.ResponseWriter, req *http.Request) {
				assert.Equal(t, http.MethodPost, req.Method)
				raw, err := io.ReadAll(req.Body)
				assert.NoError(t, err)
				assert.JSONEq(t, `{"type":"THIRD_PARTY_SERVICE","config":{"thirdPartyService":{"providerId":7,"createOnly":true}}}`, string(raw))
				w.WriteHeader(test.status)
				_, _ = io.WriteString(w, test.body)
			})
			plan := testPlan(t, exampleConfig())
			req := resource.CreateRequest{Config: tfsdk.Config(plan), Plan: plan}
			resp := resource.CreateResponse{State: tfsdk.State(plan)}
			r.Create(t.Context(), req, &resp)
			require.True(t, resp.Diagnostics.HasError())
			require.Contains(t, resp.Diagnostics[0].Detail(), test.want)
			require.True(t, resp.State.Raw.IsNull())
		})
	}
}

func TestCreateRetainsConfirmedIDOnReadFailure(t *testing.T) {
	r := testResource(t, func(w http.ResponseWriter, req *http.Request) {
		if req.Method == http.MethodPost {
			_, _ = io.WriteString(w, `{"created":true,`+existing[1:])
			return
		}
		assert.Equal(t, http.MethodGet, req.Method)
		http.Error(w, "forbidden", http.StatusForbidden)
	})
	plan := testPlan(t, exampleConfig())
	req := resource.CreateRequest{Config: tfsdk.Config(plan), Plan: plan}
	resp := resource.CreateResponse{State: tfsdk.State(plan)}
	r.Create(t.Context(), req, &resp)
	require.True(t, resp.Diagnostics.HasError())
	require.True(t, resp.State.Raw.Equal(testState(t).Raw))
}

func TestReadAndWritesRequireMatchingIdentity(t *testing.T) {
	for _, test := range []struct {
		name   string
		status int
		body   string
	}{
		{"wrong ID", 200, strings.Replace(existing, `"id":81`, `"id":82`, 1)},
		{"regular monitor", 200, strings.Replace(existing, "THIRD_PARTY_SERVICE", "HTTP", 1)},
		{"different provider", 200, strings.Replace(existing, `"providerId":7`, `"providerId":8`, 1)},
		{"missing provider", 200, strings.Replace(existing, `"providerId":7`, `"providerId":null`, 1)},
		{"missing config", 200, `{"id":81,"type":"THIRD_PARTY_SERVICE","config":{"thirdPartyService":{"providerId":7}}}`},
		{"missing review flag", 200, strings.Replace(existing, `,"needsReview":true`, "", 1)},
		{"missing notification flag", 200, strings.Replace(existing, `"incrementalUpdates":false`, `"incrementalUpdates":null`, 1)},
		{"malformed contact", 200, strings.Replace(existing, `{"alertContactId":19,"threshold":0,"recurrence":0}`, `{}`, 1)},
		{"negative group", 200, `{"groupId":-1,` + existing[1:]},
		{"invalid group", 200, `{"groupId":9007199254740992,` + existing[1:]},
		{"invalid component", 200, strings.Replace(existing, `[12]`, `[0]`, 1)},
		{"forbidden", 403, `{"message":"Forbidden"}`},
		{"missing route", 404, `{"message":"Cannot GET /monitors/81"}`},
		{"retired API route", 410, `{}`},
		{"feature unavailable", 404, `{"code":"026-019"}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			r := testResource(t, func(w http.ResponseWriter, req *http.Request) {
				assert.Equal(t, http.MethodGet, req.Method)
				assert.Equal(t, "/monitors/81", req.URL.Path)
				w.WriteHeader(test.status)
				_, _ = io.WriteString(w, test.body)
			})
			state := testState(t)
			read := resource.ReadResponse{State: state}
			r.Read(t.Context(), resource.ReadRequest{State: state}, &read)
			require.True(t, read.Diagnostics.HasError())
			require.True(t, read.State.Raw.Equal(state.Raw))
			config := exampleConfig()
			config.ComponentIDs = types.SetValueMust(types.Int64Type, nil)
			plan := testPlan(t, config)
			update := resource.UpdateResponse{State: tfsdk.State(plan)}
			r.Update(t.Context(), resource.UpdateRequest{State: state, Config: tfsdk.Config(plan), Plan: plan}, &update)
			require.True(t, update.Diagnostics.HasError())
			require.True(t, update.State.Raw.Equal(state.Raw))
			del := resource.DeleteResponse{State: state}
			r.Delete(t.Context(), resource.DeleteRequest{State: state}, &del)
			require.True(t, del.Diagnostics.HasError())
		})
	}
}

func TestImportAndRefresh(t *testing.T) {
	state := testState(t)
	for _, test := range []struct {
		name, id, body string
		status         int
		valid          bool
	}{
		{"positive ID", "81", existing, 200, true},
		{"leading zero", "081", existing, 200, false},
		{"negative", "-1", existing, 200, false},
		{"overflow", "9007199254740992", existing, 200, false},
		{"wrong type", "81", `{"id":81,"type":"HTTP"}`, 200, false},
		{"wrong ID", "82", existing, 200, false},
		{"unlinked", "81", strings.Replace(existing, `"providerId":7`, `"providerId":null`, 1), 200, false},
		{"missing", "81", `{"code":"000-004"}`, 404, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			r := testResource(t, func(w http.ResponseWriter, req *http.Request) {
				assert.Equal(t, http.MethodGet, req.Method)
				assert.Contains(t, []string{"/monitors/81", "/monitors/82"}, req.URL.Path)
				w.WriteHeader(test.status)
				_, _ = io.WriteString(w, test.body)
			})
			resp := resource.ImportStateResponse{State: tfsdk.State{Schema: state.Schema}}
			r.ImportState(t.Context(), resource.ImportStateRequest{ID: test.id}, &resp)
			require.Equal(t, !test.valid, resp.Diagnostics.HasError())
			if test.valid {
				require.True(t, resp.State.Raw.Equal(state.Raw))
				require.Equal(t, 1, resp.Diagnostics.WarningsCount())
			}
			if test.status == 404 {
				read := resource.ReadResponse{State: state}
				r.Read(t.Context(), resource.ReadRequest{State: state}, &read)
				require.Empty(t, read.Diagnostics)
				require.True(t, read.State.Raw.IsNull())
			}
		})
	}
}

func TestReadConfirmsChangedSettings(t *testing.T) {
	changed := `{"groupId":24,` + strings.Replace(existing[1:], "[12]", "[]", 1)
	status := strings.Replace(existing, "operational", "degraded", 1)
	for _, tc := range []struct {
		name      string
		responses []string
		want      string
		wantErr   bool
	}{
		{"status alone is current", []string{status}, status, false},
		{"stale after update", []string{changed, existing, existing, status}, status, false},
		{"confirmed external edit", []string{changed, changed, changed}, changed, false},
		{"reset after alternating reads", []string{changed, existing, changed, changed, changed}, changed, false},
		{"identity changes mid-refresh", []string{changed, strings.Replace(existing, `"id":81`, `"id":82`, 1)}, existing, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var reads atomic.Int32
			r := testResource(t, func(w http.ResponseWriter, req *http.Request) {
				assert.Equal(t, http.MethodGet, req.Method)
				assert.Equal(t, "/monitors/81", req.URL.Path)
				n := int(reads.Add(1))
				if n > len(tc.responses) {
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				_, _ = io.WriteString(w, tc.responses[n-1])
			})
			state := testState(t)
			resp := resource.ReadResponse{State: state}
			r.Read(t.Context(), resource.ReadRequest{State: state}, &resp)
			require.Equal(t, tc.wantErr, resp.Diagnostics.HasError())
			require.Equal(t, len(tc.responses), int(reads.Load()))
			var want client.ThirdPartyMonitor
			require.NoError(t, json.Unmarshal([]byte(tc.want), &want))
			require.True(t, resp.State.Raw.Equal(testPlan(t, stateFromAPI(&want)).Raw))
		})
	}
}

func TestMissingDuringSettingsConfirmation(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		body   string
		update bool
		remove bool
	}{
		{"deleted", 404, `{"code":"000-004"}`, false, true},
		{"gone", 410, `{"code":"000-004"}`, false, true},
		{"missing route", 404, `{"message":"Cannot GET /monitors/81"}`, false, false},
		{"unrelated code", 404, `{"code":"026-019"}`, false, false},
		{"update retains state", 404, `{"code":"000-004"}`, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var reads atomic.Int32
			r := testResource(t, func(w http.ResponseWriter, req *http.Request) {
				assert.Equal(t, http.MethodGet, req.Method)
				if reads.Add(1) == 1 {
					_, _ = io.WriteString(w, `{"groupId":32,`+existing[1:])
					return
				}
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			})
			state := testState(t)
			if tc.update {
				config := exampleConfig()
				config.GroupID = types.Int64Value(32)
				plan := testPlan(t, config)
				resp := resource.UpdateResponse{}
				r.Update(t.Context(), resource.UpdateRequest{State: state, Config: tfsdk.Config(plan), Plan: plan}, &resp)
				require.True(t, resp.Diagnostics.HasError())
				require.True(t, resp.State.Raw.Equal(state.Raw))
			} else {
				resp := resource.ReadResponse{State: state}
				r.Read(t.Context(), resource.ReadRequest{State: state}, &resp)
				require.Equal(t, !tc.remove, resp.Diagnostics.HasError())
				if tc.remove {
					require.True(t, resp.State.Raw.IsNull())
				} else {
					require.True(t, resp.State.Raw.Equal(state.Raw))
				}
			}
			require.Equal(t, int32(2), reads.Load())
		})
	}
}

func TestChangedSettingsConfirmationStopsOnCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	state := exampleConfig()
	first := state
	first.GroupID = types.Int64Value(24)
	_, err := (&monitorResource{}).confirmSettings(ctx, state, first)
	require.ErrorIs(t, err, context.Canceled)
}

func TestUpdateDoesNotTrustStaleNoOp(t *testing.T) {
	var reads atomic.Int32
	r := testResource(t, func(w http.ResponseWriter, req *http.Request) {
		assert.Equal(t, http.MethodGet, req.Method)
		if reads.Add(1) == 1 {
			_, _ = io.WriteString(w, `{"groupId":32,`+existing[1:])
			return
		}
		_, _ = io.WriteString(w, existing)
	})
	state := testState(t)
	config := exampleConfig()
	config.GroupID = types.Int64Value(32)
	plan := testPlan(t, config)
	resp := resource.UpdateResponse{}
	r.Update(t.Context(), resource.UpdateRequest{State: state, Config: tfsdk.Config(plan), Plan: plan}, &resp)
	require.True(t, resp.Diagnostics.HasError())
	require.Contains(t, resp.Diagnostics[0].Summary(), "changed during update")
	require.True(t, resp.State.Raw.Equal(state.Raw))
}

func TestWaitStopsOnCancellation(t *testing.T) {
	r := testResource(t, func(w http.ResponseWriter, req *http.Request) { _, _ = io.WriteString(w, existing) })
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	config := exampleConfig()
	config.ComponentIDs = types.SetValueMust(types.Int64Type, nil)
	_, err := r.wait(ctx, 81, 7, &config)
	require.ErrorIs(t, err, context.DeadlineExceeded)
}

func TestRejectUnknownSettingsAtApply(t *testing.T) {
	for _, mutate := range []func(*monitorModel){
		func(m *monitorModel) { m.ProviderID = types.Int64Unknown() },
		func(m *monitorModel) { m.GroupID = types.Int64Unknown() },
		func(m *monitorModel) { m.ComponentIDs = types.SetUnknown(types.Int64Type) },
		func(m *monitorModel) {
			m.ComponentIDs = types.SetValueMust(types.Int64Type, []attr.Value{types.Int64Unknown()})
		},
		func(m *monitorModel) { m.AssignedAlertContacts = types.SetUnknown(contactType) },
		func(m *monitorModel) { m.Notify = types.ObjectUnknown(notifyTypes) },
		func(m *monitorModel) { m.MaintenanceNotificationsEnabled = types.BoolUnknown() },
	} {
		config := exampleConfig()
		mutate(&config)
		var diags diag.Diagnostics
		config.changes(t.Context(), monitorModel{}, &diags)
		require.True(t, diags.HasError(), "unresolved settings must not turn into clears: %#v", config)
	}
}

func TestDuplicateAndUnknownContacts(t *testing.T) {
	contact := func(id types.String, threshold int64) attr.Value {
		return types.ObjectValueMust(contactType.AttrTypes, map[string]attr.Value{
			"alert_contact_id": id, "threshold": types.Int64Value(threshold), "recurrence": types.Int64Value(0),
		})
	}
	for _, test := range []struct {
		id    types.String
		valid bool
	}{
		{types.StringUnknown(), true},
		{types.StringValue("9"), true},
		{types.StringValue("8"), false},
		{types.StringValue("0"), false},
	} {
		var diags diag.Diagnostics
		contacts := types.SetValueMust(contactType, []attr.Value{contact(types.StringValue("8"), 0), contact(test.id, 1)})
		validateContactIDs(contacts, &diags)
		require.Equal(t, test.valid, !diags.HasError())
	}
}

func TestCreateMaintenanceSettings(t *testing.T) {
	for _, tc := range []struct {
		name      string
		enabled   types.Bool
		wantPatch bool
	}{
		{"legacy default already enabled", types.BoolValue(true), false},
		{"failed follow-up retains ID", types.BoolValue(false), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var reads, patches atomic.Int32
			r := testResource(t, func(w http.ResponseWriter, req *http.Request) {
				switch req.Method {
				case http.MethodPost:
					raw, err := io.ReadAll(req.Body)
					assert.NoError(t, err)
					assert.NotContains(t, string(raw), "maintenanceNotificationsEnabled")
					_, _ = io.WriteString(w, `{"created":true,`+existing[1:])
				case http.MethodGet:
					reads.Add(1)
					_, _ = io.WriteString(w, existing)
				case http.MethodPatch:
					patches.Add(1)
					assert.GreaterOrEqual(t, reads.Load(), int32(5))
					assert.Equal(t, "/monitors/81", req.URL.Path)
					raw, err := io.ReadAll(req.Body)
					assert.NoError(t, err)
					assert.JSONEq(t, `{"config":{"thirdPartyService":{"maintenanceNotificationsEnabled":false}}}`, string(raw))
					http.Error(w, "forbidden", http.StatusForbidden)
				default:
					t.Errorf("unexpected method %s", req.Method)
				}
			})
			model := exampleConfig()
			model.MaintenanceNotificationsEnabled = tc.enabled
			plan := testPlan(t, model)
			resp := resource.CreateResponse{State: tfsdk.State(plan)}
			r.Create(t.Context(), resource.CreateRequest{Config: tfsdk.Config(plan), Plan: plan}, &resp)
			require.True(t, resp.State.Raw.Equal(testState(t).Raw))
			require.Equal(t, tc.wantPatch, resp.Diagnostics.HasError())
			if tc.wantPatch {
				require.Equal(t, int32(1), patches.Load())
				require.Contains(t, resp.Diagnostics[0].Detail(), "Monitor 81")
			} else {
				require.Zero(t, patches.Load())
			}
		})
	}
}

func TestUpdateRejectsConcurrentChangeToManagedSettings(t *testing.T) {
	r := testResource(t, func(w http.ResponseWriter, req *http.Request) {
		assert.Equal(t, http.MethodGet, req.Method)
		_, _ = io.WriteString(w, strings.Replace(existing, "[12]", "[13]", 1))
	})
	state := testState(t)
	config := exampleConfig()
	config.ComponentIDs = types.SetValueMust(types.Int64Type, []attr.Value{types.Int64Value(12)})
	config.MaintenanceNotificationsEnabled = types.BoolValue(false)
	plan := testPlan(t, config)
	resp := resource.UpdateResponse{State: tfsdk.State(plan)}
	r.Update(t.Context(), resource.UpdateRequest{State: state, Config: tfsdk.Config(plan), Plan: plan}, &resp)
	require.True(t, resp.Diagnostics.HasError())
	require.Contains(t, resp.Diagnostics[0].Detail(), "component_ids")
	require.True(t, state.Raw.Equal(resp.State.Raw))
}

func TestDeleteRequiresConfirmedAbsence(t *testing.T) {
	var attempted atomic.Bool
	r := testResource(t, func(w http.ResponseWriter, req *http.Request) {
		if req.Method == http.MethodDelete {
			attempted.Store(true)
		}
		if attempted.Load() {
			http.Error(w, "unavailable route", http.StatusNotFound)
			return
		}
		_, _ = io.WriteString(w, existing)
	})
	state := testState(t)
	resp := resource.DeleteResponse{State: state}
	r.Delete(t.Context(), resource.DeleteRequest{State: state}, &resp)
	require.True(t, attempted.Load())
	require.True(t, resp.Diagnostics.HasError())
	require.True(t, resp.State.Raw.Equal(state.Raw))
}

func TestRejectConcurrentGroupChange(t *testing.T) {
	for _, tc := range []struct {
		name  string
		prior types.Int64
		want  int64
	}{
		{"clear existing group", types.Int64Value(31), 0},
		{"clear after null prior group", types.Int64Null(), 0},
		{"assign after null prior group", types.Int64Null(), 31},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := testResource(t, func(w http.ResponseWriter, req *http.Request) {
				if req.Method != http.MethodGet {
					t.Errorf("unexpected %s after group change", req.Method)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				_, _ = io.WriteString(w, `{"groupId":32,`+existing[1:])
			})
			state := testState(t)
			require.Empty(t, state.SetAttribute(t.Context(), path.Root("group_id"), tc.prior))
			config := exampleConfig()
			config.GroupID = types.Int64Value(tc.want)
			plan := testPlan(t, config)
			resp := resource.UpdateResponse{State: tfsdk.State(plan)}
			r.Update(t.Context(), resource.UpdateRequest{State: state, Config: tfsdk.Config(plan), Plan: plan}, &resp)
			require.True(t, resp.Diagnostics.HasError())
			require.Contains(t, resp.Diagnostics[0].Detail(), "group_id")
			require.True(t, state.Raw.Equal(resp.State.Raw))
		})
	}
}

func TestUpdateAcceptsConcurrentGroupMatchingPlanOrUnmanaged(t *testing.T) {
	for _, group := range []types.Int64{types.Int64Value(32), types.Int64Null()} {
		t.Run(group.String(), func(t *testing.T) {
			r := testResource(t, func(w http.ResponseWriter, req *http.Request) {
				assert.Equal(t, http.MethodGet, req.Method)
				_, _ = io.WriteString(w, `{"groupId":32,`+existing[1:])
			})
			config := exampleConfig()
			config.GroupID = group
			plan := testPlan(t, config)
			resp := resource.UpdateResponse{}
			r.Update(t.Context(), resource.UpdateRequest{State: testState(t), Config: tfsdk.Config(plan), Plan: plan}, &resp)
			require.False(t, resp.Diagnostics.HasError())
			var current types.Int64
			require.Empty(t, resp.State.GetAttribute(t.Context(), path.Root("group_id"), &current))
			require.Equal(t, types.Int64Value(32), current)
		})
	}
}

func TestDesiredGroupNeedsExplicitConfirmation(t *testing.T) {
	config := exampleConfig()
	config.GroupID = types.Int64Value(0)
	actual := exampleConfig()
	require.Equal(t, []string{"group_id"}, config.differences(actual))
	actual.GroupID = types.Int64Value(19)
	require.Equal(t, []string{"group_id"}, config.differences(actual))
	require.Empty(t, config.requested(exampleConfig()).differences(actual))
	actual.GroupID = types.Int64Value(0)
	require.Empty(t, config.differences(actual))
}
