package tlsutil

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"time"
)

var (
	ErrInvalidPin  = errors.New("invalid tls pin")
	ErrPinMismatch = errors.New("tls certificate pin mismatch")
)

func Fingerprint(der []byte) string {
	sum := sha256.Sum256(der)

	return hex.EncodeToString(sum[:])
}

func NormalizePin(pin string) (string, error) {
	cleaned := strings.TrimSpace(strings.ToLower(pin))
	cleaned = strings.TrimPrefix(cleaned, "sha256:")
	cleaned = strings.ReplaceAll(cleaned, ":", "")

	raw, err := hex.DecodeString(cleaned)
	if err != nil || len(raw) != sha256.Size {
		return "", fmt.Errorf("%w: expected 64 hex characters", ErrInvalidPin)
	}

	return cleaned, nil
}

func EnsureSelfSigned(certPath, keyPath string) (tls.Certificate, string, error) {
	certExists, err := fileExists(certPath)
	if err != nil {
		return tls.Certificate{}, "", err
	}

	keyExists, err := fileExists(keyPath)
	if err != nil {
		return tls.Certificate{}, "", err
	}

	if certExists != keyExists {
		return tls.Certificate{}, "", fmt.Errorf("incomplete tls key pair: cert=%t key=%t", certExists, keyExists)
	}

	if certExists {
		return loadCertWithPin(certPath, keyPath)
	}

	if err := generateSelfSigned(certPath, keyPath); err != nil {
		return tls.Certificate{}, "", err
	}

	return loadCertWithPin(certPath, keyPath)
}

func ServerTLSConfig(cert tls.Certificate) *tls.Config {
	return &tls.Config{
		MinVersion:   tls.VersionTLS13,
		Certificates: []tls.Certificate{cert},
	}
}

func PinnedClientTLSConfig(pin string) (*tls.Config, error) {
	normalized, err := NormalizePin(pin)
	if err != nil {
		return nil, err
	}

	expected, err := hex.DecodeString(normalized)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidPin, err)
	}

	return &tls.Config{
		MinVersion:         tls.VersionTLS13,
		InsecureSkipVerify: true,
		VerifyConnection: func(cs tls.ConnectionState) error {
			if len(cs.PeerCertificates) == 0 {
				return fmt.Errorf("%w: server presented no certificates", ErrPinMismatch)
			}

			sum := sha256.Sum256(cs.PeerCertificates[0].Raw)
			if subtle.ConstantTimeCompare(sum[:], expected) != 1 {
				return fmt.Errorf("%w: got %s", ErrPinMismatch, hex.EncodeToString(sum[:]))
			}

			return nil
		},
	}, nil
}

func fileExists(path string) (bool, error) {
	_, err := os.Stat(path)
	if err == nil {
		return true, nil
	}

	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}

	return false, fmt.Errorf("stat %s: %w", path, err)
}

func loadCertWithPin(certPath, keyPath string) (tls.Certificate, string, error) {
	cert, err := tls.LoadX509KeyPair(certPath, keyPath)
	if err != nil {
		return tls.Certificate{}, "", fmt.Errorf("load tls key pair: %w", err)
	}

	if len(cert.Certificate) == 0 {
		return tls.Certificate{}, "", errors.New("loaded tls certificate chain is empty")
	}

	if cert.Leaf == nil {
		leaf, err := x509.ParseCertificate(cert.Certificate[0])
		if err != nil {
			return tls.Certificate{}, "", fmt.Errorf("parse leaf certificate: %w", err)
		}

		cert.Leaf = leaf
	}

	return cert, Fingerprint(cert.Certificate[0]), nil
}

func generateSelfSigned(certPath, keyPath string) error {
	if err := os.MkdirAll(filepath.Dir(certPath), 0o700); err != nil {
		return fmt.Errorf("create cert directory: %w", err)
	}

	if err := os.MkdirAll(filepath.Dir(keyPath), 0o700); err != nil {
		return fmt.Errorf("create key directory: %w", err)
	}

	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return fmt.Errorf("generate ecdsa key: %w", err)
	}

	serialLimit := new(big.Int).Lsh(big.NewInt(1), 128)

	serial, err := rand.Int(rand.Reader, serialLimit)
	if err != nil {
		return fmt.Errorf("generate serial number: %w", err)
	}

	now := time.Now().UTC()
	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject: pkix.Name{
			CommonName: "penguin-bot",
		},
		NotBefore:             now.Add(-5 * time.Minute),
		NotAfter:              now.AddDate(10, 0, 0),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
	}

	derBytes, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	if err != nil {
		return fmt.Errorf("create certificate: %w", err)
	}

	keyBytes, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		return fmt.Errorf("marshal private key: %w", err)
	}

	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: derBytes})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyBytes})

	if err := os.WriteFile(keyPath, keyPEM, 0o600); err != nil {
		return fmt.Errorf("write private key: %w", err)
	}

	if err := os.WriteFile(certPath, certPEM, 0o600); err != nil {
		return fmt.Errorf("write certificate: %w", err)
	}

	return nil
}
