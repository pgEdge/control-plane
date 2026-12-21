package etcd

import (
	"context"

	clientv3 "go.etcd.io/etcd/client/v3"

	"github.com/pgEdge/control-plane/server/internal/config"
	"github.com/pgEdge/control-plane/server/internal/healthcheck"
)

type ClusterMember struct {
	Name       string
	PeerURLs   []string
	ClientURLs []string
}

type JoinOptions struct {
	Leader      *ClusterMember
	Credentials *HostCredentials
}

type HostCredentialOptions struct {
	HostID              string
	Addresses           []string
	EmbeddedEtcdEnabled bool
}

type HostCredentials struct {
	Username   string
	Password   string
	CaCert     []byte
	ClientCert []byte
	ClientKey  []byte
	ServerCert []byte
	ServerKey  []byte
}

type Etcd interface {
	healthcheck.HealthCheckable

	IsInitialized() (bool, error)
	Start(ctx context.Context) error
	Join(ctx context.Context, options JoinOptions) error
	Initialized() <-chan struct{}
	Error() <-chan error
	GetClient() (*clientv3.Client, error)
	Leader(ctx context.Context) (*ClusterMember, error)
	AddHost(ctx context.Context, opts HostCredentialOptions) (*HostCredentials, error)
	RemoveHost(ctx context.Context, hostID string) error
	// JoinToken reloads the CAs and returns the current join token.
	JoinToken(ctx context.Context) (string, error)
	// VerifyJoinToken reloads the CAs and checks the given token against the
	// current join token.
	VerifyJoinToken(ctx context.Context, in string) error
	ChangeMode(ctx context.Context, mode config.EtcdMode) (Etcd, error)
	// WriteHostCertificates reloads the CAs, rewrites this host's etcd
	// certificates, and reports whether the server must restart to load the
	// CA bundle.
	WriteHostCertificates(ctx context.Context) (bool, error)
}
