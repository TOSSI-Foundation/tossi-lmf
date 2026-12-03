<!--
SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
SPDX-FileCopyrightText: 2026 TOSSI Foundation
SPDX-License-Identifier: Apache-2.0
-->

# TOSSI LMF

Location Management Function for TOSSI Core (TS 23.273, TS 29.572). It answers
location requests from the AMF and runs the positioning protocols towards the
gNB (NRPPa, TS 38.455) and the UE (LPP, TS 37.355) through the AMF.

## Positioning methods

| Method | Spec | Measurements | Use |
|---|---|---|---|
| Cell ID | TS 38.305 4.3.1 | serving cell from the AMF | always; the fallback of every other method |
| NR E-CID | TS 38.305 8.9 | gNB measurements over NRPPa (E-CID MEASUREMENT INITIATION) | terrestrial cells |
| UL-TDOA | TS 38.305 8.13 | UL-RTOA of the UE's SRS at three or more synchronised TRPs | terrestrial cells |
| UL-AoA | TS 38.305 8.14 | angle of arrival of the SRS at the TRPs | terrestrial cells |
| NR Multi-RTT for NTN | TS 38.305 8.10.1, 5.4 | UE Rx-Tx over LPP and gNB Rx-Tx over NRPPa, one range to the satellite per round, solved over the pass with the satellite ephemeris | cells carried by a satellite |

A request starts from the Cell ID estimate. When that misses the requested
horizontal accuracy, the LMF tries NR Multi-RTT on a satellite cell, or the
uplink methods and then NR E-CID on a terrestrial cell, and answers with the
first that succeeds, else with Cell ID. Every method tried is reported in
`positioningDataList`.

## Interfaces

| Interface | Direction | Operations |
|---|---|---|
| Nlmf_Location (TS 29.572) | AMF to LMF | `POST /nlmf-loc/v1/determine-location`, `POST /nlmf-loc/v1/cancel-location` |
| Namf_Communication (TS 29.518) | LMF to AMF | N1N2MessageTransfer (LPP to the UE, NRPPa to the gNB), NonUeN2MessageTransfer, NonUeN2InfoSubscribe |
| Callbacks | AMF to LMF | N1MessageNotify (LPP from the UE), N2InfoNotify (NRPPa from the gNB) |
| Nnrf_NFManagement (TS 29.510) | LMF to NRF | registration with `lmfInfo`, heartbeat, deregistration |

The SBI is HTTP/2, over TLS or cleartext (`sbi.scheme`).

## Layout

| Package | What |
|---|---|
| `cmd/lmf` | the NF binary |
| `internal/location` | the Nlmf_Location service and the positioning procedures per method |
| `internal/amf`, `internal/nrf`, `internal/sbi` | AMF and NRF clients, SBI helpers (multipart/related) |
| `internal/aper`, `internal/nrppa` | ASN.1 aligned PER and the NRPPa messages the LMF uses |
| `internal/uper`, `internal/lpp` | ASN.1 unaligned PER and the LPP messages for NR Multi-RTT |
| `internal/ecid`, `internal/uplink`, `internal/ntn`, `internal/cellid`, `internal/gad` | position computation per method, GAD shapes (TS 23.032) |
| `internal/config` | configuration and the NTN satellite file |
| `config/` | sample configuration (`lmfcfg.yaml`) and satellite file (`satellites.yaml`) |
| `deploy/` | Kubernetes manifest of the test lab, certificate script |

## Build and test

```bash
make build      # bin/lmf
make test       # go test -race ./...
make lint       # golangci-lint (config .golangci.yml)
make image VERSION=<tag>
```

The NRPPa and LPP codecs are checked against reference encodings made with
pycrate from the 3GPP ASN.1 (`internal/nrppa/testdata`, `internal/lpp/testdata`);
the scripts that make them live with the specifications, outside this module.
`go test -fuzz FuzzDecode ./internal/lpp` and `./internal/nrppa` fuzz the decoders.

## Configuration

`config/lmfcfg.yaml` documents every setting. The essentials:

- `nfInstanceId` must stay fixed: the AMF uses it as the NGAP Routing ID towards the gNB.
- `cells` gives the position and coverage radius of every NR cell (Cell ID, E-CID, and the TRP positions of the uplink methods).
- `positioning.uplink` and `positioning.ntn` are off by default.
- For NTN, `positioning.ntn.satellitesFile` names the OAM satellite file (`config/satellites.yaml`): ephemeris, served cells and per satellite calibration. The LMF reads it again whenever it changes. `rangeInstant` is `midpoint` for a real satellite link.

## Dependencies on other TOSSI Core NFs

The LMF needs an AMF that implements the LMF side of TS 29.518 (N1N2MessageTransfer
of LPP and NRPPa, NonUeN2MessageTransfer, the N1 and N2 notifications, and
Namf_Location ProvidePositioningInfo towards the LMF) and an NRF that keeps
`lmfInfo` in NF profiles. See `MERGE.md`.
