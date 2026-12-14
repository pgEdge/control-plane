include common.mk

# Overridable vars
CI ?= false
DEBUG ?= 0
LOG_LEVEL ?= info
DEV_IMAGE_REPO ?= ghcr.io/pgedge
DEV_IMAGE_MANIFEST ?= local
CONTROL_PLANE_IMAGE_REPO ?= host.docker.internal:5000/control-plane
TEST_RERUN_FAILS ?= 0
TEST_DISABLE_CACHE ?= 0
E2E_FIXTURE ?=
E2E_PARALLEL ?= 4
E2E_RUN ?=
E2E_SKIP_CLEANUP ?= 0
E2E_DEBUG ?= 0
E2E_DEBUG_DIR ?=
FIXTURE_VARIANT ?= large
FIXTURE_CONTROL_PLANE_IMAGE ?=
FIXTURE_EXTRA_VARS ?=
CLUSTER_TEST_PARALLEL ?=
CLUSTER_TEST_RUN ?=
CLUSTER_TEST_SKIP_IMAGE_BUILD ?= 0
CLUSTER_TEST_SKIP_CLEANUP ?= 0
CLUSTER_TEST_IMAGE_TAG ?=
CLUSTER_TEST_DATA_DIR ?=
DEV_LIMA_OS ?= rocky-9
DEV_LIMA_USE_STAGING_PACKAGES ?= false
DEV_LIMA_SPOCK_MAJOR ?= 50

ifeq ($(DEV_IMAGE_MANIFEST),local)
	dev_manifest_vars=DEV_MANIFEST_PATH=/version-manifest.json \
		DEV_MANIFEST_URL=""
else ifeq ($(DEV_IMAGE_MANIFEST),staging)
	dev_manifest_vars=DEV_MANIFEST_URL=https://downloads.pgedge.com/manifests/staging/control-plane/version-manifest.json \
		DEV_MANIFEST_PATH=""
else ifeq ($(DEV_IMAGE_MANIFEST),release)
	dev_manifest_vars=DEV_MANIFEST_URL=https://downloads.pgedge.com/manifests/release/control-plane/version-manifest.json \
		DEV_MANIFEST_PATH=""
else
$(error Invalid DEV_IMAGE_MANIFEST '$(DEV_IMAGE_MANIFEST)'. Valid options are 'local', 'staging', and 'release')
endif


ci_enabled=$(filter true,$(CI))
docker_swarm_state=$(shell docker info --format '{{.Swarm.LocalNodeState}}')
buildx_builder=$(if $(ci_enabled),"control-plane-ci","control-plane")
buildx_config=$(if $(ci_enabled),"./buildkit.ci.toml","./buildkit.toml")
docker_compose_dev=WORKSPACE_DIR=$(shell pwd) \
		DEBUG=$(DEBUG) \
		LOG_LEVEL=$(LOG_LEVEL) \
		DEV_IMAGE_REPO=$(DEV_IMAGE_REPO) \
		$(dev_manifest_vars) \
		docker compose -f ./docker/control-plane-dev/docker-compose.yaml
docker_compose_ci=docker compose -f ./docker/control-plane-ci/docker-compose.yaml
e2e_args=-tags=e2e_test -count=1 -timeout=45m \
	$(if $(E2E_PARALLEL),-parallel $(E2E_PARALLEL)) \
	$(if $(E2E_RUN),-run "$(E2E_RUN)") \
	-args \
	$(if $(E2E_FIXTURE),-fixture $(E2E_FIXTURE)) \
	$(if $(filter 1,$(E2E_SKIP_CLEANUP)),-skip-cleanup) \
	$(if $(filter 1,$(E2E_DEBUG)),-debug) \
	$(if $(E2E_DEBUG_DIR),-debug-dir $(E2E_DEBUG_DIR))

