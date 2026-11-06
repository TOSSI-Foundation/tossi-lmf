# SPDX-FileCopyrightText: 2026 TOSSI Foundation
# SPDX-License-Identifier: Apache-2.0

FROM golang:1.27.1-bookworm@sha256:648f440f42a0958804efb24df176f806f9d353b41f1c0627f666428e40310f6b AS builder

WORKDIR /src/lmf
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN make build

FROM alpine:3.24@sha256:28bd5fe8b56d1bd048e5babf5b10710ebe0bae67db86916198a6eec434943f8b AS lmf

ARG VERSION=dev
ARG VCS_URL=unknown
ARG VCS_REF=unknown
ARG BUILD_DATE=unknown

LABEL org.opencontainers.image.source="${VCS_URL}" \
    org.opencontainers.image.version="${VERSION}" \
    org.opencontainers.image.created="${BUILD_DATE}" \
    org.opencontainers.image.revision="${VCS_REF}" \
    org.opencontainers.image.title="lmf" \
    org.opencontainers.image.description="TOSSI Core LMF Network Function" \
    org.opencontainers.image.vendor="TOSSI" \
    org.opencontainers.image.licenses="Apache-2.0"

COPY --from=builder /src/lmf/bin/lmf /usr/local/bin/lmf
COPY config/lmfcfg.yaml /etc/lmf/lmfcfg.yaml

USER 65532:65532
EXPOSE 8000
ENTRYPOINT ["/usr/local/bin/lmf"]
CMD ["-cfg", "/etc/lmf/lmfcfg.yaml"]
