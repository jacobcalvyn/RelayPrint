package securetransport

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"math/big"
	"testing"
	"time"

	"relayprint/services/agent/internal/identity"
)

func TestValidateCertificatePinsRelayPrintIdentity(t *testing.T) {
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	template := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "RelayPrint test"}, NotBefore: now.Add(-time.Minute), NotAfter: now.Add(time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, template, template, public, private)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	encoded := base64.RawStdEncoding.EncodeToString(public)
	if err := ValidateCertificate(cert, encoded, identity.Fingerprint(encoded), now); err != nil {
		t.Fatalf("expected pinned certificate to pass: %v", err)
	}
	if err := ValidateCertificate(cert, encoded, "00:00:00:00:00:00", now); err == nil {
		t.Fatal("expected fingerprint change to be rejected")
	}
}
