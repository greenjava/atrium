package plugin

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSignAndVerifyBundle(t *testing.T) {
	dir := writeTestPlugin(t, map[string]string{
		"plugin.json":     `{"id":"p","name":"P","version":"1","api_version":1}`,
		"plugin.wasm":     "wasm-bytes",
		"assets/data.txt": "asset",
	})
	publicKey, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	sig, err := SignBundle(dir, "publisher", privateKey)
	if err != nil {
		t.Fatalf("SignBundle: %v", err)
	}
	if sig.Version != 1 || sig.KeyID != "publisher" || len(sig.Files) != 3 {
		t.Fatalf("unexpected signature metadata: %+v", sig)
	}
	wasmDigest := sha256.Sum256([]byte("wasm-bytes"))
	if sig.Files["plugin.wasm"] != hex.EncodeToString(wasmDigest[:]) {
		t.Fatalf("unexpected wasm digest: %+v", sig.Files)
	}
	if _, exists := sig.Files[SignatureFileName]; exists {
		t.Fatal("signature file must not be in signed file list")
	}
	// Re-signing excludes the existing plugin.sig file.
	if _, err := SignBundle(dir, "publisher", privateKey); err != nil {
		t.Fatalf("re-sign: %v", err)
	}

	trusted := map[string]ed25519.PublicKey{"publisher": publicKey}
	info, err := VerifyBundle(dir, trusted, false)
	if err != nil || info.State != SignatureVerified || info.KeyID != "publisher" {
		t.Fatalf("VerifyBundle: %+v err=%v", info, err)
	}
	if info, err := VerifyBundle(dir, trusted, true); err != nil || info.State != SignatureVerified {
		t.Fatalf("VerifyBundle require: %+v err=%v", info, err)
	}

	// Tampered file content is rejected.
	originalWasm, _ := os.ReadFile(filepath.Join(dir, "plugin.wasm"))
	if err := os.WriteFile(filepath.Join(dir, "plugin.wasm"), []byte("tampered"), 0o600); err != nil {
		t.Fatal(err)
	}
	if info, err := VerifyBundle(dir, trusted, false); !errors.Is(err, ErrInvalidSignature) || info.State != SignatureInvalid {
		t.Fatalf("tampered file: info=%+v err=%v", info, err)
	}
	if err := os.WriteFile(filepath.Join(dir, "plugin.wasm"), originalWasm, 0o600); err != nil {
		t.Fatal(err)
	}
	// Extra unsigned file is rejected.
	extra := filepath.Join(dir, "extra.txt")
	if err := os.WriteFile(extra, []byte("extra"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyBundle(dir, trusted, false); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("extra file: expected invalid signature, got %v", err)
	}
	if err := os.Remove(extra); err != nil {
		t.Fatal(err)
	}
	// Wrong public key for the same key id.
	otherPub, _, _ := ed25519.GenerateKey(rand.Reader)
	if _, err := VerifyBundle(dir, map[string]ed25519.PublicKey{"publisher": otherPub}, false); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("wrong public key: expected invalid signature, got %v", err)
	}
	// Unknown key and missing trusted keys.
	if info, err := VerifyBundle(dir, nil, false); !errors.Is(err, ErrUntrustedKey) ||
		info.State != SignatureInvalid || info.KeyID != "publisher" {
		t.Fatalf("missing trusted keys: info=%+v err=%v", info, err)
	}
	unknownTrusted := map[string]ed25519.PublicKey{"other": publicKey}
	if _, err := VerifyBundle(dir, unknownTrusted, false); !errors.Is(err, ErrUntrustedKey) {
		t.Fatalf("unknown key: expected untrusted, got %v", err)
	}
	// Key id tampering is rejected even if the new key id is trusted.
	sigRaw, _ := os.ReadFile(filepath.Join(dir, SignatureFileName))
	var parsedSig BundleSignature
	_ = json.Unmarshal(sigRaw, &parsedSig)
	parsedSig.KeyID = "other"
	tamperedSig, _ := json.Marshal(parsedSig)
	if err := os.WriteFile(filepath.Join(dir, SignatureFileName), tamperedSig, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyBundle(dir, map[string]ed25519.PublicKey{"other": publicKey}, false); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("key id tampering: expected invalid signature, got %v", err)
	}
	// Malformed signature file.
	if err := os.WriteFile(filepath.Join(dir, SignatureFileName), []byte("{bad"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyBundle(dir, trusted, false); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("malformed signature: expected invalid, got %v", err)
	}

	// Unsigned bundles.
	unsignedDir := writeTestPlugin(t, map[string]string{
		"plugin.json": `{"id":"u","name":"U","version":"1","api_version":1}`,
		"plugin.wasm": "wasm",
	})
	if info, err := VerifyBundle(unsignedDir, trusted, false); err != nil || info.State != SignatureUnsigned {
		t.Fatalf("optional unsigned: info=%+v err=%v", info, err)
	}
	if _, err := VerifyBundle(unsignedDir, trusted, true); !errors.Is(err, ErrUnsignedBundle) {
		t.Fatalf("required unsigned: expected ErrUnsignedBundle, got %v", err)
	}
}

func TestTrustedKeysAndPrivateKeyFile(t *testing.T) {
	pub1, priv1, _ := ed25519.GenerateKey(rand.Reader)
	pub2, _, _ := ed25519.GenerateKey(rand.Reader)
	raw := " key-1=" + PublicKeyString(pub1) + " , key-2=" + PublicKeyString(pub2) + " "
	keys, err := ParseTrustedKeys(raw)
	if err != nil || len(keys) != 2 || !bytes.Equal(keys["key-1"], pub1) || !bytes.Equal(keys["key-2"], pub2) {
		t.Fatalf("ParseTrustedKeys: %+v err=%v", keys, err)
	}
	if empty, err := ParseTrustedKeys("  "); err != nil || len(empty) != 0 {
		t.Fatalf("empty trusted keys: %+v err=%v", empty, err)
	}
	for _, bad := range []string{
		"missing_separator",
		"Bad_Key=" + PublicKeyString(pub1),
		"key-1=not-base64",
		"key-1=AAAA",
		"key-1=" + PublicKeyString(pub1) + ",key-1=" + PublicKeyString(pub2),
		"key-1=" + PublicKeyString(pub1) + ",",
	} {
		if _, err := ParseTrustedKeys(bad); err == nil {
			t.Errorf("expected error for trusted keys %q", bad)
		}
	}

	keyPath := filepath.Join(t.TempDir(), "publisher.json")
	if err := WritePrivateKeyFile(keyPath, "publisher", priv1); err != nil {
		t.Fatalf("WritePrivateKeyFile: %v", err)
	}
	info, err := os.Stat(keyPath)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("private key file permissions = %o, want 600", info.Mode().Perm())
	}
	if err := WritePrivateKeyFile(keyPath, "publisher", priv1); err == nil {
		t.Fatal("expected existing key file to be protected against overwrite")
	}
	keyID, loaded, err := ReadPrivateKeyFile(keyPath)
	if err != nil || keyID != "publisher" || !bytes.Equal(loaded, priv1) {
		t.Fatalf("ReadPrivateKeyFile: keyID=%q err=%v", keyID, err)
	}

	badKeyPath := filepath.Join(t.TempDir(), "bad.json")
	if err := os.WriteFile(badKeyPath, []byte(`{"key_id":"k","private_key":"`+base64.StdEncoding.EncodeToString(make([]byte, 3))+`"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := ReadPrivateKeyFile(badKeyPath); err == nil {
		t.Fatal("expected short seed to be rejected")
	}
	unknownField := filepath.Join(t.TempDir(), "extra.json")
	if err := os.WriteFile(unknownField, []byte(`{"key_id":"k","private_key":"x","extra":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := ReadPrivateKeyFile(unknownField); err == nil {
		t.Fatal("expected unknown field to be rejected")
	}
}

func TestSignedPluginRuntime(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "plugins")
	pluginDir := filepath.Join(dir, "study-tips")
	copyExamplePlugin(t, "study-tips", pluginDir)
	publicKey, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := SignBundle(pluginDir, "publisher", privateKey); err != nil {
		t.Fatalf("SignBundle: %v", err)
	}
	trusted := "publisher=" + PublicKeyString(publicKey)

	rt, err := Load(context.Background(), Options{
		Dir: dir, DataDir: t.TempDir(), Timeout: 3 * time.Second,
		TrustedKeys: trusted, RequireSignature: true,
	})
	if err != nil {
		t.Fatalf("Load signed: %v", err)
	}
	list := rt.List()
	if len(list) != 1 || list[0].Status != StatusLoaded || list[0].Signature == nil ||
		list[0].Signature.State != SignatureVerified || list[0].Signature.KeyID != "publisher" {
		t.Fatalf("unexpected signed plugin info: %+v", list)
	}
	if _, err := rt.InvokeAction(context.Background(), "study-tips", "tip", ActionRequest{}); err != nil {
		t.Fatalf("signed plugin invocation: %v", err)
	}
	if err := rt.Close(context.Background()); err != nil {
		t.Fatal(err)
	}

	// A signed bundle cannot be verified without configured trusted keys.
	untrusted, err := Load(context.Background(), Options{
		Dir: dir, DataDir: t.TempDir(), Timeout: 3 * time.Second,
	})
	if err != nil {
		t.Fatalf("Load untrusted: %v", err)
	}
	list = untrusted.List()
	if len(list) != 1 || list[0].Status != StatusInvalid || list[0].Signature == nil ||
		list[0].Signature.State != SignatureInvalid || !strings.Contains(list[0].Error, "not trusted") {
		t.Fatalf("unexpected untrusted plugin info: %+v", list)
	}
	_ = untrusted.Close(context.Background())

	// Tampering invalidates the signed plugin at load time.
	if err := os.WriteFile(filepath.Join(pluginDir, "plugin.wasm"), []byte("tampered"), 0o600); err != nil {
		t.Fatal(err)
	}
	tampered, err := Load(context.Background(), Options{
		Dir: dir, DataDir: t.TempDir(), Timeout: 3 * time.Second, TrustedKeys: trusted,
	})
	if err != nil {
		t.Fatalf("Load tampered: %v", err)
	}
	list = tampered.List()
	if len(list) != 1 || list[0].Status != StatusInvalid || list[0].Signature == nil ||
		list[0].Signature.State != SignatureInvalid || !strings.Contains(list[0].Error, "signature") {
		t.Fatalf("unexpected tampered plugin info: %+v", list)
	}
	if _, err := tampered.InvokeAction(context.Background(), "study-tips", "tip", ActionRequest{}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("tampered plugin should not run, got %v", err)
	}
	_ = tampered.Close(context.Background())

	// Unsigned plugin under require policy is reported invalid.
	unsignedDir := filepath.Join(t.TempDir(), "plugins")
	copyExamplePlugin(t, "study-tips", filepath.Join(unsignedDir, "study-tips"))
	unsigned, err := Load(context.Background(), Options{
		Dir: unsignedDir, DataDir: t.TempDir(), Timeout: 3 * time.Second,
		TrustedKeys: trusted, RequireSignature: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	list = unsigned.List()
	if len(list) != 1 || list[0].Status != StatusInvalid || list[0].Signature == nil ||
		list[0].Signature.State != SignatureUnsigned || !strings.Contains(list[0].Error, "not signed") {
		t.Fatalf("unexpected unsigned plugin info: %+v", list)
	}
	_ = unsigned.Close(context.Background())

	// Invalid trusted-key configuration fails fast.
	if _, err := Load(context.Background(), Options{
		Dir: dir, DataDir: t.TempDir(), Timeout: time.Second,
		TrustedKeys: "bad-entry", RequireSignature: true,
	}); err == nil {
		t.Fatal("expected malformed trusted keys to fail")
	}
	if _, err := Load(context.Background(), Options{
		Dir: dir, DataDir: t.TempDir(), Timeout: time.Second, RequireSignature: true,
	}); err == nil {
		t.Fatal("expected require signature without trusted keys to fail")
	}
}
