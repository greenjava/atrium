package plugin

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// SignatureFileName is the detached bundle signature file inside a plugin
// directory. It is excluded from the signed file list.
const SignatureFileName = "plugin.sig"

const (
	bundleSignatureVersion = 1
	maxSignatureFileBytes  = 64 << 10
	maxBundleFiles         = 256
	maxBundleTotalBytes    = 64 << 20
)

// Bundle signature states reported in plugin Info.
const (
	SignatureVerified = "verified"
	SignatureUnsigned = "unsigned"
	SignatureInvalid  = "invalid"
)

// Bundle signature errors.
var (
	ErrUnsignedBundle   = errors.New("plugin: bundle is not signed")
	ErrInvalidSignature = errors.New("plugin: bundle signature is invalid")
	ErrUntrustedKey     = errors.New("plugin: bundle signing key is not trusted")
)

// BundleSignature is the detached signature file written to plugin.sig.
type BundleSignature struct {
	Version   int               `json:"version"`
	KeyID     string            `json:"key_id"`
	Signature string            `json:"signature"`
	Files     map[string]string `json:"files"`
}

// SignatureInfo describes the verification state of a discovered plugin.
type SignatureInfo struct {
	State string `json:"state"`
	KeyID string `json:"key_id,omitempty"`
}

type bundlePayload struct {
	Version int               `json:"version"`
	KeyID   string            `json:"key_id"`
	Files   map[string]string `json:"files"`
}

type privateKeyFile struct {
	KeyID      string `json:"key_id"`
	PrivateKey string `json:"private_key"`
}

// ValidateKeyID checks a signing key identifier.
func ValidateKeyID(keyID string) error {
	if !pluginIDPattern.MatchString(keyID) {
		return fmt.Errorf("invalid key id %q (lowercase letters, digits and dashes, max 64)", keyID)
	}
	return nil
}

// ParseTrustedKeys parses comma-separated key_id=base64(ed25519 public key)
// entries from configuration.
func ParseTrustedKeys(raw string) (map[string]ed25519.PublicKey, error) {
	keys := map[string]ed25519.PublicKey{}
	if strings.TrimSpace(raw) == "" {
		return keys, nil
	}
	for _, entry := range strings.Split(raw, ",") {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			return nil, errors.New("empty trusted key entry")
		}
		keyID, encoded, ok := strings.Cut(entry, "=")
		if !ok {
			return nil, fmt.Errorf("trusted key entry %q must use key_id=base64 format", entry)
		}
		keyID = strings.TrimSpace(keyID)
		if err := ValidateKeyID(keyID); err != nil {
			return nil, err
		}
		if _, exists := keys[keyID]; exists {
			return nil, fmt.Errorf("duplicate trusted key id %q", keyID)
		}
		decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(encoded))
		if err != nil || len(decoded) != ed25519.PublicKeySize {
			return nil, fmt.Errorf("trusted key %q must be a base64 Ed25519 public key", keyID)
		}
		keys[keyID] = ed25519.PublicKey(decoded)
	}
	return keys, nil
}

// PublicKeyString encodes an Ed25519 public key for ATRIUM_PLUGIN_TRUSTED_KEYS.
func PublicKeyString(publicKey ed25519.PublicKey) string {
	return base64.StdEncoding.EncodeToString(publicKey)
}

// WritePrivateKeyFile saves a private signing key as a 0600 JSON file. It
// refuses to overwrite an existing file.
func WritePrivateKeyFile(path, keyID string, privateKey ed25519.PrivateKey) error {
	if err := ValidateKeyID(keyID); err != nil {
		return err
	}
	if len(privateKey) != ed25519.PrivateKeySize {
		return errors.New("invalid Ed25519 private key")
	}
	raw, err := json.MarshalIndent(privateKeyFile{
		KeyID:      keyID,
		PrivateKey: base64.StdEncoding.EncodeToString(privateKey.Seed()),
	}, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600) //nolint:gosec // administrative CLI output path
	if err != nil {
		return fmt.Errorf("create private key file: %w", err)
	}
	if _, err := file.Write(raw); err != nil {
		_ = file.Close()
		return fmt.Errorf("write private key file: %w", err)
	}
	if err := file.Close(); err != nil {
		return fmt.Errorf("close private key file: %w", err)
	}
	return nil
}

