// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package sbi

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"strings"
)

// Part is one binary part of a multipart/related body (TS 29.500 clause
// 6.1.2.2.2, RFC 2387), referenced from the JSON root by Content-ID.
type Part struct {
	ContentID   string
	ContentType string
	Data        []byte
}

// EncodeMultipart builds a multipart/related body with the JSON root first
// and the binary parts after it. It returns the Content-Type header value.
func EncodeMultipart(root []byte, parts ...Part) (body []byte, contentType string, err error) {
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	header := textproto.MIMEHeader{}
	header.Set("Content-Type", ContentJSON)
	pw, err := w.CreatePart(header)
	if err != nil {
		return nil, "", err
	}
	if _, err := pw.Write(root); err != nil {
		return nil, "", err
	}
	for _, p := range parts {
		header := textproto.MIMEHeader{}
		header.Set("Content-Type", p.ContentType)
		header.Set("Content-Id", p.ContentID)
		pw, err := w.CreatePart(header)
		if err != nil {
			return nil, "", err
		}
		if _, err := pw.Write(p.Data); err != nil {
			return nil, "", err
		}
	}
	if err := w.Close(); err != nil {
		return nil, "", err
	}
	contentType = mime.FormatMediaType(ContentMultipart, map[string]string{
		"boundary": w.Boundary(),
		"type":     ContentJSON,
	})
	return buf.Bytes(), contentType, nil
}

// Message is a decoded request body: the JSON root and the binary parts by
// Content-ID.
type Message struct {
	JSON  []byte
	Parts map[string]Part
}

// Binary returns the part referenced by a RefToBinaryData contentId.
func (m *Message) Binary(contentID string) ([]byte, bool) {
	p, ok := m.Parts[normalizeContentID(contentID)]
	return p.Data, ok
}

// ReadMessage reads a request body that is either plain JSON or
// multipart/related. In a multipart body the root is the part named by the
// "start" parameter, else the first part (RFC 2387 clause 3.2).
func ReadMessage(r *http.Request) (*Message, *Problem) {
	mediaType, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil {
		return nil, UnsupportedMediaType(r.Header.Get("Content-Type"))
	}
	body := http.MaxBytesReader(nil, r.Body, MaxBodyBytes)
	switch mediaType {
	case ContentJSON:
		raw, err := io.ReadAll(body)
		if err != nil {
			return nil, InvalidMsgFormat(err.Error())
		}
		return &Message{JSON: raw, Parts: map[string]Part{}}, nil
	case ContentMultipart:
		m, err := decodeMultipart(body, params)
		if err != nil {
			return nil, InvalidMsgFormat(err.Error())
		}
		return m, nil
	}
	return nil, UnsupportedMediaType(mediaType)
}

func decodeMultipart(body io.Reader, params map[string]string) (*Message, error) {
	if params["boundary"] == "" {
		return nil, errors.New("multipart body without boundary")
	}
	start := normalizeContentID(params["start"])
	reader := multipart.NewReader(body, params["boundary"])
	m := &Message{Parts: map[string]Part{}}
	first := true
	for {
		part, err := reader.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		data, err := io.ReadAll(part)
		if err != nil {
			return nil, err
		}
		id := normalizeContentID(part.Header.Get("Content-Id"))
		contentType, _, err := mime.ParseMediaType(part.Header.Get("Content-Type"))
		if err != nil && !errors.Is(err, mime.ErrInvalidMediaParameter) {
			return nil, fmt.Errorf("part content type: %w", err)
		}
		isRoot := (start != "" && id == start) || (start == "" && first)
		first = false
		if isRoot {
			if contentType != ContentJSON {
				return nil, fmt.Errorf("root part is %q, not JSON", contentType)
			}
			m.JSON = data
			continue
		}
		if id == "" {
			return nil, errors.New("binary part without Content-ID")
		}
		m.Parts[id] = Part{ContentID: id, ContentType: contentType, Data: data}
	}
	if m.JSON == nil {
		return nil, errors.New("no JSON root part")
	}
	return m, nil
}

// normalizeContentID strips the angle brackets RFC 2392 allows around a
// Content-ID, so header values and contentId references compare equal.
func normalizeContentID(id string) string {
	return strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(id), "<"), ">")
}
