// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

// Package lpp encodes and decodes the LTE Positioning Protocol (TS 37.355
// v18.7.0) messages the LMF exchanges with the UE for NR Multi-RTT: the
// capability transfer, the DL-PRS assistance data, the location information
// transfer with the Rel-18 NTN measurements, abort, error and the control
// plane acknowledgement (clause 4.3.3). Other methods and other bodies are
// recognised but not decoded.
package lpp

import (
	"errors"
	"fmt"

	"github.com/TOSSI-Foundation/tossi-lmf/internal/uper"
)

// ErrUnsupported means an LPP element the LMF does not decode, in a place
// where it cannot be skipped.
var ErrUnsupported = errors.New("lpp: not supported")

// Initiator of an LPP transaction (clause 6.2).
type Initiator int

const (
	InitiatorLocationServer Initiator = iota
	InitiatorTargetDevice
)

// TransactionID is an LPP-TransactionID (clause 6.2).
type TransactionID struct {
	Initiator Initiator
	Number    int // 0..255
}

// Acknowledgement is the control plane acknowledgement (clause 4.3.3).
type Acknowledgement struct {
	Requested bool
	Indicator *int // sequence number acknowledged
}

// Message is an LPP-Message (clause 6.2). Body is one of the body types of
// this package, or nil for an acknowledgement only.
type Message struct {
	Transaction    *TransactionID
	EndTransaction bool
	SequenceNumber *int
	Ack            *Acknowledgement
	Body           any
}

// Body indices in LPP-MessageBody c1 (clause 6.2).
const (
	bodyRequestCapabilities = iota
	bodyProvideCapabilities
	bodyRequestAssistanceData
	bodyProvideAssistanceData
	bodyRequestLocationInformation
	bodyProvideLocationInformation
	bodyAbort
	bodyError
	bodyAlternatives = 16
)

// Unrecognised is a body this package does not decode.
type Unrecognised struct {
	Index int // LPP-MessageBody c1 index, -1 for messageClassExtension
	Name  string
}

// RequestAssistanceData is recognised only: its content is not decoded.
type RequestAssistanceData struct{}

// Abort is an Abort (clause 6.3.8).
type Abort struct {
	Cause *int // abortCause: 0 undefined, 1 stopPeriodicReporting, 2 targetDeviceAbort, 3 networkAbort
}

// Error is an Error (clause 6.3.9).
type Error struct {
	Cause *int // errorCause: 0 undefined, 1 header, 2 body, 3 epdu, 4 incorrectDataValue
}

// Name returns the name of a body for logs.
func Name(body any) string {
	switch b := body.(type) {
	case nil:
		return "acknowledgement"
	case *RequestCapabilities:
		return "requestCapabilities"
	case *ProvideCapabilities:
		return "provideCapabilities"
	case *RequestAssistanceData:
		return "requestAssistanceData"
	case *ProvideAssistanceData:
		return "provideAssistanceData"
	case *RequestLocationInformation:
		return "requestLocationInformation"
	case *ProvideLocationInformation:
		return "provideLocationInformation"
	case *Abort:
		return "abort"
	case *Error:
		return "error"
	case *Unrecognised:
		return b.Name
	}
	return fmt.Sprintf("%T", body)
}

var bodyNames = [...]string{"requestCapabilities", "provideCapabilities", "requestAssistanceData", "provideAssistanceData", "requestLocationInformation", "provideLocationInformation", "abort", "error"}

// Encode returns the LPP PDU.
func Encode(m *Message) ([]byte, error) {
	return uper.Encode(func(w *uper.Writer) {
		w.Bit(m.Transaction != nil)
		w.Bit(m.SequenceNumber != nil)
		w.Bit(m.Ack != nil)
		w.Bit(m.Body != nil)
		if t := m.Transaction; t != nil {
			w.Bit(false) // extension bit of LPP-TransactionID
			w.Enumerated(int(t.Initiator), 2, true)
			w.Constrained(int64(t.Number), 0, 255)
		}
		w.Bit(m.EndTransaction)
		if m.SequenceNumber != nil {
			w.Constrained(int64(*m.SequenceNumber), 0, 255)
		}
		if a := m.Ack; a != nil {
			w.Bit(a.Indicator != nil)
			w.Bit(a.Requested)
			if a.Indicator != nil {
				w.Constrained(int64(*a.Indicator), 0, 255)
			}
		}
		if m.Body != nil {
			encodeBody(w, m.Body)
		}
	})
}

