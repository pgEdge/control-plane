package certificates

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/pgEdge/control-plane/server/internal/storage"
)

// TODO: shorten this once CA rotation is implemented. In practice, leaf
// certificates are capped at the CA's expiry.
var (
	certificateDuration = time.Until(time.Now().AddDate(20, 0, 0))
)

// ErrNoRotationInProgress is returned when a rotation step runs before the
// rotation has begun.
var ErrNoRotationInProgress = errors.New("no CA rotation is in progress")

// ErrRotationInProgress is returned by operations that can't run during a CA
// rotation.
var ErrRotationInProgress = errors.New("a CA rotation is in progress")

type Service struct {
	store *Store

	mu sync.RWMutex
	ca *RootCA
	// next and stage are only set while a CA rotation is in progress.
	next  *RootCA
	stage RotationStage
}

func NewService(store *Store) *Service {
	return &Service{
		store: store,
	}
}

func (s *Service) Start(ctx context.Context) error {
	_, err := s.store.CA.Get().Exec(ctx)
	if errors.Is(err, storage.ErrNotFound) {
		if err := s.createCA(ctx); err != nil {
			return err
		}
	} else if err != nil {
		return fmt.Errorf("failed to fetch CA: %w", err)
	}

	return s.Reload(ctx)
}

func (s *Service) createCA(ctx context.Context) error {
	ca, err := CreateRootCA()
	if err != nil {
		return fmt.Errorf("failed to create CA: %w", err)
	}
	stored, err := RootCAToStored(ca)
	if err != nil {
		return fmt.Errorf("failed to marshal CA: %w", err)
	}
	if err := s.store.CA.Create(stored).Exec(ctx); err != nil {
		return fmt.Errorf("failed to store CA: %w", err)
	}
	return nil
}

