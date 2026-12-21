package certificates

import (
	"crypto"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"fmt"

	clientv3 "go.etcd.io/etcd/client/v3"

	"github.com/pgEdge/control-plane/server/internal/storage"
)

// RotationStage is the stage of an in-progress CA rotation. It's only set on
// the next CA.
type RotationStage string

const (
	// RotationStageTrust means that the next CA is trusted alongside the
	// current CA, but the current CA still signs new certificates.
	RotationStageTrust RotationStage = "trust"
	// RotationStageReissue means that the next CA signs new certificates and
	// both CAs are still trusted.
	RotationStageReissue RotationStage = "reissue"
)

type StoredCA struct {
	storage.StoredValue
	KeyPEM        string        `json:"key_pem"`
	CertPEM       string        `json:"cert_pem"`
	JoinToken     string        `json:"join_token"`
	RotationStage RotationStage `json:"rotation_stage,omitempty"`
}

type CAStore struct {
	client *clientv3.Client
	root   string
}

func NewCAStore(client *clientv3.Client, root string) *CAStore {
	return &CAStore{
		client: client,
		root:   root,
	}
}

func (s *CAStore) Key() string {
	return storage.Key("/", s.root, "root_ca")
}

func (s *CAStore) Get() storage.GetOp[*StoredCA] {
	key := s.Key()
	return storage.NewGetOp[*StoredCA](s.client, key)
}

func (s *CAStore) Create(item *StoredCA) storage.PutOp[*StoredCA] {
	key := s.Key()
	return storage.NewCreateOp(s.client, key, item)
}

func (s *CAStore) Update(item *StoredCA) storage.PutOp[*StoredCA] {
	key := s.Key()
	return storage.NewUpdateOp(s.client, key, item)
}

// NextKey is where the next CA is stored while a rotation is in progress.
func (s *CAStore) NextKey() string {
	return storage.Key("/", s.root, "root_ca_next")
}

func (s *CAStore) GetNext() storage.GetOp[*StoredCA] {
	return storage.NewGetOp[*StoredCA](s.client, s.NextKey())
}

func (s *CAStore) CreateNext(item *StoredCA) storage.PutOp[*StoredCA] {
	return storage.NewCreateOp(s.client, s.NextKey(), item)
}

func (s *CAStore) UpdateNext(item *StoredCA) storage.PutOp[*StoredCA] {
	return storage.NewUpdateOp(s.client, s.NextKey(), item)
}

func (s *CAStore) DeleteNext(item *StoredCA) storage.DeleteValueOp[*StoredCA] {
	return storage.NewDeleteValueOp(s.client, s.NextKey(), item)
}

func RootCAToStored(ca *RootCA) (*StoredCA, error) {
	keyBytes, err := x509.MarshalPKCS8PrivateKey(ca.Key)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal key: %w", err)
	}
	keyPEM := pem.EncodeToMemory(&pem.Block{
		Type:  "PRIVATE KEY",
		Bytes: keyBytes,
	})
	certPEM := pem.EncodeToMemory(&pem.Block{
		Type:  "CERTIFICATE",
		Bytes: ca.Cert.Raw,
	})

	return &StoredCA{
		KeyPEM:    base64.StdEncoding.EncodeToString(keyPEM),
		CertPEM:   base64.StdEncoding.EncodeToString(certPEM),
		JoinToken: ca.JoinToken,
	}, nil
}

func StoredToRootCA(ca *StoredCA) (*RootCA, error) {
	keyBytes, err := base64.StdEncoding.DecodeString(ca.KeyPEM)
	if err != nil {
		return nil, fmt.Errorf("failed to decode key PEM: %w", err)
	}
	keyPEM, _ := pem.Decode(keyBytes)
	certBytes, err := base64.StdEncoding.DecodeString(ca.CertPEM)
	if err != nil {
		return nil, fmt.Errorf("failed to decode cert PEM: %w", err)
	}
	certPEM, _ := pem.Decode(certBytes)
	key, err := x509.ParsePKCS8PrivateKey(keyPEM.Bytes)
	if err != nil {
		return nil, fmt.Errorf("failed to parse key: %w", err)
	}
	cert, err := x509.ParseCertificate(certPEM.Bytes)
	if err != nil {
		return nil, fmt.Errorf("failed to parse cert: %w", err)
	}

	return &RootCA{
		Cert:      cert,
		Key:       key.(crypto.Signer),
		JoinToken: ca.JoinToken,
	}, nil
}
