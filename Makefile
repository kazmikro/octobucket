# Octobucket — build, test and stage gates.
#
#   make build        backend + frontend into build/bin
#   make run          start the app
#   make rustfs-up    local S3 test environment (deploy/rustfs)
#   make ftp-up       local FTP/FTPS test servers (deploy/ftp); needs nothing of the S3 stand
#   make sftp-up      local SFTP test servers (deploy/sftp); needs nothing of the other stands
#   make test-int     integration tests of every stand (all stands up; in CI a missing one fails)
#   make test-int-s3  only the tests that need the S3 stand (make rustfs-up)
#   make test-int-ftp only the tests that need the FTP stand (make ftp-up)
#   make test-int-sftp only the tests that need the SFTP stand (make sftp-up)
#                     tests that need two stands (FTP or SFTP <-> S3 sync, insecure TLS on both
#                     sides) belong to none of them: they run in test-int only
#   make check-cross  build + vet of the backend for darwin and windows (amd64, arm64)
#   make macos-helpers universal octod + rclone for the macOS app into build/macos/Helpers
#   make macos-app    the macOS app into build/macos/Octobucket.app (macos/, Swift)
#   make macos-run    build and open it
#   make macos-test   tests of the macOS client (Swift; starts octod built for them;
#                     the S3 stand tests run when it is up)
#   make macos-lint   SwiftLint, swift format lint, Periphery on the macOS client (formatting is checked)
#   make macos-dev    the macOS app against the local stands (rustfs-up, ftp-up), build/macos/dev
#   make macos-strings check the translations of the macOS client (macos/Resources/*.lproj)
#   make macos-release universal, signed (DEVELOPER_ID, else ad hoc) Octobucket.app and dmg in
#                     build/macos/release; notarized with NOTARY_PROFILE (see macos/scripts/release.sh)
#   make gate-N      full Stage N gate on a fresh S3 stand (includes earlier stages)
#   make translations refresh po/octobucket.pot and merge into po/<lang>/*.po
#   make site-dev     project website (site/, Astro) with live reload on http://localhost:4321/octobucket/
#   make site-build   type-check and build the website into site/dist
#
# Go and Node come from mise (mise.toml); outside an activated shell we fall back to `mise exec`.

SHELL := bash
.SHELLFLAGS := -eu -o pipefail -c

GO      ?= $(shell command -v go >/dev/null 2>&1 && echo go || echo "mise exec -- go")
NPM     ?= $(shell command -v npm >/dev/null 2>&1 && echo npm || echo "mise exec -- npm")
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
BUILD   := build
BIN     := $(BUILD)/bin
COMPOSE := docker compose -f deploy/rustfs/docker-compose.yml
FTP_COMPOSE := docker compose -f deploy/ftp/docker-compose.yml
SFTP_COMPOSE := docker compose -f deploy/sftp/docker-compose.yml

export OCTO_TEST_S3_ENDPOINT     ?= http://127.0.0.1:19000
export OCTO_TEST_S3_TLS_ENDPOINT ?= https://127.0.0.1:19443
export OCTO_TEST_FTP_A_ADDR      ?= 127.0.0.1:19021
export OCTO_TEST_FTP_A_TLS_ADDR  ?= 127.0.0.1:19990
export OCTO_TEST_FTP_B_ADDR      ?= 127.0.0.1:19022
export OCTO_TEST_SFTP_A_ADDR     ?= 127.0.0.1:19222
export OCTO_TEST_SFTP_B_ADDR     ?= 127.0.0.1:19223

.PHONY: all build backend frontend run clean translations flatpak flatpak-smoke flatpak-run test-real test-keyring gate-5 check-cross \
        test test-unit test-int test-int-s3 test-int-ftp test-int-sftp test-gui \
        rustfs-up rustfs-down rustfs-reset rustfs-certs rustfs-logs \
        ftp-up ftp-down ftp-reset ftp-certs ftp-logs \
        sftp-up sftp-down sftp-reset sftp-keys sftp-logs \
        gate-0 gate-1 gate-2 gate-3 gate-4 checklist-% \
        site-deps site-dev site-build macos-helpers macos-app macos-run macos-test macos-strings macos-lint macos-dev macos-release