cluster_test_args=-tags=cluster_test -count=1 -timeout=15m \
	$(if $(CLUSTER_TEST_PARALLEL),-parallel $(CLUSTER_TEST_PARALLEL)) \
	$(if $(CLUSTER_TEST_RUN),-run $(CLUSTER_TEST_RUN)) \
	-args \
	$(if $(filter 1,$(CLUSTER_TEST_SKIP_CLEANUP)),-skip-cleanup) \
	$(if $(filter 1,$(CLUSTER_TEST_SKIP_IMAGE_BUILD)),-skip-image-build) \
	$(if $(CLUSTER_TEST_IMAGE_TAG),-image-tag $(CLUSTER_TEST_IMAGE_TAG)) \
	$(if $(CLUSTER_TEST_DATA_DIR),-data-dir $(CLUSTER_TEST_DATA_DIR))

test_disable_cache=$(if $(filter 1,$(TEST_DISABLE_CACHE)),-count=1)
workflows_backend_skip=-skip=Test_EtcdBackendE2E/AutoExpiration/StartsWorkflowAndRemoves

# Automatically adds junit output named after the rule, e.g.
# 'test-e2e-results.xml' in CI environment.
gotestsum=$(gobin)/gotestsum \
	$(if $(ci_enabled),--junitfile $@-results.xml)

golangci-lint=$(gobin)/golangci-lint \
	$(if $(ci_enabled),--output.text.path stdout --output.junit-xml.path $@-results.xml)

.DEFAULT_GOAL := build

############
# e2e-help #
############

.PHONY: e2e-help
e2e-help:
	@echo ""
	@echo "Usage: make <target> [VARIABLE=value ...]"
	@echo ""
	@echo "──────────────────────────────────────────────────────────────────────"
	@echo "E2E fixture targets"
	@echo "──────────────────────────────────────────────────────────────────────"
	@echo ""
	@echo "  Swarm (Docker) fixtures:"
	@echo "    deploy-lima-fixture          Deploy CP to Lima VMs (Docker Swarm)"
	@echo "    deploy-ec2-fixture           Deploy CP to EC2 VMs (Docker Swarm)"
	@echo "    update-{lima,ec2}-fixture    Redeploy CP on existing VMs"
	@echo "    reset-{lima,ec2}-fixture     Teardown + redeploy CP"
	@echo "    stop-{lima,ec2}-fixture      Stop VMs (keep state)"
	@echo "    teardown-{lima,ec2}-fixture  Terminate VMs"
	@echo ""
	@echo "  Systemd fixtures:"
	@echo "    deploy-ec2-systemd-fixture   Deploy CP as systemd service on EC2"
	@echo "    deploy-lima-systemd-fixture  Deploy CP as systemd service on Lima"
	@echo "    update-{ec2,lima}-systemd-fixture"
	@echo "    reset-{ec2,lima}-systemd-fixture"
	@echo "    stop-{ec2,lima}-systemd-fixture"
	@echo "    teardown-{ec2,lima}-systemd-fixture"
	@echo ""
	@echo "  Common fixture variables:"
	@echo "    FIXTURE_VARIANT=small        3-host cluster (default: large = 6 hosts)"
	@echo "    FIXTURE_EXTRA_VARS='k=v ..'  Pass extra Ansible vars (see below)"
	@echo ""
	@echo "  Systemd FIXTURE_EXTRA_VARS:"
	@echo "    instance_os=rocky-9          OS: rocky-9 | debian-12 | debian-13"
	@echo "    pg_version=18                PostgreSQL version (default: 18)"
	@echo "    spock_version=5              Spock major version (default: 5)"
	@echo "    cp_source=staging            CP source: staging | live | local"
	@echo ""
	@echo "  Examples:"
	@echo "    make deploy-ec2-systemd-fixture FIXTURE_VARIANT=small"
	@echo "    make deploy-ec2-systemd-fixture FIXTURE_VARIANT=small FIXTURE_EXTRA_VARS='instance_os=debian-13'"
	@echo "    make deploy-ec2-systemd-fixture FIXTURE_VARIANT=small FIXTURE_EXTRA_VARS='cp_source=local'"
	@echo ""
	@echo "──────────────────────────────────────────────────────────────────────"
	@echo "E2E test targets"
	@echo "──────────────────────────────────────────────────────────────────────"
	@echo ""
	@echo "    make test-e2e E2E_FIXTURE=ec2-systemd"
	@echo "    make test-e2e E2E_FIXTURE=ec2-systemd E2E_RUN=TestCreateSingleNodeDB"
	@echo "    make test-e2e E2E_FIXTURE=ec2-systemd E2E_DEBUG=1"
	@echo ""
	@echo "  E2E variables:"
	@echo "    E2E_FIXTURE      Fixture name (lima, ec2, ec2-systemd, lima-systemd,"
	@echo "                     docker-systemd-rocky-9, docker-systemd-debian-13,"
	@echo "                     docker-systemd-rocky-9-community,"
	@echo "                     docker-systemd-debian-13-community)"
	@echo "    E2E_RUN          Test name regex filter"
	@echo "    E2E_PARALLEL     Parallelism (default: 4)"
	@echo "    E2E_DEBUG=1      Print debug output for failing tests"
	@echo "    E2E_SKIP_CLEANUP=1  Skip cleanup after tests"
	@echo ""
	@echo "  Note: PostgREST, RAG, MCP, and minor-version-upgrade tests"
	@echo "        auto-skip when E2E_FIXTURE is a systemd fixture."
	@echo ""

