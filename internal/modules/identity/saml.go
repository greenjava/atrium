package identity

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/xml"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/crewjam/saml"
	"github.com/crewjam/saml/samlsp"

	"github.com/jwaechter/atrium/internal/platform/httpapi"
)

// SAMLOptions configures the SAML 2.0 service provider.
type SAMLOptions struct {
	IDPMetadata string
	KeyFile     string
	CertFile    string
}

// SAMLHandler handles SAML 2.0 metadata, login and ACS endpoints.
type SAMLHandler struct {
	mw *samlsp.Middleware
}

// NewSAMLHandler loads IdP metadata and SP credentials and builds the handler.
// When key/cert files are omitted, an ephemeral self-signed SP key pair is
// generated for the process lifetime.
func NewSAMLHandler(ctx context.Context, svc *Service, opts SAMLOptions, publicURL string, secure bool, ttl time.Duration) (*SAMLHandler, error) {
	metadataURL, err := url.Parse(strings.TrimRight(publicURL, "/"))
	if err != nil || metadataURL.Scheme == "" || metadataURL.Host == "" {
		return nil, fmt.Errorf("identity: invalid public URL for SAML: %q", publicURL)
	}
	metadataXML, err := loadSAMLMetadata(ctx, opts.IDPMetadata)
	if err != nil {
		return nil, err
	}
	var idpMetadata saml.EntityDescriptor
	if err := xml.Unmarshal(metadataXML, &idpMetadata); err != nil {
		return nil, fmt.Errorf("identity: parse SAML IdP metadata: %w", err)
	}
	if strings.TrimSpace(idpMetadata.EntityID) == "" {
		return nil, fmt.Errorf("identity: SAML IdP metadata has no entityID")
	}
	signer, certificate, err := loadOrGenerateSAMLPair(opts.KeyFile, opts.CertFile)
	if err != nil {
		return nil, err
	}
	sameSite := http.SameSiteLaxMode
	if secure {
		sameSite = http.SameSiteNoneMode
	}
	baseURL := *metadataURL
	if baseURL.Path == "" {
		baseURL.Path = "/"
	}
	mw, err := samlsp.New(samlsp.Options{
		EntityID:           strings.TrimRight(publicURL, "/"),
		URL:                baseURL,
		Key:                signer,
		Certificate:        certificate,
		IDPMetadata:        &idpMetadata,
		CookieName:         "atrium_saml_session",
		CookieSameSite:     sameSite,
		MetadataPath:       "/api/v1/auth/saml/metadata",
		AcsPath:            "/api/v1/auth/saml/acs",
		DefaultRedirectURI: "/",
		SignRequest:        true,
		AllowIDPInitiated:  false,
	})
	if err != nil {
		return nil, fmt.Errorf("identity: configure SAML: %w", err)
	}
	mw.Session = samlSessionProvider{svc: svc, ttl: ttl, secure: secure}
	mw.OnError = func(w http.ResponseWriter, _ *http.Request, _ error) {
		httpapi.WriteError(w, http.StatusUnauthorized, "auth.saml_failed", "SAML authentication failed", nil)
	}
	return &SAMLHandler{mw: mw}, nil
}

// RegisterRoutes registers public SAML endpoints.
func (h *SAMLHandler) RegisterRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/auth/saml/metadata", h.mw.ServeMetadata)
	mux.HandleFunc("GET /api/v1/auth/saml/login", h.login)
	mux.HandleFunc("POST /api/v1/auth/saml/acs", h.mw.ServeACS)
}

func (h *SAMLHandler) login(w http.ResponseWriter, r *http.Request) {
	req := r.Clone(r.Context())
	clonedURL := *r.URL
	clonedURL.Path = "/"
	clonedURL.RawPath = ""
	clonedURL.RawQuery = ""
	req.URL = &clonedURL
	h.mw.HandleStartAuthFlow(w, req)
}

func loadSAMLMetadata(ctx context.Context, source string) ([]byte, error) {
	source = strings.TrimSpace(source)
	if source == "" {
		return nil, fmt.Errorf("identity: SAML IdP metadata is required")
	}
	if strings.HasPrefix(source, "http://") || strings.HasPrefix(source, "https://") {
		reqCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, source, nil)
		if err != nil {
			return nil, fmt.Errorf("identity: SAML metadata request: %w", err)
		}
		client := &http.Client{Timeout: 10 * time.Second}
		resp, err := client.Do(req)
		if err != nil {
			return nil, fmt.Errorf("identity: fetch SAML metadata: %w", err)
		}
		defer func() { _ = resp.Body.Close() }()
		if resp.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("identity: fetch SAML metadata: HTTP %d", resp.StatusCode)
		}
		raw, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
		if err != nil {
			return nil, fmt.Errorf("identity: read SAML metadata: %w", err)
		}
		return raw, nil
	}
	raw, err := os.ReadFile(source) //nolint:gosec // path is operator-supplied configuration
	if err != nil {
		return nil, fmt.Errorf("identity: read SAML metadata: %w", err)
	}
	return raw, nil
}

