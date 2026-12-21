package logging_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/rs/zerolog"
	"github.com/stretchr/testify/assert"

	"github.com/pgEdge/control-plane/server/internal/logging"
)

func TestSlogCanceledErrors(t *testing.T) {
	canceled := fmt.Errorf("failed to get: %w", context.Canceled)

	for _, tc := range []struct {
		name     string
		level    zerolog.Level
		err      error
		expected string
	}{
		{"canceled error at debug level", zerolog.DebugLevel, canceled, `"level":"debug"`},
		{"canceled error at info level", zerolog.InfoLevel, canceled, ""},
		{"other error at info level", zerolog.InfoLevel, errors.New("boom"), `"level":"error"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			logger := logging.Slog(zerolog.New(&buf).Level(tc.level), tc.level)

			logger.ErrorContext(context.Background(), "error polling task", "error", tc.err)

			if tc.expected == "" {
				assert.Empty(t, buf.String())
			} else {
				assert.Contains(t, buf.String(), tc.expected)
			}
		})
	}
}
