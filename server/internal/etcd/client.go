package etcd

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/pgEdge/control-plane/server/internal/config"
	"github.com/rs/zerolog"
	clientv3 "go.etcd.io/etcd/client/v3"
)

func clientConfig(cfg config.Config, logger zerolog.Logger, endpoints ...string) (clientv3.Config, error) {
	zap, err := newZapLogger(logger, cfg.EtcdClient.LogLevel, "etcd_client")
	if err != nil {
		return clientv3.Config{}, fmt.Errorf("failed to initialize etcd client logger: %w", err)
	}

	tlsCfg, err := clientTLSConfig(cfg.DataDir)
	if err != nil {
		return clientv3.Config{}, err
	}

	return clientv3.Config{
		Logger:             zap,
		Endpoints:          endpoints,
		TLS:                tlsCfg,
		Username:           cfg.EtcdUsername,
		Password:           cfg.EtcdPassword,
		DialTimeout:        5 * time.Second,
		MaxCallSendMsgSize: 10 * 1024 * 1024, // 10MB
		MaxCallRecvMsgSize: 10 * 1024 * 1024, // 10MB
	}, nil
}

func clientTLSConfig(dataDir string) (*tls.Config, error) {
	certPath := filepath.Join(dataDir, "certificates", "etcd-user.crt")
	keyPath := filepath.Join(dataDir, "certificates", "etcd-user.key")
	if _, err := tls.LoadX509KeyPair(certPath, keyPath); err != nil {
		return nil, fmt.Errorf("failed to read client cert: %w", err)
	}
	rootCA, err := os.ReadFile(filepath.Join(dataDir, "certificates", "ca.crt"))
	if err != nil {
		return nil, fmt.Errorf("failed to read CA cert: %w", err)
	}
	certPool := x509.NewCertPool()
	if ok := certPool.AppendCertsFromPEM(rootCA); !ok {
		return nil, errors.New("failed to use CA cert")
	}

	return &tls.Config{
		RootCAs: certPool,
		// The client cert is read on each handshake so that new connections
		// use a cert that's been reissued during a CA rotation. The CA pool is
		// only read at startup, so the server restarts to pick up a new one.
		GetClientCertificate: func(*tls.CertificateRequestInfo) (*tls.Certificate, error) {
			cert, err := tls.LoadX509KeyPair(certPath, keyPath)
			if err != nil {
				return nil, fmt.Errorf("failed to read client cert: %w", err)
			}
			return &cert, nil
		},
		MinVersion: tls.VersionTLS13,
	}, nil
}