###########
# testing #
###########

.PHONY: test
test:
	$(gotestsum) \
		--format-hide-empty-pkg \
		--rerun-fails=$(TEST_RERUN_FAILS) \
		--packages='./...' \
		-- \
		$(test_disable_cache)

.PHONY: test-etcd
test-etcd-lifecycle:
	$(gotestsum) \
		--format-hide-empty-pkg \
		--rerun-fails=$(TEST_RERUN_FAILS) \
		--packages='./server/internal/etcd/...' \
		-- \
		$(test_disable_cache) \
		-tags=etcd_lifecycle_test

# We skip StartsWorkflowAndRemoves because it contains a race condition that's
# much more prevalent now that we're executing workflows more quickly. This test
# uses the "autoexpire" feature to remove workflows that are older than 1
# millisecond. It starts a workflow, waits for the result, and then waits for
# the workflow to be removed. Occasionally, the workflow gets removed while the
# "waiting for result" step is still polling the workflow status.
.PHONY: test-workflows-backend
test-workflows-backend:
	$(gotestsum) \
		--format-hide-empty-pkg \
		--rerun-fails=$(TEST_RERUN_FAILS) \
		--packages='./server/internal/workflows/backend/etcd/...' \
		-- \
		$(test_disable_cache) \
		-tags=workflows_backend_test \
		$(workflows_backend_skip)

.PHONY: test-ci
test-ci:
	$(gotestsum) \
		--format-hide-empty-pkg \
		--junitfile test-results.xml \
		--rerun-fails=$(TEST_RERUN_FAILS) \
		--packages='./...' \
		-- \
		-count=1 \
		-tags=workflows_backend_test,etcd_lifecycle_test \
		$(workflows_backend_skip)

.PHONY: test-e2e
test-e2e:
	$(gotestsum) \
		--format-hide-empty-pkg \
		--format standard-verbose \
		--rerun-fails=$(TEST_RERUN_FAILS) \
		--rerun-fails-max-failures=4 \
		--packages='./e2e/...' \
		-- \
		$(e2e_args)

.PHONY: test-cluster
test-cluster:
	CONTROL_PLANE_VERSION="$(CONTROL_PLANE_VERSION)" \
	$(gotestsum) \
		--format-hide-empty-pkg \
		--format standard-verbose \
		--rerun-fails=$(TEST_RERUN_FAILS) \
		--rerun-fails-max-failures=4 \
		--packages='./clustertest/...' \
		-- \
		$(cluster_test_args)

.PHONY: lint
lint:
	$(golangci-lint) run ./...

