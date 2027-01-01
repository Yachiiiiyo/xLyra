package adapter

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"

	"xlyra/server/internal/upstream"
)

const (
	googleDefaultTokenURI     = "https://oauth2.googleapis.com/token"
	googleCloudPlatformScope  = "https://www.googleapis.com/auth/cloud-platform"
	googleJWTBearerGrantType  = "urn:ietf:params:oauth:grant-type:jwt-bearer"
	googleTokenRefreshMargin  = 2 * time.Minute
	googleDefaultTokenTTLSecs = 3600
)

type googleServiceAccount struct {
	Type        string `json:"type"`
	ProjectID   string `json:"project_id"`
	PrivateKey  string `json:"private_key"`
	ClientEmail string `json:"client_email"`
	TokenURI    string `json:"token_uri"`
}

type cachedGoogleToken struct {
	accessToken string
	expiresAt   time.Time
}

var (
	googleTokenCacheMu    sync.Mutex
	googleTokenCache      = map[string]cachedGoogleToken{}
	googleTokenFlight     singleflight.Group
	googleOAuthHTTPClient = &http.Client{Timeout: 20 * time.Second}
)

func ExtractGoogleServiceAccountProjectID(rawSecret string) string {
	trimmed := strings.TrimSpace(rawSecret)
	if !strings.HasPrefix(trimmed, "{") {
		return ""
	}
	var sa googleServiceAccount
	if err := json.Unmarshal([]byte(trimmed), &sa); err != nil {
		return ""
	}
	if sa.Type != "" && sa.Type != "service_account" {
		return ""
	}
	return strings.TrimSpace(sa.ProjectID)
}

func ResolveGoogleBearerToken(ctx context.Context, client *http.Client, rawSecret string) (string, string, error) {
	trimmed := strings.TrimSpace(rawSecret)
	if trimmed == "" {
		return "", "", fmt.Errorf("vertex ai credential is empty")
	}
	if !strings.HasPrefix(trimmed, "{") {
		return trimmed, "", nil
	}
	var sa googleServiceAccount
	if err := json.Unmarshal([]byte(trimmed), &sa); err != nil {
		return "", "", fmt.Errorf("parse google service account json: %w", err)
	}
	if sa.Type != "" && sa.Type != "service_account" {
		return "", "", fmt.Errorf("unsupported google credential type %q", sa.Type)
	}
	sa.ClientEmail = strings.TrimSpace(sa.ClientEmail)
	sa.PrivateKey = strings.TrimSpace(sa.PrivateKey)
	sa.ProjectID = strings.TrimSpace(sa.ProjectID)
	sa.TokenURI = strings.TrimSpace(sa.TokenURI)
	if sa.ClientEmail == "" || sa.PrivateKey == "" {
		return "", "", fmt.Errorf("google service account json requires client_email and private_key")
	}
	if sa.TokenURI == "" {
		sa.TokenURI = googleDefaultTokenURI
	}

	cacheKey := googleTokenCacheKey(sa)
	if token, ok := lookupCachedGoogleToken(cacheKey, time.Now()); ok {
		return token, sa.ProjectID, nil
	}

	result, err, _ := googleTokenFlight.Do(cacheKey, func() (any, error) {
		now := time.Now()
		if token, ok := lookupCachedGoogleToken(cacheKey, now); ok {
			return token, nil
		}
		token, expiresAt, err := exchangeGoogleServiceAccountToken(ctx, client, sa, now)
		if err != nil {
			return "", err
		}
		storeCachedGoogleToken(cacheKey, token, expiresAt)
		return token, nil
	})
	if err != nil {
		return "", sa.ProjectID, err
	}
	token, _ := result.(string)
	return token, sa.ProjectID, nil
}

func googleTokenCacheKey(sa googleServiceAccount) string {
	sum := sha256.Sum256([]byte(sa.ClientEmail + "\x00" + sa.PrivateKey + "\x00" + sa.TokenURI))
	return hex.EncodeToString(sum[:])
}

func lookupCachedGoogleToken(key string, now time.Time) (string, bool) {
	googleTokenCacheMu.Lock()
	defer googleTokenCacheMu.Unlock()
	entry, ok := googleTokenCache[key]
	if !ok || entry.accessToken == "" {
		return "", false
	}
	if !now.Before(entry.expiresAt) {
		delete(googleTokenCache, key)
		return "", false
	}
	return entry.accessToken, true
}

