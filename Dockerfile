# SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
# SPDX-FileCopyrightText: 2026 TOSSI Foundation
# SPDX-License-Identifier: Apache-2.0

FROM golang:1.27.1-bookworm@sha256:648f440f42a0958804efb24df176f806f9d353b41f1c0627f666428e40310f6b AS builder

# TossiCore's Tossi-libs (build context "tossilibs", as for every TossiCore NF): go.mod replaces it with
# ../tossi-libs, so it sits at /go/src/tossi-libs next to /go/src/lmf
WORKDIR /go/src/lmf
COPY --from=tossilibs . /go/src/tossi-libs
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG TOSSI_LDFLAGS
RUN make build TOSSI_LDFLAGS="$TOSSI_LDFLAGS"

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

COPY --from=builder /go/src/lmf/bin/lmf /usr/local/bin/lmf
COPY config/lmfcfg.yaml /etc/lmf/lmfcfg.yaml

USER 65532:65532
EXPOSE 8000
ENTRYPOINT ["/usr/local/bin/lmf"]
CMD ["-cfg", "/etc/lmf/lmfcfg.yaml"]
