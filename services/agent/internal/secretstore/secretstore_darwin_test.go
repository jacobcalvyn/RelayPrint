//go:build darwin

package secretstore

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestPlatformMasterKeyNativeKeychainRoundTrip(t *testing.T) {
	if os.Getenv("RELAYPRINT_TEST_NATIVE_KEYCHAIN") != "1" {
		t.Skip("set RELAYPRINT_TEST_NATIVE_KEYCHAIN=1 to exercise a disposable Keychain item")
	}
	dataDir, err := filepath.Abs(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256([]byte(dataDir))
	account := hex.EncodeToString(digest[:16])
	t.Cleanup(func() {
		if output, err := exec.Command("/usr/bin/security", "delete-generic-password", "-a", account, "-s", keychainService).CombinedOutput(); err != nil {
			t.Errorf("delete disposable Keychain item: %v: %s", err, output)
		}
	})

	first, err := platformMasterKey(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	second, err := platformMasterKey(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(first) != keySize || !bytes.Equal(first, second) {
		t.Fatal("native Keychain did not preserve the installation master key")
	}
}
