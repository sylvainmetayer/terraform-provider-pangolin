package resources

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/stackopshq/terraform-provider-pangolin/internal/client"
)

func guardrailModel() AIGuardrailResourceModel {
	return AIGuardrailResourceModel{
		ID:         types.Int64Value(4),
		ProviderID: types.Int64Null(), ModelID: types.Int64Null(), ResourceID: types.Int64Value(7),
		SiteResourceID: types.Int64Null(), RoleID: types.Int64Null(), VirtualAPIKeyID: types.StringNull(),
		SecretsAction: types.StringValue("redact"),
		PIIDetectors: map[string]aiPIIDetectorModel{
			"EMAIL":       {Action: types.StringValue("redact"), Pattern: types.StringNull(), AllowedValues: aiGuardrailStrings([]string{"a@example.com"})},
			"CREDIT_CARD": {Action: types.StringValue("block"), Pattern: types.StringValue("x"), AllowedValues: types.ListNull(types.StringType)},
		},
		RegexRules: []aiRegexRuleModel{{
			Name: types.StringValue("IBAN"), Pattern: types.StringValue("FR"), Flags: types.StringValue("i"),
			Action: types.StringValue("redact"), RedactionStrategy: types.StringValue("replace"),
			EntityType: types.StringValue("IBAN"), AllowedValues: aiGuardrailStrings(nil),
		}},
		Enabled: types.BoolValue(true),
	}
}

const guardrailChecks = `"secretsEnabled":true,"secretsAction":"redact",` +
	`"piiDetectors":[{"type":"CREDIT_CARD","action":"block","pattern":"x"},{"type":"EMAIL","action":"redact","allowedValues":["a@example.com"]}],` +
	`"regexRules":[{"name":"IBAN","pattern":"FR","flags":"i","action":"redact","redactionStrategy":"replace","entityType":"IBAN","allowedValues":[]}],"enabled":true}`

// Create refuses null scopes (omitted); update sends them to clear the old one.
func TestAIGuardrailRequests(t *testing.T) {
	create, diags := aiGuardrailCreateRequest(context.Background(), guardrailModel())
	if diags.HasError() {
		t.Fatal(diags)
	}
	c, _ := json.Marshal(create)
	if want := `{"resourceId":7,` + guardrailChecks; string(c) != want {
		t.Errorf("create = %s, want %s", c, want)
	}
	update, _ := aiGuardrailUpdateRequest(context.Background(), guardrailModel())
	u, _ := json.Marshal(update)
	want := `{"providerId":null,"modelId":null,"resourceId":7,"siteResourceId":null,"roleId":null,"virtualApiKeyId":null,` + guardrailChecks
	if string(u) != want {
		t.Errorf("update = %s, want %s", u, want)
	}
}

// Unset checks are sent off, never null: update must clear the previous ones.
func TestAIGuardrailRequest_NothingSet(t *testing.T) {
	req, _ := aiGuardrailCreateRequest(context.Background(), AIGuardrailResourceModel{Enabled: types.BoolValue(false)})
	got, _ := json.Marshal(req)
	if want := `{"secretsEnabled":false,"secretsAction":"block","piiDetectors":[],"regexRules":[],"enabled":false}`; string(got) != want {
		t.Errorf("got %s, want %s", got, want)
	}
}

// What the server answers to a request must read back as the planned model,
// else every apply fails with an inconsistent result.
func TestAIGuardrail_RoundTrip(t *testing.T) {
	for name, want := range map[string]AIGuardrailResourceModel{
		"full": guardrailModel(),
		"bare": {ID: types.Int64Value(4), SecretsAction: types.StringNull(), Enabled: types.BoolValue(true)},
	} {
		req, _ := aiGuardrailCreateRequest(context.Background(), want)
		raw, _ := json.Marshal(req)
		var g client.AIGuardrail
		if err := json.Unmarshal(raw, &g); err != nil {
			t.Fatal(err)
		}
		g.GuardrailID = 4
		if got := aiGuardrailToModel(&g); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: got %+v, want %+v", name, got, want)
		}
	}
}

func TestAIGuardrailSchema(t *testing.T) {
	resp := &resource.SchemaResponse{}
	NewAIGuardrailResource().Schema(context.Background(), resource.SchemaRequest{}, resp)
	if d := resp.Schema.ValidateImplementation(context.Background()); d.HasError() {
		t.Fatal(d)
	}
}
