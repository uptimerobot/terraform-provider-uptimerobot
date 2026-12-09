package integration

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/stretchr/testify/require"
	"github.com/uptimerobot/terraform-provider-uptimerobot/internal/client"
)

func TestPagerDutyLocationFromAPI(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		integration *client.Integration
		wantValue   string
		wantOK      bool
	}{
		{
			name: "custom_value2_preferred",
			integration: &client.Integration{
				CustomValue2: "EU",
				Location:     "us",
			},
			wantValue: "eu",
			wantOK:    true,
		},
		{
			name: "fallback_to_location_field",
			integration: &client.Integration{
				Location: "US",
			},
			wantValue: "us",
			wantOK:    true,
		},
		{
			name: "missing",
			integration: &client.Integration{
				CustomValue2: "",
				Location:     "",
			},
			wantValue: "",
			wantOK:    false,
		},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			gotValue, gotOK := pagerDutyLocationFromAPI(tt.integration)
			if gotOK != tt.wantOK {
				t.Fatalf("ok mismatch: got=%v want=%v", gotOK, tt.wantOK)
			}
			if gotValue != tt.wantValue {
				t.Fatalf("value mismatch: got=%q want=%q", gotValue, tt.wantValue)
			}
		})
	}
}

func TestStickyEFUsesExplicitAPIValue(t *testing.T) {
	t.Parallel()

	got := stickyEF(types.Int64Value(2), "UpAndDown")
	if got.IsNull() || got.IsUnknown() {
		t.Fatal("expected known value")
	}
	if got.ValueInt64() != 1 {
		t.Fatalf("expected API value 1 to replace stale state, got %d", got.ValueInt64())
	}
}

func TestIntegrationSettingsMatch(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		integration *client.Integration
		want        bool
	}{
		{
			name: "matching",
			integration: &client.Integration{
				EnableNotificationsFor: "Down",
				SSLExpirationReminder:  true,
			},
			want: true,
		},
		{
			name: "notification drift",
			integration: &client.Integration{
				EnableNotificationsFor: "UpAndDown",
				SSLExpirationReminder:  true,
			},
		},
		{
			name: "ssl drift",
			integration: &client.Integration{
				EnableNotificationsFor: "Down",
				SSLExpirationReminder:  false,
			},
		},
		{name: "missing response"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := integrationSettingsMatch(tt.integration, "Down", true); got != tt.want {
				t.Fatalf("match mismatch: got=%v want=%v", got, tt.want)
			}
		})
	}
}

