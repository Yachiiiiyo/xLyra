package gateway

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"xlyra/server/internal/credential"
	"xlyra/server/internal/httpclient"
	routeengine "xlyra/server/internal/router"
	"xlyra/server/internal/store"
)

func TestLogGatewayCredentialDecisionIncludesFailoverFields(t *testing.T) {
	t.Parallel()

	var output bytes.Buffer
	handler := Handler{logger: slog.New(slog.NewJSONHandler(&output, nil))}
	requestID := "req-log-failover"
	siteID := uuid.New()
	handler.logGatewayCredentialDecision(context.Background(), requestID, routeengine.Candidate{
		Site:  routeengine.CandidateSite{ID: siteID, Name: "primary", SiteType: "codex"},
		Model: routeengine.CandidateModel{UpstreamName: "gpt-5.6-terra"},
	}, gatewayRequest{DownstreamPath: gatewayEndpointChatCompletions, Stream: true}, gatewayAttemptResult{
		attempt:                  2,
		statusCode:               http.StatusBadGateway,
		upstreamStatusCode:       http.StatusOK,
		errorType:                "codex_model_capacity",
		upstreamErrorCode:        "server_is_overloaded",
		stream:                   true,
		streamEndReason:          "upstream_stream_error",
		streamErrorDetail:        `{"type":"response.failed"}`,
		credentialAttempt:        1,
		credentialTotal:          2,
		credentialMasked:         "sk-...abcd",
		preOutputEventsBuffered:  1,
		preOutputFailureDeferred: true,
		preOutputCommitEventType: "",
	}, credentialFailoverDecision{
		NextCredentialAvailable: true,
		ShouldTryNextCredential: true,
		Action:                  "try_next_credential",
	})

	line := output.String()
	for _, want := range []string{
		`"msg":"gateway credential failover decision"`,
		`"request_id":"req-log-failover"`,
		`"site_id":"` + siteID.String() + `"`,
		`"model":"gpt-5.6-terra"`,
		`"downstream_path":"/v1/chat/completions"`,
		`"upstream_protocol":""`,
		`"credential_attempt":1`,
		`"credential_total":2`,
		`"upstream_error_code":"server_is_overloaded"`,
		`"response_started":false`,
		`"stream_end_reason":"upstream_stream_error"`,
		`"pre_output_events_buffered":1`,
		`"pre_output_commit_event":""`,
		`"pre_output_failure_deferred":true`,
		`"should_try_next_credential":true`,
		`"failover_action":"try_next_credential"`,
	} {
		if !strings.Contains(line, want) {
			t.Fatalf("failover log missing %s: %s", want, line)
		}
	}
	if strings.Contains(line, "response.failed") {
		t.Fatalf("failover log should not include raw stream error detail: %s", line)
	}
	if strings.Contains(line, "credential_masked") || strings.Contains(line, "sk-...abcd") {
		t.Fatalf("failover log must not include credential material: %s", line)
	}
}

func TestPreOutputCommitEventTypePersistsToLogAndAttemptMetadata(t *testing.T) {
	t.Parallel()

	result := Handler{logger: gatewayDiscardLogger()}.handleStreamResponse(
		context.Background(),
		httptest.NewRecorder(),
		"req-commit-event",
		uuid.New(),
		uuid.New(),
		routeengine.Candidate{Site: routeengine.CandidateSite{Name: "primary"}},
		&testGatewayProtocol{
			streamCapture: streamCaptureState{
				streamCompleted:          true,
				sawDone:                  true,
				endReason:                "done",
				preOutputEventsBuffered:  3,
				preOutputCommitEventType: "response.output_text.delta",
			},
			streamStarted: true,
		},
		&http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader("")),
		},
		gatewayAttemptResult{attempt: 1, downstreamPath: gatewayEndpointResponses, stream: true},
		time.Now(),
	)

	if result.preOutputCommitEventType != "response.output_text.delta" {
		t.Fatalf("result.preOutputCommitEventType = %q, want response.output_text.delta", result.preOutputCommitEventType)
	}

	var output bytes.Buffer
	Handler{logger: slog.New(slog.NewJSONHandler(&output, &slog.HandlerOptions{Level: slog.LevelDebug}))}.logGatewayCredentialDecision(
		context.Background(),
		"req-commit-event",
		routeengine.Candidate{
			Site:  routeengine.CandidateSite{ID: uuid.New(), Name: "primary", SiteType: "openai"},
			Model: routeengine.CandidateModel{UpstreamName: "gpt-5.4"},
		},
		gatewayRequest{DownstreamPath: gatewayEndpointResponses, Stream: true},
		result,
		credentialFailoverDecision{Action: "stop"},
	)
	if !strings.Contains(output.String(), `"pre_output_commit_event":"response.output_text.delta"`) {
		t.Fatalf("structured log missing pre_output_commit_event: %s", output.String())
	}

	meta := attemptMetadata(
		context.Background(),
		"req-commit-event:1",
		"req-commit-event",
		uuid.Nil,
		uuid.Nil,
		routeengine.Candidate{},
		result,
	)
	if got := meta["pre_output_commit_event"]; got != "response.output_text.delta" {
		t.Fatalf("attemptMetadata pre_output_commit_event = %#v, want response.output_text.delta", got)
	}

	emptyMeta := attemptMetadata(
		context.Background(),
		"req-commit-empty:1",
		"req-commit-empty",
		uuid.Nil,
		uuid.Nil,
		routeengine.Candidate{},
		gatewayAttemptResult{},
	)
	if got := emptyMeta["pre_output_commit_event"]; got != nil {
		t.Fatalf("empty attemptMetadata pre_output_commit_event = %#v, want nil", got)
	}
}

