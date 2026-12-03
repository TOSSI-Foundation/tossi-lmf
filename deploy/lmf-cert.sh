#!/usr/bin/env bash
# SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
# SPDX-FileCopyrightText: 2026 TOSSI Foundation
# SPDX-License-Identifier: Apache-2.0
#
# Issues the LMF SBI certificate from the control plane CA of the namespace
# and stores it as secret lmf-certs (same names and usages as the other NFs).
set -euo pipefail
NS=${NS:-aether-5gc}
W=$(mktemp -d); trap 'rm -rf "$W"' EXIT
kubectl -n "$NS" get secret 5g-control-plane-ca-private -o jsonpath='{.data.ca\.crt}' | base64 -d > "$W/ca.crt"
kubectl -n "$NS" get secret 5g-control-plane-ca-private -o jsonpath='{.data.ca\.key}' | base64 -d > "$W/ca.key"
cat > "$W/ext.cnf" <<EXT
basicConstraints=CA:FALSE
keyUsage=critical,digitalSignature,keyEncipherment
extendedKeyUsage=serverAuth,clientAuth
subjectAltName=DNS:lmf,DNS:lmf.$NS,DNS:lmf.$NS.svc,DNS:lmf.$NS.svc.cluster.local
EXT
openssl ecparam -name prime256v1 -genkey -noout -out "$W/tls.key"
openssl req -new -key "$W/tls.key" -subj /CN=lmf -out "$W/tls.csr"
openssl x509 -req -in "$W/tls.csr" -CA "$W/ca.crt" -CAkey "$W/ca.key" -CAcreateserial \
  -days 365 -sha256 -extfile "$W/ext.cnf" -out "$W/tls.crt"
kubectl -n "$NS" create secret tls lmf-certs --cert="$W/tls.crt" --key="$W/tls.key" \
  --dry-run=client -o yaml | kubectl apply -f -