// Reload reads the CAs from storage. Every server must reload after each
// change to an in-progress rotation.
func (s *Service) Reload(ctx context.Context) error {
	// The next CA is read first so that a rotation completing between the two
	// reads leaves the new CA in both fields, rather than dropping it.
	var next *RootCA
	var stage RotationStage
	storedNext, err := s.store.CA.GetNext().Exec(ctx)
	switch {
	case errors.Is(err, storage.ErrNotFound):
	case err != nil:
		return fmt.Errorf("failed to fetch next CA: %w", err)
	default:
		next, err = StoredToRootCA(storedNext)
		if err != nil {
			return fmt.Errorf("failed to unmarshal next CA: %w", err)
		}
		stage = storedNext.RotationStage
	}

	stored, err := s.store.CA.Get().Exec(ctx)
	if err != nil {
		return fmt.Errorf("failed to fetch CA: %w", err)
	}
	ca, err := StoredToRootCA(stored)
	if err != nil {
		return fmt.Errorf("failed to unmarshal stored CA: %w", err)
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	s.ca = ca
	s.next = next
	s.stage = stage

	return nil
}

func (s *Service) signingCA() *RootCA {
	s.mu.RLock()
	defer s.mu.RUnlock()

	if s.next != nil && s.stage == RotationStageReissue {
		return s.next
	}
	return s.ca
}

func (s *Service) trustedCAs() []*RootCA {
	s.mu.RLock()
	defer s.mu.RUnlock()

	if s.next != nil && !s.next.Cert.Equal(s.ca.Cert) {
		return []*RootCA{s.ca, s.next}
	}
	return []*RootCA{s.ca}
}

// CACert returns a PEM bundle of every trusted CA. It contains two CAs while a
// rotation is in progress.
func (s *Service) CACert() []byte {
	var bundle []byte
	for _, ca := range s.trustedCAs() {
		bundle = append(bundle, pem.EncodeToMemory(&pem.Block{
			Type:  "CERTIFICATE",
			Bytes: ca.Cert.Raw,
		})...)
	}
	return bundle
}

// CertificatesOutdated reports whether certificate files need to be rewritten
// because the CA bundle has changed or a certificate wasn't issued by the
// signing CA.
func (s *Service) CertificatesOutdated(caCert []byte, certPEMs ...[]byte) bool {
	if !bytes.Equal(caCert, s.CACert()) {
		return true
	}
	signing := s.signingCA()
	for _, certPEM := range certPEMs {
		cert, err := parseCertPEM(certPEM)
		if err != nil || cert.CheckSignatureFrom(signing.Cert) != nil {
			return true
		}
	}
	return false
}

// CARotationStatus reloads the CA and reports whether it needs rotating.
func (s *Service) CARotationStatus(ctx context.Context, now time.Time) (RotationStatus, error) {
	if err := s.Reload(ctx); err != nil {
		return RotationStatus{}, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()

	return RotationStatus{
		NeedsRotation: NeedsRotation(s.ca.Cert, now),
		NotBefore:     s.ca.Cert.NotBefore,
		NotAfter:      s.ca.Cert.NotAfter,
	}, nil
}

// BeginRotation creates the next CA, which is trusted alongside the current
// CA until CompleteRotation. It does nothing if a rotation is in progress.
func (s *Service) BeginRotation(ctx context.Context) error {
	_, err := s.store.CA.GetNext().Exec(ctx)
	if err == nil {
		return nil
	} else if !errors.Is(err, storage.ErrNotFound) {
		return fmt.Errorf("failed to fetch next CA: %w", err)
	}

	ca, err := CreateRootCA()
	if err != nil {
		return fmt.Errorf("failed to create next CA: %w", err)
	}
	stored, err := RootCAToStored(ca)
	if err != nil {
		return fmt.Errorf("failed to marshal next CA: %w", err)
	}
	stored.RotationStage = RotationStageTrust

	err = s.store.CA.CreateNext(stored).Exec(ctx)
	if err != nil && !errors.Is(err, storage.ErrAlreadyExists) {
		return fmt.Errorf("failed to store next CA: %w", err)
	}
	return nil
}

// RotationInProgress reloads the CAs from storage and reports whether a CA
// rotation has begun and not yet completed. Because it reloads, credentials
// issued after it reports false trust only the current CA, even if this server
// hasn't yet refreshed its certificates after the rotation completed.
func (s *Service) RotationInProgress(ctx context.Context) (bool, error) {
	if err := s.Reload(ctx); err != nil {
		return false, err
	}

	s.mu.RLock()
	defer s.mu.RUnlock()

	return s.next != nil, nil
}

// BeginReissue makes the next CA sign new certificates. Every server must
// trust the next CA before this is called.
func (s *Service) BeginReissue(ctx context.Context) error {
	next, err := s.store.CA.GetNext().Exec(ctx)
	if errors.Is(err, storage.ErrNotFound) {
		return ErrNoRotationInProgress
	} else if err != nil {
		return fmt.Errorf("failed to fetch next CA: %w", err)
	}
	if next.RotationStage == RotationStageReissue {
		return nil
	}

	next.RotationStage = RotationStageReissue
	if err := s.store.CA.UpdateNext(next).Exec(ctx); err != nil {
		return fmt.Errorf("failed to update next CA: %w", err)
	}
	return nil
}

// CompleteRotation replaces the current CA with the next CA, which also
// replaces the join token. Every certificate must have been reissued by the
// next CA before this is called. It does nothing if no rotation is in
// progress.
func (s *Service) CompleteRotation(ctx context.Context) error {
	next, err := s.store.CA.GetNext().Exec(ctx)
	if errors.Is(err, storage.ErrNotFound) {
		return nil
	} else if err != nil {
		return fmt.Errorf("failed to fetch next CA: %w", err)
	}
	if next.RotationStage != RotationStageReissue {
		return fmt.Errorf("cannot complete a CA rotation in the %q stage", next.RotationStage)
	}
	current, err := s.store.CA.Get().Exec(ctx)
	if err != nil {
		return fmt.Errorf("failed to fetch CA: %w", err)
	}

	current.KeyPEM = next.KeyPEM
	current.CertPEM = next.CertPEM
	current.JoinToken = next.JoinToken

	err = s.store.Txn(
		s.store.CA.Update(current),
		s.store.CA.DeleteNext(next),
	).Commit(ctx)
	if err != nil {
		return fmt.Errorf("failed to replace CA: %w", err)
	}
	return nil
}

func postgresUserID(instanceID, username string) string {
	return fmt.Sprintf("instance:%s:postgres-user:%s", instanceID, username)
}

func (s *Service) PostgresUser(ctx context.Context, instanceID, username string) (*Principal, error) {
	id := postgresUserID(instanceID, username)

	return s.getPrincipal(ctx, id, userCertTemplate(username))
}

func (s *Service) PostgresUserTLS(ctx context.Context, instanceID, hostname, username string) (*tls.Config, error) {
	id := postgresUserID(instanceID, username)

	principal, err := s.getPrincipal(ctx, id, userCertTemplate(username))
	if err != nil {
		return nil, err
	}
	clientCert, err := tls.X509KeyPair(principal.CertPEM, principal.KeyPEM)
	if err != nil {
		return nil, fmt.Errorf("failed to read client cert: %w", err)
	}
	certPool := x509.NewCertPool()
	if ok := certPool.AppendCertsFromPEM(s.CACert()); !ok {
		return nil, errors.New("failed to use CA cert")
	}

	return &tls.Config{
		RootCAs:      certPool,
		Certificates: []tls.Certificate{clientCert},
		ServerName:   hostname,
		MinVersion:   tls.VersionTLS13,
	}, nil
}

func (s *Service) RemovePostgresUser(ctx context.Context, instanceID, username string) error {
	id := postgresUserID(instanceID, username)

	return s.removePrincipal(ctx, id)
}

func instanceEtcdUserID(instanceID string) string {
	return fmt.Sprintf("instance:%s:etcd-user", instanceID)
}

func (s *Service) InstanceEtcdUser(ctx context.Context, instanceID string) (*Principal, error) {
	id := instanceEtcdUserID(instanceID)

	return s.getPrincipal(ctx, id, &x509.CertificateRequest{})
}

func (s *Service) RemoveInstanceEtcdUser(ctx context.Context, instanceID string) error {
	id := instanceEtcdUserID(instanceID)

	return s.removePrincipal(ctx, id)
}

func hostEtcdUserID(hostID string) string {
	return fmt.Sprintf("host:%s:etcd-user", hostID)
}

func (s *Service) HostEtcdUser(ctx context.Context, hostID string) (*Principal, error) {
	id := hostEtcdUserID(hostID)

	return s.getPrincipal(ctx, id, &x509.CertificateRequest{})
}

func (s *Service) RemoveHostEtcdUser(ctx context.Context, hostID string) error {
	id := hostEtcdUserID(hostID)

	return s.removePrincipal(ctx, id)
}

func postgresServerID(instanceID string) string {
	return fmt.Sprintf("instance:%s:postgres-server", instanceID)
}

func (s *Service) PostgresServer(ctx context.Context, instanceID string, addresses []string) (*Principal, error) {
	id := postgresServerID(instanceID)

	return s.getPrincipal(ctx, id, serverCertTemplate(instanceID, addresses))
}

func (s *Service) RemovePostgresServer(ctx context.Context, instanceID string) error {
	id := postgresServerID(instanceID)

	return s.removePrincipal(ctx, id)
}

func etcdServerID(hostID string) string {
	return fmt.Sprintf("host:%s:etcd-server", hostID)
}

func (s *Service) EtcdServer(ctx context.Context, hostID string, addresses []string) (*Principal, error) {
	id := etcdServerID(hostID)

	return s.getPrincipal(ctx, id, serverCertTemplate(hostID, addresses))
}

func (s *Service) RemoveEtcdServer(ctx context.Context, hostID string) error {
	id := etcdServerID(hostID)

	return s.removePrincipal(ctx, id)
}

func (s *Service) JoinToken() string {
	s.mu.RLock()
	defer s.mu.RUnlock()

	return s.ca.JoinToken
}

func (s *Service) getPrincipal(ctx context.Context, id string, template *x509.CertificateRequest) (*Principal, error) {
	signing := s.signingCA()

	stored, err := s.store.Principal.GetByKey(id).Exec(ctx)
	if err == nil {
		principal, err := StoredToPrincipal(stored)
		if err != nil {
			return nil, err
		}
		cert, err := parseCertPEM(principal.CertPEM)
		if err != nil {
			return nil, fmt.Errorf("failed to parse stored cert: %w", err)
		}
		// Recreate the cert if it no longer matches our template, or if it was
		// issued by a CA that's being rotated out.
		if certMatchesTemplate(cert, template) && cert.CheckSignatureFrom(signing.Cert) == nil {
			return principal, nil
		}
	} else if !errors.Is(err, storage.ErrNotFound) {
		return nil, fmt.Errorf("failed to fetch principal: %w", err)
	}
	// principal does not exist, create a new one
	key, err := generateKey()
	if err != nil {
		return nil, fmt.Errorf("failed to generate key pair for new principal: %w", err)
	}
	csr, err := x509.CreateCertificateRequest(rand.Reader, template, key)
	if err != nil {
		return nil, fmt.Errorf("failed to create CSR for new principal: %w", err)
	}
	csrPEM := pem.EncodeToMemory(&pem.Block{
		Type:  "CERTIFICATE REQUEST",
		Bytes: csr,
	})
	certPEM, err := signing.CreateSignedCertFromCSR(csrPEM, certificateDuration)
	if err != nil {
		return nil, fmt.Errorf("failed to sign certificate for new principal: %w", err)
	}
	keyBytes, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal key: %w", err)
	}
	keyPEM := pem.EncodeToMemory(&pem.Block{
		Type:  "PRIVATE KEY",
		Bytes: keyBytes,
	})
	principal := &Principal{
		ID:      id,
		KeyPEM:  keyPEM,
		CertPEM: certPEM,
	}
	if err := s.store.Principal.Put(PrincipalToStored(principal)).Exec(ctx); err != nil {
		return nil, fmt.Errorf("failed to store new principal: %w", err)
	}
	return principal, nil
}

func (s *Service) removePrincipal(ctx context.Context, id string) error {
	if _, err := s.store.Principal.DeleteByKey(id).Exec(ctx); err != nil {
		return fmt.Errorf("failed to delete principal: %w", err)
	}
	return nil
}

// Verify checks that the certificate was issued by a trusted CA.
func (s *Service) Verify(certPEM []byte) error {
	var errs []error
	for _, ca := range s.trustedCAs() {
		err := ca.Verify(certPEM)
		if err == nil {
			return nil
		}
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}
