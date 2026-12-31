package resources

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"github.com/stackopshq/terraform-provider-pangolin/internal/client"
)

// routeClient serves "METHOD /path" -> "status body"; anything else is a 400.
func routeClient(t *testing.T, routes map[string]string) *client.Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		data, ok := routes[r.Method+" "+r.URL.Path]
		if status, isStatus := map[string]int{"403": 403, "404": 404}[data]; isStatus || !ok {
			if !ok {
				status = http.StatusBadRequest
			}
			w.WriteHeader(status)
			_, _ = w.Write([]byte(`{"success":false,"error":true,"message":"no"}`))
			return
		}
		_, _ = w.Write([]byte(`{"success":true,"data":` + data + `}`))
	}))
	t.Cleanup(srv.Close)
	return client.NewClient(srv.URL, "k", "org")
}

func schemaOf(r resource.Resource) schema.Schema {
	var resp resource.SchemaResponse
	r.Schema(context.Background(), resource.SchemaRequest{}, &resp)
	return resp.Schema
}

// nullRaw is an object of the resource type with every attribute null.
func nullRaw(s schema.Schema) tftypes.Value {
	typ := s.Type().TerraformType(context.Background()).(tftypes.Object)
	attrs := map[string]tftypes.Value{}
	for name, t := range typ.AttributeTypes {
		attrs[name] = tftypes.NewValue(t, nil)
	}
	return tftypes.NewValue(typ, attrs)
}

// create runs Create and returns the id left in the state (0: none) and
// whether it failed.
func create(t *testing.T, r resource.Resource, attrs map[string]any) (tfsdk.State, int64, bool) {
	t.Helper()
	ctx := context.Background()
	s := schemaOf(r)
	plan := tfsdk.Plan{Schema: s, Raw: nullRaw(s)}
	for name, v := range attrs {
		if d := plan.SetAttribute(ctx, path.Root(name), v); d.HasError() {
			t.Fatalf("%s: %v", name, d)
		}
	}
	resp := resource.CreateResponse{State: tfsdk.State{Schema: s, Raw: tftypes.NewValue(s.Type().TerraformType(ctx), nil)}}
	r.Create(ctx, resource.CreateRequest{Plan: plan}, &resp)
	var id types.Int64
	if !resp.State.Raw.IsNull() {
		resp.State.GetAttribute(ctx, path.Root("id"), &id)
	}
	return resp.State, id.ValueInt64(), resp.Diagnostics.HasError()
}

// A create whose follow-up call fails must leave the object in the state.
func TestCreate_FollowUpFailureKeepsTheObject(t *testing.T) {
	name := map[string]any{"name": "n"}
	if _, id, failed := create(t, &RoleResource{client: routeClient(t, map[string]string{"PUT /v1/org/org/role": `{"roleId":7}`})}, name); id != 7 || !failed {
		t.Errorf("role: id = %d, failed = %v, want 7 and an error", id, failed)
	}
	if _, id, failed := create(t, &IDPResource{client: routeClient(t, map[string]string{"PUT /v1/idp/oidc": `{"idpId":8}`})}, name); id != 8 || !failed {
		t.Errorf("idp: id = %d, failed = %v, want 8 and an error", id, failed)
	}
	st, id, failed := create(t, &OLMClientResource{client: routeClient(t, map[string]string{
		"GET /v1/org/org/pick-client-defaults": `{"olmId":"o","olmSecret":"s","subnet":"10.0.0.1"}`,
		"PUT /v1/org/org/client":               `{"clientId":9,"name":"n"}`,
	})}, map[string]any{"name": "n", "blocked": true})
	var secret types.String
	st.GetAttribute(context.Background(), path.Root("secret"), &secret)
	if id != 9 || !failed || secret.ValueString() != "s" {
		t.Errorf("olm client: id = %d, failed = %v, secret kept = %v", id, failed, !secret.IsNull())
	}
}

// A failed delete keeps the login provider in the state; a 404 is a success.
func TestIDPDelete_OnlyA404IsGone(t *testing.T) {
	ctx := context.Background()
	for answer, wantErr := range map[string]bool{"403": true, "404": false, "{}": false} {
		r := &IDPResource{client: routeClient(t, map[string]string{"DELETE /v1/idp/3": answer})}
		s := schemaOf(r)
		state := tfsdk.State{Schema: s, Raw: nullRaw(s)}
		state.SetAttribute(ctx, path.Root("id"), int64(3))
		resp := resource.DeleteResponse{State: state}
		r.Delete(ctx, resource.DeleteRequest{State: state}, &resp)
		if resp.Diagnostics.HasError() != wantErr {
			t.Errorf("%s: diagnostics = %v, want error %v", answer, resp.Diagnostics, wantErr)
		}
	}
}