// ReadPrivateKeyFile loads a private signing key file written by WritePrivateKeyFile.
func ReadPrivateKeyFile(path string) (string, ed25519.PrivateKey, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return "", nil, fmt.Errorf("read private key file: %w", err)
	}
	if !info.Mode().IsRegular() {
		return "", nil, errors.New("private key file must be a regular file")
	}
	raw, err := os.ReadFile(path) //nolint:gosec // administrative CLI path
	if err != nil {
		return "", nil, fmt.Errorf("read private key file: %w", err)
	}
	var file privateKeyFile
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&file); err != nil || ensureEOF(dec) != nil {
		return "", nil, errors.New("invalid private key file")
	}
	if err := ValidateKeyID(file.KeyID); err != nil {
		return "", nil, err
	}
	seed, err := base64.StdEncoding.DecodeString(file.PrivateKey)
	if err != nil || len(seed) != ed25519.SeedSize {
		return "", nil, errors.New("private key file must contain a base64 Ed25519 seed")
	}
	return file.KeyID, ed25519.NewKeyFromSeed(seed), nil
}

// ComputeBundleFiles hashes every regular file in a plugin directory except
// the root plugin.sig file. Paths are slash-separated and relative to dir.
func ComputeBundleFiles(dir string) (map[string]string, error) {
	files := map[string]string{}
	total := int64(0)
	err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		rel = filepath.ToSlash(rel)
		if rel == SignatureFileName && entry.IsDir() {
			return errors.New("plugin.sig must be a regular file")
		}
		if entry.IsDir() {
			return nil
		}
		if entry.Type()&os.ModeSymlink != 0 || !entry.Type().IsRegular() {
			return fmt.Errorf("bundle entry %q must be a regular file", rel)
		}
		if rel == SignatureFileName {
			return nil
		}
		if len(files) >= maxBundleFiles {
			return fmt.Errorf("bundle has too many files (max %d)", maxBundleFiles)
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if info.Size() < 0 || total+info.Size() > maxBundleTotalBytes {
			return fmt.Errorf("bundle exceeds %d bytes", maxBundleTotalBytes)
		}
		digest, err := hashBundleFile(path)
		if err != nil {
			return err
		}
		total += info.Size()
		files[rel] = digest
		return nil
	})
	if err != nil {
		return nil, err
	}
	if len(files) == 0 {
		return nil, errors.New("bundle contains no files")
	}
	return files, nil
}

