// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

// Package sbi holds the HTTP/2 plumbing of the service based interface
// (TS 29.500): server, client, JSON and problem details.
package sbi

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	stdlog "log"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"os"
	"reflect"
	"strings"
	"time"

	"github.com/TOSSI-Foundation/Tossi-libs/openapi/models"
)

// Media types of TS 29.500 clause 5.4 and TS 29.502/29.518.
const (
	ContentJSON        = "application/json"
	ContentProblemJSON = "application/problem+json"
	ContentPatchJSON   = "application/json-patch+json"
	ContentNAS         = "application/vnd.3gpp.5gnas"
	ContentNGAP        = "application/vnd.3gpp.ngap"
	ContentMultipart   = "multipart/related"
)

// MaxBodyBytes bounds a request or response body.
const MaxBodyBytes = 1 << 20

// NewServer returns an HTTP server speaking HTTP/2 (TS 29.500 clause 5.2.1),
// with prior knowledge over cleartext TCP and through ALPN over TLS.
// HTTP/1.1 stays enabled for tools such as curl without --http2.
func NewServer(addr string, handler http.Handler, log *slog.Logger) *http.Server {
	protocols := new(http.Protocols)
	protocols.SetHTTP1(true)
	protocols.SetHTTP2(true)
	protocols.SetUnencryptedHTTP2(true)
	return &http.Server{
		Addr:              addr,
		Handler:           handler,
		Protocols:         protocols,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       2 * time.Minute,
		ErrorLog:          stdlog.New(serverErrors{log}, "", 0),
	}
}

// serverErrors writes the HTTP server's own error lines at WARN, except a TLS handshake that ends before it starts
// (EOF): that is a TCP health probe opening and closing the TLS port — Kubernetes' readiness and liveness probes, every
// 10 s each — and it is DEBUG (live 2026-11-18: 720 WARN lines an hour, nothing else in the LMF's log).
type serverErrors struct{ log *slog.Logger }

func (w serverErrors) Write(p []byte) (int, error) {
	msg := strings.TrimSpace(string(p))
	if strings.Contains(msg, "TLS handshake error") && strings.HasSuffix(msg, ": EOF") {
		w.log.Debug(msg)
	} else {
		w.log.Warn(msg)
	}
	return len(p), nil
}