# Exclude some dependencies from NOTICE.txt generation
# - github.com/pgEdge/control-plane is our own code
# - github.com/eclipse/paho.golang is licensed under EDL-1.0 explicitly in # NOTICES.txt.tmpl
.PHONY: licenses
licenses:
	GOOS=linux $(go-licenses) check ./...
	GOOS=linux $(go-licenses) report ./... \
	--ignore github.com/pgEdge/control-plane \
	--ignore github.com/eclipse/paho.golang \
	--template=NOTICE.txt.tmpl > NOTICE.txt
	# go-licenses duplicates the package subpath before "LICENSE" for
	# opentelemetry-go's per-submodule tags (e.g. .../blob/metric/v1.44.0/metric/LICENSE),
	# but the LICENSE file only exists once at the repo root, so those links 404.
	# Collapse the duplicated segment; verified via HTTP status that the
	# resulting root-tag URL always resolves. See
	# https://github.com/google/go-licenses/issues for upstream tracking.
	sed -i.bak -E 's#(open-telemetry/opentelemetry-go/blob/[a-zA-Z0-9_./-]*v[0-9]+\.[0-9]+\.[0-9]+)(/[a-zA-Z0-9_./-]+)?/LICENSE#\1/LICENSE#' NOTICE.txt
	rm -f NOTICE.txt.bak

.PHONY: licenses-ci
licenses-ci: licenses
	@sort NOTICE.txt > ./licenses-ci-local.txt
	@git show HEAD:NOTICE.txt | sort > ./licenses-ci-upstream.txt
	@if ! diff -u ./licenses-ci-upstream.txt ./licenses-ci-local.txt > ./licenses-ci.diff; then \
		cat ./licenses-ci.diff; \
		echo "Please commit the updated NOTICE.txt file via 'make licenses'."; \
		echo "The sorted diff is in licenses-ci.diff."; \
		rm ./licenses-ci-local.txt ./licenses-ci-upstream.txt; \
		exit 1; \
	fi
	@rm ./licenses-ci-local.txt ./licenses-ci-upstream.txt ./licenses-ci.diff
	@echo "NOTICE.txt is up to date."

.PHONY: ci
ci: test-ci lint licenses-ci

################
# e2e fixtures #
################

_fixture_extra_vars=$(if $(FIXTURE_CONTROL_PLANE_IMAGE),external_control_plane_image=$(FIXTURE_CONTROL_PLANE_IMAGE) ,)$(FIXTURE_EXTRA_VARS)

# Set to 'goreleaser-build' if no external image is specified
_fixture_goreleaser_build=$(if $(findstring external_control_plane_image,$(_fixture_extra_vars)),,goreleaser-build)

.PHONY: _deploy-%-fixture
_deploy-%-fixture: $(_fixture_goreleaser_build)
	VARIANT=$(FIXTURE_VARIANT) \
	EXTRA_VARS='$(_fixture_extra_vars)' \
	$(MAKE) -C e2e/fixtures \
		deploy-$*-machines \
		setup-$*-hosts \
		deploy-$*-control-plane

.PHONY: deploy-lima-fixture
deploy-lima-fixture: _deploy-lima-fixture

.PHONY: deploy-ec2-fixture
deploy-ec2-fixture: _deploy-ec2-fixture

# ec2-systemd installs CP from the repo — no local build needed
.PHONY: deploy-ec2-systemd-fixture
deploy-ec2-systemd-fixture:
	VARIANT=$(FIXTURE_VARIANT) \
	EXTRA_VARS='$(_fixture_extra_vars)' \
	$(MAKE) -C e2e/fixtures \
		deploy-ec2-systemd-machines \
		setup-ec2-systemd-hosts \
		deploy-ec2-systemd-control-plane

# lima-systemd installs CP from the repo by default; for cp_source=local, run
# goreleaser-test-release first to produce packages in dist/
.PHONY: deploy-lima-systemd-fixture
deploy-lima-systemd-fixture:
	VARIANT=$(FIXTURE_VARIANT) \
	EXTRA_VARS='$(_fixture_extra_vars)' \
	$(MAKE) -C e2e/fixtures \
		deploy-lima-systemd-machines \
		setup-lima-systemd-hosts \
		deploy-lima-systemd-control-plane

