package main

import (
	"os"

	"github.com/spf13/cobra"

	"github.com/foxws/lpod/internal/contract"
	"github.com/foxws/lpod/internal/doctor"
)

// newDoctor returns "lpod doctor [--json]".
func newDoctor() *cobra.Command {
	var asJSON bool

	command := &cobra.Command{
		Use:   "doctor",
		Short: "Check the host for what rootless Quadlets need, and say how to fix what's missing",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			podmanClient, systemdClient := clients()

			name, err := username()
			if err != nil {
				return err
			}

			report := doctor.Check(cmd.Context(), doctor.System(podmanClient, systemdClient, name), version)

			if asJSON {
				err = contract.Write(cmd.OutOrStdout(), report)
			} else {
				err = doctor.Text(cmd.OutOrStdout(), report, isTerminal(cmd.OutOrStdout()))
			}

			if err != nil {
				return err
			}

			if report.Failures > 0 {
				return doctor.ErrProblems
			}

			return nil
		},
	}

	command.Flags().BoolVar(&asJSON, "json", false, "print the checks as JSON")

	return command
}

// isTerminal says whether w is a terminal, which gets colors.
func isTerminal(w any) bool {
	file, ok := w.(*os.File)
	if !ok {
		return false
	}

	info, err := file.Stat()

	return err == nil && info.Mode()&os.ModeCharDevice != 0
}
