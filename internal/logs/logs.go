// Package logs writes arbetern's log: one structured event a line, with attribute keys that mean the same in every package.
package logs

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"slices"
	"strings"
)

// The formats a log can be written in.
const (
	FormatJSON = "json"
	FormatText = "text"
)

// The variables a process reads its log settings from.
const (
	EnvFormat = "LOG_FORMAT"
	EnvLevel  = "LOG_LEVEL"
)

// Options are the log settings of one process.
type Options struct {
	// Format is FormatJSON or FormatText; empty is FormatJSON.
	Format string
	// Level is debug, info, warn or error; empty is info.
	Level string
}

// FromEnv reads the log settings from the environment.
func FromEnv() Options {
	return Options{Format: os.Getenv(EnvFormat), Level: os.Getenv(EnvLevel)}
}

var levels = map[string]slog.Level{"debug": slog.LevelDebug, "info": slog.LevelInfo, "warn": slog.LevelWarn, "error": slog.LevelError}

func (o Options) normalize() (Options, error) {
	out := Options{Format: strings.ToLower(strings.TrimSpace(o.Format)), Level: strings.ToLower(strings.TrimSpace(o.Level))}
	var errs []error
	switch out.Format {
	case FormatJSON, FormatText:
	case "":
		out.Format = FormatJSON
	default:
		out.Format = FormatJSON
		errs = append(errs, fmt.Errorf("invalid %s %q: must be %s or %s", EnvFormat, o.Format, FormatJSON, FormatText))
	}
	if _, known := levels[out.Level]; !known {
		if out.Level != "" {
			errs = append(errs, fmt.Errorf("invalid %s %q: must be debug, info, warn or error", EnvLevel, o.Level))
		}
		out.Level = "info"
	}
	return out, errors.Join(errs...)
}

// Setup makes every logger of the process write to w as o says and returns the settings in effect; a setting it cannot read becomes the default and the error.
func Setup(w io.Writer, o Options) (Options, error) {
	o, err := o.normalize()
	opts := &slog.HandlerOptions{Level: levels[o.Level]}
	var h slog.Handler = slog.NewJSONHandler(w, opts)
	if o.Format == FormatText {
		h = slog.NewTextHandler(w, opts)
	}
	slog.SetDefault(slog.New(h))
	return o, err
}

// For returns the logger of one component; one made before Setup still writes as Setup says.
func For(component string) *slog.Logger {
	return slog.New(deferred{}).With(ComponentAttr(component))
}

// Fatal logs an error and ends the process.
func Fatal(l *slog.Logger, msg string, attrs ...slog.Attr) {
	l.LogAttrs(context.Background(), slog.LevelError, msg, attrs...)
	os.Exit(1)
}

// deferred looks up the default handler at each event, which lets a logger made before Setup follow it.
type deferred struct {
	steps []func(slog.Handler) slog.Handler
}

func (d deferred) Enabled(ctx context.Context, level slog.Level) bool {
	return slog.Default().Handler().Enabled(ctx, level)
}

func (d deferred) Handle(ctx context.Context, r slog.Record) error {
	h := slog.Default().Handler()
	for _, step := range d.steps {
		h = step(h)
	}
	return h.Handle(ctx, r)
}

func (d deferred) WithAttrs(attrs []slog.Attr) slog.Handler {
	return d.with(func(h slog.Handler) slog.Handler { return h.WithAttrs(attrs) })
}

func (d deferred) WithGroup(name string) slog.Handler {
	return d.with(func(h slog.Handler) slog.Handler { return h.WithGroup(name) })
}

func (d deferred) with(step func(slog.Handler) slog.Handler) deferred {
	return deferred{steps: append(slices.Clip(d.steps), step)}
}

// Replacing returns a handler that passes every text of an event through replace before h writes it.
func Replacing(h slog.Handler, replace func(string) string) slog.Handler {
	return replacing{next: h, replace: replace}
}

type replacing struct {
	next    slog.Handler
	replace func(string) string
}

func (h replacing) Enabled(ctx context.Context, level slog.Level) bool {
	return h.next.Enabled(ctx, level)
}

func (h replacing) Handle(ctx context.Context, r slog.Record) error {
	out := slog.NewRecord(r.Time, r.Level, h.replace(r.Message), r.PC)
	r.Attrs(func(a slog.Attr) bool {
		out.AddAttrs(h.attr(a))
		return true
	})
	return h.next.Handle(ctx, out)
}

func (h replacing) WithAttrs(attrs []slog.Attr) slog.Handler {
	replaced := make([]slog.Attr, len(attrs))
	for i, a := range attrs {
		replaced[i] = h.attr(a)
	}
	return replacing{next: h.next.WithAttrs(replaced), replace: h.replace}
}

func (h replacing) WithGroup(name string) slog.Handler {
	return replacing{next: h.next.WithGroup(name), replace: h.replace}
}

func (h replacing) attr(a slog.Attr) slog.Attr {
	switch v := a.Value.Resolve(); v.Kind() {
	case slog.KindString:
		a.Value = slog.StringValue(h.replace(v.String()))
	case slog.KindGroup:
		members := v.Group()
		replaced := make([]slog.Attr, len(members))
		for i, m := range members {
			replaced[i] = h.attr(m)
		}
		a.Value = slog.GroupValue(replaced...)
	case slog.KindAny:
		if err, ok := v.Any().(error); ok {
			a.Value = slog.StringValue(h.replace(err.Error()))
		}
	}
	return a
}
