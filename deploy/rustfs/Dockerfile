# mc for seeding the RustFS test server, built from pinned sources.
#
# RustFS speaks the MinIO admin API (users, policies), so the seed uses mc.
# Official MinIO community images are no longer published on Docker Hub / Quay,
# so mc is built from the Go module proxy at a fixed commit:
#
#   mc RELEASE.2025-08-13T08-35-41Z  (commit 7394ce0dd2a8)

FROM docker.io/library/golang:1.25-alpine AS build
ENV CGO_ENABLED=0 GOFLAGS=-trimpath GOTOOLCHAIN=auto
RUN go install github.com/minio/mc@v0.0.0-20250813083541-7394ce0dd2a8

FROM docker.io/library/alpine:3.22
RUN apk add --no-cache bash ca-certificates curl coreutils
COPY --from=build /go/bin/mc /usr/local/bin/
ENTRYPOINT ["bash"]
