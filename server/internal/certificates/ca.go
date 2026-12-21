package certificates

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"time"

	"github.com/google/uuid"
)

// CAValidity is kept short because the CA is rotated at half its lifetime.
const CAValidity = 3 * 365 * 24 * time.Hour

// P-384 per CNSA 2.0. Go picks the signature hash from the CA's curve, so this
// also makes the CA sign with ECDSA-SHA384.
func generateKey() (*ecdsa.PrivateKey, error) {
	return ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
}

// NeedsRotation reports whether a CA should be rotated: its key isn't P-384,
// or less than half of its lifetime remains.
func NeedsRotation(ca *x509.Certificate, now time.Time) bool {
	key, ok := ca.PublicKey.(*ecdsa.PublicKey)
	if !ok || key.Curve != elliptic.P384() {
		return true
	}
	halfLife := ca.NotAfter.Sub(ca.NotBefore) / 2
	return now.After(ca.NotBefore.Add(halfLife))
}

// RotationStatus reports whether a CA needs rotating, and when it's valid.
type RotationStatus struct {
	NeedsRotation bool
	NotBefore     time.Time
	NotAfter      time.Time
}

// Urgent reports whether less than a quarter of the CA's lifetime remains. A
// CA first needs rotating with half its lifetime left, so by this point
// rotations have been failing or skipped for a long time.
func (s RotationStatus) Urgent(now time.Time) bool {
	quarter := s.NotAfter.Sub(s.NotBefore) / 4
	return now.After(s.NotAfter.Add(-quarter))
}

type RootCA struct {
	Cert      *x509.Certificate
	Key       crypto.Signer
	JoinToken string
}

func CreateRootCA() (*RootCA, error) {
	// Random 128-bit serial number
	sn, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return nil, fmt.Errorf("failed to generate serial number: %w", err)
	}

	now := time.Now()
	template := &x509.Certificate{
		SerialNumber: sn,
		Subject: pkix.Name{
			CommonName:   uuid.NewString(),
			Organization: []string{"pgEdge, Inc."},
		},
		NotAfter:              now.Add(CAValidity),
		NotBefore:             now,
		IsCA:                  true,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth, x509.ExtKeyUsageServerAuth},
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		BasicConstraintsValid: true,
	}

	key, err := generateKey()
	if err != nil {
		return nil, fmt.Errorf("failed to generate key pair: %w", err)
	}

	certDER, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		return nil, fmt.Errorf("failed to generate root CA: %w", err)
	}

	cert, err := x509.ParseCertificate(certDER)
	if err != nil {
		return nil, err
	}

	token, err := newJoinToken(cert.Raw)
	if err != nil {
		return nil, err
	}

	return &RootCA{Cert: cert, Key: key, JoinToken: token}, nil
}

func (ca *RootCA) CreateSignedCertFromCSR(csrPEM []byte, validFor time.Duration) ([]byte, error) {
	csrBlock, _ := pem.Decode(csrPEM)
	if csrBlock == nil || csrBlock.Type != "CERTIFICATE REQUEST" {
		return nil, errors.New("failed to decode CSR PEM")
	}

	csr, err := x509.ParseCertificateRequest(csrBlock.Bytes)
	if err != nil {
		return nil, err
	}

	if err := csr.CheckSignature(); err != nil {
		return nil, errors.New("CSR signature verification failed")
	}

	serialNumber, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return nil, err
	}

	// Certificates can't be verified after the CA expires.
	now := time.Now()
	notAfter := now.Add(validFor)
	if notAfter.After(ca.Cert.NotAfter) {
		notAfter = ca.Cert.NotAfter
	}

	template := x509.Certificate{
		SerialNumber: serialNumber,
		Subject:      csr.Subject,
		NotBefore:    now,
		NotAfter:     notAfter,
		KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth},
		IPAddresses:  csr.IPAddresses,
		DNSNames:     csr.DNSNames,
	}

	certDER, err := x509.CreateCertificate(rand.Reader, &template, ca.Cert, csr.PublicKey, ca.Key)
	if err != nil {
		return nil, err
	}

	certPEM := pem.EncodeToMemory(&pem.Block{
		Type:  "CERTIFICATE",
		Bytes: certDER,
	})

	return certPEM, nil
}

func (ca *RootCA) Verify(certPEM []byte) error {
	certBlock, _ := pem.Decode(certPEM)
	if certBlock == nil || certBlock.Type != "CERTIFICATE" {
		return errors.New("failed to decode certificate PEM")
	}

	cert, err := x509.ParseCertificate(certBlock.Bytes)
	if err != nil {
		return fmt.Errorf("failed to parse certificate: %w", err)
	}

	pool := x509.NewCertPool()
	pool.AddCert(ca.Cert)

	_, err = cert.Verify(x509.VerifyOptions{
		Roots: pool,
	})
	if err != nil {
		return fmt.Errorf("failed to verify certificate: %w", err)
	}

	return nil
}

func newJoinToken(cert []byte) (string, error) {
	hash := sha256.Sum256(cert)
	secret := make([]byte, 16)
	_, err := rand.Read(secret)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("PGEDGE-%x-%x", hash, secret), nil
}
