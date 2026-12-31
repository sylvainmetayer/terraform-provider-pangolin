package client

import (
	"context"
	"encoding/json"
	"fmt"
)

// AIPIIDetector turns on one built-in PII detector of a guardrail.
type AIPIIDetector struct {
	Type          string   `json:"type"`
	Action        string   `json:"action"`
	Pattern       *string  `json:"pattern,omitempty"`
	AllowedValues []string `json:"allowedValues,omitempty"`
}

// AIRegexRule is a custom RE2 rule of a guardrail.
type AIRegexRule struct {
	Name              string   `json:"name"`
	Pattern           string   `json:"pattern"`
	Flags             string   `json:"flags"`
	Action            string   `json:"action"`
	RedactionStrategy string   `json:"redactionStrategy"`
	EntityType        string   `json:"entityType"`
	AllowedValues     []string `json:"allowedValues"`
}

// AIGuardrail holds the content checks of the AI gateway for one scope
// (Pangolin 1.29+). At most one scope ID is set; none means the whole
// organization.
type AIGuardrail struct {
	GuardrailID     int             `json:"guardrailId"`
	ProviderID      *int            `json:"providerId"`
	ModelID         *int            `json:"modelId"`
	ResourceID      *int            `json:"resourceId"`
	SiteResourceID  *int            `json:"siteResourceId"`
	RoleID          *int            `json:"roleId"`
	VirtualAPIKeyID *string         `json:"virtualApiKeyId"`
	SecretsEnabled  bool            `json:"secretsEnabled"`
	SecretsAction   string          `json:"secretsAction"`
	PIIDetectors    []AIPIIDetector `json:"piiDetectors"`
	RegexRules      []AIRegexRule   `json:"regexRules"`
	Enabled         bool            `json:"enabled"`
}

// AIGuardrailRequest is the body of PUT /org/{org}/ai-guardrail. The schema
// is strict and refuses null scopes, so unset ones are omitted.
type AIGuardrailRequest struct {
	ProviderID      *int            `json:"providerId,omitempty"`
	ModelID         *int            `json:"modelId,omitempty"`
	ResourceID      *int            `json:"resourceId,omitempty"`
	SiteResourceID  *int            `json:"siteResourceId,omitempty"`
	RoleID          *int            `json:"roleId,omitempty"`
	VirtualAPIKeyID *string         `json:"virtualApiKeyId,omitempty"`
	SecretsEnabled  bool            `json:"secretsEnabled"`
	SecretsAction   string          `json:"secretsAction"`
	PIIDetectors    []AIPIIDetector `json:"piiDetectors"`
	RegexRules      []AIRegexRule   `json:"regexRules"`
	Enabled         bool            `json:"enabled"`
}

// AIGuardrailUpdateRequest is the body of POST /ai-guardrail/{id}. The
// scopes are always sent: null clears the one that was set before.
type AIGuardrailUpdateRequest struct {
	ProviderID      *int            `json:"providerId"`
	ModelID         *int            `json:"modelId"`
	ResourceID      *int            `json:"resourceId"`
	SiteResourceID  *int            `json:"siteResourceId"`
	RoleID          *int            `json:"roleId"`
	VirtualAPIKeyID *string         `json:"virtualApiKeyId"`
	SecretsEnabled  bool            `json:"secretsEnabled"`
	SecretsAction   string          `json:"secretsAction"`
	PIIDetectors    []AIPIIDetector `json:"piiDetectors"`
	RegexRules      []AIRegexRule   `json:"regexRules"`
	Enabled         bool            `json:"enabled"`
}

func parseAIGuardrail(data json.RawMessage) (*AIGuardrail, error) {
	var out struct {
		Guardrail *AIGuardrail `json:"guardrail"`
	}
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, fmt.Errorf("failed to parse AI guardrail: %w", err)
	}
	if out.Guardrail == nil || out.Guardrail.GuardrailID == 0 {
		return nil, fmt.Errorf("AI guardrail response has no guardrailId: %s", truncateForDiag(data))
	}
	return out.Guardrail, nil
}

// CreateAIGuardrail creates an AI guardrail. Not retried: a repeated PUT
// after a lost response would hit the per-scope uniqueness check and fail.
func (c *Client) CreateAIGuardrail(ctx context.Context, req *AIGuardrailRequest) (*AIGuardrail, error) {
	resp, err := c.doRequestNoRetry(ctx, "PUT", fmt.Sprintf("/org/%s/ai-guardrail", c.OrgID), req)
	if err != nil {
		return nil, err
	}
	return parseAIGuardrail(resp.Data)
}

// GetAIGuardrail reads an AI guardrail by ID.
func (c *Client) GetAIGuardrail(ctx context.Context, guardrailID int) (*AIGuardrail, error) {
	resp, err := c.doRequest(ctx, "GET", fmt.Sprintf("/ai-guardrail/%d", guardrailID), nil)
	if err != nil {
		return nil, err
	}
	return parseAIGuardrail(resp.Data)
}

// UpdateAIGuardrail updates an AI guardrail.
func (c *Client) UpdateAIGuardrail(ctx context.Context, guardrailID int, req *AIGuardrailUpdateRequest) (*AIGuardrail, error) {
	resp, err := c.doRequest(ctx, "POST", fmt.Sprintf("/ai-guardrail/%d", guardrailID), req)
	if err != nil {
		return nil, err
	}
	return parseAIGuardrail(resp.Data)
}

// DeleteAIGuardrail deletes an AI guardrail.
func (c *Client) DeleteAIGuardrail(ctx context.Context, guardrailID int) error {
	_, err := c.doRequest(ctx, "DELETE", fmt.Sprintf("/ai-guardrail/%d", guardrailID), nil)
	return err
}