func TestForwardGatewayRequestReturnsCredentialLookupFailure(t *testing.T) {
	t.Parallel()

	db := gatewayGormWithQueryCallback(t, func(tx *gorm.DB) {
		tx.AddError(gorm.ErrInvalidDB)
	})

	handler := Handler{
		logger:   gatewayDiscardLogger(),
		db:       gatewayStoreWithGorm(t, db),
		recorder: Recorder{},
	}
	result := handler.forwardGatewayRequest(
		context.Background(),
		httptest.NewRecorder(),
		"req-forward",
		2,
		uuid.New(),
		uuid.New(),
		routeengine.Candidate{
			Site:  routeengine.CandidateSite{ID: uuid.New()},
			Model: routeengine.CandidateModel{SiteModelID: uuid.New()},
		},
		gatewayRequest{DownstreamPath: gatewayEndpointResponses, Stream: true, Diagnostic: true},
		nil,
		&testGatewayProtocol{name: "test_protocol"},
	)

	if result.statusCode != http.StatusBadGateway {
		t.Fatalf("statusCode = %d, want %d", result.statusCode, http.StatusBadGateway)
	}
	if result.errorType != "upstream_credential_unavailable" {
		t.Fatalf("errorType = %q, want upstream_credential_unavailable", result.errorType)
	}
	if !result.stream || result.downstreamPath != gatewayEndpointResponses || result.upstreamProtocol != "test_protocol" || !result.diagnostic {
		t.Fatalf("result metadata = %#v", result)
	}
	if result.requestLogID != uuid.Nil {
		t.Fatalf("requestLogID = %s, want nil when recorder store is unavailable", result.requestLogID)
	}
}

func TestForwardGatewayRequestReturnsPayloadEncodeFailureAfterCredentialSelection(t *testing.T) {
	t.Parallel()

	siteID := uuid.New()
	siteModelID := uuid.New()
	credentialID := uuid.New()
	credentialService := credential.NewService("test-master")
	encrypted, masked, err := credentialService.Encrypt("test-secret")
	if err != nil {
		t.Fatalf("encrypt credential: %v", err)
	}
	db := gatewayOfflineGorm(t)
	credentialMeta := store.JSON(`{"enabled":true,"quota_probe":{"status":"ok"}}`)
	installGatewayCredentialQueries(t, db, siteID, siteModelID, store.SiteCredential{
		ID:              credentialID,
		SiteID:          siteID,
		CredentialType:  "api_key",
		EncryptedSecret: encrypted,
		MaskedSecret:    masked,
		Meta:            credentialMeta,
		CreatedAt:       time.Unix(10, 0),
	})

	wantErr := errors.New("payload encode failed")
	handler := Handler{
		logger:      gatewayDiscardLogger(),
		db:          gatewayStoreWithGorm(t, db),
		credentials: credentialService,
		recorder:    Recorder{},
	}
	result := handler.forwardGatewayRequest(
		context.Background(),
		httptest.NewRecorder(),
		"req-forward",
		1,
		uuid.New(),
		uuid.New(),
		routeengine.Candidate{
			Site:  routeengine.CandidateSite{ID: siteID, BaseURL: "https://upstream.example.test"},
			Model: routeengine.CandidateModel{SiteModelID: siteModelID, UpstreamName: "upstream-model"},
		},
		gatewayRequest{DownstreamPath: gatewayEndpointChatCompletions},
		nil,
		&testGatewayProtocol{name: "test_protocol", payloadErr: wantErr},
	)

	if result.statusCode != http.StatusBadRequest {
		t.Fatalf("statusCode = %d, want %d", result.statusCode, http.StatusBadRequest)
	}
	if result.errorType != "request_encode_failed" || !strings.Contains(result.errorMessage, wantErr.Error()) {
		t.Fatalf("encode failure = type %q message %q", result.errorType, result.errorMessage)
	}
	if result.contentType != "application/json" || !strings.Contains(string(result.body), "request_encode_failed") || !strings.Contains(string(result.body), wantErr.Error()) {
		t.Fatalf("encode failure body = content-type %q body %q", result.contentType, string(result.body))
	}
	if result.credentialID != credentialID || result.credentialMasked != masked || result.credentialAttempt != 1 || result.credentialTotal != 1 {
		t.Fatalf("credential metadata = %#v", result)
	}
	if string(result.credentialMeta) != string(credentialMeta) {
		t.Fatalf("credential quota metadata = %s, want %s", result.credentialMeta, credentialMeta)
	}
}

