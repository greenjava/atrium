package main

import (
	"crypto/ed25519"
	"os"
	"path/filepath"
	"testing"

	"github.com/jwaechter/atrium/internal/platform/plugin"
)

func TestPluginsKeygenAndSignCommands(t *testing.T) {
	base := t.TempDir()
	pluginDir := filepath.Join(base, "demo-plugin")
	if err := os.MkdirAll(pluginDir, 0o755); err != nil {
		t.Fatal(err)
	}
	manifest := `{"id":"demo-plugin","name":"Demo","version":"1.0.0","api_version":1}`
	if err := os.WriteFile(filepath.Join(pluginDir, "plugin.json"), []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pluginDir, "plugin.wasm"), []byte("wasm-bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	keyPath := filepath.Join(base, "signing-key.json")

	if err := pluginsKeygen([]string{"-key-id", "cli-key", "-output", keyPath}); err != nil {
		t.Fatalf("pluginsKeygen: %v", err)
	}
	if info, err := os.Stat(keyPath); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("key file mode: info=%v err=%v", info, err)
	}
	keyID, privateKey, err := plugin.ReadPrivateKeyFile(keyPath)
	if err != nil || keyID != "cli-key" {
		t.Fatalf("ReadPrivateKeyFile: keyID=%q err=%v", keyID, err)
	}
	if err := pluginsSign([]string{"-dir", pluginDir, "-key", keyPath}); err != nil {
		t.Fatalf("pluginsSign: %v", err)
	}
	publicKey := privateKey.Public().(ed25519.PublicKey)
	trusted, err := plugin.ParseTrustedKeys("cli-key=" + plugin.PublicKeyString(publicKey))
	if err != nil {
		t.Fatal(err)
	}
	info, err := plugin.VerifyBundle(pluginDir, trusted, true)
	if err != nil || info.State != plugin.SignatureVerified || info.KeyID != "cli-key" {
		t.Fatalf("VerifyBundle: info=%+v err=%v", info, err)
	}

	// Command-line argument validation.
	if err := pluginsKeygen(nil); err == nil {
		t.Fatal("expected keygen flag error")
	}
	if err := pluginsKeygen([]string{"-key-id", "Bad_ID", "-output", filepath.Join(base, "bad.json")}); err == nil {
		t.Fatal("expected invalid key id error")
	}
	if err := pluginsKeygen([]string{"-key-id", "cli-key", "-output", keyPath}); err == nil {
		t.Fatal("expected existing key file error")
	}
	if err := pluginsSign(nil); err == nil {
		t.Fatal("expected sign flag error")
	}
	if err := pluginsSign([]string{"-dir", filepath.Join(base, "missing"), "-key", keyPath}); err == nil {
		t.Fatal("expected missing plugin directory error")
	}
}