.PHONY: _update-%-fixture
_update-%-fixture: $(_fixture_goreleaser_build)
	VARIANT=$(FIXTURE_VARIANT) \
	EXTRA_VARS='$(_fixture_extra_vars)' \
	$(MAKE) -C e2e/fixtures \
		deploy-$*-control-plane

.PHONY: update-lima-fixture
update-lima-fixture: _update-lima-fixture

.PHONY: update-ec2-fixture
update-ec2-fixture: _update-ec2-fixture

.PHONY: update-ec2-systemd-fixture
update-ec2-systemd-fixture:
	VARIANT=$(FIXTURE_VARIANT) \
	EXTRA_VARS='$(_fixture_extra_vars)' \
	$(MAKE) -C e2e/fixtures \
		setup-ec2-systemd-hosts \
		deploy-ec2-systemd-control-plane

.PHONY: update-lima-systemd-fixture
update-lima-systemd-fixture:
	VARIANT=$(FIXTURE_VARIANT) \
	EXTRA_VARS='$(_fixture_extra_vars)' \
	$(MAKE) -C e2e/fixtures \
		setup-lima-systemd-hosts \
		deploy-lima-systemd-control-plane

.PHONY: _reset-%-fixture
_reset-%-fixture: $(_fixture_goreleaser_build)
	VARIANT=$(FIXTURE_VARIANT) \
	EXTRA_VARS='$(_fixture_extra_vars)' \
	$(MAKE) -C e2e/fixtures \
		teardown-$*-control-plane \
		deploy-$*-control-plane

.PHONY: reset-lima-fixture
reset-lima-fixture: _reset-lima-fixture

.PHONY: reset-ec2-fixture
reset-ec2-fixture: _reset-ec2-fixture

.PHONY: reset-ec2-systemd-fixture
reset-ec2-systemd-fixture:
	VARIANT=$(FIXTURE_VARIANT) \
	EXTRA_VARS='$(_fixture_extra_vars)' \
	$(MAKE) -C e2e/fixtures \
		teardown-ec2-systemd-control-plane \
		deploy-ec2-systemd-control-plane

.PHONY: reset-lima-systemd-fixture
reset-lima-systemd-fixture:
	VARIANT=$(FIXTURE_VARIANT) \
	EXTRA_VARS='$(_fixture_extra_vars)' \
	$(MAKE) -C e2e/fixtures \
		teardown-lima-systemd-control-plane \
		deploy-lima-systemd-control-plane

.PHONY: _stop-%-fixture
_stop-%-fixture:
	VARIANT=$(FIXTURE_VARIANT) \
	EXTRA_VARS='$(_fixture_extra_vars)' \
	$(MAKE) -C e2e/fixtures \
		stop-$*-machines

.PHONY: stop-lima-fixture
stop-lima-fixture: _stop-lima-fixture

.PHONY: stop-ec2-fixture
stop-ec2-fixture: _stop-ec2-fixture

.PHONY: stop-ec2-systemd-fixture
stop-ec2-systemd-fixture: _stop-ec2-systemd-fixture

.PHONY: stop-lima-systemd-fixture
stop-lima-systemd-fixture: _stop-lima-systemd-fixture

.PHONY: _teardown-%-fixture
_teardown-%-fixture:
	VARIANT=$(FIXTURE_VARIANT) \
	EXTRA_VARS='$(_fixture_extra_vars)' \
	$(MAKE) -C e2e/fixtures \
		teardown-$*-machines

.PHONY: teardown-lima-fixture
teardown-lima-fixture: _teardown-lima-fixture

.PHONY: teardown-ec2-fixture
teardown-ec2-fixture: _teardown-ec2-fixture

.PHONY: teardown-ec2-systemd-fixture
teardown-ec2-systemd-fixture: _teardown-ec2-systemd-fixture

