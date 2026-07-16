package identity

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"math/big"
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
