package client

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
)

// A proxy answers in HTML while Pangolin restarts: reads are retried, and a
// proxy's 404 never reads as a deleted object.
func TestDoRequest_NonJSONErrors(t *testing.T) {
	disableRetryBackoff(t)
	hits := 0
	status := http.StatusBadGateway
	c := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		hits++
		if hits < 3 {
			w.WriteHeader(status)
			_, _ = w.Write([]byte("<html>Bad Gateway</html>"))
			return
		}
		writeEnvelope(t, w, http.StatusOK, map[string]any{})
	})
	if _, err := c.doRequest(context.Background(), "GET", "/x", nil); err != nil || hits != 3 {
		t.Errorf("502: err = %v after %d attempts, want success on the third", err, hits)
	}
	hits, status = 0, http.StatusNotFound
	if _, err := c.doRequest(context.Background(), "GET", "/x", nil); err == nil || errors.Is(err, ErrNotFound) || hits != 1 {
		t.Errorf("404: err = %v after %d attempts, want one plain error", err, hits)
	}
}

func TestListOrgAccessTokens_Pages(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		page := make([]map[string]any, 1000)
		for i := range page {
			page[i] = map[string]any{"accessTokenId": "a"}
		}
		if r.URL.Query().Get("offset") == "1000" {
			page = []map[string]any{{"accessTokenId": "b"}}
		}
		// total as the server sends it: a number of resources, not of tokens.
		writeEnvelope(t, w, http.StatusOK, map[string]any{"accessTokens": page, "pagination": map[string]any{"total": 3}})
	})
	if got, err := c.GetResourceAccessToken(context.Background(), "b"); err != nil || got.AccessTokenID != "b" {
		t.Errorf("second page: got %+v, err %v", got, err)
	}
}

func TestListOrgAccessTokens_UnexpectedShapeIsNotAMiss(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		writeEnvelope(t, w, http.StatusOK, map[string]any{"pagination": map[string]any{"total": 1}})
	})
	if _, err := c.GetResourceAccessToken(context.Background(), "a"); err == nil || errors.Is(err, ErrNotFound) {
		t.Errorf("err = %v, want an error that is not ErrNotFound", err)
	}
}

// Nil is left out, an explicit empty value is sent to clear the field.
func TestUpdateRequests_EmptyValuesAreSent(t *testing.T) {
	empty := ""
	for _, tc := range []struct {
		req  any
		want string
	}{
		{&UpdateRoleRequest{}, `{}`},
		{&UpdateRoleRequest{Description: &empty, SSHSudoCommands: []string{}, SSHUnixGroups: []string{}}, `{"description":"","sshSudoCommands":[],"sshUnixGroups":[]}`},
		{&SetIDPOrgPolicyRequest{}, `{}`},
		{&SetIDPOrgPolicyRequest{RoleMapping: &empty}, `{"roleMapping":""}`},
	} {
		if b, _ := json.Marshal(tc.req); string(b) != tc.want {
			t.Errorf("body = %s, want %s", b, tc.want)
		}
	}
}

func TestParse_MissingIDDoesNotLeakSecrets(t *testing.T) {
	_, err1 := parseAIProvider(json.RawMessage(`{"provider":{"apiKey":"hidden"}}`))
	_, err2 := parseVirtualAPIKey(json.RawMessage(`{"virtualApiKey":{"secret":"hidden"}}`))
	for _, err := range []error{err1, err2} {
		if err == nil || strings.Contains(err.Error(), "hidden") {
			t.Errorf("err = %v, want one without the body", err)
		}
	}
}