func TestRollbackIntegrationAfterCreateFailureDeletesCreatedIntegration(t *testing.T) {
	t.Parallel()

	var deleteCalled bool
	var getCalled bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "DELETE /integrations/101":
			deleteCalled = true
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{}`))
		case "GET /integrations/101":
			getCalled = true
			if !deleteCalled {
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(`{"id":101}`))
				return
			}
			http.Error(w, `{"message":"not found"}`, http.StatusNotFound)
		default:
			t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
		}
	}))
	defer srv.Close()

	apiClient := client.NewClient("test-key")
	apiClient.SetBaseURL(srv.URL)

	parentCtx, cancel := context.WithCancel(context.Background())
	cancel()

	var diags diag.Diagnostics
	rollbackIntegrationAfterCreateFailure(parentCtx, apiClient, 101, errors.New("update failed"), &diags)

	if !deleteCalled {
		t.Fatal("expected rollback delete to be called")
	}
	if !getCalled {
		t.Fatal("expected rollback wait to confirm deletion")
	}
	if !diags.HasError() {
		t.Fatal("expected diagnostic for original update failure")
	}
	if !strings.Contains(diags[0].Detail(), "rolled it back by deleting it") {
		t.Fatalf("unexpected diagnostic: %#v", diags)
	}
}

func TestIntegrationCreateLockKeyNormalizesAndHashesValue(t *testing.T) {
	t.Parallel()

	key := integrationCreateLockKey(" Mattermost ", " https://example.com/hook ")
	if key == "" {
		t.Fatal("expected non-empty lock key")
	}
	if key != integrationCreateLockKey("mattermost", "https://example.com/hook") {
		t.Fatalf("expected type and value whitespace/case normalization")
	}
	if key == integrationCreateLockKey("webhook", "https://example.com/hook") {
		t.Fatalf("expected integration type to contribute to lock key")
	}
	if strings.Contains(key, "example.com") {
		t.Fatalf("expected lock key to avoid storing the sensitive integration value")
	}
}

func TestLockIntegrationCreateSerializesSameKey(t *testing.T) {
	t.Parallel()

	key := "test-lock-" + t.Name()
	unlock, err := lockIntegrationCreate(context.Background(), key)
	if err != nil {
		t.Fatalf("first lock failed: %v", err)
	}

	acquired := make(chan struct{})
	releaseSecond := make(chan struct{})
	errCh := make(chan error, 1)
	go func() {
		unlockSecond, err := lockIntegrationCreate(context.Background(), key)
		if err != nil {
			errCh <- err
			return
		}
		close(acquired)
		<-releaseSecond
		unlockSecond()
		errCh <- nil
	}()

	select {
	case <-acquired:
		t.Fatal("second lock acquired before first lock was released")
	case err := <-errCh:
		t.Fatalf("second lock failed early: %v", err)
	case <-time.After(25 * time.Millisecond):
	}

	unlock()

	select {
	case <-acquired:
	case err := <-errCh:
		t.Fatalf("second lock failed: %v", err)
	case <-time.After(time.Second):
		t.Fatal("second lock did not acquire after first lock was released")
	}

	close(releaseSecond)
	if err := <-errCh; err != nil {
		t.Fatalf("second lock returned error: %v", err)
	}
}

func TestPagerDutyAutoResolveFromAPI(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		integration *client.Integration
		wantValue   bool
		wantOK      bool
	}{
		{
			name: "from_custom_value_true",
			integration: &client.Integration{
				CustomValue: "1",
			},
			wantValue: true,
			wantOK:    true,
		},
		{
			name: "from_custom_value_false",
			integration: &client.Integration{
				CustomValue: "false",
			},
			wantValue: false,
			wantOK:    true,
		},
		{
			name: "fallback_to_field",
			integration: &client.Integration{
				AutoResolve: true,
			},
			wantValue: true,
			wantOK:    true,
		},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			gotValue, gotOK := pagerDutyAutoResolveFromAPI(tt.integration)
			if gotOK != tt.wantOK {
				t.Fatalf("ok mismatch: got=%v want=%v", gotOK, tt.wantOK)
			}
			if gotValue != tt.wantValue {
				t.Fatalf("value mismatch: got=%v want=%v", gotValue, tt.wantValue)
			}
		})
	}
}

func TestStickyStringPreferPrevOnMismatch(t *testing.T) {
	t.Parallel()

	prev := types.StringValue("eu")
	got := stickyStringPreferPrevOnMismatch(prev, "us", nil)
	if got.IsNull() || got.IsUnknown() {
		t.Fatal("expected known value")
	}
	if got.ValueString() != "eu" {
		t.Fatalf("expected previous value to win on mismatch, got=%q", got.ValueString())
	}

	got = stickyStringPreferPrevOnMismatch(prev, "eu", nil)
	if got.ValueString() != "eu" {
		t.Fatalf("expected matching api value, got=%q", got.ValueString())
	}

	got = stickyStringPreferPrevOnMismatch(types.StringNull(), "us", nil)
	if got.ValueString() != "us" {
		t.Fatalf("expected api value when previous is null, got=%q", got.ValueString())
	}
}

func TestExpandWebhookCustomHeaders(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	headers := types.MapValueMust(types.StringType, map[string]attr.Value{
		"Authorization": types.StringValue("Bearer token"),
		"X-Source":      types.StringValue("terraform"),
	})

	got, diags := expandWebhookCustomHeaders(ctx, "webhook", headers)
	if diags.HasError() {
		t.Fatalf("unexpected diagnostics: %+v", diags)
	}
	if got == nil {
		t.Fatal("expected custom headers pointer")
	}
	if (*got)["Authorization"] != "Bearer token" || (*got)["X-Source"] != "terraform" {
		t.Fatalf("unexpected custom headers: %#v", *got)
	}

	empty, diags := expandWebhookCustomHeaders(ctx, "webhook", types.MapValueMust(types.StringType, map[string]attr.Value{}))
	if diags.HasError() {
		t.Fatalf("unexpected diagnostics for empty map: %+v", diags)
	}
	if empty == nil || len(*empty) != 0 {
		t.Fatalf("expected empty map pointer for clear, got %#v", empty)
	}
}

func TestExpandWebhookCustomHeadersRejectsInvalidUsage(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	headers := types.MapValueMust(types.StringType, map[string]attr.Value{
		"Authorization": types.StringValue("Bearer token"),
	})

	if _, diags := expandWebhookCustomHeaders(ctx, "slack", headers); !diags.HasError() {
		t.Fatal("expected diagnostics for non-webhook custom_headers")
	}

	invalidName := types.MapValueMust(types.StringType, map[string]attr.Value{
		"Bad Header": types.StringValue("value"),
	})
	if _, diags := expandWebhookCustomHeaders(ctx, "webhook", invalidName); !diags.HasError() {
		t.Fatal("expected diagnostics for invalid header name")
	}

	duplicate := types.MapValueMust(types.StringType, map[string]attr.Value{
		"X-Test": types.StringValue("one"),
		"x-test": types.StringValue("two"),
	})
	if _, diags := expandWebhookCustomHeaders(ctx, "webhook", duplicate); !diags.HasError() {
		t.Fatal("expected diagnostics for case-insensitive duplicate header names")
	}
}

func TestWebhookCustomHeadersState(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	prev := types.MapValueMust(types.StringType, map[string]attr.Value{
		"Authorization": types.StringValue("Bearer old"),
	})

	got, diags := webhookCustomHeadersState(ctx, prev, map[string]string{
		"Authorization": "Bearer new",
	})
	if diags.HasError() {
		t.Fatalf("unexpected diagnostics: %+v", diags)
	}
	var gotMap map[string]string
	diags.Append(got.ElementsAs(ctx, &gotMap, false)...)
	if diags.HasError() {
		t.Fatalf("unexpected map diagnostics: %+v", diags)
	}
	if gotMap["Authorization"] != "Bearer new" {
		t.Fatalf("expected API headers to win, got %#v", gotMap)
	}

	got, diags = webhookCustomHeadersState(ctx, prev, nil)
	if diags.HasError() {
		t.Fatalf("unexpected diagnostics: %+v", diags)
	}
	if got.IsNull() || got.IsUnknown() {
		t.Fatal("expected previous headers to be preserved when API omits customHeaders")
	}

	got, diags = webhookCustomHeadersState(ctx, types.MapNull(types.StringType), nil)
	if diags.HasError() {
		t.Fatalf("unexpected diagnostics: %+v", diags)
	}
	if !got.IsNull() {
		t.Fatalf("expected null headers when API and state omit customHeaders, got %#v", got)
	}
}

func TestParseWebhookStateFields_PostValueString(t *testing.T) {
	t.Parallel()

	fields, err := parseWebhookStateFields(`{"postValue":"{\"b\":\"x\",\"a\":1}","sendJSON":"1","sendQuery":"0","sendPost":"0"}`)
	if err != nil {
		t.Fatalf("parseWebhookStateFields returned error: %v", err)
	}

	if fields.PostValue.IsNull() || fields.PostValue.ValueString() != `{"a":1,"b":"x"}` {
		t.Fatalf("expected normalized post_value, got %q", fields.PostValue.ValueString())
	}
	if !fields.PostValueKnown {
		t.Fatalf("expected postValue to be marked known")
	}
	if !fields.SendAsJSON.ValueBool() || !fields.SendAsJSONKnown {
		t.Fatalf("expected send_as_json to be true and known")
	}
	if fields.SendAsQueryString.ValueBool() || !fields.SendAsQueryKnown {
		t.Fatalf("expected send_as_query_string to be false and known")
	}
	if fields.SendAsPostParameters.ValueBool() || !fields.SendAsPostKnown {
		t.Fatalf("expected send_as_post_parameters to be false and known")
	}
}

func TestParseWebhookStateFields_PostValueObject(t *testing.T) {
	t.Parallel()

	fields, err := parseWebhookStateFields(`{"postValue":{"b":"x","a":1},"sendJSON":true,"sendQuery":false,"sendPost":0}`)
	if err != nil {
		t.Fatalf("parseWebhookStateFields returned error: %v", err)
	}

	if fields.PostValue.IsNull() || fields.PostValue.ValueString() != `{"a":1,"b":"x"}` {
		t.Fatalf("expected normalized post_value, got %q", fields.PostValue.ValueString())
	}
	if !fields.SendAsJSON.ValueBool() {
		t.Fatalf("expected send_as_json to be true")
	}
}

func TestWebhookDeliveryFlag(t *testing.T) {
	t.Parallel()
	require.Nil(t, webhookDeliveryFlag(types.BoolNull()))
	require.Nil(t, webhookDeliveryFlag(types.BoolUnknown()))
	for _, value := range []bool{false, true} {
		require.Equal(t, &value, webhookDeliveryFlag(types.BoolValue(value)))
	}
}

func TestWebhookDeliveryFlagsRead(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"id":101,"type":"Webhook","sendAsQueryString":true,"sendAsPostParameters":false}`))
	}))
	defer srv.Close()
	r := &integrationResource{client: client.NewClient("test-key")}
	r.client.SetBaseURL(srv.URL)
	var schemaResp resource.SchemaResponse
	r.Schema(t.Context(), resource.SchemaRequest{}, &schemaResp)

	webhook := types.StringValue("webhook")
	on, off, unset := types.BoolValue(true), types.BoolValue(false), types.BoolNull()
	for _, tt := range []struct {
		name      string
		priorType types.String
		query     types.Bool
		post      types.Bool
		wantQuery types.Bool
		wantPost  types.Bool
	}{
		{"import reads both flags", types.StringNull(), unset, unset, on, off},
		{"unmanaged query, managed post drifts", webhook, unset, on, unset, off},
		{"managed query drifts, unmanaged post", webhook, off, unset, on, unset},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx := t.Context()
			model := integrationResourceModel{
				ID: types.StringValue("101"), Type: tt.priorType, CustomHeaders: types.MapNull(types.StringType),
				SendAsQueryString: tt.query, SendAsPostParameters: tt.post,
			}
			state := tfsdk.State{Schema: schemaResp.Schema}
			require.Empty(t, state.Set(ctx, &model))
			resp := resource.ReadResponse{State: state}
			r.Read(ctx, resource.ReadRequest{State: state}, &resp)
			require.Empty(t, resp.Diagnostics)
			require.Empty(t, resp.State.Get(ctx, &model))
			require.Equal(t, tt.wantQuery, model.SendAsQueryString)
			require.Equal(t, tt.wantPost, model.SendAsPostParameters)
		})
	}
}

