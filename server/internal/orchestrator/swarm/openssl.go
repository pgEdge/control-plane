package swarm

import (
	"context"
	"fmt"
	"strings"

	"github.com/pgEdge/control-plane/server/internal/ds"
)

// openSSLVersionCommand prints the version of the OpenSSL library that the
// image's postgres binary loads. Our images are built on Rocky Linux, so rpm
// reports the version of the package that installed the library.
const openSSLVersionCommand = `ldd "$(command -v postgres)" | awk '/libssl/ {print $3}' | xargs rpm -qf --queryformat '%{VERSION}'`

// imageOpenSSLVersion returns the version of the OpenSSL library that the
// given image's Postgres uses, or nil if it can't be detected. It runs the
// image once to detect it, and caches the result by image.
func (o *Orchestrator) imageOpenSSLVersion(ctx context.Context, image string) *ds.Version {
	o.openSSLMu.Lock()
	version, ok := o.openSSLVersions[image]
	o.openSSLMu.Unlock()
	if ok {
		return version.Clone()
	}

	detect := o.detectImageOpenSSL
	if detect == nil {
		if o.docker == nil {
			return nil
		}
		detect = func(ctx context.Context, image string) (string, error) {
			return o.runValidationContainer(ctx, image, []string{"sh", "-c", openSSLVersionCommand}, nil, nil, nil)
		}
	}
	// The lock isn't held while detecting, since it can pull the image, so
	// that other images are still served from the cache. Two calls that
	// detect the same image at once store the same result.
	out, err := detect(ctx, image)
	if err == nil {
		version, err = parseImageOpenSSLVersion(out)
	}
	if err != nil {
		// Failures aren't cached, so that a transient failure is retried.
		o.logger.Warn().
			Err(err).
			Str("image", image).
			Msg("failed to detect the openssl version of the postgres image, so hybrid post-quantum key exchange won't be offered")
		return nil
	}

	o.openSSLMu.Lock()
	if o.openSSLVersions == nil {
		o.openSSLVersions = map[string]*ds.Version{}
	}
	o.openSSLVersions[image] = version
	o.openSSLMu.Unlock()
	return version.Clone()
}

// parseImageOpenSSLVersion parses the output of openSSLVersionCommand, e.g.
// "3.5.1".
func parseImageOpenSSLVersion(output string) (*ds.Version, error) {
	version, err := ds.ParseVersion(strings.TrimSpace(output))
	if err != nil {
		return nil, fmt.Errorf("unexpected openssl version output %q: %w", output, err)
	}
	return version, nil
}