func TestReadResponseBodyWithLimitRejectsOversizeBody(t *testing.T) {
	t.Parallel()

	body, err := readResponseBodyWithLimit(strings.NewReader("12345"), 4)
	if err == nil || body != nil || !strings.Contains(err.Error(), "4 byte limit") {
		t.Fatalf("readResponseBodyWithLimit = body %q err %v, want explicit oversize error", body, err)
	}
}

func TestHandleStreamResponseRecordsNon2xxBodyWithoutProxying(t *testing.T) {
	t.Parallel()

	body := `{"error":{"message":"limited"}}`
	result := Handler{logger: gatewayDiscardLogger()}.handleStreamResponse(
		context.Background(),
		httptest.NewRecorder(),
		"req-forward",
		uuid.New(),
		uuid.New(),
		routeengine.Candidate{Site: routeengine.CandidateSite{SiteType: "openai"}},
		&testGatewayProtocol{},
		&http.Response{
			StatusCode: http.StatusTooManyRequests,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(body)),
		},
		gatewayAttemptResult{attempt: 1, downstreamPath: gatewayEndpointResponses, stream: true},
		time.Now(),
	)

	if result.statusCode != http.StatusTooManyRequests || result.upstreamStatusCode != http.StatusTooManyRequests {
		t.Fatalf("status = %d upstream = %d, want 429/429", result.statusCode, result.upstreamStatusCode)
	}
	if result.errorType != "upstream_credential_limited" || result.errorMessage != "limited" {
		t.Fatalf("stream error = %q %q", result.errorType, result.errorMessage)
	}
	if string(result.body) != body || result.failureResponse != body {
		t.Fatalf("body/failureResponse = %q %#v", string(result.body), result.failureResponse)
	}
}

func TestHandleStreamResponseEmptySuccessfulUpstreamMarksSemanticFailure(t *testing.T) {
	t.Parallel()

	recorder := httptest.NewRecorder()
	result := Handler{logger: gatewayDiscardLogger()}.handleStreamResponse(
		context.Background(),
		recorder,
		"req-forward",
		uuid.New(),
		uuid.New(),
		routeengine.Candidate{Site: routeengine.CandidateSite{Name: "unused-site"}},
		&testGatewayProtocol{streamCapture: streamCaptureState{}, streamStarted: false},
		&http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader("")),
		},
		gatewayAttemptResult{attempt: 1, downstreamPath: gatewayEndpointResponses, stream: true},
		time.Now(),
	)

	if result.success {
		t.Fatal("empty stream should not be successful")
	}
	if result.errorType != "upstream_stream_empty" || result.errorMessage != "upstream stream returned without any data" {
		t.Fatalf("empty stream result = %#v", result)
	}
	if result.responseStarted {
		t.Fatal("empty stream should not mark the downstream response as started")
	}
}

func TestHandleStreamResponseUnstartedErrorKeepsFailureSemantics(t *testing.T) {
	t.Parallel()

	result := Handler{logger: gatewayDiscardLogger()}.handleStreamResponse(
		context.Background(),
		httptest.NewRecorder(),
		"req-forward",
		uuid.New(),
		uuid.New(),
		routeengine.Candidate{Site: routeengine.CandidateSite{Name: "unused-site"}},
		&testGatewayProtocol{
			streamCapture: streamCaptureState{
				endReason:   "upstream_stream_error",
				errorDetail: `{"type":"response.failed","error":{"code":"server_is_overloaded"}}`,
			},
			streamStarted: false,
		},
		&http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader("")),
		},
		gatewayAttemptResult{attempt: 1, downstreamPath: gatewayEndpointResponses, stream: true},
		time.Now(),
	)

	if result.success || result.responseStarted {
		t.Fatalf("unstarted error result = %#v", result)
	}
	if result.statusCode != http.StatusBadGateway || result.upstreamStatusCode != http.StatusOK {
		t.Fatalf("status = %d upstream = %d, want 502/200", result.statusCode, result.upstreamStatusCode)
	}
	if result.errorType != "upstream_stream_error" || result.errorMessage != "upstream stream returned an error event" {
		t.Fatalf("stream error = %q %q", result.errorType, result.errorMessage)
	}
	if result.upstreamErrorCode != "server_is_overloaded" {
		t.Fatalf("upstream error code = %q", result.upstreamErrorCode)
	}
	if shouldTryNextCredential(result) {
		t.Fatal("generic pre-output overload should keep the existing route-level failover behavior")
	}
}