func storeCachedGoogleToken(key string, accessToken string, refreshAt time.Time) {
	googleTokenCacheMu.Lock()
	defer googleTokenCacheMu.Unlock()
	googleTokenCache[key] = cachedGoogleToken{
		accessToken: accessToken,
		expiresAt:   refreshAt,
	}
}

func exchangeGoogleServiceAccountToken(ctx context.Context, client *http.Client, sa googleServiceAccount, now time.Time) (string, time.Time, error) {
	privateKey, err := parseGoogleRSAPrivateKey(sa.PrivateKey)
	if err != nil {
		return "", time.Time{}, err
	}
	assertion, err := signGoogleServiceAccountJWT(privateKey, sa.ClientEmail, sa.TokenURI, now)
	if err != nil {
		return "", time.Time{}, err
	}
	form := url.Values{}
	form.Set("grant_type", googleJWTBearerGrantType)
	form.Set("assertion", assertion)

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, sa.TokenURI, strings.NewReader(form.Encode()))
	if err != nil {
		return "", time.Time{}, fmt.Errorf("create google oauth token request: %w", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")

	httpClient := client
	if httpClient == nil {
		httpClient = googleOAuthHTTPClient
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return "", time.Time{}, fmt.Errorf("exchange google service account token: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", time.Time{}, fmt.Errorf("read google oauth token response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", time.Time{}, upstream.NewHTTPError("google oauth token returned", resp.StatusCode, resp.Header, body)
	}
	var payload struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int64  `json:"expires_in"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return "", time.Time{}, fmt.Errorf("decode google oauth token response: %w", err)
	}
	accessToken := strings.TrimSpace(payload.AccessToken)
	if accessToken == "" {
		return "", time.Time{}, fmt.Errorf("google oauth token response missing access_token")
	}
	expiresIn := payload.ExpiresIn
	if expiresIn <= 0 {
		expiresIn = googleDefaultTokenTTLSecs
	}
	ttl := time.Duration(expiresIn) * time.Second
	margin := googleTokenRefreshMargin
	if maxMargin := ttl / 5; margin > maxMargin {
		margin = maxMargin
	}
	return accessToken, now.Add(ttl - margin), nil
}

func parseGoogleRSAPrivateKey(raw string) (*rsa.PrivateKey, error) {
	block, _ := pem.Decode([]byte(raw))
	if block == nil {
		return nil, fmt.Errorf("google service account private_key is not valid PEM")
	}
	if parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes); err == nil {
		rsaKey, ok := parsed.(*rsa.PrivateKey)
		if !ok {
			return nil, fmt.Errorf("google service account private_key is not RSA")
		}
		return rsaKey, nil
	}
	if rsaKey, err := x509.ParsePKCS1PrivateKey(block.Bytes); err == nil {
		return rsaKey, nil
	}
	return nil, fmt.Errorf("parse google service account private_key failed")
}

func signGoogleServiceAccountJWT(privateKey *rsa.PrivateKey, clientEmail string, tokenURI string, now time.Time) (string, error) {
	headerBytes, err := json.Marshal(map[string]string{
		"alg": "RS256",
		"typ": "JWT",
	})
	if err != nil {
		return "", fmt.Errorf("marshal google jwt header: %w", err)
	}
	iat := now.Unix()
	claimsBytes, err := json.Marshal(map[string]any{
		"iss":   clientEmail,
		"scope": googleCloudPlatformScope,
		"aud":   tokenURI,
		"iat":   iat,
		"exp":   iat + googleDefaultTokenTTLSecs,
	})
	if err != nil {
		return "", fmt.Errorf("marshal google jwt claims: %w", err)
	}
	unsigned := base64.RawURLEncoding.EncodeToString(headerBytes) + "." + base64.RawURLEncoding.EncodeToString(claimsBytes)
	digest := sha256.Sum256([]byte(unsigned))
	sig, err := rsa.SignPKCS1v15(rand.Reader, privateKey, crypto.SHA256, digest[:])
	if err != nil {
		return "", fmt.Errorf("sign google jwt: %w", err)
	}
	return unsigned + "." + base64.RawURLEncoding.EncodeToString(sig), nil
}
