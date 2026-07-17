package identity

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/hex"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"strings"
	"time"
)

func Sign(privateKey string, message []byte) (string, error) {
	decoded, err := base64.RawStdEncoding.DecodeString(privateKey)
	if err != nil || len(decoded) != ed25519.PrivateKeySize {
		return "", fmt.Errorf("invalid identity private key")
	}
	return base64.RawStdEncoding.EncodeToString(ed25519.Sign(ed25519.PrivateKey(decoded), message)), nil
}

func Verify(publicKey string, message []byte, signature string) bool {
	decodedKey, keyErr := base64.RawStdEncoding.DecodeString(publicKey)
	decodedSignature, signatureErr := base64.RawStdEncoding.DecodeString(signature)
	if keyErr != nil || signatureErr != nil || len(decodedKey) != ed25519.PublicKeySize || len(decodedSignature) != ed25519.SignatureSize {
		return false
	}
	return ed25519.Verify(ed25519.PublicKey(decodedKey), message, decodedSignature)
}

func ValidPublicKey(publicKey string) bool {
	decoded, err := base64.RawStdEncoding.DecodeString(publicKey)
	return err == nil && len(decoded) == ed25519.PublicKeySize
}

func RandomID(prefix string) (string, error) {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return prefix + "_" + hex.EncodeToString(buf), nil
}

func GenerateKeyPair() (string, string, error) {
	publicKey, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return "", "", err
	}
	return base64.RawStdEncoding.EncodeToString(publicKey), base64.RawStdEncoding.EncodeToString(privateKey), nil
}

// Certificate creates the installation's self-signed TLS certificate from the
// same Ed25519 identity used for pairing. Peers pin this public key instead of
// relying on a public certificate authority.
func Certificate(privateKey, deviceID, hostname string) ([]byte, []byte, error) {
	decoded, err := base64.RawStdEncoding.DecodeString(privateKey)
	if err != nil || len(decoded) != ed25519.PrivateKeySize {
		return nil, nil, fmt.Errorf("invalid identity private key")
	}
	key := ed25519.PrivateKey(decoded)
	serialLimit := new(big.Int).Lsh(big.NewInt(1), 128)
	serial, err := rand.Int(rand.Reader, serialLimit)
	if err != nil {
		return nil, nil, err
	}
	now := time.Now().UTC()
	template := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkixName("RelayPrint " + deviceID),
		NotBefore:             now.Add(-5 * time.Minute),
		NotAfter:              now.AddDate(5, 0, 0),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		DNSNames:              uniqueNames(hostname, strings.TrimSuffix(hostname, ".local")),
		IPAddresses:           []net.IP{net.ParseIP("127.0.0.1")},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, key.Public(), key)
	if err != nil {
		return nil, nil, err
	}
	privateDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, nil, err
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: privateDER})
	return certPEM, keyPEM, nil
}

func pkixName(commonName string) pkix.Name {
	return pkix.Name{CommonName: commonName, Organization: []string{"RelayPrint"}}
}

func uniqueNames(values ...string) []string {
	seen := map[string]bool{}
	result := []string{}
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value != "" && !seen[value] {
			seen[value] = true
			result = append(result, value)
		}
	}
	return result
}

func Fingerprint(publicKey string) string {
	sum := sha256.Sum256([]byte(publicKey))
	return fmt.Sprintf("%X:%X:%X:%X:%X:%X", sum[0:2], sum[2:4], sum[4:6], sum[6:8], sum[8:10], sum[10:12])
}

func PairingPIN() (string, error) {
	n, err := rand.Int(rand.Reader, big.NewInt(1_000_000))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%06d", n.Int64()), nil
}

func Token() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}
