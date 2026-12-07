<!-- SPDX-FileCopyrightText: 2026 TOSSI Foundation -->
<!-- SPDX-License-Identifier: Apache-2.0 -->

<p align="center">
  <img src="docs/images/tossi_logo.webp" width="96" alt="TOSSI logo">
</p>

<h1 align="center">TOSSI Core LMF</h1>

<p align="center">
  The Location Management Function of TOSSI Core: it computes the position of a UE for the AMF.
</p>

<p align="center">
  <a href="https://github.com/TOSSI-Foundation/tossi-lmf"><b>Source code</b></a>
  &nbsp;·&nbsp;
  <a href="https://github.com/TOSSI-Foundation/TOSSI-CORE">TOSSI Core</a>
  &nbsp;·&nbsp;
  <a href="#configuration">Configuration</a>
  &nbsp;·&nbsp;
  <a href="#build-from-source">Build from source</a>
</p>

## Overview

TOSSI Core LMF is the Location Management Function of TOSSI Core (3GPP TS 23.273, TS 29.572). It answers location
requests from the AMF and runs the positioning protocols through the AMF: NRPPa towards the gNB (TS 38.455) and LPP
towards the UE (TS 37.355).

The LMF is written by the TOSSI Foundation. It is not based on an upstream network function. In TOSSI Core it is the
submodule `nfs/lmf` of [TOSSI-CORE](https://github.com/TOSSI-Foundation/TOSSI-CORE).

## Positioning methods

| Method | Spec | Measurements | Use |
|---|---|---|---|
| Cell ID | TS 38.305 4.3.1 | serving cell from the AMF | always; the fallback of every other method |
| NR E-CID | TS 38.305 8.9 | gNB measurements over NRPPa (E-CID MEASUREMENT INITIATION) | terrestrial cells |
| UL-TDOA | TS 38.305 8.13 | UL-RTOA of the UE's SRS at three or more synchronised TRPs | terrestrial cells |
| UL-AoA | TS 38.305 8.14 | angle of arrival of the SRS at the TRPs | terrestrial cells |
| NR Multi-RTT for NTN | TS 38.305 8.10.1, 5.4 | UE Rx-Tx over LPP and gNB Rx-Tx over NRPPa, one range to the satellite per round, solved over the pass with the satellite ephemeris | cells carried by a satellite |

A request starts from the Cell ID estimate. When that misses the requested horizontal accuracy, the LMF tries NR
Multi-RTT on a satellite cell, or the uplink methods and then NR E-CID on a terrestrial cell. It answers with the first
method that succeeds, else with Cell ID. Every method tried is reported in `positioningDataList`. Positions are
returned as GAD shapes (TS 23.032).

## Interfaces

| Interface | Direction | Operations |
|---|---|---|
| Nlmf_Location (TS 29.572) | AMF to LMF | `POST /nlmf-loc/v1/determine-location`, `POST /nlmf-loc/v1/cancel-location` |
| Namf_Communication (TS 29.518) | LMF to AMF | N1N2MessageTransfer (LPP to the UE, NRPPa to the gNB), NonUeN2MessageTransfer, NonUeN2InfoSubscribe |
| Callbacks | AMF to LMF | N1MessageNotify (LPP from the UE), N2InfoNotify (NRPPa from the gNB) |
| Nnrf_NFManagement (TS 29.510) | LMF to NRF | registration with `lmfInfo`, heartbeat, deregistration |

The SBI is HTTP/2 on port 8000, over TLS or cleartext (`sbi.scheme`).

The LMF needs an AMF that implements the LMF side of TS 29.518 (N1N2MessageTransfer of LPP and NRPPa,
NonUeN2MessageTransfer, the N1 and N2 notifications, and Namf_Location ProvidePositioningInfo towards the LMF), and an
NRF that keeps `lmfInfo` in NF profiles. The AMF finds the LMF in the NRF (NF type
LMF, `lmfInfo.lmfId`), so no AMF configuration change is needed. [MERGE.md](MERGE.md) lists the changes in the AMF, NRF
and tossi-libs.

## Configuration

[config/lmfcfg.yaml](config/lmfcfg.yaml) documents every setting. The essentials:

- `nfInstanceId` must stay fixed: the AMF uses it as the NGAP Routing ID towards the gNB (TS 38.413).
- `cells` gives the position and coverage radius of every NR cell (Cell ID, E-CID, and the TRP positions of the
  uplink methods).
- `positioning.uplink` and `positioning.ntn` are off by default.
- For NTN, `positioning.ntn.satellitesFile` names the OAM satellite file ([config/satellites.yaml](config/satellites.yaml)):
  ephemeris, served cells and calibration per satellite. The LMF reads it again whenever it changes. `rangeInstant`
  is `midpoint` for a real satellite link.

`deploy/lmf.yaml` is the Kubernetes manifest of the test lab, and `deploy/lmf-cert.sh` makes its SBI certificate.

## Build from source

The module depends on tossi-libs, which `go.mod` replaces with the sibling checkout `../tossi-libs`.

```bash
make build      # bin/lmf
make test       # go test -race ./...
make lint       # golangci-lint (config .golangci.yml)
make image VERSION=<tag>
```

The `Dockerfile` reads tossi-libs from the build context `tossilibs`, as for every TOSSI Core network function. The
image runs `lmf -cfg /etc/lmf/lmfcfg.yaml` as a non-root user.

The NRPPa and LPP codecs are checked against reference encodings made with pycrate from the 3GPP ASN.1
(`internal/nrppa/testdata`, `internal/lpp/testdata`). `go test -fuzz FuzzDecode ./internal/lpp` and
`./internal/nrppa` fuzz the decoders.

## Project layout

```text
cmd/lmf/              the NF binary
internal/location/    Nlmf_Location service and the positioning procedure of each method
internal/amf/         AMF client
internal/nrf/         NRF client
internal/sbi/         SBI helpers (multipart/related)
internal/aper/        ASN.1 aligned PER
internal/nrppa/       NRPPa messages used by the LMF
internal/uper/        ASN.1 unaligned PER
internal/lpp/         LPP messages for NR Multi-RTT
internal/cellid/, ecid/, uplink/, ntn/, gad/   position computation per method, GAD shapes
internal/config/      configuration and the NTN satellite file
config/               sample configuration and satellite file
deploy/               test lab manifest and certificate script
```

## License

Licensed under the Apache License, Version 2.0 (see [LICENSE](LICENSE)). `.golangci.yml` is derived from the SD-Core
AMF (Intel Corporation, Apache-2.0); its notice is kept in [NOTICE.txt](NOTICE.txt).

## References

| Project | Use in this repository | Licence |
|---|---|---|
| [tossi-libs](https://github.com/TOSSI-Foundation/tossi-libs) | Shared Go library of TOSSI Core (OpenAPI models, logging) | Apache-2.0 |
| [tossi-amf](https://github.com/TOSSI-Foundation/tossi-amf), [tossi-nrf](https://github.com/TOSSI-Foundation/tossi-nrf) | AMF and NRF the LMF works with | Apache-2.0 |
| [SD-Core AMF](https://github.com/omec-project/amf) | Source of `.golangci.yml` | Apache-2.0 |
| [zap](https://go.uber.org/zap) | Logging | MIT |
| [google/uuid](https://github.com/google/uuid) | NF instance IDs | BSD-3-Clause |
| [go-yaml v4](https://go.yaml.in/yaml/v4) | Configuration files | Apache-2.0, MIT |
| 3GPP TS 23.273 | 5G System location services (LCS): architecture | Specification |
| 3GPP TS 29.572 | Location Management services (Nlmf) | Specification |
| 3GPP TS 29.518 | Access and Mobility Management services (Namf) | Specification |
| 3GPP TS 29.510 | Network function repository services (Nnrf) | Specification |
| 3GPP TS 38.305 | NG-RAN: stage 2 functional specification of UE positioning | Specification |
| 3GPP TS 38.455 | NR Positioning Protocol A (NRPPa) | Specification |
| 3GPP TS 37.355 | LTE Positioning Protocol (LPP) | Specification |
| 3GPP TS 23.032 | Universal Geographical Area Description (GAD) | Specification |
| 3GPP TS 38.413 | NG Application Protocol (NGAP) | Specification |
