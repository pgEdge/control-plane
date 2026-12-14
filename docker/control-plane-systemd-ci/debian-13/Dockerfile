# Debian 13 host image for the systemd E2E fixture for ci: installs systemd, the pgEdge
# prerequisites, and the locally built Control Plane package.
FROM debian:trixie

ENV container=docker
ENV DEBIAN_FRONTEND=noninteractive

# Run systemd as PID 1, with only the units a container needs. curl is used
# by the healthcheck and to fetch the pgEdge repo package.
RUN apt-get update && \
    apt-get install -y --no-install-recommends \
      systemd systemd-sysv sudo curl ca-certificates gnupg2 lsb-release && \
    rm -f /lib/systemd/system/multi-user.target.wants/* \
          /etc/systemd/system/*.wants/* \
          /lib/systemd/system/local-fs.target.wants/* \
          /lib/systemd/system/sockets.target.wants/*udev* \
          /lib/systemd/system/sockets.target.wants/*initctl* \
          /lib/systemd/system/basic.target.wants/* && \
    rm -rf /var/lib/apt/lists/*

# The Postgres and Spock major versions to install. Set these through
# SYSTEMD_PG_MAJOR and SYSTEMD_SPOCK_MAJOR in the Makefile.
ARG PG_MAJOR=18
ARG SPOCK_MAJOR=5

# pgEdge prerequisites from the release repo, so CI tests certified builds.
# The RAG server package enables its own unit, which would listen on port
# 8080 at boot. The Control Plane runs its own RAG units, so disable it.
RUN --mount=type=secret,id=repo_client_crt \
    --mount=type=secret,id=repo_client_key \
    <<EOF
#!/usr/bin/env bash

set -o errexit
set -o pipefail
set -o nounset

curl -fsSL --retry 5 https://downloads.pgedge.com/repodeb/pgedge-release_latest_all.deb \
    -o /tmp/pgedge-release.deb
dpkg -i /tmp/pgedge-release.deb
rm /tmp/pgedge-release.deb

# The pgEdge repositories authenticate clients with mutual TLS. BuildKit mounts
# the secrets for this RUN alone and never writes them to a layer; the copies
# pgedge-subscription-manager installs are removed, so the image carries no
# credentials.
trap 'rm -f /etc/pgedge/client.crt /etc/pgedge/client.key' EXIT

pgedge-subscription-manager install /run/secrets/repo_client_crt /run/secrets/repo_client_key --force

apt-get update -o Acquire::Retries=5
apt-get install -y -o Acquire::Retries=5 \
    "pgedge-postgresql-${PG_MAJOR}" \
    "pgedge-postgresql-${PG_MAJOR}-spock${SPOCK_MAJOR}0" \
    pgedge-pgbackrest \
    pgedge-patroni \
    pgedge-postgrest \
    pgedge-postgres-mcp \
    pgedge-rag-server2
rm -f /etc/systemd/system/multi-user.target.wants/pgedge-rag-server2.service
rm -rf /var/lib/apt/lists/*

EOF

# Locally built CP package copying and installing
COPY pgedge-control-plane.deb /tmp/pgedge-control-plane.deb
RUN dpkg -i /tmp/pgedge-control-plane.deb && \
    rm /tmp/pgedge-control-plane.deb && \
    systemctl enable pgedge-control-plane

# systemd related setting for stopping container
STOPSIGNAL SIGRTMIN+3
CMD ["/lib/systemd/systemd"]
