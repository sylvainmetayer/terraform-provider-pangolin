package resources

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"

	"github.com/hashicorp/terraform-plugin-framework-validators/listvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/mapvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/listdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/stackopshq/terraform-provider-pangolin/internal/client"
	"github.com/stackopshq/terraform-provider-pangolin/internal/tfconv"
)

var (
	_ resource.Resource                = &AIGuardrailResource{}
	_ resource.ResourceWithImportState = &AIGuardrailResource{}
)

// AIGuardrailResource manages the content checks of the AI gateway for one scope.
type AIGuardrailResource struct {
	client *client.Client
}

// AIGuardrailResourceModel describes the resource data model.
type AIGuardrailResourceModel struct {
	ID              types.Int64                   `tfsdk:"id"`
	ProviderID      types.Int64                   `tfsdk:"provider_id"`
	ModelID         types.Int64                   `tfsdk:"model_id"`
	ResourceID      types.Int64                   `tfsdk:"resource_id"`
	SiteResourceID  types.Int64                   `tfsdk:"site_resource_id"`
	RoleID          types.Int64                   `tfsdk:"role_id"`
	VirtualAPIKeyID types.String                  `tfsdk:"virtual_api_key_id"`
	SecretsAction   types.String                  `tfsdk:"secrets_action"`
	PIIDetectors    map[string]aiPIIDetectorModel `tfsdk:"pii_detectors"`
	RegexRules      []aiRegexRuleModel            `tfsdk:"regex_rules"`
	Enabled         types.Bool                    `tfsdk:"enabled"`
}

type aiPIIDetectorModel struct {
	Action        types.String `tfsdk:"action"`
	Pattern       types.String `tfsdk:"pattern"`
	AllowedValues types.List   `tfsdk:"allowed_values"`
}

type aiRegexRuleModel struct {
	Name              types.String `tfsdk:"name"`
	Pattern           types.String `tfsdk:"pattern"`
	Flags             types.String `tfsdk:"flags"`
	Action            types.String `tfsdk:"action"`
	RedactionStrategy types.String `tfsdk:"redaction_strategy"`
	EntityType        types.String `tfsdk:"entity_type"`
	AllowedValues     types.List   `tfsdk:"allowed_values"`
}

// NewAIGuardrailResource returns a new resource factory.
func NewAIGuardrailResource() resource.Resource {
	return &AIGuardrailResource{}
}

func (r *AIGuardrailResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_ai_guardrail"
}

var (
	aiGuardrailAction = []validator.String{stringvalidator.OneOf("block", "redact", "detect")}
	aiGuardrailValues = []validator.List{
		listvalidator.SizeAtMost(500),
		listvalidator.ValueStringsAre(stringvalidator.LengthAtMost(1000)),
	}
)