func TestForwardGatewayRequestDoesNotRetryPreOutputOverloadWithNextCredential(t *testing.T) {
	siteID := uuid.New()
	siteModelID := uuid.New()
	firstCredentialID := uuid.New()
	secondCredentialID := uuid.New()
	credentialService := credential.NewService("test-master")
	firstEncrypted, firstMasked, err := credentialService.Encrypt("first-secret")
	if err != nil {
		t.Fatalf("encrypt first credential: %v", err)
	}
	secondEncrypted, secondMasked, err := credentialService.Encrypt("second-secret")
	if err != nil {
		t.Fatalf("encrypt second credential: %v", err)
	}

	seenCredentials := make([]string, 0, 2)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenCredentials = append(seenCredentials, r.Header.Get("Authorization"))
		w.Header().Set("Content-Type", "text/event-stream")
		if r.Header.Get("Authorization") == "Bearer first-secret" {
			_, _ = w.Write([]byte(
				gatewaySSEEvent("response.created", `{"type":"response.created","response":{"id":"resp_overloaded"}}`) +
					gatewaySSEEvent("response.output_item.added", `{"type":"response.output_item.added","output_index":0,"item":{"id":"msg_overloaded","type":"message","role":"assistant","status":"in_progress","content":[]}}`) +
					gatewaySSEEvent("response.failed", `{"type":"response.failed","response":{"id":"resp_overloaded","status":"failed","error":{"code":"server_is_overloaded","message":"try again later"}}}`),
			))
			return
		}
		_, _ = w.Write([]byte(
			gatewaySSEEvent("response.created", `{"type":"response.created","response":{"id":"resp_ok"}}`) +
				gatewaySSEEvent("response.output_text.delta", `{"type":"response.output_text.delta","item_id":"msg_ok","delta":"recovered"}`) +
				gatewaySSEEvent("response.completed", `{"type":"response.completed","response":{"id":"resp_ok","output":[]}}`),
		))
	}))
	defer upstream.Close()

	firstCredential := store.SiteCredential{
		ID:              firstCredentialID,
		SiteID:          siteID,
		CredentialType:  "api_key",
		EncryptedSecret: firstEncrypted,
		MaskedSecret:    firstMasked,
		RoutingPriority: 2,
	}
	secondCredential := store.SiteCredential{
		ID:              secondCredentialID,
		SiteID:          siteID,
		CredentialType:  "api_key",
		EncryptedSecret: secondEncrypted,
		MaskedSecret:    secondMasked,
		RoutingPriority: 1,
	}
	db := gatewayGormWithQueryCallback(t, func(tx *gorm.DB) {
		switch dest := tx.Statement.Dest.(type) {
		case *[]store.SiteAPIKeyModel:
			*dest = []store.SiteAPIKeyModel{
				{SiteID: siteID, SiteCredentialID: firstCredentialID, SiteModelID: uuid.NullUUID{UUID: siteModelID, Valid: true}, UpstreamModelName: "test-upstream", Available: true, Enabled: true},
				{SiteID: siteID, SiteCredentialID: secondCredentialID, SiteModelID: uuid.NullUUID{UUID: siteModelID, Valid: true}, UpstreamModelName: "test-upstream", Available: true, Enabled: true},
			}
			tx.Statement.RowsAffected = 2
		case *[]store.SiteCredential:
			*dest = []store.SiteCredential{firstCredential, secondCredential}
			tx.Statement.RowsAffected = 2
		case *[]store.SiteAPIKeyState:
			*dest = []store.SiteAPIKeyState{
				{SiteCredentialID: firstCredentialID, SiteID: siteID, Enabled: true, SyncStatus: "synced"},
				{SiteCredentialID: secondCredentialID, SiteID: siteID, Enabled: true, SyncStatus: "synced"},
			}
			tx.Statement.RowsAffected = 2
		case *[]store.RouteCooldown, *[]store.SiteModelPricing:
			tx.Statement.RowsAffected = 0
		case *store.Site:
			*dest = store.Site{ID: siteID}
			tx.Statement.RowsAffected = 1
		default:
			tx.AddError(gorm.ErrRecordNotFound)
		}
	})
	handler := Handler{
		logger:      gatewayDiscardLogger(),
		db:          gatewayStoreWithGorm(t, db),
		credentials: credentialService,
		clients:     httpclient.NewManager(nil),
		recorder:    Recorder{},
	}
	handler.httpClient, _ = handler.clients.Client(httpclient.DefaultProfile())
	recorder := httptest.NewRecorder()
	result := handler.forwardGatewayRequest(
		context.Background(),
		recorder,
		"req-pre-output-overload",
		1,
		uuid.New(),
		uuid.New(),
		routeengine.Candidate{
			Site:  routeengine.CandidateSite{ID: siteID, SiteType: "openai", BaseURL: upstream.URL},
			Model: routeengine.CandidateModel{SiteModelID: siteModelID, UpstreamName: "test-upstream"},
		},
		gatewayRequest{DownstreamPath: gatewayEndpointResponses, Stream: true, Diagnostic: true, Payload: map[string]any{"stream": true}},
		nil,
		openAIResponsesProtocolAdapter{downstreamProtocol: canonicalProtocolOpenAIResponses},
	)

	if result.success || result.responseStarted {
		t.Fatalf("result = %#v, want unstarted failure", result)
	}
	if result.errorType != "upstream_response_failed" || result.upstreamErrorCode != "server_is_overloaded" {
		t.Fatalf("result = %#v, want existing semantic failure classification", result)
	}
	if len(seenCredentials) != 1 || seenCredentials[0] != "Bearer first-secret" {
		t.Fatalf("upstream credentials = %v, want only first credential", seenCredentials)
	}
	if body := recorder.Body.String(); body != "" {
		t.Fatalf("downstream body = %q, want empty before route failover", body)
	}
}

