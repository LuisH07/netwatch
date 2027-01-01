package cmd

import (
	"errors"
	"fmt"
	"os"

	"github.com/spf13/cobra"
)

// version é preenchida em tempo de build via -ldflags="-X netwatch/cmd.version=vX.Y.Z".
var version = "dev"

// rootCmd representa o comando base do NetWatch.
var rootCmd = &cobra.Command{
	Use:   "netwatch",
	Short: "Ferramenta CLI e TUI para diagnóstico de rede e gerenciamento de Wi-Fi",
	Long: `NetWatch é um utilitário de linha de comando e interface interativa para Linux.
Ele centraliza o diagnóstico rápido de conectividade (IPv4, ICMP, DNS, TCP)
e o gerenciamento de Wi-Fi via NetworkManager (D-Bus) sem wrappers de processos externos.`,
	Version:       version,
	SilenceErrors: true,
	SilenceUsage:  true,
	// A ausência de um campo Run significa que executar apenas "netwatch"
	// sem subcomandos exibirá a ajuda (help) padrão do Cobra automaticamente.
}

func init() {
	rootCmd.SetVersionTemplate("netwatch {{.Version}}\n")
}

// Execute adiciona todos os comandos filhos ao comando raiz e executa o parsing das flags.
// Esta função é o principal ponto de entrada chamado pelo main.go.
func Execute() {
	if err := rootCmd.Execute(); err != nil {
		// Subcomandos que retornam *exitError já imprimiram sua própria saída/erro formatado;
		// imprimimos em stderr apenas erros de parsing/uso do próprio Cobra.
		var exitErr *exitError
		if !errors.As(err, &exitErr) {
			fmt.Fprintf(os.Stderr, "Erro: %v\n", err)
		}
		os.Exit(resolveExitCode(err))
	}
}

// resolveExitCode extrai o código de saída customizado de um *exitError, quando presente,
// para que subcomandos possam distinguir problemas de rede (1) de erros de execução/configuração (2).
func resolveExitCode(err error) int {
	var exitErr *exitError
	if errors.As(err, &exitErr) {
		return exitErr.code
	}
	return 2
}