all: build

# --- build -------------------------------------------------------------------

backend:
	cd backend && $(GO) build -trimpath -ldflags "-X main.version=$(VERSION)" -o ../$(BIN)/octod ./cmd/octod

$(BUILD)/build.ninja:
	cmake -S frontend -B $(BUILD) -G Ninja -DCMAKE_BUILD_TYPE=Debug -DBUILD_TESTING=ON

frontend: $(BUILD)/build.ninja
	cmake --build $(BUILD)

build: backend frontend

run: build
	$(BIN)/octobucket

clean:
	rm -rf $(BUILD)

translations:
	frontend/po/extract.sh

# --- website -----------------------------------------------------------------

site/node_modules: site/package-lock.json
	cd site && $(NPM) ci
	touch $@

site-deps: site/node_modules

site-dev: site-deps
	cd site && $(NPM) run dev

site-build: site-deps
	cd site && $(NPM) run build

# --- tests -------------------------------------------------------------------

test-unit:
	cd backend && $(GO) vet ./... && $(GO) test -race -count=1 ./...
	ctest --test-dir $(BUILD) -L unit --output-on-failure

# Every package with the integration tag runs: the itest suite and the kinds'
# own tests (the sourcetest contracts of ftpx and sftpx), a new kind needs no line here.
# A test without its stand skips; with CI set it fails instead.
INT_TEST = $(GO) test -tags integration -count=1 ./...

test-int:
	cd backend && $(GO) vet -tags integration ./... && $(INT_TEST)

test-int-s3:
	cd backend && OCTO_TEST_STANDS=s3 $(INT_TEST)

test-int-ftp:
	cd backend && OCTO_TEST_STANDS=ftp $(INT_TEST)

test-int-sftp:
	cd backend && OCTO_TEST_STANDS=sftp $(INT_TEST)

test-gui:
	ctest --test-dir $(BUILD) -L 'backend|gui|s3' --output-on-failure

test: test-unit test-int test-gui

CROSS_TARGETS := darwin/amd64 darwin/arm64 windows/amd64 windows/arm64

check-cross:
	cd backend && for target in $(CROSS_TARGETS); do \
	  export GOOS=$$(dirname $$target) GOARCH=$$(basename $$target) CGO_ENABLED=0; \
	  echo "== $$target"; \
	  $(GO) build ./... && $(GO) vet ./... && $(GO) vet -tags integration ./... || exit 1; \
	done

# --- macOS --------------------------------------------------------------------

macos-helpers:
	GO="$(GO)" scripts/macos-helpers.sh $(BUILD)/macos/Helpers $(VERSION)

macos-app:
	GO="$(GO)" macos/scripts/bundle.sh $(BUILD)/macos $(VERSION)

macos-run: macos-app
	open $(BUILD)/macos/Octobucket.app

macos-test:
	GO="$(GO)" macos/scripts/test.sh

macos-strings:
	python3 -I macos/scripts/strings.py --check

macos-lint:
	macos/scripts/lint.sh

macos-dev:
	GO="$(GO)" macos/scripts/dev-stands.sh

macos-release:
	GO="$(GO)" macos/scripts/release.sh $(BUILD)/macos/release $(VERSION)

# --- S3 test environment (RustFS) ---------------------------------------------

deploy/rustfs/certs/public.crt:
	mkdir -p deploy/rustfs/certs
	openssl req -x509 -newkey rsa:2048 -nodes -days 3650 -subj "/CN=localhost" \
	  -addext "subjectAltName=DNS:localhost,IP:127.0.0.1" \
	  -keyout deploy/rustfs/certs/private.key -out deploy/rustfs/certs/public.crt 2>/dev/null
	chmod 644 deploy/rustfs/certs/private.key