func TestHandleStreamResponseClassifiesUnstartedSemanticCredentialFailure(t *testing.T) {
	t.Parallel()

	body := []byte(`{"type":"response.failed","response":{"status":"failed","error":{"code":"invalid_api_key","message":"credential rejected"}}}`)
	failure, ok := semanticFailureFromJSON(body)
	if !ok {
		t.Fatal("expected semantic failure")
	}
	result := Handler{logger: gatewayDiscardLogger()}.handleStreamResponse(
		context.Background(),
		httptest.NewRecorder(),
		"req-forward",
		uuid.New(),
		uuid.New(),
		routeengine.Candidate{Site: routeengine.CandidateSite{SiteType: "codex"}},
		&testGatewayProtocol{
			streamCapture: streamCaptureState{
				endReason:       "upstream_stream_error",
				errorDetail:     string(body),
				semanticFailure: failure,
			},
		},
		&http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader("")),
		},
		gatewayAttemptResult{attempt: 1, downstreamPath: gatewayEndpointResponses, stream: true},
		time.Now(),
	)

	if result.success || result.responseStarted {
		t.Fatalf("semantic credential failure result = %#v", result)
	}
	if result.errorType != "upstream_credential_invalid" || result.cooldownScope != "credential" {
		t.Fatalf("semantic credential classification = %#v", result)
	}
	if !strings.Contains(string(result.body), "invalid_api_key") || !strings.Contains(string(result.body), "credential rejected") || !shouldTryNextCredential(result) {
		t.Fatalf("semantic credential body/retry = %q/%v", string(result.body), shouldTryNextCredential(result))
	}
}

func TestHandleStreamResponseClassifiesPreOutputLimitAsRetryableStreamFailure(t *testing.T) {
	t.Parallel()

	result := Handler{logger: gatewayDiscardLogger()}.handleStreamResponse(
		context.Background(),
		httptest.NewRecorder(),
		"req-forward",
		uuid.New(),
		uuid.New(),
		routeengine.Candidate{},
		&testGatewayProtocol{
			streamCapture: streamCaptureState{endReason: "upstream_stream_preoutput_too_large"},
			streamErr:     errResponsesPreOutputTooLarge,
		},
		&http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader("")),
		},
		gatewayAttemptResult{attempt: 1, downstreamPath: gatewayEndpointResponses, stream: true},
		time.Now(),
	)

	if result.success || result.responseStarted || result.statusCode != http.StatusBadGateway {
		t.Fatalf("pre-output limit result = %#v", result)
	}
	if result.errorType != "upstream_stream_preoutput_too_large" || !upstreamStreamFailure(result) {
		t.Fatalf("pre-output limit classification = %#v", result)
	}
}

