package cmd

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/samber/do"
	"github.com/spf13/cobra"

	"github.com/pgEdge/control-plane/server/internal/app"
	"github.com/pgEdge/control-plane/server/internal/restart"
)

func newRunCommand(i *do.Injector) *cobra.Command {
	return &cobra.Command{
		Use:   "run",
		Short: "Run the server",
		RunE: func(cmd *cobra.Command, args []string) error {
			cmd.SilenceUsage = true

			ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
			defer stop()

			a, err := app.NewApp(i)
			if err != nil {
				return fmt.Errorf("failed to initialize application: %w", err)
			}

			err = a.Run(ctx)
			if errors.Is(err, restart.ErrRequested) {
				logger.Info().Msg("restarting")
				err = restart.Reexec()
				logger.Err(err).Msg("failed to restart in place, exiting so that the server can be restarted")
				os.Exit(restart.ExitCode)
			}
			return err
		},
	}
}
