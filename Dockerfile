# SPDX-FileCopyrightText: The Skopos Authors
# SPDX-License-Identifier: Apache-2.0

# Base images are pinned by digest. Update tag and digest together.
FROM golang:1.26.12-alpine@sha256:d8fb4fff81351d1107e8cf6e1e542e556dcb78bb55e70631c65813e4a4e685dd AS build

WORKDIR /src
ENV CGO_ENABLED=0 GOTOOLCHAIN=local GOFLAGS=-trimpath

COPY go.mod go.sum* ./
RUN go mod download

COPY cmd ./cmd
COPY internal ./internal
RUN go build -ldflags='-s -w -buildid=' -o /out/skopos ./cmd/skopos

# The data directory belongs to the user of the runtime image and is closed
# to everyone else. A named volume mounted on it takes over owner and mode.
# It is created inside a root directory that is copied as a whole, because
# COPY of a directory copies only its contents and would create the target
# with default permissions.
RUN mkdir -p /out/root/data && chown 65532:65532 /out/root/data && chmod 0700 /out/root/data

FROM gcr.io/distroless/static-debian13:nonroot@sha256:8ce6dd87e9823c5b48dcfb2c8604714ccb351ce59607327bcc4957448da279b5

COPY --from=build /out/skopos /skopos
COPY --from=build /out/root/ /

# In a container, the UI must listen on all interfaces for a published port to
# reach it. That makes a password mandatory: without SKOPOS_ADMIN_PASSWORD or
# SKOPOS_ADMIN_PASSWORD_FILE, the container refuses to start.
ENV SKOPOS_UI_ADDR=:9090

USER 65532:65532
EXPOSE 8080 9090
ENTRYPOINT ["/skopos"]