func (r *AIGuardrailResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Manages the AI guardrails of one scope (Pangolin 1.29+): what the AI gateway looks for in the text of a " +
			"request, and whether it blocks the request, redacts the match or only logs it. The scope is one AI provider, AI " +
			"model, public inference resource, private inference resource, role or virtual API key, or the whole organization " +
			"when none is set. A scope holds one guardrail; when several apply to a request, the strictest action wins.",
		Attributes: map[string]schema.Attribute{
			"id": schema.Int64Attribute{
				Description:   "The numeric guardrail ID.",
				Computed:      true,
				PlanModifiers: []planmodifier.Int64{int64planmodifier.UseStateForUnknown()},
			},
			"provider_id":      aiBudgetIntScope("provider_id", "ID of the `pangolin_ai_provider` the guardrail applies to."),
			"model_id":         aiBudgetIntScope("model_id", "ID of the `pangolin_ai_model` the guardrail applies to."),
			"resource_id":      aiBudgetIntScope("resource_id", "ID of the public inference `pangolin_resource` the guardrail applies to."),
			"site_resource_id": aiBudgetIntScope("site_resource_id", "ID of the private inference `pangolin_site_resource` the guardrail applies to."),
			"role_id":          aiBudgetIntScope("role_id", "ID of the `pangolin_role` the guardrail applies to."),
			"virtual_api_key_id": schema.StringAttribute{
				Description: "ID of the `pangolin_virtual_api_key` the guardrail applies to. " +
					"At most one scope attribute may be set; none means the whole organization.",
				Optional: true,
				Validators: []validator.String{
					stringvalidator.LengthAtLeast(1),
					stringvalidator.ConflictsWith(aiBudgetConflicts("virtual_api_key_id")...),
				},
				PlanModifiers: []planmodifier.String{aiVirtualAPIKeyScopeReplace()},
			},
			"secrets_action": schema.StringAttribute{
				Description: "Turns on secrets detection (API keys, tokens, private keys) with this action: `block`, `redact` or `detect` (log only). Unset, secrets are not looked for.",
				Optional:    true,
				Validators:  aiGuardrailAction,
			},
			"pii_detectors": schema.MapNestedAttribute{
				Description: "Built-in personal data detectors to turn on, by type: `EMAIL`, `PHONE_NUMBER` (US format unless `pattern` is set), `US_SSN`, `CREDIT_CARD` or `IP_ADDRESS` (IPv4).",
				Optional:    true,
				Validators: []validator.Map{
					mapvalidator.SizeAtLeast(1),
					mapvalidator.KeysAre(stringvalidator.OneOf("EMAIL", "PHONE_NUMBER", "US_SSN", "CREDIT_CARD", "IP_ADDRESS")),
				},
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"action": schema.StringAttribute{
							Description: "`block`, `redact` or `detect` (log only).",
							Required:    true,
							Validators:  aiGuardrailAction,
						},
						"pattern": schema.StringAttribute{
							Description: "RE2 pattern that replaces the built-in one.",
							Optional:    true,
							Validators:  []validator.String{stringvalidator.LengthBetween(1, 1000)},
						},
						"allowed_values": schema.ListAttribute{
							Description: "Whole matches (case-insensitive) that are let through.",
							ElementType: types.StringType,
							Optional:    true,
							Validators:  append([]validator.List{listvalidator.SizeAtLeast(1)}, aiGuardrailValues...),
						},
					},
				},
			},
			"regex_rules": schema.ListNestedAttribute{
				Description: "Custom rules, at most 100.",
				Optional:    true,
				Validators:  []validator.List{listvalidator.SizeBetween(1, 100)},
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"name": schema.StringAttribute{
							Description: "Name shown in the log and in block messages.",
							Required:    true,
							// The server trims the name: a padded one could never match its applied value.
							Validators: []validator.String{
								stringvalidator.LengthBetween(1, 255),
								stringvalidator.RegexMatches(regexp.MustCompile(`^\S(?s:.*\S)?$`), "must not start or end with a space"),
							},
						},
						"pattern": schema.StringAttribute{
							Description: "RE2 pattern: no lookaround, no backreferences.",
							Required:    true,
							Validators:  []validator.String{stringvalidator.LengthBetween(1, 1000)},
						},
						"flags": schema.StringAttribute{
							Description: "Any of `i`, `m` and `s`, in that order. Defaults to none.",
							Optional:    true,
							Computed:    true,
							Default:     stringdefault.StaticString(""),
							Validators:  []validator.String{stringvalidator.OneOf("", "i", "m", "s", "im", "is", "ms", "ims")},
						},
						"action": schema.StringAttribute{
							Description: "`block`, `redact` or `detect` (log only). Defaults to `block`.",
							Optional:    true,
							Computed:    true,
							Default:     stringdefault.StaticString("block"),
							Validators:  aiGuardrailAction,
						},
						"redaction_strategy": schema.StringAttribute{
							Description: "With `redact`: `replace` (by `[entity_type]`), `mask` or `hash`. Defaults to `replace`.",
							Optional:    true,
							Computed:    true,
							Default:     stringdefault.StaticString("replace"),
							Validators:  []validator.String{stringvalidator.OneOf("replace", "mask", "hash")},
						},
						"entity_type": schema.StringAttribute{
							Description: "Token written in place of a match, e.g. `IBAN` gives `[IBAN]`. Letters, digits and underscores.",
							Optional:    true,
							Computed:    true,
							Default:     stringdefault.StaticString(""),
							Validators: []validator.String{
								stringvalidator.RegexMatches(regexp.MustCompile(`^[A-Za-z0-9_]{0,64}$`), "must be at most 64 letters, digits or underscores"),
							},
						},
						"allowed_values": schema.ListAttribute{
							Description: "Whole matches (case-insensitive) that are let through. Defaults to none.",
							ElementType: types.StringType,
							Optional:    true,
							Computed:    true,
							Default:     listdefault.StaticValue(types.ListValueMust(types.StringType, []attr.Value{})),
							Validators:  aiGuardrailValues,
						},
					},
				},
			},
			"enabled": schema.BoolAttribute{
				Description: "Whether the guardrail is active. Defaults to `true`.",
				Optional:    true,
				Computed:    true,
				Default:     booldefault.StaticBool(true),
			},
		},
	}
}