// The server cascades a deleted scope to its budgets and guardrails, so a
// scope being recreated (unknown ID) replaces them; a move updates in place.
func TestAIScope_UnknownScopeReplaces(t *testing.T) {
	ctx := context.Background()
	for _, r := range []resource.Resource{&AIBudgetResource{}, &AIGuardrailResource{}} {
		s := schemaOf(r)
		raw := tfsdk.State{Schema: s, Raw: nullRaw(s)}
		other := tfsdk.Plan{Schema: s, Raw: nullRaw(s)}
		other.SetAttribute(ctx, path.Root("id"), int64(1))
		for _, tc := range []struct {
			provider types.Int64
			key      types.String
			want     bool
		}{
			{types.Int64Unknown(), types.StringUnknown(), true},
			{types.Int64Value(2), types.StringValue("b"), false},
		} {
			ir := planmodifier.Int64Response{PlanValue: tc.provider}
			s.Attributes["provider_id"].(schema.Int64Attribute).PlanModifiers[0].PlanModifyInt64(ctx, planmodifier.Int64Request{
				State: raw, Plan: other, StateValue: types.Int64Value(1), PlanValue: tc.provider,
			}, &ir)
			sr := planmodifier.StringResponse{PlanValue: tc.key}
			s.Attributes["virtual_api_key_id"].(schema.StringAttribute).PlanModifiers[0].PlanModifyString(ctx, planmodifier.StringRequest{
				State: raw, Plan: other, StateValue: types.StringValue("a"), PlanValue: tc.key,
			}, &sr)
			if ir.RequiresReplace != tc.want || sr.RequiresReplace != tc.want {
				t.Errorf("%T: replace = %v / %v, want %v", r, ir.RequiresReplace, sr.RequiresReplace, tc.want)
			}
		}
	}
}

func TestHTTPResource_HealthIsNotPromised(t *testing.T) {
	if m := schemaOf(&HTTPResource{}).Attributes["health"].(schema.StringAttribute).PlanModifiers; len(m) != 0 {
		t.Errorf("health has plan modifiers %v: the probes move it during an apply", m)
	}
}

func TestVirtualAPIKeyRead_EmptySecretAndExpiry(t *testing.T) {
	ctx := context.Background()
	r := &VirtualAPIKeyResource{client: routeClient(t, map[string]string{
		"GET /v1/virtual-api-key/abc": `{"virtualApiKey":{"virtualApiKeyId":"abc","name":"k","allResources":true,"secret":"","expiresAt":1000}}`,
	})}
	s := schemaOf(r)
	state := tfsdk.State{Schema: s, Raw: nullRaw(s)}
	state.SetAttribute(ctx, path.Root("id"), "abc")
	state.SetAttribute(ctx, path.Root("secret"), "kept")
	resp := resource.ReadResponse{State: state}
	r.Read(ctx, resource.ReadRequest{State: state}, &resp)
	var secret types.String
	resp.State.GetAttribute(ctx, path.Root("secret"), &secret)
	if secret.ValueString() != "kept" {
		t.Error("an empty secret from the server replaced the known one")
	}
	if resp.Diagnostics.HasError() || resp.Diagnostics.WarningsCount() != 1 {
		t.Errorf("diagnostics = %v, want one expiry warning", resp.Diagnostics)
	}
}

func TestVirtualAPIKeyExpiryWarning(t *testing.T) {
	now := time.UnixMilli(5000)
	past, future := int64(4000), int64(6000)
	for _, tc := range []struct {
		at         *int64
		undeclared bool
		want       string
	}{
		{nil, true, ""}, {&future, false, ""}, {&past, false, "expired"}, {&future, true, "outside Terraform"},
	} {
		got := virtualAPIKeyExpiryWarning(tc.at, tc.undeclared, now)
		if (tc.want == "") != (got == "") || !strings.Contains(got, tc.want) {
			t.Errorf("warning = %q, want %q", got, tc.want)
		}
	}
}
