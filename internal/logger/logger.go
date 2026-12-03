// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

// Package logger writes the LMF's log/slog records as TossiCore lines (Tossi-libs util/logger): the same columns,
// colours and identity masking as every other TossiCore NF, e.g.
//
//	2026-11-13 09:12:04.511  LMF    NRF       INFO   Registered in the NRF  nf_instance_id=...
//
// A logger's "part" attribute (log.With("part", "nrf")) is the line's category column. Messages start with a
// capital letter, an "err" attribute is written "error", and a SUPI, IMSI, GPSI or MSISDN shows only its last 4
// digits. The LMF's call sites stay plain slog.
package logger

import (
	"context"
	"log/slog"
	"os"
	"runtime"
	"strings"
	"unicode"
	"unicode/utf8"

	tossilog "github.com/TOSSI-Foundation/Tossi-libs/util/logger"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
)

// identityKeys are masked on every line.
var identityKeys = map[string]bool{"supi": true, "imsi": true, "gpsi": true, "msisdn": true}

// New returns the LMF's logger: TossiCore lines on stdout from level up (component LMF, category MAIN), coloured
// only where the TossiCore NFs colour theirs (a terminal, not NO_COLOR).
func New(level slog.Level) *slog.Logger {
	return NewTo(level, zapcore.Lock(os.Stdout), tossilog.ColourWanted())
}

// NewTo is New writing to out, with or without colour (tests).
func NewTo(level slog.Level, out zapcore.WriteSyncer, colour bool) *slog.Logger {
	core := tossilog.NewTossiCore(zapLevel(level), out, colour).With([]zapcore.Field{
		zap.String("component", "LMF"), zap.String("category", "MAIN"),
	})
	return slog.New(&handler{core: core, level: level})
}

type handler struct {
	core  zapcore.Core
	level slog.Level
	group string // the prefix of attribute keys under WithGroup
}

func (h *handler) Enabled(_ context.Context, l slog.Level) bool { return l >= h.level }

func (h *handler) Handle(_ context.Context, r slog.Record) error {
	fields := make([]zapcore.Field, 0, r.NumAttrs())
	r.Attrs(func(a slog.Attr) bool {
		fields = appendAttr(fields, h.group, a)
		return true
	})
	ent := zapcore.Entry{Level: zapLevel(r.Level), Time: r.Time, Message: capital(r.Message)}
	if r.Level >= slog.LevelWarn && r.PC != 0 { // the code location on WARN and ERROR lines, as every NF writes it
		f, _ := runtime.CallersFrames([]uintptr{r.PC}).Next()
		ent.Caller = zapcore.NewEntryCaller(r.PC, f.File, f.Line, true)
	}
	return h.core.Write(ent, fields)
}

func (h *handler) WithAttrs(as []slog.Attr) slog.Handler {
	fields := make([]zapcore.Field, 0, len(as))
	for _, a := range as {
		if a.Key == "part" && h.group == "" { // the category column (the last one given wins)
			fields = append(fields, zap.String("category", strings.ToUpper(a.Value.String())))
			continue
		}
		fields = appendAttr(fields, h.group, a)
	}
	return &handler{core: h.core.With(fields), level: h.level, group: h.group}
}

func (h *handler) WithGroup(name string) slog.Handler {
	if name == "" {
		return h
	}
	g := name
	if h.group != "" {
		g = h.group + "." + name
	}
	return &handler{core: h.core, level: h.level, group: g}
}

// appendAttr adds one slog attribute as zap fields: a group's attributes flattened as group.key, identities masked.
func appendAttr(fields []zapcore.Field, group string, a slog.Attr) []zapcore.Field {
	a.Value = a.Value.Resolve()
	if a.Equal(slog.Attr{}) {
		return fields
	}
	key := a.Key
	if key == "err" {
		key = "error"
	}
	if group != "" && key != "" {
		key = group + "." + key
	} else if key == "" {
		key = group
	}
	if a.Value.Kind() == slog.KindGroup {
		for _, ga := range a.Value.Group() {
			fields = appendAttr(fields, key, ga)
		}
		return fields
	}
	if identityKeys[strings.ToLower(a.Key)] {
		return append(fields, zap.String(key, mask(a.Value.String())))
	}
	switch a.Value.Kind() {
	case slog.KindString:
		return append(fields, zap.String(key, a.Value.String()))
	case slog.KindInt64:
		return append(fields, zap.Int64(key, a.Value.Int64()))
	case slog.KindUint64:
		return append(fields, zap.Uint64(key, a.Value.Uint64()))
	case slog.KindFloat64:
		return append(fields, zap.Float64(key, a.Value.Float64()))
	case slog.KindBool:
		return append(fields, zap.Bool(key, a.Value.Bool()))
	case slog.KindDuration:
		return append(fields, zap.Duration(key, a.Value.Duration()))
	case slog.KindTime:
		return append(fields, zap.Time(key, a.Value.Time()))
	}
	if err, ok := a.Value.Any().(error); ok {
		return append(fields, zap.String(key, err.Error()))
	}
	return append(fields, zap.Any(key, a.Value.Any()))
}

// mask shows an identity's last 4 characters only, as the other NFs do ("-" for none).
func mask(s string) string {
	switch {
	case s == "":
		return "-"
	case len(s) <= 4:
		return "***"
	}
	return "***" + s[len(s)-4:]
}

// capital starts a message with a capital letter, as TossiCore messages do ("location determined" ->
// "Location determined"); one that starts otherwise (a number, "UL-AoA") stays as it is.
func capital(s string) string {
	r, n := utf8.DecodeRuneInString(s)
	if n == 0 || !unicode.IsLower(r) {
		return s
	}
	return string(unicode.ToUpper(r)) + s[n:]
}

func zapLevel(l slog.Level) zapcore.Level {
	switch {
	case l >= slog.LevelError:
		return zapcore.ErrorLevel
	case l >= slog.LevelWarn:
		return zapcore.WarnLevel
	case l >= slog.LevelInfo:
		return zapcore.InfoLevel
	}
	return zapcore.DebugLevel
}
