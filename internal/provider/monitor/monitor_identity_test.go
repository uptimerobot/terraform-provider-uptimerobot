package monitor

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"github.com/stretchr/testify/require"
	"github.com/uptimerobot/terraform-provider-uptimerobot/internal/client"
)

func monitorResourceForServer(t *testing.T, handler http.HandlerFunc) *monitorResource {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	api := client.NewClient("test-key")
	api.SetBaseURL(srv.URL)
	return &monitorResource{client: api}
}

func TestMonitorImportChecksRemoteIdentity(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name        string
		id          int64
		monitorType string
		wantErr     string
	}{
		{"ordinary monitor", 42, "HTTP", ""},
		{"third-party monitor", 42, "THIRD_PARTY_SERVICE", "third-party"},
		{"lowercase", 42, "third_party_service", "third-party"},
		{"unknown type", 42, "UNKNOWN", "unsupported"},
		{"different ID", 41, "HTTP", "ID"},
		{"missing type", 42, "", "type"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := monitorResourceForServer(t, func(w http.ResponseWriter, req *http.Request) {
				if req.Method != http.MethodGet || req.URL.Path != "/monitors/42" {
					t.Errorf("unexpected request %s %s", req.Method, req.URL.Path)
				}
				_ = json.NewEncoder(w).Encode(client.Monitor{ID: tc.id, Type: tc.monitorType, Name: "monitor", URL: "https://example.com", Interval: 300})
			})
			ctx := t.Context()
			s := monitorSchema(7, true, true)
			imp := resource.ImportStateResponse{State: tfsdk.State{Schema: s, Raw: tftypes.NewValue(s.Type().TerraformType(ctx), nil)}}
			r.ImportState(ctx, resource.ImportStateRequest{ID: "42"}, &imp)
			requireNoDiags(t, imp.Diagnostics)
			resp := resource.ReadResponse{State: imp.State}
			r.Read(ctx, resource.ReadRequest{State: imp.State}, &resp)
			if tc.wantErr != "" {
				require.True(t, resp.Diagnostics.HasError())
				require.Contains(t, resp.Diagnostics[0].Detail(), tc.wantErr)
				require.True(t, resp.State.Raw.Equal(imp.State.Raw))
				return
			}
			requireNoDiags(t, resp.Diagnostics)
			var state monitorResourceModel
			requireNoDiags(t, resp.State.Get(ctx, &state))
			require.Equal(t, "HTTP", state.Type.ValueString())
		})
	}
}

func TestMonitorChecksIdentityBeforeWritesWithoutRefresh(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		remote client.Monitor
		status int
	}{
		{"third-party", client.Monitor{ID: 42, Type: "THIRD_PARTY_SERVICE"}, http.StatusOK},
		{"different ID", client.Monitor{ID: 43, Type: "HTTP"}, http.StatusOK},
		{"different type", client.Monitor{ID: 42, Type: "PING"}, http.StatusOK},
		{"missing type", client.Monitor{ID: 42}, http.StatusOK},
		{"forbidden", client.Monitor{}, http.StatusForbidden},
		{"already gone", client.Monitor{}, http.StatusNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var writes atomic.Int32
			r := monitorResourceForServer(t, func(w http.ResponseWriter, req *http.Request) {
				if req.Method != http.MethodGet {
					writes.Add(1)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				w.WriteHeader(tc.status)
				_ = json.NewEncoder(w).Encode(tc.remote)
			})
			ctx := t.Context()
			state := urlCaseMonitorState(t, monitorSchema(7, true, true), "https://example.com")
			update := resource.UpdateResponse{State: state}
			r.Update(ctx, resource.UpdateRequest{
				Plan:   tfsdk.Plan(state),
				Config: tfsdk.Config(state),
				State:  state,
			}, &update)
			require.True(t, update.Diagnostics.HasError())
			require.True(t, state.Raw.Equal(update.State.Raw))
			del := resource.DeleteResponse{State: state}
			r.Delete(ctx, resource.DeleteRequest{State: state}, &del)
			require.Equal(t, tc.status != http.StatusNotFound, del.Diagnostics.HasError())
			require.Zero(t, writes.Load())
		})
	}
}

