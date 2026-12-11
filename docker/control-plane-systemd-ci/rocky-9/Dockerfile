# Rocky 9 host for the systemd E2E fixture: systemd as PID 1, the pgEdge
# prerequisites, and the locally built Control Plane package.
FROM rockylinux/rockylinux:9

ENV container=docker

RUN dnf install -y systemd systemd-sysv sudo && \
    (cd /lib/systemd/system/sysinit.target.wants/ && \
     for i in *; do [ "$i" = systemd-tmpfiles-setup.service ] || rm -f "$i"; done) && \
    rm -f /lib/systemd/system/multi-user.target.wants/* \
          /etc/systemd/system/*.wants/* \
          /lib/systemd/system/local-fs.target.wants/* \
          /lib/systemd/system/sockets.target.wants/*udev* \
          /lib/systemd/system/sockets.target.wants/*initctl* \
          /lib/systemd/system/basic.target.wants/* && \
    sed -i '1a account    sufficient   pam_rootok.so' /etc/pam.d/sudo && \
    dnf clean all

# The Postgres and Spock major versions to install. Set these through
# SYSTEMD_PG_MAJOR and SYSTEMD_SPOCK_MAJOR in the Makefile.
ARG PG_MAJOR=18
ARG SPOCK_MAJOR=5

# pgEdge prerequisites from the release repo, so CI tests certified builds.
RUN --mount=type=secret,id=repo_client_crt \
    --mount=type=secret,id=repo_client_key \
    <<EOF
#!/usr/bin/env bash

set -o errexit
set -o pipefail
set -o nounset

dnf install -y --setopt=retries=10 epel-release
dnf config-manager --set-enabled crb
dnf install -y https://downloads.pgedge.com/reporpm/pgedge-release-latest.noarch.rpm

# The pgEdge repositories authenticate clients with mutual TLS. BuildKit mounts
# the secrets for this RUN alone and never writes them to a layer; the copies
# pgedge-subscription-manager installs are removed, so the image carries no
# credentials.
trap 'rm -f /etc/pki/pgedge/client.crt /etc/pki/pgedge/client.key' EXIT

pgedge-subscription-manager install /run/secrets/repo_client_crt /run/secrets/repo_client_key --force

dnf install -y --setopt=retries=10 \
    "pgedge-postgresql${PG_MAJOR}" \
    "pgedge-spock${SPOCK_MAJOR}0_${PG_MAJOR}" \
    "pgedge-postgresql${PG_MAJOR}-contrib" \
    pgedge-pgbackrest \
    pgedge-patroni \
    pgedge-postgrest \
    pgedge-postgres-mcp \
    pgedge-rag-server2
dnf clean all

EOF

# Locally built CP package, copying and installing
COPY pgedge-control-plane.rpm /tmp/pgedge-control-plane.rpm
RUN rpm -ivh /tmp/pgedge-control-plane.rpm && \
    rm /tmp/pgedge-control-plane.rpm && \
    systemctl enable pgedge-control-plane

STOPSIGNAL SIGRTMIN+3
CMD ["/sbin/init"]