func TestHandleStreamResponseDownstreamCancelAfterHeadersUses499(t *testing.T) {
	t.Parallel()

	recorder := httptest.NewRecorder()
	result := Handler{logger: gatewayDiscardLogger()}.handleStreamResponse(
		context.Background(),
		recorder,
		"req-forward",
		uuid.New(),
		uuid.New(),
		routeengine.Candidate{Site: routeengine.CandidateSite{Name: "tokenfree"}},
		&testGatewayProtocol{
			streamCapture: streamCaptureState{endReason: "downstream_client_cancelled", firstByteLatency: 7},
			streamStarted: true,
			streamErr:     context.Canceled,
		},
		&http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader("data: partial\n\n")),
		},
		gatewayAttemptResult{attempt: 1, downstreamPath: gatewayEndpointResponses, stream: true},
		time.Now(),
	)

	if result.statusCode != 499 || result.errorType != "downstream_client_cancelled" {
		t.Fatalf("cancel result = status %d type %q", result.statusCode, result.errorType)
	}
	if !result.responseStarted || result.firstByteLatencyMS != 7 {
		t.Fatalf("stream metadata = responseStarted %v firstByte %d", result.responseStarted, result.firstByteLatencyMS)
	}
}

func TestHandleStreamResponsePreservesUpstreamStreamErrorOnClientCancel(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name           string
		endReason      string
		started        bool
		wantSuccess    bool
		wantStatusCode int
		wantErrorType  string
	}{
		{
			name:           "upstream error after headers stays upstream_stream_error",
			endReason:      "upstream_stream_error",
			started:        true,
			wantSuccess:    false,
			wantStatusCode: http.StatusOK,
			wantErrorType:  "upstream_stream_error",
		},
		{
			name:           "upstream error before headers uses 502",
			endReason:      "upstream_stream_error",
			started:        false,
			wantSuccess:    false,
			wantStatusCode: http.StatusBadGateway,
			wantErrorType:  "upstream_stream_error",
		},
		{
			name:           "invalid tool call arguments stays tool_call_arguments_invalid_json",
			endReason:      "tool_call_arguments_invalid_json",
			started:        true,
			wantSuccess:    false,
			wantStatusCode: http.StatusOK,
			wantErrorType:  "tool_call_arguments_invalid_json",
		},
		{
			name:           "response incomplete after headers stays succeeded",
			endReason:      "response_incomplete",
			started:        true,
			wantSuccess:    true,
			wantStatusCode: http.StatusOK,
			wantErrorType:  "",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			result := Handler{logger: gatewayDiscardLogger()}.handleStreamResponse(
				context.Background(),
				httptest.NewRecorder(),
				"req-forward",
				uuid.New(),
				uuid.New(),
				routeengine.Candidate{Site: routeengine.CandidateSite{Name: "site-a"}},
				&testGatewayProtocol{
					streamCapture: streamCaptureState{endReason: test.endReason, firstByteLatency: 9},
					streamStarted: test.started,
					streamErr:     context.Canceled,
				},
				&http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
					Body:       io.NopCloser(strings.NewReader("")),
				},
				gatewayAttemptResult{attempt: 1, downstreamPath: gatewayEndpointResponses, stream: true},
				time.Now(),
			)

			if result.success != test.wantSuccess || result.statusCode != test.wantStatusCode || result.errorType != test.wantErrorType {
				t.Fatalf("result = success:%v status:%d type:%q, want %v/%d/%q", result.success, result.statusCode, result.errorType, test.wantSuccess, test.wantStatusCode, test.wantErrorType)
			}
		})
	}
}

type cancelAfterFailureWriter struct {
	*httptest.ResponseRecorder
	cancel     context.CancelFunc
	failNext   bool
	seenFailed bool
}

func (w *cancelAfterFailureWriter) Write(p []byte) (int, error) {
	if w.seenFailed && w.failNext {
		return 0, errors.New("broken pipe")
	}
	n, err := w.ResponseRecorder.Write(p)
	if strings.Contains(string(p), `"type":"response.failed"`) {
		w.seenFailed = true
		if w.cancel != nil {
			w.cancel()
		}
	}
	return n, err
}