.PHONY: teardown-lima-systemd-fixture
teardown-lima-systemd-fixture: _teardown-lima-systemd-fixture

###############
# image build #
###############

.PHONY: start-local-registry
start-local-registry:
	docker service create --name registry --publish published=5000,target=5000 registry:2

.PHONY: buildx-init
buildx-init:
	docker buildx create \
		--name=$(buildx_builder) \
		--platform=linux/arm64,linux/amd64 \
		--config=$(buildx_config)

.PHONY: control-plane-images
control-plane-images:
	CONTROL_PLANE_IMAGE_REPO="$(CONTROL_PLANE_IMAGE_REPO)" \
	CONTROL_PLANE_VERSION="$(CONTROL_PLANE_VERSION)" \
	docker buildx bake \
		--builder $(buildx_builder) \
		--push \
		control_plane

.PHONY: goreleaser-build
goreleaser-build:
	GORELEASER_CURRENT_TAG=$(CONTROL_PLANE_VERSION) \
	$(goreleaser) build --snapshot --clean
	tar -C dist/pgedge-control-plane_linux_amd64_v1 -c -z \
		-f dist/pgedge-control-plane_$(CONTROL_PLANE_VERSION:v%=%)_linux_amd64.tar.gz \
		pgedge-control-plane
	tar -C dist/pgedge-control-plane_linux_arm64_v8.0 -c -z \
		-f dist/pgedge-control-plane_$(CONTROL_PLANE_VERSION:v%=%)_linux_arm64.tar.gz \
		pgedge-control-plane

goreleaser-test-release:
	GORELEASER_CURRENT_TAG=$(CONTROL_PLANE_VERSION) \
	$(goreleaser) release --skip=publish --snapshot --clean

###########
# release #
###########

.PHONY: changelog-entry
changelog-entry:
	$(changie) new

.PHONY: release
release:
ifeq ($(VERSION),)
	$(error VERSION must be set to trigger a release. )
endif
ifeq ($(shell uname -s),Darwin)
	sed -i '' 's/$(shell $(changie) latest)/$(VERSION)/g' $(shell find docs -name '*.md')
else
	sed -i 's/$(shell $(changie) latest)/$(VERSION)/g' $(shell find docs -name '*.md')
endif
	$(changie) batch $(VERSION)
	$(changie) merge
	$(changie) latest > api/version.txt
	$(MAKE) -C api generate
	cp CHANGELOG.md docs/changelog.md
	git checkout -b release/$(VERSION)
	git add api changes docs CHANGELOG.md mkdocs.yml
	git -c core.pager='' diff --staged
	git -c core.pager='' diff --staged --compact-summary
	@echo -n "Are you sure? [y/N] " && read ans && [ $${ans:-N} == y ]
	git commit -m "build(release): bump version to $(VERSION)"
	git push origin release/$(VERSION)
	git tag -a -F changes/$(VERSION).md $(VERSION)-rc.1
	git push origin $(VERSION)-rc.1
	@echo "Go to https://github.com/pgEdge/control-plane/compare/release/$(VERSION)?expand=1 to open the release PR."

.PHONY: major-release
major-release:
	$(MAKE) release VERSION=$(shell $(changie) next major)

.PHONY: minor-release
minor-release:
	$(MAKE) release VERSION=$(shell $(changie) next minor)

.PHONY: patch-release
patch-release:
	$(MAKE) release VERSION=$(shell $(changie) next patch)

.PHONY: print-next-versions
print-next-versions:
	@echo "Next major version: $(shell $(changie) next major)"
	@echo "Next minor version: $(shell $(changie) next minor)"
	@echo "Next patch version: $(shell $(changie) next patch)"

##################################
# docker compose dev environment #
##################################

.PHONY: build
build: dev-build

.PHONY: dev-build
dev-build: 
	CGO_ENABLED=0 GOOS=linux go build \
		-gcflags "all=-N -l" \
		-o docker/control-plane-dev/pgedge-control-plane \
		$(shell pwd)/server

