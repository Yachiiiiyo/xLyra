package admin

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"

	routeengine "xlyra/server/internal/router"
	"xlyra/server/internal/store"
)

func TestRouteGroupErrorResponses(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		err    error
		status int
		code   string
	}{
		{err: &routeengine.RouteGroupError{Code: routeengine.RouteGroupErrorInvalid}, status: http.StatusBadRequest, code: "route_group_invalid"},
		{err: &routeengine.RouteGroupError{Code: routeengine.RouteGroupErrorNameTaken}, status: http.StatusConflict, code: "route_group_name_taken"},
		{err: &routeengine.RouteGroupError{Code: routeengine.RouteGroupErrorAliasConflict}, status: http.StatusConflict, code: "route_group_alias_conflict"},
		{err: store.ErrRouteGroupNotFound, status: http.StatusNotFound, code: "route_group_not_found"},
		{err: errors.New("private detail"), status: http.StatusInternalServerError, code: "route_group_get_failed"},
	} {
		recorder := httptest.NewRecorder()
		Handler{}.writeRouteGroupError(recorder, httptest.NewRequest(http.MethodGet, "/", nil), tc.err, "route_group_get_failed")
		body := recorder.Body.String()
		if recorder.Code != tc.status || !strings.Contains(body, tc.code) || strings.Contains(body, "private detail") {
			t.Fatalf("%v: status = %d, body = %s", tc.err, recorder.Code, body)
		}
	}
}

func TestRouteGroupInputDecoding(t *testing.T) {
	t.Parallel()

	model := uuid.NewString()
	decode := func(body string) (routeengine.RouteGroupInput, bool, int) {
		recorder := httptest.NewRecorder()
		input, ok := Handler{}.routeGroupInput(recorder, httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body)))
		return input, ok, recorder.Code
	}
	input, ok, _ := decode(`{"name":"g","model_name":"m","members":[{"tier":1,"weight":2,"canonical_model_id":"` + model + `","site_model_id":null},{"tier":1,"weight":1,"enabled":false,"canonical_model_id":"` + model + `"}]}`)
	if !ok || !input.Enabled || !input.Members[0].Enabled || input.Members[1].Enabled || input.Members[0].CanonicalModelID.String() != model || input.APIKeyIDs != nil || input.MaxAttempts != nil {
		t.Fatalf("input = %#v", input)
	}
	input, ok, _ = decode(`{"max_attempts":3}`)
	if !ok || input.MaxAttempts == nil || *input.MaxAttempts != 3 {
		t.Fatalf("input = %#v", input)
	}
	input, ok, _ = decode(`{"enabled":false,"api_key_ids":[]}`)
	if !ok || input.Enabled || input.APIKeyIDs == nil || len(*input.APIKeyIDs) != 0 {
		t.Fatalf("input = %#v", input)
	}
	if _, ok, status := decode(`{"members":[{"canonical_model_id":"bad"}]}`); ok || status != http.StatusBadRequest {
		t.Fatalf("bad id accepted, status = %d", status)
	}
}

func TestRequestLogPayloadRouteGroup(t *testing.T) {
	t.Parallel()

	metadata, err := json.Marshal(map[string]any{"route_group": map[string]any{"id": "group-id", "name": "team", "seats": []any{}}})
	if err != nil {
		t.Fatal(err)
	}
	payload := requestLogPayload(store.RequestLogDetail{RequestLog: store.RequestLog{Metadata: metadata}}, false)
	group, _ := payload["route_group"].(map[string]any)
	if len(group) != 2 || group["id"] != "group-id" || group["name"] != "team" {
		t.Fatalf("route group = %#v", payload["route_group"])
	}
	if payload := requestLogPayload(store.RequestLogDetail{}, false); payload["route_group"] != nil {
		t.Fatalf("route group = %#v, want nil", payload["route_group"])
	}
}