func (r *AIGuardrailResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	c, ok := req.ProviderData.(*client.Client)
	if !ok {
		resp.Diagnostics.AddError("Unexpected Resource Configure Type", "Expected *client.Client")
		return
	}
	r.client = c
}

func aiGuardrailCreateRequest(ctx context.Context, m AIGuardrailResourceModel) (*client.AIGuardrailRequest, diag.Diagnostics) {
	var diags diag.Diagnostics
	req := &client.AIGuardrailRequest{
		ProviderID:      int64PtrToIntPtr(m.ProviderID),
		ModelID:         int64PtrToIntPtr(m.ModelID),
		ResourceID:      int64PtrToIntPtr(m.ResourceID),
		SiteResourceID:  int64PtrToIntPtr(m.SiteResourceID),
		RoleID:          int64PtrToIntPtr(m.RoleID),
		VirtualAPIKeyID: m.VirtualAPIKeyID.ValueStringPointer(),
		SecretsEnabled:  !m.SecretsAction.IsNull(),
		SecretsAction:   "block",
		PIIDetectors:    []client.AIPIIDetector{},
		RegexRules:      []client.AIRegexRule{},
		Enabled:         m.Enabled.ValueBool(),
	}
	if req.SecretsEnabled {
		req.SecretsAction = m.SecretsAction.ValueString()
	}
	for _, kind := range slices.Sorted(maps.Keys(m.PIIDetectors)) {
		d := m.PIIDetectors[kind]
		out := client.AIPIIDetector{Type: kind, Action: d.Action.ValueString(), Pattern: d.Pattern.ValueStringPointer()}
		diags.Append(d.AllowedValues.ElementsAs(ctx, &out.AllowedValues, false)...)
		req.PIIDetectors = append(req.PIIDetectors, out)
	}
	for _, rule := range m.RegexRules {
		out := client.AIRegexRule{
			Name:              rule.Name.ValueString(),
			Pattern:           rule.Pattern.ValueString(),
			Flags:             rule.Flags.ValueString(),
			Action:            rule.Action.ValueString(),
			RedactionStrategy: rule.RedactionStrategy.ValueString(),
			EntityType:        rule.EntityType.ValueString(),
			AllowedValues:     []string{},
		}
		diags.Append(rule.AllowedValues.ElementsAs(ctx, &out.AllowedValues, false)...)
		req.RegexRules = append(req.RegexRules, out)
	}
	return req, diags
}

// aiGuardrailUpdateRequest has the create fields; only the JSON tags differ
// (the scopes are always sent on update, null clears one).
func aiGuardrailUpdateRequest(ctx context.Context, m AIGuardrailResourceModel) (*client.AIGuardrailUpdateRequest, diag.Diagnostics) {
	req, diags := aiGuardrailCreateRequest(ctx, m)
	u := client.AIGuardrailUpdateRequest(*req)
	return &u, diags
}