.PHONY: docker-swarm-init
docker-swarm-init:
ifneq ($(docker_swarm_state),active)
	@echo "Docker is not in swarm mode, running 'docker swarm init'..."
	docker swarm init
else
	@echo "Docker is already in swarm mode"
endif

.PHONY: docker-swarm-leave
docker-swarm-leave:
ifeq ($(docker_swarm_state),active)
	@echo "Docker is in swarm mode, running 'docker swarm leave --force'..."
	docker swarm leave --force
else
	@echo "Docker Swarm is already inactive"
endif

.PHONY: dev-watch
dev-watch: dev-build docker-swarm-init
	$(docker_compose_dev) build
	$(docker_compose_dev) up --watch

.PHONY: dev-detached
dev-detached: dev-build docker-swarm-init
	$(docker_compose_dev) build
	$(docker_compose_dev) up --detach --wait --wait-timeout 30

.PHONY: dev-down
dev-down:
	$(docker_compose_dev) down

.PHONY: dev-reset
dev-reset: dev-down
	# remove postgres and supporting services
	ids=$$(docker service ls -q); \
	if [ -n "$$ids" ]; then \
		echo "$$ids" \
			| xargs docker service inspect \
			--format '{{.ID}} {{index .Spec.Labels "pgedge.component"}}' \
			| awk '$$2=="postgres" || $$2=="service" {print $$1}' \
			| xargs docker service rm; \
	fi
	docker network ls \
		--filter=scope=swarm \
		--format '{{ .Name }}' \
		| awk '$$1 ~ /-database$$/' \
		| xargs docker network rm
	rm -rf ./docker/control-plane-dev/data

.PHONY: api-docs
api-docs:
	WORKSPACE_DIR=$(shell pwd) DEBUG=0 docker compose -f ./docker/control-plane-dev/docker-compose.yaml up api-docs

########################
# lima dev environment #
########################

.PHONY: dev-lima-deploy
dev-lima-deploy:
	$(MAKE) -C lima deploy \
		DEV_LIMA_OS=$(DEV_LIMA_OS) \
		DEV_LIMA_USE_STAGING_PACKAGES=$(DEV_LIMA_USE_STAGING_PACKAGES) \
		DEV_LIMA_SPOCK_MAJOR=$(DEV_LIMA_SPOCK_MAJOR)

.PHONY: dev-lima-build
dev-lima-build:
	$(MAKE) -C lima build

.PHONY: dev-lima-run
dev-lima-run:
	$(MAKE) -C lima run

.PHONY: dev-lima-reset
dev-lima-reset:
	$(MAKE) -C lima reset

.PHONY: dev-lima-teardown
dev-lima-teardown:
	$(MAKE) -C lima teardown

#################################
# docker compose ci environment #
#################################

.PHONY: ci-compose-build
ci-compose-build: 
	CGO_ENABLED=0 GOOS=linux go build \
		-gcflags "all=-N -l" \
		-o docker/control-plane-ci/pgedge-control-plane \
		$(shell pwd)/server

.PHONY: ci-compose-detached
ci-compose-detached: ci-compose-build docker-swarm-init
	$(docker_compose_ci) build
	$(docker_compose_ci) up --detach --wait --wait-timeout 30

.PHONY: ci-compose-down
ci-compose-down:
	$(docker_compose_ci) down

# rocky-9, debian-13, rocky-9-community, or debian-13-community
SYSTEMD_OS ?= rocky-9
# The Postgres major version to install on the hosts, e.g. 18 or 19.
SYSTEMD_PG_MAJOR ?= 18
# The Spock major version to install on the hosts, e.g. 5 or 6. The community
# images don't install Spock, so they ignore this.
SYSTEMD_SPOCK_MAJOR ?= 5
systemd_ci_dir=./docker/control-plane-systemd-ci/$(SYSTEMD_OS)
docker_compose_systemd_ci=SYSTEMD_PG_MAJOR=$(SYSTEMD_PG_MAJOR) \
	SYSTEMD_SPOCK_MAJOR=$(SYSTEMD_SPOCK_MAJOR) \
	docker compose -f $(systemd_ci_dir)/docker-compose.yaml
