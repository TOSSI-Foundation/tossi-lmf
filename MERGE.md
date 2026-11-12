<!--
SPDX-FileCopyrightText: 2026 TOSSI Foundation
SPDX-License-Identifier: Apache-2.0
-->

# Merging the LMF into TOSSI Core

Four repositories take part. The LMF is a new NF; the other three are small
changes on top of the TOSSI Core branches.

| Repository | Branch | Base in TOSSI Core | Commits | What |
|---|---|---|---|---|
| `lmf` (new, module `github.com/Shiva-Marshall/tossi-lmf`) | `main` | none | all | the LMF; goes to `nfs/lmf` |
| `nfs/amf` | `lmf-transport` | `tossi` at `edcb4bb` | `e9a59f0` Add LMF positioning transport, `1407408` Accept a paged Service Request with nothing pending | the AMF side of LCS: Namf_Location ProvidePositioningInfo to the LMF, LPP over NAS, NRPPa over NGAP, N1N2MessageTransfer, NonUeN2MessageTransfer and the N1/N2 notifications to the LMF |
| `nfs/nrf` | `lmf` | `tossi` at `16d74f4` | `cb1d569` Keep lmfInfo and notification subscriptions of NF profiles | the NRF dropped `lmfInfo`, so the AMF could not select the LMF by `lmfId` |
| `Tossi-libs` | `lmf` | `main` at `3d05602` | `bbfca23`, `f67ce1d`, `f3e3c97` | GlobalRanNodeId field names and gNB ID coding of TS 29.571, multipart/related parts in any order |

## Order

1. **NRF**: merge `lmf` into `tossi`. Self-contained, with a test (`context/management_data_lmf_test.go`).
2. **AMF**: merge `lmf-transport` into `tossi`. It builds and its tests pass against the published Tossi-libs (`v0.0.0-20261022130834-3cc709c6dcf3`), so it does not wait for step 4. Unit tests are in `consumer`, `context`, `gmm`, `ngap`, `producer`.
3. **LMF**: add as `nfs/lmf` (branch `tossi`, like the others). It also builds and tests against the published Tossi-libs. Image: `make image VERSION=<tag>`.
4. **Tossi-libs** (independent): merge `lmf` into `main`, then bump the Tossi-libs version in `amf`, `lmf` and any other NF that wants the fixes. The gNB ID change (`f3e3c97`) changes how `gNBValue` is written for every NF that uses it (the right-aligned hex of TS 29.571, e.g. gNB ID 411 with 22 bits is `00019b`, was `00066c`); check the NFs that compare gNB IDs (sctplb) before rolling it out. The LMF only uses the gNB ID as an opaque key and works with either.

If the TOSSI Core branches moved on since the bases above, rebase onto them; the changes do not touch upstream files beyond those listed in each commit.

## Deployment

- The LMF registers in the NRF itself; the AMF finds it there (NF type LMF, `lmfInfo.lmfId`). No AMF configuration change is needed.
- The LMF needs a fixed `nfInstanceId` (it is the NGAP Routing ID) and its `cells` list.
- `deploy/lmf.yaml` is the manifest of the test lab (namespace `aether-5gc`, its cells and test satellite). For TOSSI Core the LMF needs a chart or values in `tossi-deploy` like the other NFs: one Deployment, a Service on the SBI port, the config as a ConfigMap, the CA bundle when the SBI uses TLS, and for NTN the satellite file as a second ConfigMap mounted as a directory (a subPath mount does not see updates).
- For NTN, whatever produces the satellite ephemeris (OAM) rewrites that file for every new epoch.

## What was verified

- Unit and integration tests in each repository; in the LMF 182 tests, also with the race detector, and lint clean.
- NRPPa and LPP encodings byte for byte against pycrate (3GPP ASN.1), random LPP PDUs in both directions, fuzzing of both decoders.
- End to end on the lab core with OCUDU gNBs: Cell ID and E-CID (ZMQ and LEO NTN rfsim), UL-RTOA from a real phone on a LiteOn RU (one TRP), and NR Multi-RTT over a simulated LEO pass (OAI UE): 12 m from the truth after 5 minutes, 0.7 m over the whole pass with the per satellite calibration.