func TestMonitorReadRejectsThirdPartyDuringStabilization(t *testing.T) {
	t.Parallel()
	for _, paused := range []bool{false, true} {
		var reads atomic.Int32
		r := monitorResourceForServer(t, func(w http.ResponseWriter, req *http.Request) {
			m := client.Monitor{ID: 42, Type: "HTTP", Status: "UP", Timeout: 20}
			if reads.Add(1) > 1 {
				m.Type, m.Timeout, m.Status = "THIRD_PARTY_SERVICE", 30, "PAUSED"
			}
			_ = json.NewEncoder(w).Encode(m)
		})
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		defer cancel()
		state := urlCaseMonitorState(t, monitorSchema(7, true, true), "https://example.com")
		if paused {
			requireNoDiags(t, state.SetAttribute(ctx, path.Root("is_paused"), types.BoolValue(true)))
		}
		resp := resource.ReadResponse{State: state}
		r.Read(ctx, resource.ReadRequest{State: state}, &resp)
		require.True(t, resp.Diagnostics.HasError())
		require.Contains(t, resp.Diagnostics[0].Detail(), "third-party")
		require.Equal(t, int32(2), reads.Load())
		require.True(t, state.Raw.Equal(resp.State.Raw))
	}
}

func TestMonitorDeleteVerifiesIDBeforeDeleteAndWaitsForAbsence(t *testing.T) {
	t.Parallel()
	var calls atomic.Int32
	r := monitorResourceForServer(t, func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path != "/monitors/42" {
			t.Errorf("unexpected path %s", req.URL.Path)
		}
		switch calls.Add(1) {
		case 1:
			if req.Method != http.MethodGet {
				t.Error("expected identity check before delete")
			}
			_ = json.NewEncoder(w).Encode(client.Monitor{ID: 42, Type: "HTTP"})
		case 2:
			if req.Method != http.MethodDelete {
				t.Error("expected delete after identity check")
			}
			w.WriteHeader(http.StatusNoContent)
		default:
			if req.Method != http.MethodGet {
				t.Error("expected deletion check")
			}
			w.WriteHeader(http.StatusNotFound)
		}
	})
	state := urlCaseMonitorState(t, monitorSchema(7, true, true), "https://example.com")
	resp := resource.DeleteResponse{State: state}
	r.Delete(t.Context(), resource.DeleteRequest{State: state}, &resp)
	requireNoDiags(t, resp.Diagnostics)
	require.Equal(t, int32(3), calls.Load())
}

func TestMonitorRejectsUnsafeCreateBeforePause(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name        string
		plannedType string
		createdType string
		wantCalls   int32
	}{
		{"unsupported plan", "THIRD_PARTY_SERVICE", "", 0},
		{"unexpected create response", "HTTP", "THIRD_PARTY_SERVICE", 1},
		{"unexpected subsequent read", "HTTP", "HTTP", 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			r := monitorResourceForServer(t, func(w http.ResponseWriter, req *http.Request) {
				calls.Add(1)
				switch {
				case req.Method == http.MethodPost && req.URL.Path == "/monitors":
					_ = json.NewEncoder(w).Encode(client.Monitor{ID: 42, Type: tc.createdType})
				case req.Method == http.MethodGet && req.URL.Path == "/monitors/42":
					_ = json.NewEncoder(w).Encode(client.Monitor{ID: 42, Type: "THIRD_PARTY_SERVICE"})
				default:
					t.Errorf("unexpected request %s %s", req.Method, req.URL.Path)
					w.WriteHeader(http.StatusBadRequest)
				}
			})
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
			defer cancel()
			state := urlCaseMonitorState(t, monitorSchema(7, true, true), "https://example.com")
			plan := tfsdk.Plan(state)
			requireNoDiags(t, plan.SetAttribute(ctx, path.Root("id"), types.StringUnknown()))
			requireNoDiags(t, plan.SetAttribute(ctx, path.Root("type"), types.StringValue(tc.plannedType)))
			requireNoDiags(t, plan.SetAttribute(ctx, path.Root("is_paused"), types.BoolValue(true)))
			resp := resource.CreateResponse{State: tfsdk.State{Schema: state.Schema}}
			r.Create(ctx, resource.CreateRequest{Plan: plan}, &resp)
			require.True(t, resp.Diagnostics.HasError())
			require.Contains(t, resp.Diagnostics[0].Detail(), "third-party")
			require.True(t, resp.State.Raw.IsNull())
			require.Equal(t, tc.wantCalls, calls.Load())
		})
	}
}