// ClientTLS returns the client TLS configuration (TLS 1.2 or later, TS 33.210
// profile). caFile, when set, is a PEM bundle that replaces the system roots.
func ClientTLS(caFile string) (*tls.Config, error) {
	cfg := &tls.Config{MinVersion: tls.VersionTLS12}
	if caFile == "" {
		return cfg, nil
	}
	pem, err := os.ReadFile(caFile)
	if err != nil {
		return nil, fmt.Errorf("CA bundle: %w", err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(pem) {
		return nil, fmt.Errorf("CA bundle %s: no PEM certificate", caFile)
	}
	cfg.RootCAs = pool
	return cfg, nil
}

// NewClient returns an HTTP/2 only client: prior knowledge for http URIs and
// ALPN h2 for https URIs (TS 29.500 clause 5.2.1).
func NewClient(tlsConfig *tls.Config) *http.Client {
	protocols := new(http.Protocols)
	protocols.SetHTTP2(true)
	protocols.SetUnencryptedHTTP2(true)
	transport := &http.Transport{
		Protocols:           protocols,
		TLSClientConfig:     tlsConfig,
		DialContext:         (&net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		MaxIdleConnsPerHost: 4,
		IdleConnTimeout:     90 * time.Second,
	}
	return &http.Client{Transport: transport}
}

// mapper is implemented by the generated models. ToMap leaves out every
// attribute that is not set, where encoding/json on the struct can write
// null for an absent nullable attribute or Go names for untagged fields.
type mapper interface {
	ToMap() (map[string]any, error)
}

// Marshal encodes a body with the attribute names and presence rules of the
// OpenAPI definitions. ToMap is applied at every level, so a nested model
// without its own MarshalJSON is encoded correctly too.
func Marshal(v any) ([]byte, error) {
	n, err := normalize(v)
	if err != nil {
		return nil, err
	}
	return json.Marshal(n)
}

func normalize(v any) (any, error) {
	if v == nil {
		return nil, nil
	}
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Pointer, reflect.Interface:
		if rv.IsNil() {
			return nil, nil
		}
	}
	if m, ok := v.(mapper); ok {
		fields, err := m.ToMap()
		if err != nil {
			return nil, err
		}
		return normalizeMap(reflect.ValueOf(fields))
	}
	if _, ok := v.(json.Marshaler); ok {
		return v, nil
	}
	switch rv.Kind() {
	case reflect.Pointer:
		return normalize(rv.Elem().Interface())
	case reflect.Map:
		if rv.Type().Key().Kind() == reflect.String {
			return normalizeMap(rv)
		}
	case reflect.Slice, reflect.Array:
		if rv.Type().Elem().Kind() == reflect.Uint8 {
			return v, nil // []byte is base64 in JSON
		}
		if rv.Kind() == reflect.Slice && rv.IsNil() {
			return v, nil
		}
		out := make([]any, rv.Len())
		for i := range out {
			n, err := normalize(rv.Index(i).Interface())
			if err != nil {
				return nil, err
			}
			out[i] = n
		}
		return out, nil
	}
	return v, nil
}

func normalizeMap(rv reflect.Value) (any, error) {
	if rv.IsNil() {
		return nil, nil
	}
	out := make(map[string]any, rv.Len())
	iter := rv.MapRange()
	for iter.Next() {
		n, err := normalize(iter.Value().Interface())
		if err != nil {
			return nil, err
		}
		out[iter.Key().String()] = n
	}
	return out, nil
}

// WriteJSON writes a JSON response.
func WriteJSON(w http.ResponseWriter, status int, body any) {
	raw, err := Marshal(body)
	if err != nil {
		WriteProblem(w, SystemFailure("encode response: "+err.Error()))
		return
	}
	w.Header().Set("Content-Type", ContentJSON)
	w.WriteHeader(status)
	write(w, raw)
}

// write sends a body. A failed write means the peer went away; the request
// is over either way.
func write(w http.ResponseWriter, raw []byte) {
	if _, err := w.Write(raw); err != nil {
		return
	}
}

// Problem is an error answer carried as ProblemDetails (TS 29.571 clause
// 5.2.4.1).
type Problem struct {
	Status int
	Title  string
	Cause  string
	Detail string
	// InvalidParams names the attributes at fault for 400 answers.
	InvalidParams []models.InvalidParam
}

func (p *Problem) Error() string {
	if p.Detail != "" {
		return fmt.Sprintf("%d %s: %s", p.Status, p.Cause, p.Detail)
	}
	return fmt.Sprintf("%d %s", p.Status, p.Cause)
}

// Details returns the ProblemDetails body.
func (p *Problem) Details() models.ProblemDetails {
	var d models.ProblemDetails
	d.SetStatus(int32(p.Status))
	if p.Title != "" {
		d.SetTitle(p.Title)
	} else {
		d.SetTitle(http.StatusText(p.Status))
	}
	if p.Cause != "" {
		d.SetCause(p.Cause)
	}
	if p.Detail != "" {
		d.SetDetail(p.Detail)
	}
	if len(p.InvalidParams) > 0 {
		d.SetInvalidParams(p.InvalidParams)
	}
	return d
}

// WriteProblem writes a ProblemDetails answer.
func WriteProblem(w http.ResponseWriter, p *Problem) {
	raw, err := Marshal(p.Details())
	if err != nil {
		raw = []byte(`{"status":500,"cause":"SYSTEM_FAILURE"}`)
		p = &Problem{Status: http.StatusInternalServerError}
	}
	w.Header().Set("Content-Type", ContentProblemJSON)
	w.WriteHeader(p.Status)
	write(w, raw)
}

// Protocol and application errors of TS 29.500 clause 5.2.7.2 used by
// several operations.
func MalformedRequest(detail string) *Problem {
	return &Problem{Status: http.StatusBadRequest, Cause: "MANDATORY_IE_INCORRECT", Detail: detail}
}

func InvalidMsgFormat(detail string) *Problem {
	return &Problem{Status: http.StatusBadRequest, Cause: "INVALID_MSG_FORMAT", Detail: detail}
}

func MandatoryIEMissing(param string) *Problem {
	return &Problem{
		Status: http.StatusBadRequest, Cause: "MANDATORY_IE_MISSING", Detail: param + " is missing",
		InvalidParams: []models.InvalidParam{{Param: "/" + param}},
	}
}

func UnsupportedMediaType(got string) *Problem {
	return &Problem{Status: http.StatusUnsupportedMediaType, Cause: "UNSUPPORTED_MEDIA_TYPE", Detail: got}
}

func SystemFailure(detail string) *Problem {
	return &Problem{Status: http.StatusInternalServerError, Cause: "SYSTEM_FAILURE", Detail: detail}
}

// ReadJSON reads a JSON request body into v. It returns a Problem fit for
// the answer when the body is not JSON or cannot be decoded.
func ReadJSON(r *http.Request, v any) *Problem {
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != ContentJSON {
		return UnsupportedMediaType(r.Header.Get("Content-Type"))
	}
	raw, err := io.ReadAll(http.MaxBytesReader(nil, r.Body, MaxBodyBytes))
	if err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			return &Problem{Status: http.StatusRequestEntityTooLarge, Cause: "INVALID_MSG_FORMAT", Detail: "body too large"}
		}
		return InvalidMsgFormat(err.Error())
	}
	if err := json.Unmarshal(raw, v); err != nil {
		return InvalidMsgFormat(err.Error())
	}
	return nil
}