func TestProxyResponsesStreamPassthroughPreservesUpstreamStreamErrorOnCancel(t *testing.T) {
	t.Parallel()

	streamBody := gatewaySSEEvent("response.created", `{"type":"response.created","response":{"id":"resp_cancel"}}`) +
		gatewaySSEEvent("response.output_text.delta", `{"type":"response.output_text.delta","item_id":"msg_1","delta":"hi"}`) +
		gatewaySSEEvent("response.failed", `{"type":"response.failed","response":{"id":"resp_cancel","status":"failed","error":{"code":"server_error","message":"upstream broke"}}}`)

	t.Run("context canceled right after response.failed", func(t *testing.T) {
		t.Parallel()

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		writer := &cancelAfterFailureWriter{
			ResponseRecorder: httptest.NewRecorder(),
			cancel:           cancel,
		}
		capture, started, err := proxyResponsesStreamPassthrough(ctx, writer, gatewayStreamTestResponse(streamBody), time.Now())
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want context.Canceled", err)
		}
		if !started || capture.endReason != "upstream_stream_error" {
			t.Fatalf("started=%v endReason=%q, want true/upstream_stream_error", started, capture.endReason)
		}
	})

	t.Run("trailing write fails right after response.failed", func(t *testing.T) {
		t.Parallel()

		writer := &cancelAfterFailureWriter{
			ResponseRecorder: httptest.NewRecorder(),
			failNext:         true,
		}
		trailingBody := streamBody + "data: [DONE]\n\n"
		capture, started, err := proxyResponsesStreamPassthrough(context.Background(), writer, gatewayStreamTestResponse(trailingBody), time.Now())
		if err == nil {
			t.Fatal("err = nil, want write error")
		}
		if !started || capture.endReason != "upstream_stream_error" {
			t.Fatalf("started=%v endReason=%q, want true/upstream_stream_error", started, capture.endReason)
		}
	})
}

type readErrAfterDataBody struct {
	data []byte
	read bool
	err  error
}

func (r *readErrAfterDataBody) Read(p []byte) (int, error) {
	if !r.read {
		r.read = true
		return copy(p, r.data), nil
	}
	return 0, r.err
}

func (r *readErrAfterDataBody) Close() error {
	return nil
}

func TestProxyProviderAnthropicStreamPreservesDoneOnPostStopReadError(t *testing.T) {
	t.Parallel()

	body := &readErrAfterDataBody{
		data: []byte("event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_1\"}}\n\nevent: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"hi\"}}\n\nevent: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"),
		err:  context.Canceled,
	}
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
		Body:       body,
	}

	capture, started, err := proxyProviderAnthropicMessagesStream(context.Background(), httptest.NewRecorder(), resp, time.Now())
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if !started || !capture.streamCompleted || capture.endReason != "done" {
		t.Fatalf("started=%v completed=%v endReason=%q, want true/true/done", started, capture.streamCompleted, capture.endReason)
	}
}

func TestHandleStreamResponseWebSocketStateFailureUses413AndUsage(t *testing.T) {
	t.Parallel()

	result := Handler{logger: gatewayDiscardLogger()}.handleStreamResponse(
		context.Background(),
		httptest.NewRecorder(),
		"req-forward",
		uuid.New(),
		uuid.New(),
		routeengine.Candidate{},
		&testGatewayProtocol{
			streamCapture: streamCaptureState{endReason: "downstream_stream_write_failed"},
			streamStarted: true,
			streamErr: &responsesWebSocketStateCommitError{
				message: "state too large",
				usage:   gatewayUsage{PromptTokens: 11, CompletionTokens: 7},
			},
		},
		&http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": []string{"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(""))},
		gatewayAttemptResult{attempt: 1, downstreamPath: gatewayEndpointResponses, stream: true},
		time.Now(),
	)

	if result.success || result.statusCode != http.StatusRequestEntityTooLarge || result.errorType != "websocket_state_too_large" {
		t.Fatalf("state failure result = %#v", result)
	}
	if result.promptTokens != 11 || result.completionTokens != 7 {
		t.Fatalf("usage = %d/%d", result.promptTokens, result.completionTokens)
	}
}

func TestHandleStreamResponseWebSocketWriteFailureUses499(t *testing.T) {
	t.Parallel()

	writeErr := &responsesWebSocketClientWriteError{err: errors.New("socket closed"), usage: gatewayUsage{PromptTokens: 13, CompletionTokens: 5}}
	result := Handler{logger: gatewayDiscardLogger()}.handleStreamResponse(
		context.Background(),
		httptest.NewRecorder(),
		"req-forward",
		uuid.New(),
		uuid.New(),
		routeengine.Candidate{},
		&testGatewayProtocol{streamCapture: streamCaptureState{endReason: "downstream_stream_write_failed"}, streamStarted: true, streamErr: writeErr},
		&http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": []string{"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(""))},
		gatewayAttemptResult{attempt: 1, downstreamPath: gatewayEndpointResponses, stream: true},
		time.Now(),
	)

	if result.success || result.statusCode != 499 || result.errorType != "downstream_client_cancelled" {
		t.Fatalf("write failure result = %#v", result)
	}
	if result.promptTokens != 13 || result.completionTokens != 5 {
		t.Fatalf("usage = %d/%d", result.promptTokens, result.completionTokens)
	}
}

