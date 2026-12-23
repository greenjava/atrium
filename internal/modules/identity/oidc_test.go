package identity

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	jose "github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
)

func TestOIDCLoginAndCallback(t *testing.T) {
	privateKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: privateKey}, (&jose.SignerOptions{}).WithType("JWT"))
	if err != nil {
		t.Fatal(err)
	}
	var idToken string
	var provider *httptest.Server
	provider = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/.well-known/openid-configuration":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"issuer":                 provider.URL,
				"authorization_endpoint": provider.URL + "/authorize",
				"token_endpoint":         provider.URL + "/token",
				"jwks_uri":               provider.URL + "/keys",
			})
		case "/keys":
			jwk := jose.JSONWebKey{Key: &privateKey.PublicKey, KeyID: "test-key", Algorithm: "RS256", Use: "sig"}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"keys": []jose.JSONWebKey{jwk}})
		case "/token":
			_ = r.ParseForm()
			if r.Form.Get("code") != "good-code" || r.Form.Get("client_id") != "client-1" {
				http.Error(w, "bad code", http.StatusBadRequest)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token": "access", "token_type": "Bearer", "expires_in": 3600, "id_token": idToken,
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer provider.Close()

	svc, prov, _ := newTestService(t)
	handler, err := NewOIDCHandler(context.Background(), svc, OIDCOptions{
		Issuer: provider.URL, ClientID: "client-1", ClientSecret: "secret",
	}, "https://atrium.example", true, time.Hour)
	if err != nil {
		t.Fatalf("NewOIDCHandler: %v", err)
	}
	mux := http.NewServeMux()
	handler.RegisterRoutes(mux)
	RegisterProviderRoute(mux, ProviderInfo{OIDCEnabled: true, OIDCLabel: "ENT", OIDCLogin: "/api/v1/auth/oidc/login"})

	// Public providers endpoint advertises the login URL.
	providersReq := httptest.NewRequest(http.MethodGet, "/api/v1/auth/providers", nil)
	providersRec := httptest.NewRecorder()
	mux.ServeHTTP(providersRec, providersReq)
	if providersRec.Code != http.StatusOK || !strings.Contains(providersRec.Body.String(), `"oidc_enabled":true`) {
		t.Fatalf("providers endpoint: %d %s", providersRec.Code, providersRec.Body.String())
	}

	// Login redirects to the provider and sets state/nonce cookies.
	loginReq := httptest.NewRequest(http.MethodGet, "/api/v1/auth/oidc/login", nil)
	loginRec := httptest.NewRecorder()
	mux.ServeHTTP(loginRec, loginReq)
	if loginRec.Code != http.StatusFound {
		t.Fatalf("login status = %d %s", loginRec.Code, loginRec.Body.String())
	}
	location, err := url.Parse(loginRec.Header().Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	state := location.Query().Get("state")
	nonce := location.Query().Get("nonce")
	if state == "" || nonce == "" || location.Query().Get("client_id") != "client-1" {
		t.Fatalf("unexpected authorization URL: %s", location.String())
	}
	var stateCookie, nonceCookie *http.Cookie
	for _, cookie := range loginRec.Result().Cookies() {
		switch cookie.Name {
		case "atrium_oidc_state":
			stateCookie = cookie
		case "atrium_oidc_nonce":
			nonceCookie = cookie
		}
	}
	if stateCookie == nil || stateCookie.Value != state || nonceCookie == nil || nonceCookie.Value != nonce ||
		!stateCookie.HttpOnly || !stateCookie.Secure || stateCookie.Path != "/api/v1/auth/oidc/" {
		t.Fatalf("unexpected state cookies: %+v %+v", stateCookie, nonceCookie)
	}

	// Invalid state is rejected before contacting the token endpoint.
	badReq := httptest.NewRequest(http.MethodGet, "/api/v1/auth/oidc/callback?state=wrong&code=good-code", nil)
	badRec := httptest.NewRecorder()
	mux.ServeHTTP(badRec, badReq)
	if badRec.Code != http.StatusBadRequest {
		t.Fatalf("bad state status = %d", badRec.Code)
	}

	now := time.Now()
	idToken, err = jwt.Signed(signer).Claims(map[string]any{
		"iss": provider.URL, "sub": "subject-1", "aud": "client-1",
		"exp": now.Add(time.Hour).Unix(), "iat": now.Unix(), "nonce": nonce,
		"email": "sso@example.com", "email_verified": true, "name": "SSO User",
	}).Serialize()
	if err != nil {
		t.Fatal(err)
	}

	callbackReq := httptest.NewRequest(http.MethodGet, "/api/v1/auth/oidc/callback?state="+url.QueryEscape(state)+"&code=good-code", nil)
	callbackReq.AddCookie(stateCookie)
	callbackReq.AddCookie(nonceCookie)
	callbackRec := httptest.NewRecorder()
	mux.ServeHTTP(callbackRec, callbackReq)
	if callbackRec.Code != http.StatusSeeOther || callbackRec.Header().Get("Location") != "https://atrium.example/" {
		t.Fatalf("callback status = %d location=%q body=%s", callbackRec.Code, callbackRec.Header().Get("Location"), callbackRec.Body.String())
	}
	var sessionCookie *http.Cookie
	for _, cookie := range callbackRec.Result().Cookies() {
		if cookie.Name == SessionCookieName {
			sessionCookie = cookie
		}
	}
	if sessionCookie == nil || sessionCookie.Value == "" || !sessionCookie.Secure {
		t.Fatalf("expected session cookie, got %+v", sessionCookie)
	}
	user, err := svc.FindByEmail(context.Background(), "sso@example.com")
	if err != nil || user.DisplayName != "SSO User" {
		t.Fatalf("provisioned user: %+v err=%v", user, err)
	}
	if len(prov.calls) != 1 {
		t.Fatalf("provisioner calls = %v", prov.calls)
	}
	// A second callback with the same subject reuses the local account.
	second, err := svc.LoginWithExternalIdentity(context.Background(), "oidc", "subject-1", "ignored@example.com", "Ignored", true)
	if err != nil || second.User.ID != user.ID {
		t.Fatalf("second external login: %+v err=%v", second.User, err)
	}
	if len(prov.calls) != 1 {
		t.Fatalf("existing external identity must not provision again: %v", prov.calls)
	}
}

func TestOIDCHandlerRequiresConfiguration(t *testing.T) {
	svc, _, _ := newTestService(t)
	if _, err := NewOIDCHandler(context.Background(), svc, OIDCOptions{}, "http://localhost", false, time.Hour); err == nil {
		t.Fatal("expected configuration error")
	}
}
