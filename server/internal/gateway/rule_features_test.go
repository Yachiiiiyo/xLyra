package gateway

import (
	"strings"
	"testing"

	"github.com/google/uuid"
	"gorm.io/gorm"

	routeengine "xlyra/server/internal/router"
	"xlyra/server/internal/store"
)

func ruleQuery(rules ...store.RouteGroupRule) func(*gorm.DB) {
	return func(tx *gorm.DB) {
		if dest, ok := tx.Statement.Dest.(*[]store.RouteGroupRule); ok {
			*dest = append([]store.RouteGroupRule(nil), rules...)
		}
	}
}

func TestRuleFeatureExtraction(t *testing.T) {
	t.Parallel()
	for path, want := range map[string]string{
		gatewayEndpointChatCompletions: "chat",
		gatewayEndpointResponses:       "responses",
		gatewayEndpointMessages:        "messages",
		gatewayEndpointGeminiGenerate:  "gemini",
		gatewayEndpointImagesEdits:     "",
	} {
		if got := ruleProtocol(path); got != want {
			t.Errorf("protocol %s = %q", path, got)
		}
	}
	for _, tc := range []struct {
		payload map[string]any
		want    string
	}{
		{map[string]any{"reasoning_effort": "High"}, "high"},
		{map[string]any{"reasoning": map[string]any{"effort": "low"}}, "low"},
		{map[string]any{"output_config": map[string]any{"effort": "max"}}, "max"},
		{map[string]any{"generationConfig": map[string]any{"thinkingConfig": map[string]any{"thinkingLevel": "MINIMAL"}}}, "minimal"},
		{map[string]any{}, ""},
	} {
		if got := requestedReasoningEffort(tc.payload); got != tc.want {
			t.Errorf("effort %v = %q", tc.payload, got)
		}
	}
	image := map[string]any{"type": "image", "source": map[string]any{"type": "base64", "media_type": "image/png", "data": strings.Repeat("A", 40000)}}
	withImage := gatewayRequest{Payload: map[string]any{"messages": []any{map[string]any{"role": "user", "content": []any{image}}}}}
	if tokens := estimatedInputTokens(withImage); tokens > 100 {
		t.Errorf("inline image inflated the estimate: %d", tokens)
	}
	if tokens := estimatedInputTokens(gatewayRequest{Payload: map[string]any{"input": strings.Repeat("a", 4000)}}); tokens < 1000 {
		t.Errorf("text estimate = %d", tokens)
	}
	for _, tc := range []struct {
		name    string
		message canonicalMessage
		want    bool
	}{
		{"input image", canonicalMessage{Content: []canonicalContentPart{{Type: "input_image"}}}, true},
		{"gemini audio", canonicalMessage{Content: []canonicalContentPart{{Type: "input_image", MimeType: "audio/wav"}}}, false},
		{"image file", canonicalMessage{Content: []canonicalContentPart{{Type: "input_file", MimeType: "image/jpeg"}}}, true},
		{"tool result image", canonicalMessage{Output: []any{image}}, true},
		{"text", canonicalMessage{Content: []canonicalContentPart{{Type: "input_text", Text: "hi"}}}, false},
	} {
		if got := requestHasImage(gatewayRequest{Canonical: &canonicalRequest{Messages: []canonicalMessage{tc.message}}}); got != tc.want {
			t.Errorf("%s = %v", tc.name, got)
		}
	}
}

func TestRouteGroupRuleLeadsAndIsRecorded(t *testing.T) {
	t.Parallel()
	f := newRouteGroupFixture(t,
		attemptSite{slug: "a", models: []string{"m-a"}, replies: []attemptReply{{body: attemptChatOK}}},
		attemptSite{slug: "b", models: []string{"m-b"}, replies: []attemptReply{{body: attemptChatOK}}},
	)
	f.member("m-a")
	second := f.member("m-b")
	rule := store.RouteGroupRule{ID: uuid.New(), GroupID: f.group.ID, MemberID: second.ID, Enabled: true, Conditions: store.JSON(`{"protocols":["chat"],"max_input_tokens":1000,"has_image":false}`)}
	if err := f.handler.db.DB().Callback().Query().After("route-group:query").Register("route-group:rules", ruleQuery(rule)); err != nil {
		t.Fatal(err)
	}

	f.chat(routeGroupChatBody)

	calls := f.calls()
	if len(calls) != 1 || !strings.HasPrefix(calls[0], "b ") {
		t.Fatalf("calls = %v", calls)
	}
	if len(f.logs) == 0 || !strings.Contains(string(f.logs[len(f.logs)-1].Metadata), rule.ID.String()) || !strings.Contains(string(f.logs[len(f.logs)-1].Metadata), `"`+routeengine.RoutePickRule+`"`) {
		t.Fatalf("logs = %#v", f.logs)
	}
}