func TestHandleStreamResponseGenericWriteFailureIsNotClientCancellation(t *testing.T) {
	t.Parallel()

	result := Handler{logger: gatewayDiscardLogger()}.handleStreamResponse(
		context.Background(),
		httptest.NewRecorder(),
		"req-forward",
		uuid.New(),
		uuid.New(),
		routeengine.Candidate{},
		&testGatewayProtocol{streamCapture: streamCaptureState{endReason: "downstream_stream_write_failed"}, streamStarted: true, streamErr: errors.New("transform failed")},
		&http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": []string{"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(""))},
		gatewayAttemptResult{attempt: 1, downstreamPath: gatewayEndpointResponses, stream: true},
		time.Now(),
	)

	if result.errorType != "upstream_stream_failed" {
		t.Fatalf("errorType = %q", result.errorType)
	}
}

func TestHandleBufferedResponseReturnsTransformFailure(t *testing.T) {
	t.Parallel()

	wantErr := errors.New("transform broke")
	result := Handler{logger: gatewayDiscardLogger()}.handleBufferedResponse(
		context.Background(),
		"req-forward",
		uuid.New(),
		uuid.New(),
		routeengine.Candidate{},
		&testGatewayProtocol{bufferedErr: wantErr},
		&http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"malformed":"bad-shape"}`)),
		},
		gatewayAttemptResult{attempt: 1, downstreamPath: gatewayEndpointResponses, currency: "USD"},
		time.Now(),
	)

	if result.statusCode != http.StatusBadGateway {
		t.Fatalf("statusCode = %d, want %d", result.statusCode, http.StatusBadGateway)
	}
	if result.errorType != "upstream_response_transform_failed" || !strings.Contains(result.errorMessage, wantErr.Error()) {
		t.Fatalf("transform failure = type %q message %q", result.errorType, result.errorMessage)
	}
	if result.failureResponse != `{"malformed":"bad-shape"}` {
		t.Fatalf("failureResponse = %#v, want raw body string", result.failureResponse)
	}
}

type testGatewayProtocol struct {
	name          string
	payload       map[string]any
	payloadErr    error
	buffered      gatewayBufferedResponse
	bufferedErr   error
	streamCapture streamCaptureState
	streamStarted bool
	streamErr     error
}

func (p *testGatewayProtocol) ProtocolName() string {
	if p.name != "" {
		return p.name
	}
	return "test_protocol"
}

func (p *testGatewayProtocol) BuildUpstreamPayload(gatewayRequest, routeengine.Candidate) (map[string]any, error) {
	if p.payloadErr != nil {
		return nil, p.payloadErr
	}
	if p.payload != nil {
		return clonePayload(p.payload), nil
	}
	return map[string]any{"model": "test-upstream"}, nil
}

func (p *testGatewayProtocol) UpstreamPath(baseURL string) string {
	return strings.TrimRight(baseURL, "/") + "/test"
}

func (p *testGatewayProtocol) TransformBufferedResponse(int, http.Header, []byte) (gatewayBufferedResponse, error) {
	if p.bufferedErr != nil {
		return gatewayBufferedResponse{}, p.bufferedErr
	}
	if p.buffered.StatusCode == 0 {
		p.buffered.StatusCode = http.StatusOK
	}
	return p.buffered, nil
}

func (p *testGatewayProtocol) ProxyStream(context.Context, http.ResponseWriter, *http.Response, time.Time, routeengine.Candidate) (streamCaptureState, bool, error) {
	return p.streamCapture, p.streamStarted, p.streamErr
}

func installGatewayCredentialQueries(t *testing.T, db *gorm.DB, siteID uuid.UUID, siteModelID uuid.UUID, credential store.SiteCredential) {
	t.Helper()

	gatewayReplaceQueryCallback(t, db, func(tx *gorm.DB) {
		switch dest := tx.Statement.Dest.(type) {
		case *[]store.SiteAPIKeyModel:
			*dest = []store.SiteAPIKeyModel{{
				SiteID:            siteID,
				SiteCredentialID:  credential.ID,
				SiteModelID:       uuid.NullUUID{UUID: siteModelID, Valid: true},
				UpstreamModelName: "test-upstream",
				Available:         true,
				Enabled:           true,
				UpdatedAt:         time.Unix(20, 0),
			}}
			tx.Statement.RowsAffected = 1
		case *[]store.SiteCredential:
			*dest = []store.SiteCredential{credential}
			tx.Statement.RowsAffected = 1
		case *[]store.SiteAPIKeyState:
			*dest = []store.SiteAPIKeyState{{
				SiteCredentialID: credential.ID,
				SiteID:           siteID,
				Enabled:          true,
				SyncStatus:       "synced",
			}}
			tx.Statement.RowsAffected = 1
		case *[]store.RouteCooldown:
			*dest = nil
			tx.Statement.RowsAffected = 0
		case *[]store.SiteModelPricing:
			*dest = nil
			tx.Statement.RowsAffected = 0
		default:
			tx.AddError(gorm.ErrRecordNotFound)
		}
	})
}
