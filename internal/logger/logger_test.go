// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package logger

import (
	"bytes"
	"errors"
	"log/slog"
	"regexp"
	"strings"
	"testing"

	"go.uber.org/zap/zapcore"
)

type buf struct{ bytes.Buffer }

func (b *buf) Sync() error { return nil }

func TestALineIsATossiCoreLine(t *testing.T) {
	var out buf
	log := NewTo(slog.LevelInfo, &out, false)
	nrf := log.With("part", "nrf")
	nrf.Info("registered in the NRF", "nfInstanceId", "c0ffee", "supi", "imsi-001010100007488")
	nrf.Warn("heartbeat failed", "err", errors.New("connection refused"))
	log.Debug("not shown below INFO")

	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("%d lines, want 2:\n%s", len(lines), out.String())
	}
	// 2026-11-13 09:12:04.511  LMF    NRF       INFO   Registered in the NRF  nfInstanceId=c0ffee supi=***7488
	if !regexp.MustCompile(`^\d{4}-\d\d-\d\d \d\d:\d\d:\d\d\.\d{3}  LMF +NRF +INFO +Registered in the NRF`).MatchString(lines[0]) {
		t.Fatalf("not a TossiCore line: %q", lines[0])
	}
	if !strings.Contains(lines[0], "supi=***7488") || strings.Contains(lines[0], "0010101000074") {
		t.Fatalf("identity not masked: %q", lines[0])
	}
	if !strings.Contains(lines[1], "WARN") || !strings.Contains(lines[1], `error="connection refused"`) ||
		!strings.Contains(lines[1], "logger_test.go") {
		t.Fatalf("warn line: %q (want the error key and the code location)", lines[1])
	}
}

func TestGroupsAndTheDefaultCategory(t *testing.T) {
	var out buf
	log := NewTo(slog.LevelDebug, &out, false)
	log.WithGroup("trp").Info("UL-AoA estimate", "id", 3, slog.Group("pos", "lat", 28.6))
	line := out.String()
	if !strings.Contains(line, "  LMF    MAIN") || !strings.Contains(line, "UL-AoA estimate") ||
		!strings.Contains(line, "trp.id=3") || !strings.Contains(line, "trp.pos.lat=28.6") {
		t.Fatalf("line: %q", line)
	}
	if zapLevel(slog.LevelError) != zapcore.ErrorLevel || capital("") != "" || mask("") != "-" {
		t.Fatal("helpers")
	}
}
