package logging

import (
	"context"
	"errors"
	"log/slog"

	"github.com/rs/zerolog"
	slogzerolog "github.com/samber/slog-zerolog/v2"
	"go.mau.fi/zerozap"
	"go.uber.org/zap"
)

func Slog(base zerolog.Logger, level zerolog.Level) *slog.Logger {
	translatedLevel := slog.LevelDebug
	for sl, zl := range slogzerolog.LogLevels {
		if zl == level {
			translatedLevel = sl
			break
		}
	}
	return slog.New(canceledHandler{slogzerolog.Option{
		Level:  translatedLevel,
		Logger: &base,
	}.NewZerologHandler()})
}

// canceledHandler logs errors caused by a canceled context at the debug level.
// Libraries, such as go-workflows, log these as errors when the server shuts
// down. It only checks attributes passed to the logging call, not ones added
// with With, so errors logged that way keep their level.
type canceledHandler struct {
	slog.Handler
}

func (h canceledHandler) Handle(ctx context.Context, r slog.Record) error {
	if r.Level > slog.LevelDebug && hasCanceledErr(r) {
		if !h.Enabled(ctx, slog.LevelDebug) {
			return nil
		}
		r.Level = slog.LevelDebug
	}
	return h.Handler.Handle(ctx, r)
}

func (h canceledHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return canceledHandler{h.Handler.WithAttrs(attrs)}
}

func (h canceledHandler) WithGroup(name string) slog.Handler {
	return canceledHandler{h.Handler.WithGroup(name)}
}

func hasCanceledErr(r slog.Record) bool {
	var canceled bool
	r.Attrs(func(a slog.Attr) bool {
		err, ok := a.Value.Any().(error)
		canceled = ok && errors.Is(err, context.Canceled)
		return !canceled
	})
	return canceled
}

func Zap(base zerolog.Logger, level zerolog.Level) *zap.Logger {
	core := zerozap.New(base.
		Level(level).
		With().
		Logger())
	return zap.New(core)
}
