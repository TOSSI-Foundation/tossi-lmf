// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package sbi

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"
)

// A TCP probe on the TLS port is DEBUG; any other server error stays WARN.
func TestServerErrorsQuietOnlyForAProbe(t *testing.T) {
	var buf bytes.Buffer
	w := serverErrors{slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))}
	w.Write([]byte("http: TLS handshake error from 10.0.0.9:51234: EOF\n"))
	w.Write([]byte("http: TLS handshake error from 10.0.0.9:51235: remote error: tls: bad certificate\n"))
	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	if len(lines) != 2 || !strings.Contains(lines[0], "level=DEBUG") || !strings.Contains(lines[1], "level=WARN") {
		t.Fatalf("want DEBUG then WARN, got:\n%s", buf.String())
	}
}