# The architecture the image is built for: DOCKER_DEFAULT_PLATFORM's when it's
# set (e.g. linux/amd64), otherwise the Docker daemon's.
systemd_ci_arch=$(or $(word 2,$(subst /, ,$(DOCKER_DEFAULT_PLATFORM))),$(shell docker info --format '{{.Architecture}}'))

# The packages bundle a signed SBOM that's only generated in the release job.
# Test packages don't need a real one, but nfpm requires the files to exist.
.PHONY: ci-sbom-placeholder
ci-sbom-placeholder:
	mkdir -p .sbom
	test -f .sbom/sbom.json || echo '{}' > .sbom/sbom.json
	touch .sbom/sbom.rpm.asc .sbom/sbom.deb.asc

# Copies the package for this OS and architecture from dist/ into the image's
# build context.
.PHONY: ci-systemd-package
ci-systemd-package:
	@case "$(SYSTEMD_OS):$(systemd_ci_arch)" in \
		rocky-9:x86_64|rocky-9:amd64|rocky-9-community:x86_64|rocky-9-community:amd64) pattern='*.el9.x86_64.rpm'; ext=rpm ;; \
		rocky-9:aarch64|rocky-9:arm64|rocky-9-community:aarch64|rocky-9-community:arm64) pattern='*.el9.aarch64.rpm'; ext=rpm ;; \
		debian-13:x86_64|debian-13:amd64|debian-13-community:x86_64|debian-13-community:amd64) pattern='*.trixie_amd64.deb'; ext=deb ;; \
		debian-13:aarch64|debian-13:arm64|debian-13-community:aarch64|debian-13-community:arm64) pattern='*.trixie_arm64.deb'; ext=deb ;; \
		*) echo "unsupported SYSTEMD_OS/arch: $(SYSTEMD_OS)/$(systemd_ci_arch)"; exit 1 ;; \
	esac; \
	pkg=$$(ls dist/pgedge-control-plane$$pattern 2>/dev/null | sort -V | tail -1); \
	if [ -z "$$pkg" ]; then \
		echo "no package matching dist/pgedge-control-plane$$pattern, run 'make goreleaser-test-release'"; \
		exit 1; \
	fi; \
	echo "using $$pkg"; \
	cp "$$pkg" $(systemd_ci_dir)/pgedge-control-plane.$$ext

# Set SKIP_PACKAGE_BUILD=1 to use packages that are already in dist/, e.g. ones
# that an earlier CI job built.
.PHONY: ci-systemd-up
ci-systemd-up: ci-sbom-placeholder
ifneq ($(SKIP_PACKAGE_BUILD),1)
	$(MAKE) goreleaser-test-release
endif
	$(MAKE) ci-systemd-package
	$(docker_compose_systemd_ci) up --build --detach --wait --wait-timeout 300

.PHONY: ci-systemd-down
ci-systemd-down:
	$(docker_compose_systemd_ci) down

#################################
# 		  documentation 	    #
#################################
.PHONY: docs
docs:
	docker build -t control-plane-docs ./docs
	docker run --rm -it -p 8000:8000 -v ${PWD}:/docs control-plane-docs

###################################
#         pgEdge repo key         #
###################################

repo_key_dir=$(HOME)/.pgedge
repo_key=$(repo_key_dir)/client.key
repo_csr=$(repo_key_dir)/client.csr
repo_crt=$(repo_key_dir)/client.crt

$(repo_key_dir):
	mkdir $(repo_key_dir)

$(repo_key): $(repo_key_dir)
	openssl genrsa -out $(repo_key) 3072

$(repo_csr): $(repo_key)
	openssl req -new -key $(repo_key) -out $(repo_csr) -subj "/CN=$(shell hostname)"

.PHONY: pgedge-repo-csr
pgedge-repo-csr: $(repo_csr)