func encodeBody(w *uper.Writer, body any) {
	var index int
	switch body.(type) {
	case *RequestCapabilities:
		index = bodyRequestCapabilities
	case *ProvideAssistanceData:
		index = bodyProvideAssistanceData
	case *RequestLocationInformation:
		index = bodyRequestLocationInformation
	case *ProvideLocationInformation:
		index = bodyProvideLocationInformation
	case *Abort:
		index = bodyAbort
	case *Error:
		index = bodyError
	default:
		w.Fail(fmt.Errorf("%w: encoding %T", ErrUnsupported, body))
		return
	}
	w.Choice(0, 2, false) // c1
	w.Constrained(int64(index), 0, bodyAlternatives-1)
	if index == bodyError {
		w.Choice(0, 2, false) // error-r9
	} else {
		w.Choice(0, 2, false) // criticalExtensions c1
		w.Choice(0, 4, false) // the -r9 IEs
	}
	switch b := body.(type) {
	case *RequestCapabilities:
		b.encode(w)
	case *ProvideAssistanceData:
		b.encode(w)
	case *RequestLocationInformation:
		b.encode(w)
	case *ProvideLocationInformation:
		b.encode(w)
	case *Abort:
		w.Bit(false) // no extension
		w.Bit(b.Cause != nil)
		if b.Cause != nil {
			w.Enumerated(*b.Cause, 4, true)
		}
	case *Error:
		w.Bit(false)
		w.Bit(b.Cause != nil)
		if b.Cause != nil {
			w.Enumerated(*b.Cause, 5, true)
		}
	}
}

// Decode reads an LPP PDU.
func Decode(b []byte) (*Message, error) {
	r := uper.NewReader(b)
	m := &Message{}
	hasTransaction, hasSequence, hasAck, hasBody := r.Bit(), r.Bit(), r.Bit(), r.Bit()
	if hasTransaction {
		ext := r.Bit()
		m.Transaction = &TransactionID{Initiator: Initiator(r.Enumerated(2, true)), Number: int(r.Constrained(0, 255))}
		r.Extensions(ext)
	}
	m.EndTransaction = r.Bit()
	if hasSequence {
		v := int(r.Constrained(0, 255))
		m.SequenceNumber = &v
	}
	if hasAck {
		hasIndicator := r.Bit()
		m.Ack = &Acknowledgement{Requested: r.Bit()}
		if hasIndicator {
			v := int(r.Constrained(0, 255))
			m.Ack.Indicator = &v
		}
	}
	if r.Err() != nil {
		return nil, fmt.Errorf("lpp header: %w", r.Err())
	}
	if !hasBody {
		return m, nil
	}
	body, err := decodeBody(r)
	if err != nil {
		return m, err
	}
	m.Body = body
	return m, nil
}

func decodeBody(r *uper.Reader) (any, error) {
	if c, _ := r.Choice(2, false); c == 1 {
		return &Unrecognised{Index: -1, Name: "messageClassExtension"}, nil
	}
	index := int(r.Constrained(0, bodyAlternatives-1))
	if r.Err() != nil {
		return nil, fmt.Errorf("lpp body: %w", r.Err())
	}
	if index > bodyError {
		return &Unrecognised{Index: index, Name: fmt.Sprintf("spare%d", bodyAlternatives-1-index)}, nil
	}
	name := bodyNames[index]
	// criticalExtensions: c1 then the -r9 IEs; criticalExtensionsFuture and
	// the spares are later versions this LMF does not know.
	if index == bodyError {
		if c, _ := r.Choice(2, false); c != 0 {
			return &Unrecognised{Index: index, Name: name + " (criticalExtensionsFuture)"}, nil
		}
	} else {
		c, _ := r.Choice(2, false)
		if c != 0 || r.Constrained(0, 3) != 0 {
			return &Unrecognised{Index: index, Name: name + " (later version)"}, nil
		}
	}
	var (
		body any
		err  error
	)
	switch index {
	case bodyProvideCapabilities:
		body, err = decodeProvideCapabilities(r)
	case bodyRequestAssistanceData:
		body = &RequestAssistanceData{}
	case bodyProvideLocationInformation:
		body, err = decodeProvideLocationInformation(r)
	case bodyAbort:
		ext := r.Bit() // epdu-Abort, not used
		a := &Abort{}
		if r.Bit() {
			v := r.Enumerated(4, true)
			a.Cause = &v
		}
		r.Extensions(ext)
		body = a
	case bodyError:
		ext := r.Bit()
		e := &Error{}
		if r.Bit() {
			v := r.Enumerated(5, true)
			e.Cause = &v
		}
		r.Extensions(ext)
		body = e
	default:
		body = &Unrecognised{Index: index, Name: name}
	}
	if err == nil && r.Err() != nil {
		err = r.Err()
	}
	if err != nil {
		return body, fmt.Errorf("lpp %s: %w", name, err)
	}
	return body, nil
}

// encodeGroup returns the complete encoding of an extension addition group.
func encodeGroup(w *uper.Writer, f func(*uper.Writer)) []byte {
	g, err := uper.Encode(f)
	if err != nil {
		w.Fail(err)
		return nil
	}
	return g
}

// rootPresent reads the presence bits of n root components.
func rootPresent(r *uper.Reader, n int) []bool {
	p := make([]bool, n)
	for i := range p {
		p[i] = r.Bit()
	}
	return p
}