func hashBundleFile(path string) (string, error) {
	file, err := os.Open(path) //nolint:gosec // path comes from walking the validated plugin directory
	if err != nil {
		return "", err
	}
	defer func() { _ = file.Close() }()
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return "", err
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

func bundleSigningPayload(version int, keyID string, files map[string]string) ([]byte, error) {
	return json.Marshal(bundlePayload{Version: version, KeyID: keyID, Files: files})
}

// SignBundle computes the bundle file hashes and writes plugin.sig into dir.
func SignBundle(dir, keyID string, privateKey ed25519.PrivateKey) (BundleSignature, error) {
	if err := ValidateKeyID(keyID); err != nil {
		return BundleSignature{}, err
	}
	if len(privateKey) != ed25519.PrivateKeySize {
		return BundleSignature{}, errors.New("invalid Ed25519 private key")
	}
	files, err := ComputeBundleFiles(dir)
	if err != nil {
		return BundleSignature{}, err
	}
	payload, err := bundleSigningPayload(bundleSignatureVersion, keyID, files)
	if err != nil {
		return BundleSignature{}, err
	}
	sig := BundleSignature{
		Version:   bundleSignatureVersion,
		KeyID:     keyID,
		Signature: base64.StdEncoding.EncodeToString(ed25519.Sign(privateKey, payload)),
		Files:     files,
	}
	raw, err := json.MarshalIndent(sig, "", "  ")
	if err != nil {
		return BundleSignature{}, err
	}
	raw = append(raw, '\n')
	target := filepath.Join(dir, SignatureFileName)
	if err := os.WriteFile(target, raw, 0o644); err != nil { //nolint:gosec // signature is public metadata
		return BundleSignature{}, fmt.Errorf("write %s: %w", SignatureFileName, err)
	}
	return sig, nil
}

// VerifyBundle verifies plugin.sig against the plugin files and trusted keys.
// It returns ErrUnsignedBundle when plugin.sig is absent and signatures are
// optional; callers should treat that as a valid unsigned plugin.
func VerifyBundle(dir string, trustedKeys map[string]ed25519.PublicKey, requireSignature bool) (*SignatureInfo, error) {
	sigPath := filepath.Join(dir, SignatureFileName)
	info, err := os.Lstat(sigPath)
	if errors.Is(err, fs.ErrNotExist) {
		if requireSignature {
			return &SignatureInfo{State: SignatureUnsigned}, fmt.Errorf("%w: %s is missing", ErrUnsignedBundle, SignatureFileName)
		}
		return &SignatureInfo{State: SignatureUnsigned}, nil
	}
	if err != nil {
		return &SignatureInfo{State: SignatureInvalid}, fmt.Errorf("read %s: %w", SignatureFileName, err)
	}
	if !info.Mode().IsRegular() {
		return &SignatureInfo{State: SignatureInvalid}, fmt.Errorf("%s must be a regular file", SignatureFileName)
	}
	if info.Size() > maxSignatureFileBytes {
		return &SignatureInfo{State: SignatureInvalid}, fmt.Errorf("%s exceeds %d bytes", SignatureFileName, maxSignatureFileBytes)
	}
	raw, err := os.ReadFile(sigPath) //nolint:gosec // validated regular file inside plugin directory
	if err != nil {
		return &SignatureInfo{State: SignatureInvalid}, fmt.Errorf("read %s: %w", SignatureFileName, err)
	}
	var sig BundleSignature
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&sig); err != nil || ensureEOF(dec) != nil {
		return &SignatureInfo{State: SignatureInvalid}, fmt.Errorf("%w: invalid %s", ErrInvalidSignature, SignatureFileName)
	}
	invalid := &SignatureInfo{State: SignatureInvalid, KeyID: sig.KeyID}
	if sig.Version != bundleSignatureVersion {
		return invalid, fmt.Errorf("%w: unsupported version %d", ErrInvalidSignature, sig.Version)
	}
	if err := ValidateKeyID(sig.KeyID); err != nil {
		return invalid, fmt.Errorf("%w: %w", ErrInvalidSignature, err)
	}
	signatureBytes, err := base64.StdEncoding.DecodeString(sig.Signature)
	if err != nil || len(signatureBytes) != ed25519.SignatureSize {
		return invalid, fmt.Errorf("%w: malformed signature", ErrInvalidSignature)
	}
	if len(sig.Files) == 0 || len(sig.Files) > maxBundleFiles {
		return invalid, fmt.Errorf("%w: invalid signed file list", ErrInvalidSignature)
	}
	actual, err := ComputeBundleFiles(dir)
	if err != nil {
		return invalid, fmt.Errorf("%w: %w", ErrInvalidSignature, err)
	}
	if !equalDigestMaps(sig.Files, actual) {
		return invalid, fmt.Errorf("%w: bundle files do not match %s", ErrInvalidSignature, SignatureFileName)
	}
	publicKey, ok := trustedKeys[sig.KeyID]
	if !ok {
		if len(trustedKeys) == 0 {
			return invalid, fmt.Errorf("%w: no trusted keys configured for %q", ErrUntrustedKey, sig.KeyID)
		}
		return invalid, fmt.Errorf("%w: %q", ErrUntrustedKey, sig.KeyID)
	}
	payload, err := bundleSigningPayload(sig.Version, sig.KeyID, actual)
	if err != nil {
		return invalid, fmt.Errorf("%w: %w", ErrInvalidSignature, err)
	}
	if !ed25519.Verify(publicKey, payload, signatureBytes) {
		return invalid, fmt.Errorf("%w: signature verification failed", ErrInvalidSignature)
	}
	return &SignatureInfo{State: SignatureVerified, KeyID: sig.KeyID}, nil
}

func equalDigestMaps(left, right map[string]string) bool {
	if len(left) != len(right) {
		return false
	}
	for path, digest := range left {
		if right[path] != digest {
			return false
		}
	}
	return true
}