rustfs-certs: deploy/rustfs/certs/public.crt

rustfs-up: rustfs-certs
	$(COMPOSE) up -d --wait rustfs rustfs-tls
	$(COMPOSE) run --rm --build seed

rustfs-down:
	$(COMPOSE) down --remove-orphans

rustfs-reset:
	$(COMPOSE) down --remove-orphans
	$(MAKE) --no-print-directory rustfs-up

rustfs-logs:
	$(COMPOSE) logs -f rustfs

# --- FTP test environment -------------------------------------------------------
# ProFTPD (ftp-a: MLSD, explicit and implicit TLS, and a port that lists links
# as folders) and vsftpd (ftp-b: LIST only);
# TLS uses a test certificate of its own (deploy/ftp/certs).

deploy/ftp/certs/public.crt:
	mkdir -p deploy/ftp/certs
	openssl req -x509 -newkey rsa:2048 -nodes -days 3650 -subj "/CN=localhost" \
	  -addext "subjectAltName=DNS:localhost,IP:127.0.0.1" \
	  -keyout deploy/ftp/certs/private.key -out deploy/ftp/certs/public.crt 2>/dev/null
	chmod 644 deploy/ftp/certs/private.key

ftp-certs: deploy/ftp/certs/public.crt

ftp-up: ftp-certs
	$(FTP_COMPOSE) up -d --build --wait

ftp-down:
	$(FTP_COMPOSE) down --remove-orphans

ftp-reset:
	$(FTP_COMPOSE) down --remove-orphans
	$(MAKE) --no-print-directory ftp-up

ftp-logs:
	$(FTP_COMPOSE) logs -f

# --- SFTP test environment ------------------------------------------------------
# Two OpenSSH servers, SFTP only (sftp-a: Ed25519 + RSA host keys, sftp-b: other
# Ed25519 + ECDSA); host and client keys of their own (deploy/sftp/keys), with
# the client keys in the formats OpenSSH writes, plain and with a passphrase.
SFTP_KEYS := deploy/sftp/keys
SFTP_KEY_PASS := octo-key-pass-0001

