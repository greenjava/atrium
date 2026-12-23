package identity

import (
	"context"
	"encoding/xml"
	"html"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/crewjam/saml"
)

type samlSPProvider struct{ metadataURL string }

func (p samlSPProvider) GetServiceProvider(_ *http.Request, _ string) (*saml.EntityDescriptor, error) {
	_ = os.ErrNotExist
	resp, err := http.Get(p.metadataURL) //nolint:gosec,noctx // local test server
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	var metadata saml.EntityDescriptor
	if err := xml.NewDecoder(resp.Body).Decode(&metadata); err != nil {
		return nil, err
	}
	return &metadata, nil
}

type staticSAMLSession struct{ session *saml.Session }

func (s staticSAMLSession) GetSession(http.ResponseWriter, *http.Request, *saml.IdpAuthnRequest) *saml.Session {
	return s.session
}

var (
	samlResponsePattern = regexp.MustCompile(`name="SAMLResponse" value="([^"]+)"`)
	samlRelayPattern    = regexp.MustCompile(`name="RelayState" value="([^"]*)"`)
)

func TestSAMLHandlerLoginAndACS(t *testing.T) {
	ctx := context.Background()
	idpKey, idpCert, err := generateSAMLPair()
	if err != nil {
		t.Fatal(err)
	}
	var idp *saml.IdentityProvider
	idpServer := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/metadata":
			w.Header().Set("Content-Type", "application/samlmetadata+xml")
			_ = xml.NewEncoder(w).Encode(idp.Metadata())
		case "/sso":
			idp.ServeSSO(w, r)
		default:
			http.NotFound(w, r)
		}
	}))
	idpServer.Start()
	defer idpServer.Close()
	idpURL, _ := url.Parse(idpServer.URL)
	idp = &saml.IdentityProvider{
		Key: idpKey, Certificate: idpCert,
		MetadataURL:             *idpURL.ResolveReference(&url.URL{Path: "/metadata"}),
		SSOURL:                  *idpURL.ResolveReference(&url.URL{Path: "/sso"}),
		ServiceProviderProvider: samlSPProvider{},
		SessionProvider: staticSAMLSession{session: &saml.Session{
			ID: "session-1", CreateTime: time.Now(), ExpireTime: time.Now().Add(time.Hour),
			NameID: "saml@example.com", UserEmail: "saml@example.com",
			UserName: "SAML User", UserCommonName: "SAML User",
		}},
	}

	svc, prov, _ := newTestService(t)
	spServer := httptest.NewUnstartedServer(nil)
	spURL := "http://" + spServer.Listener.Addr().String()
	handler, err := NewSAMLHandler(ctx, svc, SAMLOptions{IDPMetadata: idpServer.URL + "/metadata"}, spURL, false, time.Hour)
	if err != nil {
		t.Fatalf("NewSAMLHandler: %v", err)
	}
	mux := http.NewServeMux()
	handler.RegisterRoutes(mux)
	spServer.Config.Handler = mux
	spServer.Start()
	defer spServer.Close()
	if provider, ok := idp.ServiceProviderProvider.(samlSPProvider); ok {
		provider.metadataURL = spURL + "/api/v1/auth/saml/metadata"
		idp.ServiceProviderProvider = provider
	}

	jar, _ := cookiejar.New(nil)
	client := &http.Client{
		Jar: jar,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	loginResp, err := client.Get(spURL + "/api/v1/auth/saml/login")
	if err != nil {
		t.Fatal(err)
	}
	_ = loginResp.Body.Close()
	if loginResp.StatusCode != http.StatusFound {
		t.Fatalf("login status = %d", loginResp.StatusCode)
	}
	idpAuthURL := loginResp.Header.Get("Location")
	if !strings.HasPrefix(idpAuthURL, idpServer.URL+"/sso?") {
		t.Fatalf("unexpected IdP redirect: %s", idpAuthURL)
	}
	authResp, err := client.Get(idpAuthURL)
	if err != nil {
		t.Fatal(err)
	}
	var authHTML strings.Builder
	buf := make([]byte, 4096)
	for {
		n, readErr := authResp.Body.Read(buf)
		if n > 0 {
			authHTML.Write(buf[:n])
		}
		if readErr != nil {
			break
		}
	}
	_ = authResp.Body.Close()
	htmlBody := authHTML.String()
	responseMatch := samlResponsePattern.FindStringSubmatch(htmlBody)
	if len(responseMatch) < 2 {
		t.Fatalf("SAMLResponse not found in IdP form: %s", htmlBody)
	}
	relayState := ""
	if relayMatch := samlRelayPattern.FindStringSubmatch(htmlBody); len(relayMatch) == 2 {
		relayState = relayMatch[1]
	}
	acsResp, err := client.PostForm(spURL+"/api/v1/auth/saml/acs", url.Values{
		"SAMLResponse": {html.UnescapeString(responseMatch[1])},
		"RelayState":   {html.UnescapeString(relayState)},
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = acsResp.Body.Close()
	if acsResp.StatusCode != http.StatusFound {
		t.Fatalf("ACS status = %d", acsResp.StatusCode)
	}
	parsedSP, _ := url.Parse(spURL)
	var sessionToken string
	for _, cookie := range jar.Cookies(parsedSP) {
		if cookie.Name == SessionCookieName {
			sessionToken = cookie.Value
		}
	}
	if sessionToken == "" {
		t.Fatal("Atrium session cookie not set by SAML ACS")
	}
	session, err := svc.Authenticate(ctx, sessionToken)
	if err != nil || session.User.Email != "saml@example.com" {
		t.Fatalf("SAML session invalid: %+v err=%v", session.User, err)
	}
	user, err := svc.FindByEmail(ctx, "saml@example.com")
	if err != nil || user.ID == "" {
		t.Fatalf("SAML user not provisioned: %+v err=%v", user, err)
	}
	if len(prov.calls) != 1 {
		t.Fatalf("expected one provisioner call, got %v", prov.calls)
	}

	// Missing metadata and malformed options are rejected.
	if _, err := NewSAMLHandler(ctx, svc, SAMLOptions{IDPMetadata: "/does/not/exist.xml"}, spURL, false, time.Hour); err == nil {
		t.Fatal("expected missing metadata error")
	}
}