func loadOrGenerateSAMLPair(keyFile, certFile string) (crypto.Signer, *x509.Certificate, error) {
	if keyFile == "" && certFile == "" {
		return generateSAMLPair()
	}
	certPEM, err := os.ReadFile(certFile) //nolint:gosec // path is operator-supplied configuration
	if err != nil {
		return nil, nil, fmt.Errorf("identity: read SAML certificate: %w", err)
	}
	keyPEM, err := os.ReadFile(keyFile) //nolint:gosec // path is operator-supplied configuration
	if err != nil {
		return nil, nil, fmt.Errorf("identity: read SAML key: %w", err)
	}
	pair, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		return nil, nil, fmt.Errorf("identity: load SAML key pair: %w", err)
	}
	if len(pair.Certificate) == 0 {
		return nil, nil, fmt.Errorf("identity: SAML certificate is empty")
	}
	certificate, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil {
		return nil, nil, fmt.Errorf("identity: parse SAML certificate: %w", err)
	}
	signer, ok := pair.PrivateKey.(crypto.Signer)
	if !ok {
		return nil, nil, fmt.Errorf("identity: SAML private key cannot sign")
	}
	return signer, certificate, nil
}

func generateSAMLPair() (crypto.Signer, *x509.Certificate, error) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return nil, nil, fmt.Errorf("identity: generate SAML key: %w", err)
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return nil, nil, fmt.Errorf("identity: generate SAML serial: %w", err)
	}
	now := time.Now()
	template := &x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: "Atrium SAML SP"},
		NotBefore:    now.Add(-time.Hour),
		NotAfter:     now.Add(10 * 365 * 24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames:     []string{"localhost"},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		return nil, nil, fmt.Errorf("identity: create SAML certificate: %w", err)
	}
	certificate, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, nil, fmt.Errorf("identity: parse generated SAML certificate: %w", err)
	}
	return key, certificate, nil
}

type samlSessionProvider struct {
	svc    *Service
	ttl    time.Duration
	secure bool
}

func (p samlSessionProvider) CreateSession(w http.ResponseWriter, r *http.Request, assertion *saml.Assertion) error {
	if assertion == nil || assertion.Subject == nil {
		return ErrExternalEmail
	}
	subject := strings.TrimSpace(assertion.Subject.NameID.Value)
	email, displayName := extractSAMLClaims(assertion)
	if email == "" && strings.Contains(subject, "@") {
		email = subject
	}
	if subject == "" {
		subject = email
	}
	if email == "" {
		return ErrExternalEmail
	}
	session, err := p.svc.LoginWithExternalIdentity(r.Context(), "saml", subject, email, displayName, true)
	if err != nil {
		return err
	}
	setSessionCookie(w, session, p.ttl, p.secure)
	return nil
}

func (p samlSessionProvider) DeleteSession(w http.ResponseWriter, r *http.Request) error {
	http.SetCookie(w, &http.Cookie{ //nolint:gosec // Secure is configurable for local HTTP development
		Name: SessionCookieName, Value: "", Path: "/", HttpOnly: true,
		Secure: p.secure, SameSite: http.SameSiteLaxMode, MaxAge: -1,
	})
	return nil
}

func (p samlSessionProvider) GetSession(*http.Request) (samlsp.Session, error) {
	return nil, samlsp.ErrNoSession
}

func extractSAMLClaims(assertion *saml.Assertion) (email, displayName string) {
	attrs := map[string]string{}
	for _, statement := range assertion.AttributeStatements {
		for _, attr := range statement.Attributes {
			key := strings.ToLower(strings.TrimSpace(attr.FriendlyName))
			if key == "" {
				key = strings.ToLower(strings.TrimSpace(attr.Name))
			}
			if key == "" || len(attr.Values) == 0 {
				continue
			}
			value := strings.TrimSpace(attr.Values[0].Value)
			if value == "" {
				continue
			}
			attrs[key] = value
			nameKey := strings.ToLower(strings.TrimSpace(attr.Name))
			if nameKey != "" {
				attrs[nameKey] = value
			}
		}
	}
	lookup := func(keys ...string) string {
		for _, key := range keys {
			if value := attrs[strings.ToLower(key)]; value != "" {
				return value
			}
		}
		return ""
	}
	email = lookup("email", "mail", "emailaddress", "urn:oid:0.9.2342.19200300.100.1.3",
		"http://schemas.xmlsoap.org/ws/2005/05/identity/claims/emailaddress")
	displayName = lookup("displayname", "name", "cn", "commonname",
		"urn:oid:2.16.840.1.113730.3.1.241", "http://schemas.xmlsoap.org/ws/2005/05/identity/claims/name")
	if displayName == "" {
		given := lookup("givenname", "gn", "urn:oid:2.5.4.42")
		surname := lookup("surname", "sn", "urn:oid:2.5.4.4")
		displayName = strings.TrimSpace(given + " " + surname)
	}
	return email, displayName
}
