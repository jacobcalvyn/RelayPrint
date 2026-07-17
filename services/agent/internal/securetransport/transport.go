package securetransport

import (
	"crypto/ed25519"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"time"

	"relayprint/services/agent/internal/identity"
)

// Client returns an HTTPS client that accepts only a valid self-signed
// Ed25519 certificate matching the expected RelayPrint identity. An empty
// expectation is allowed only for initial manual TOFU; callers must then bind
// the response identity with ValidateResponseIdentity.
func Client(expectedPublicKey, expectedFingerprint string, timeout time.Duration) *http.Client {
	tlsConfig := &tls.Config{
		MinVersion:         tls.VersionTLS13,
		InsecureSkipVerify: true, // Replaced by RelayPrint public-key pinning below.
		VerifyConnection: func(state tls.ConnectionState) error {
			if len(state.PeerCertificates) != 1 {
				return errors.New("RelayPrint peer must present exactly one certificate")
			}
			return ValidateCertificate(state.PeerCertificates[0], expectedPublicKey, expectedFingerprint, time.Now())
		},
	}
	return &http.Client{
		Timeout: timeout,
		Transport: &http.Transport{
			Proxy:                 nil,
			TLSClientConfig:       tlsConfig,
			ForceAttemptHTTP2:     true,
			MaxIdleConns:          32,
			IdleConnTimeout:       30 * time.Second,
			TLSHandshakeTimeout:   4 * time.Second,
			ResponseHeaderTimeout: timeout,
		},
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse },
	}
}

func ValidateCertificate(cert *x509.Certificate, expectedPublicKey, expectedFingerprint string, now time.Time) error {
	if cert == nil || now.Before(cert.NotBefore) || now.After(cert.NotAfter) {
		return errors.New("RelayPrint peer certificate is expired or not yet valid")
	}
	if err := cert.CheckSignature(cert.SignatureAlgorithm, cert.RawTBSCertificate, cert.Signature); err != nil {
		return errors.New("RelayPrint peer certificate is not self-signed")
	}
	publicKey, ok := cert.PublicKey.(ed25519.PublicKey)
	if !ok || len(publicKey) != ed25519.PublicKeySize {
		return errors.New("RelayPrint peer certificate does not use Ed25519")
	}
	encoded := base64.RawStdEncoding.EncodeToString(publicKey)
	fingerprint := identity.Fingerprint(encoded)
	if expectedPublicKey != "" && encoded != expectedPublicKey {
		return errors.New("RelayPrint peer certificate public key changed")
	}
	if expectedFingerprint != "" && fingerprint != expectedFingerprint {
		return errors.New("RelayPrint peer certificate fingerprint changed")
	}
	return nil
}

func ValidateResponseIdentity(response *http.Response, publicKey, fingerprint string) error {
	if response == nil || response.TLS == nil || len(response.TLS.PeerCertificates) != 1 {
		return errors.New("RelayPrint response did not use a pinned TLS certificate")
	}
	cert := response.TLS.PeerCertificates[0]
	peerKey, ok := cert.PublicKey.(ed25519.PublicKey)
	if !ok {
		return errors.New("RelayPrint response has an invalid certificate key")
	}
	encoded := base64.RawStdEncoding.EncodeToString(peerKey)
	if encoded != publicKey || identity.Fingerprint(encoded) != fingerprint {
		return fmt.Errorf("RelayPrint response identity does not match its TLS certificate")
	}
	return nil
}