func aiGuardrailStrings(values []string) types.List {
	elems := make([]attr.Value, len(values))
	for i, v := range values {
		elems[i] = types.StringValue(v)
	}
	return types.ListValueMust(types.StringType, elems)
}

func aiGuardrailToModel(g *client.AIGuardrail) AIGuardrailResourceModel {
	m := AIGuardrailResourceModel{
		ID:              types.Int64Value(int64(g.GuardrailID)),
		ProviderID:      tfconv.Int64FromIntPtr(g.ProviderID),
		ModelID:         tfconv.Int64FromIntPtr(g.ModelID),
		ResourceID:      tfconv.Int64FromIntPtr(g.ResourceID),
		SiteResourceID:  tfconv.Int64FromIntPtr(g.SiteResourceID),
		RoleID:          tfconv.Int64FromIntPtr(g.RoleID),
		VirtualAPIKeyID: types.StringPointerValue(g.VirtualAPIKeyID),
		SecretsAction:   types.StringNull(),
		Enabled:         types.BoolValue(g.Enabled),
	}
	if g.SecretsEnabled {
		m.SecretsAction = types.StringValue(g.SecretsAction)
	}
	// Empty lists stay null: the schema refuses an empty one.
	for _, d := range g.PIIDetectors {
		if m.PIIDetectors == nil {
			m.PIIDetectors = map[string]aiPIIDetectorModel{}
		}
		values := types.ListNull(types.StringType)
		if len(d.AllowedValues) > 0 {
			values = aiGuardrailStrings(d.AllowedValues)
		}
		m.PIIDetectors[d.Type] = aiPIIDetectorModel{
			Action:        types.StringValue(d.Action),
			Pattern:       types.StringPointerValue(d.Pattern),
			AllowedValues: values,
		}
	}
	for _, rule := range g.RegexRules {
		m.RegexRules = append(m.RegexRules, aiRegexRuleModel{
			Name:              types.StringValue(rule.Name),
			Pattern:           types.StringValue(rule.Pattern),
			Flags:             types.StringValue(rule.Flags),
			Action:            types.StringValue(rule.Action),
			RedactionStrategy: types.StringValue(rule.RedactionStrategy),
			EntityType:        types.StringValue(rule.EntityType),
			AllowedValues:     aiGuardrailStrings(rule.AllowedValues),
		})
	}
	return m
}

func (r *AIGuardrailResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan AIGuardrailResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	body, diags := aiGuardrailCreateRequest(ctx, plan)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	created, err := r.client.CreateAIGuardrail(ctx, body)
	if err != nil {
		resp.Diagnostics.AddError("Failed to create AI guardrail", err.Error())
		return
	}
	state := aiGuardrailToModel(created)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *AIGuardrailResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state AIGuardrailResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	got, err := r.client.GetAIGuardrail(ctx, int(state.ID.ValueInt64()))
	if err != nil {
		if errors.Is(err, client.ErrNotFound) {
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError("Failed to read AI guardrail", err.Error())
		return
	}
	state = aiGuardrailToModel(got)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *AIGuardrailResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan AIGuardrailResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	body, diags := aiGuardrailUpdateRequest(ctx, plan)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	updated, err := r.client.UpdateAIGuardrail(ctx, int(plan.ID.ValueInt64()), body)
	if err != nil {
		resp.Diagnostics.AddError("Failed to update AI guardrail", err.Error())
		return
	}
	state := aiGuardrailToModel(updated)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *AIGuardrailResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state AIGuardrailResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	// Deleting the scope cascades to its guardrail: a gone one is fine.
	if err := r.client.DeleteAIGuardrail(ctx, int(state.ID.ValueInt64())); err != nil && !errors.Is(err, client.ErrNotFound) {
		resp.Diagnostics.AddError("Failed to delete AI guardrail", err.Error())
	}
}

func (r *AIGuardrailResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	id, err := strconv.ParseInt(req.ID, 10, 64)
	if err != nil {
		resp.Diagnostics.AddError("Invalid import ID", fmt.Sprintf("Expected a numeric AI guardrail ID, got: %q", req.ID))
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), id)...)
}
