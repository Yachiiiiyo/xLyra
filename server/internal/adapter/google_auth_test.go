package adapter

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func generateTestServiceAccountJSON(t *testing.T, tokenURI string, projectID string) string {
	t.Helper()

	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate rsa key: %v", err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatalf("marshal pkcs8 key: %v", err)
	}
	pemBytes := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})
	payload, err := json.Marshal(map[string]string{
		"type":         "service_account",
		"project_id":   projectID,
		"client_email": "test-sa@test-project.iam.gserviceaccount.com",
		"private_key":  string(pemBytes),
		"token_uri":    tokenURI,
	})
	if err != nil {
		t.Fatalf("marshal service account: %v", err)
	}
	return string(payload)
}

func TestResolveGoogleBearerTokenPassthrough(t *testing.T) {
	t.Parallel()

	token, projectID, err := ResolveGoogleBearerToken(context.Background(), nil, " raw-bearer-token ")
	if err != nil {
		t.Fatalf("ResolveGoogleBearerToken error: %v", err)
	}
	if token != "raw-bearer-token" || projectID != "" {
		t.Fatalf("got (%q, %q), want (raw-bearer-token, empty)", token, projectID)
	}
}

func TestResolveGoogleBearerTokenExchangesAndCachesServiceAccountJWT(t *testing.T) {
	t.Parallel()

	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if err := r.ParseForm(); err != nil {
			t.Fatalf("ParseForm: %v", err)
		}
		if r.FormValue("grant_type") != googleJWTBearerGrantType {
			t.Fatalf("grant_type = %q", r.FormValue("grant_type"))
		}
		assertion := r.FormValue("assertion")
		if len(strings.Split(assertion, ".")) != 3 {
			t.Fatalf("expected 3-part JWT assertion, got %q", assertion)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token": "ya29.test-token",
			"expires_in":   3600,
		})
	}))
	defer server.Close()

	saJSON := generateTestServiceAccountJSON(t, server.URL, "test-project")
	if got := ExtractGoogleServiceAccountProjectID(saJSON); got != "test-project" {
		t.Fatalf("ExtractGoogleServiceAccountProjectID = %q", got)
	}

	token1, project1, err := ResolveGoogleBearerToken(context.Background(), server.Client(), saJSON)
	if err != nil {
		t.Fatalf("first ResolveGoogleBearerToken error: %v", err)
	}
	token2, project2, err := ResolveGoogleBearerToken(context.Background(), server.Client(), saJSON)
	if err != nil {
		t.Fatalf("second ResolveGoogleBearerToken error: %v", err)
	}
	if token1 != "ya29.test-token" || token2 != "ya29.test-token" {
		t.Fatalf("tokens = (%q, %q)", token1, token2)
	}
	if project1 != "test-project" || project2 != "test-project" {
		t.Fatalf("projects = (%q, %q)", project1, project2)
	}
	if calls.Load() != 1 {
		t.Fatalf("token exchange calls = %d, want 1", calls.Load())
	}
}

func TestResolveGoogleBearerTokenRejectsInvalidInputs(t *testing.T) {
	t.Parallel()

	if _, _, err := ResolveGoogleBearerToken(context.Background(), nil, " "); err == nil {
		t.Fatal("expected empty credential error")
	}
	if _, _, err := ResolveGoogleBearerToken(context.Background(), nil, `{bad`); err == nil {
		t.Fatal("expected invalid json error")
	}
	if _, _, err := ResolveGoogleBearerToken(context.Background(), nil, `{"type":"authorized_user"}`); err == nil {
		t.Fatal("expected unsupported type error")
	}
	if _, _, err := ResolveGoogleBearerToken(context.Background(), nil, `{"type":"service_account","client_email":"test@example.com","private_key":"not-pem"}`); err == nil {
		t.Fatal("expected invalid pem error")
	}
}