// RemoteError is a non 2xx answer of a peer NF.
type RemoteError struct {
	Status  int
	Problem *models.ProblemDetails // nil when the body was not ProblemDetails
}

func (e *RemoteError) Error() string {
	if e.Problem != nil && e.Problem.GetCause() != "" {
		return fmt.Sprintf("peer answered %d %s", e.Status, e.Problem.GetCause())
	}
	return fmt.Sprintf("peer answered %d", e.Status)
}

// Cause returns the ProblemDetails cause of err if err is a RemoteError.
func Cause(err error) string {
	var remote *RemoteError
	if errors.As(err, &remote) && remote.Problem != nil {
		return remote.Problem.GetCause()
	}
	return ""
}

// Do sends a request with an optional body and decodes a JSON answer into
// out when out is not nil. Answers outside 2xx become a RemoteError; any
// other error means the peer was not reached or its answer was unreadable.
func Do(ctx context.Context, client *http.Client, method, uri, contentType string, body []byte, out any) error {
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, uri, reader)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", contentType)
	}
	req.Header.Set("Accept", ContentJSON+", "+ContentProblemJSON)
	rsp, err := client.Do(req)
	if err != nil {
		return err
	}
	raw, err := io.ReadAll(io.LimitReader(rsp.Body, MaxBodyBytes))
	if closeErr := rsp.Body.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return fmt.Errorf("read answer: %w", err)
	}
	if rsp.StatusCode < 200 || rsp.StatusCode > 299 {
		remote := &RemoteError{Status: rsp.StatusCode}
		var problem models.ProblemDetails
		if len(raw) > 0 && json.Unmarshal(raw, &problem) == nil {
			remote.Problem = &problem
		}
		return remote
	}
	if out != nil && len(raw) > 0 {
		if err := json.Unmarshal(raw, out); err != nil {
			return fmt.Errorf("decode answer: %w", err)
		}
	}
	return nil
}

// Unreached reports whether err means the peer gave no HTTP answer at all.
func Unreached(err error) bool {
	var remote *RemoteError
	return err != nil && !errors.As(err, &remote)
}

// ProblemHandler serves mux and answers requests that match no route with
// ProblemDetails (TS 29.500 clause 5.2.7): 405 with Allow when the path
// exists for other methods, else 404 RESOURCE_URI_STRUCTURE_NOT_FOUND.
func ProblemHandler(mux *http.ServeMux) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, pattern := mux.Handler(r); pattern != "" {
			mux.ServeHTTP(w, r)
			return
		}
		var allow []string
		for _, m := range []string{http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete} {
			probe := r.Clone(r.Context())
			probe.Method = m
			if _, pattern := mux.Handler(probe); pattern != "" {
				allow = append(allow, m)
			}
		}
		if len(allow) > 0 {
			w.Header().Set("Allow", strings.Join(allow, ", "))
			WriteProblem(w, &Problem{Status: http.StatusMethodNotAllowed, Title: "Method Not Allowed", Detail: r.Method + " " + r.URL.Path})
			return
		}
		WriteProblem(w, &Problem{Status: http.StatusNotFound, Title: "Not Found", Cause: "RESOURCE_URI_STRUCTURE_NOT_FOUND", Detail: r.URL.Path})
	})
}
