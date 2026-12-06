package main

import (
	"context"
	"fmt"
	"io"
	"time"

	"github.com/spf13/cobra"

	"herdr-recall/internal/agent"
)

func herdrDoctorCmd(e *env) *cobra.Command {
	return &cobra.Command{
		Use:   "doctor",
		Short: "Confere se o status publicado das abas acompanha a tela",
		Long: "Lê a lista de agentes do Herdr. Quando uma aba está publicada como unknown e a tela\n" +
			"já classifica o harness, a notificação de fim de turno não dispara.\n" +
			"O agente enrolado publica a contagem no painel da máquina.\n" +
			"Não altera o Herdr. O serviço, a fila e o servidor ficam em herdr-recall service doctor.\n" +
			"Sai com 1 quando o Herdr não responde ou quando o status publicado esconde a tela.",
		GroupID: groupAgent,
		Args:    noArgs("herdr-recall doctor"),
		RunE: func(cmd *cobra.Command, args []string) error {
			return exitWith(herdrDoctor(e.out, e.errW))
		},
	}
}

func herdrDoctor(out, errW io.Writer) int {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	checks := agent.DeskChecks(ctx, agent.RunHerdr)
	warned := false
	for _, check := range checks {
		if check.Status == agent.StatusWarn {
			warned = true
		}
		if check.Fix != "" {
			fmt.Fprintf(out, "%s\t%s\t%s\t%s\n", check.Status, check.Name, check.Detail, check.Fix)
			continue
		}
		fmt.Fprintf(out, "%s\t%s\t%s\n", check.Status, check.Name, check.Detail)
	}
	if agent.Failed(checks) {
		fmt.Fprintln(errW, "doctor fail")
		return 1
	}
	if warned {
		fmt.Fprintln(errW, "doctor warn")
		return 1
	}
	fmt.Fprintln(out, "doctor ok")
	return 0
}