func TestWebhookStateKeepsPreviousValuesWhenAPIOmitsConfig(t *testing.T) {
	t.Parallel()

	prevBool := types.BoolValue(true)
	gotBool := webhookBoolState(types.BoolValue(false), false, prevBool, nil)
	if gotBool.IsNull() || !gotBool.ValueBool() {
		t.Fatalf("expected previous webhook bool value to be preserved")
	}

	topLevelTrue := true
	gotTopLevelBool := webhookBoolState(types.BoolValue(false), false, types.BoolNull(), &topLevelTrue)
	if gotTopLevelBool.IsNull() || !gotTopLevelBool.ValueBool() {
		t.Fatalf("expected top-level webhook bool value to be used")
	}

	topLevelFalse := false
	gotTopLevelFalse := webhookBoolState(types.BoolValue(true), false, prevBool, &topLevelFalse)
	if gotTopLevelFalse.IsNull() || gotTopLevelFalse.ValueBool() {
		t.Fatalf("expected explicit false from top-level webhook field to win")
	}

	gotKnownFalse := webhookBoolState(types.BoolValue(false), true, prevBool, &topLevelTrue)
	if gotKnownFalse.IsNull() || gotKnownFalse.ValueBool() {
		t.Fatalf("expected explicit false from webhook config to win")
	}

	prevPostValue := types.StringValue(`{"message":"existing"}`)
	gotPostValue, err := webhookPostValueState(types.StringNull(), false, prevPostValue, "")
	if err != nil {
		t.Fatalf("webhookPostValueState returned error: %v", err)
	}
	if gotPostValue.IsNull() || gotPostValue.ValueString() != prevPostValue.ValueString() {
		t.Fatalf("expected previous post_value to be preserved, got %q", gotPostValue.ValueString())
	}
}
