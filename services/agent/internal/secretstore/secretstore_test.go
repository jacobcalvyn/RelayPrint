package secretstore

import (
	"bytes"
	"testing"
)

func TestDecodeStoredKeySupportsNativeAndLegacyValues(t *testing.T) {
	native := bytes.Repeat([]byte{0x5a}, keySize)
	decoded, err := decodeStoredKey(native)
	if err != nil || !bytes.Equal(decoded, native) {
		t.Fatalf("native Keychain value was not decoded: %x %v", decoded, err)
	}
	decoded[0] = 0
	if native[0] == 0 {
		t.Fatal("decoded native key aliases Keychain input memory")
	}

	legacy := encodeKey(native)
	decoded, err = decodeStoredKey([]byte(legacy))
	if err != nil || !bytes.Equal(decoded, native) {
		t.Fatalf("legacy Keychain value was not decoded: %x %v", decoded, err)
	}
}

func TestDecodeStoredKeyRejectsInvalidValues(t *testing.T) {
	for _, value := range [][]byte{nil, []byte("short"), bytes.Repeat([]byte{'a'}, keySize-1)} {
		if _, err := decodeStoredKey(value); err == nil {
			t.Fatalf("invalid Keychain value was accepted: %q", value)
		}
	}
}
