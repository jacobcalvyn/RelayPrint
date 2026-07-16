package identity

import "testing"

func TestIdentitySignatureBindsMessageAndPublicKey(t *testing.T) {
	publicKey, privateKey, err := GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	message := []byte("relayprint-endpoint-proof")
	signature, err := Sign(privateKey, message)
	if err != nil {
		t.Fatal(err)
	}
	if !ValidPublicKey(publicKey) || !Verify(publicKey, message, signature) {
		t.Fatal("valid identity proof was rejected")
	}
	if Verify(publicKey, []byte("different-endpoint"), signature) {
		t.Fatal("identity proof was accepted for a different message")
	}
}
