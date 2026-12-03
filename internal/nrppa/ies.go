// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package nrppa

import (
	"fmt"
	"strings"

	"github.com/TOSSI-Foundation/tossi-lmf/internal/aper"
)

// PLMN is a PLMN-Identity (TS 38.455 clause 9.2.14, coded as in TS 38.413
// clause 9.3.3.5).
type PLMN [3]byte

// NewPLMN codes an MCC and MNC.
func NewPLMN(mcc, mnc string) (PLMN, error) {
	digit := func(s string, i int) (byte, error) {
		c := s[i]
		if c < '0' || c > '9' {
			return 0, fmt.Errorf("nrppa: %q is not a digit string", s)
		}
		return c - '0', nil
	}
	if len(mcc) != 3 || (len(mnc) != 2 && len(mnc) != 3) {
		return PLMN{}, fmt.Errorf("nrppa: PLMN %s-%s", mcc, mnc)
	}
	var d [6]byte
	for i := range 3 {
		v, err := digit(mcc, i)
		if err != nil {
			return PLMN{}, err
		}
		d[i] = v
	}
	for i := range len(mnc) {
		v, err := digit(mnc, i)
		if err != nil {
			return PLMN{}, err
		}
		d[3+i] = v
	}
	p := PLMN{d[1]<<4 | d[0], d[2], d[4]<<4 | d[3]}
	if len(mnc) == 2 {
		p[1] |= 0xf0
	} else {
		p[1] |= d[5] << 4
	}
	return p, nil
}

// MCC and MNC of the PLMN.
func (p PLMN) MCC() string { return fmt.Sprintf("%d%d%d", p[0]&0xf, p[0]>>4, p[1]&0xf) }

func (p PLMN) MNC() string {
	if p[1]>>4 == 0xf {
		return fmt.Sprintf("%d%d", p[2]&0xf, p[2]>>4)
	}
	return fmt.Sprintf("%d%d%d", p[2]&0xf, p[2]>>4, p[1]>>4)
}

// CGI is an NG-RAN-CGI (clause 9.2.9) of an NR or E-UTRA cell.
type CGI struct {
	PLMN PLMN
	// CellID is the 36 bit NR cell identity, or the 28 bit E-UTRA one
	// when EUTRA is set.
	CellID uint64
	EUTRA  bool
}

// NRCellHex is the NR cell identity as the 9 hex digits of TS 29.571 Ncgi.
func (c CGI) NRCellHex() string { return strings.ToUpper(fmt.Sprintf("%09x", c.CellID)) }

func readNgRanCGI(r *aper.Reader) CGI {
	ext := r.Bit()
	hasExt := r.Bit()
	var c CGI
	copy(c.PLMN[:], r.OctetString(3, 3))
	switch r.Constrained(0, 2) {
	case 0:
		c.EUTRA = true
		c.CellID = r.FixedBitString(28)
	case 1:
		c.CellID = r.FixedBitString(36)
	default: // choice-Extension: no extension is defined in Rel-18
		readField(r)
	}
	if hasExt {
		readExtensionContainer(r)
	}
	r.SkipExtensions(ext)
	return c
}

// readCGINR reads a CGI-NR (clause 9.2.38).
func readCGINR(r *aper.Reader) CGI {
	ext := r.Bit()
	hasExt := r.Bit()
	var c CGI
	copy(c.PLMN[:], r.OctetString(3, 3))
	c.CellID = r.FixedBitString(36)
	if hasExt {
		readExtensionContainer(r)
	}
	r.SkipExtensions(ext)
	return c
}

func readCGIEUTRA(r *aper.Reader) CGI {
	ext := r.Bit()
	hasExt := r.Bit()
	c := CGI{EUTRA: true}
	copy(c.PLMN[:], r.OctetString(3, 3))
	c.CellID = r.FixedBitString(28)
	if hasExt {
		readExtensionContainer(r)
	}
	r.SkipExtensions(ext)
	return c
}

// CauseGroup is the alternative of Cause (clause 9.2.1).
type CauseGroup int

const (
	CauseRadioNetwork CauseGroup = iota
	CauseProtocol
	CauseMisc
	CauseExtension
)

// Cause values of the radio network and protocol groups used by the LMF.
const (
	CauseRadioUnspecified                  = 0
	CauseRadioRequestedItemNotSupported    = 1
	CauseRadioRequestedItemTempUnavailable = 2
	CauseProtoMessageNotCompatible         = 3
	CauseProtoUnspecified                  = 5
	CauseProtoAbstractSyntaxErrorReject    = 1
	CauseProtoAbstractSyntaxErrorIgnore    = 2
	CauseProtoTransferSyntaxError          = 0
	CauseProtoSemanticError                = 4
	CauseProtoFalselyConstructedMessage    = 6
)

// Cause is a Cause IE.
type Cause struct {
	Group CauseGroup
	Value int // index, extension values count on from the root values
}

var causeRoots = [...]int{3, 7, 1} // root values of each group

const unspecified = "unspecified"

var causeNames = [...][]string{
	{
		unspecified, "requested-item-not-supported", "requested-item-temporarily-not-available",
		"serving-NG-RAN-node-changed", "requested-item-not-supported-on-time",
	},
	{
		"transfer-syntax-error", "abstract-syntax-error-reject", "abstract-syntax-error-ignore-and-notify",
		"message-not-compatible-with-receiver-state", "semantic-error", unspecified,
		"abstract-syntax-error-falsely-constructed-message",
	},
	{unspecified},
}

func (c Cause) String() string {
	group := [...]string{"radioNetwork", "protocol", "misc", "choice-Extension"}[c.Group]
	if c.Group < CauseExtension && c.Value < len(causeNames[c.Group]) {
		return group + ":" + causeNames[c.Group][c.Value]
	}
	return fmt.Sprintf("%s:%d", group, c.Value)
}

func readCause(r *aper.Reader) Cause {
	c := Cause{Group: CauseGroup(r.Constrained(0, 3))}
	if c.Group == CauseExtension {
		readField(r)
		return c
	}
	c.Value = r.Enumerated(causeRoots[c.Group], true)
	return c
}

func writeCause(w *aper.Writer, c Cause) {
	w.Constrained(int64(c.Group), 0, 3)
	w.Enumerated(c.Value, causeRoots[c.Group], true)
}

// readCriticalityDiagnostics skips a CriticalityDiagnostics value: the LMF
// only logs that one was received.
func readCriticalityDiagnostics(r *aper.Reader) {
	ext := r.Bit()
	present := r.Bits(6)
	if present&0x20 != 0 {
		r.Constrained(0, 255)
	}
	if present&0x10 != 0 {
		r.Enumerated(3, false)
	}
	if present&0x08 != 0 {
		r.Enumerated(3, false)
	}
	if present&0x04 != 0 {
		r.Constrained(0, MaxTransactionID)
	}
	if present&0x02 != 0 {
		n := r.Length(1, 256)
		for range n {
			itemExt := r.Bit()
			itemHasExt := r.Bit()
			r.Enumerated(3, false)
			r.Constrained(0, protocolIEIDBits)
			r.Enumerated(2, true)
			if itemHasExt {
				readExtensionContainer(r)
			}
			r.SkipExtensions(itemExt)
		}
	}
	if present&0x01 != 0 {
		readExtensionContainer(r)
	}
	r.SkipExtensions(ext)
}