$(SFTP_KEYS)/host_a_ed25519:
	rm -rf $(SFTP_KEYS).tmp && mkdir -p $(SFTP_KEYS).tmp
	cd $(SFTP_KEYS).tmp && \
	  ssh-keygen -q -t ed25519 -N '' -C octo-test-host-a -f host_a_ed25519 && \
	  ssh-keygen -q -t rsa -b 3072 -N '' -C octo-test-host-a -f host_a_rsa && \
	  ssh-keygen -q -t ed25519 -N '' -C octo-test-host-b -f host_b_ed25519 && \
	  ssh-keygen -q -t ecdsa -b 256 -N '' -C octo-test-host-b -f host_b_ecdsa && \
	  ssh-keygen -q -t ed25519 -N '' -C octo-test-client -f client_ed25519 && \
	  ssh-keygen -q -t ed25519 -N '$(SFTP_KEY_PASS)' -C octo-test-client-pass -f client_ed25519_pass && \
	  ssh-keygen -q -t rsa -b 3072 -m PEM -N '' -C octo-test-client-rsa -f client_rsa_pem && \
	  ssh-keygen -q -t ecdsa -b 384 -m PEM -N '$(SFTP_KEY_PASS)' -C octo-test-client-ecdsa -f client_ecdsa_pem_pass
	# Readable by the containers' root whatever the uid mapping; test keys only.
	chmod 644 $(SFTP_KEYS).tmp/*
	rm -rf $(SFTP_KEYS) && mv $(SFTP_KEYS).tmp $(SFTP_KEYS)

sftp-keys: $(SFTP_KEYS)/host_a_ed25519

sftp-up: sftp-keys
	$(SFTP_COMPOSE) up -d --build --wait

sftp-down:
	$(SFTP_COMPOSE) down --remove-orphans

sftp-reset:
	$(SFTP_COMPOSE) down --remove-orphans
	$(MAKE) --no-print-directory sftp-up

sftp-logs:
	$(SFTP_COMPOSE) logs -f

# --- Flatpak ---------------------------------------------------------------------
# Uses the org.flatpak.Builder app (flatpak install flathub org.flatpak.Builder)
# and the user runtimes org.kde.Sdk//6.11 + org.freedesktop.Sdk.Extension.golang//25.08.
FLATPAK_ID       := org.octobucket.Octobucket.Devel
FLATPAK_MANIFEST := flatpak/$(FLATPAK_ID).yml
FLATPAK_BUILDER  ?= flatpak run --filesystem=$(CURDIR) org.flatpak.Builder

flatpak:
	$(FLATPAK_BUILDER) --user --install --force-clean --ccache \
	  --state-dir=$(BUILD)/flatpak-state $(BUILD)/flatpak-app $(FLATPAK_MANIFEST)

flatpak-run:
	flatpak run $(FLATPAK_ID)

flatpak-smoke:
	scripts/flatpak-smoke.sh $(FLATPAK_ID)

# --- system keyring ------------------------------------------------------------
# Writes a connection secret and an SSE-C key into the desktop's Secret Service
# (KWallet / GNOME Keyring), restarts the backend and removes them again.
test-keyring:
	cd backend && $(GO) test -tags 'integration systemkeyring' -count=1 -run TestSystemKeyring -v ./internal/itest/

# --- real providers ----------------------------------------------------------------
# Smoke tests (case 5.7) against a real S3 provider; credentials come from an
# env file that is never committed, e.g. ~/.config/octobucket-real.env:
#   OCTO_REAL_PROVIDER=hetzner  OCTO_REAL_ENDPOINT=https://fsn1.your-objectstorage.com
#   OCTO_REAL_REGION=fsn1       OCTO_REAL_KEY=...  OCTO_REAL_SECRET=...
# The tests create an isolated bucket "octobucket-test-<random>" and delete it,
# or, with OCTO_REAL_BUCKET=<existing bucket>, work under a random prefix in it
# (needed on Hetzner, where a bucket answers inconsistently for minutes after
# it is created; enable versioning on that bucket to run the version tests).
# Copies between connections also use a second provider, named by the same
# variables with the prefix OCTO_PEER_ (OCTO_PEER_PROVIDER, OCTO_PEER_KEY, …,
# OCTO_PEER_BUCKET optional), and the SFTP stand when it runs (make sftp-up).
REAL_ENV ?= $(HOME)/.config/octobucket-real.env

test-real:
	@test -f "$(REAL_ENV)" || { echo "missing $(REAL_ENV) (see Makefile)"; exit 1; }
	set -a; . "$(REAL_ENV)"; set +a; cd backend && $(GO) test -tags realprovider -count=1 -v -timeout 20m ./internal/itest/...

# --- stage gates ---------------------------------------------------------------
# A gate runs on a freshly reset S3 stand and includes all previous stages.

checklist-%:
	@echo
	@echo "== Automated part of gate passed. Manual checklist: docs/test-checklists/stage-$*.md"
	@grep -E '^- \[ \]' docs/test-checklists/stage-$*.md || echo "(all items checked)"

gate-0: rustfs-reset ftp-reset sftp-reset build test checklist-0

gate-1: rustfs-reset ftp-reset sftp-reset build test checklist-1

gate-2: rustfs-reset ftp-reset sftp-reset build test checklist-2

gate-3: rustfs-reset ftp-reset sftp-reset build test checklist-3

gate-4: rustfs-reset ftp-reset sftp-reset build test checklist-4

gate-5: rustfs-reset ftp-reset sftp-reset build test flatpak flatpak-smoke checklist-5
