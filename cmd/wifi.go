package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"syscall"
	"time"

	"github.com/spf13/cobra"
	"golang.org/x/term"
	"netwatch/internal/wifi"
)

var (
	wifiInterface            string
	wifiJSON                 bool
	wifiListRescan           bool
	wifiListJSON             bool
	wifiConnectForcePassword bool
)

// Pontos de injeção substituíveis em testes, para exercitar os comandos "wifi" com um
// wifi.Manager fake e sem depender de um terminal real para leitura de senha.
var (
	newManager = func() (wifi.Manager, error) {
		return wifi.NewNetworkManagerForInterface(wifiInterface)
	}
	readPassword = func() (string, error) {
		b, err := term.ReadPassword(int(syscall.Stdin))
		return string(b), err
	}
)

type wifiStatusJSON struct {
	Connected bool   `json:"connected"`
	SSID      string `json:"ssid,omitempty"`
	BSSID     string `json:"bssid,omitempty"`
	Interface string `json:"interface,omitempty"`
	IPv4      string `json:"ipv4,omitempty"`
	Strength  uint8  `json:"strength,omitempty"`
	Frequency uint32 `json:"frequency,omitempty"`
	Band      string `json:"band,omitempty"`
}

type wifiAPJSON struct {
	SSID      string `json:"ssid"`
	BSSID     string `json:"bssid"`
	Strength  uint8  `json:"strength"`
	Frequency uint32 `json:"frequency"`
	Band      string `json:"band,omitempty"`
	Security  string `json:"security"`
	Secured   bool   `json:"secured"`
	Known     bool   `json:"known"`
}

var wifiCmd = &cobra.Command{
	Use:   "wifi",
	Short: "Gerencia redes Wi-Fi",
	Long:  `Exibe o status da conexão, lista redes disponíveis, conecta, desconecta e esquece perfis via NetworkManager.`,
	RunE: func(cmd *cobra.Command, args []string) error {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		mgr, err := newManager()
		if err != nil {
			fmt.Fprintf(cmd.ErrOrStderr(), "Erro ao inicializar NetworkManager: %v\n", err)
			return &exitError{code: 2}
		}

		current, err := mgr.Current(ctx)
		if err != nil {
			// Distingue erro real de D-Bus de simplesmente não estar conectado a nenhuma rede
			if errors.Is(err, wifi.ErrNoActiveConnection) {
				if wifiJSON {
					return writeJSON(cmd.OutOrStdout(), wifiStatusJSON{Connected: false})
				}
				fmt.Fprintln(cmd.OutOrStdout(), "Nenhuma rede Wi-Fi ativa no momento.")
				fmt.Fprintln(cmd.OutOrStdout(), "\nUse 'netwatch wifi list' para ver as redes disponíveis.")
				return nil
			}
			fmt.Fprintf(cmd.ErrOrStderr(), "Erro ao consultar conexão Wi-Fi: %v\n", err)
			return &exitError{code: 2}
		}

		if wifiJSON {
			ip := ""
			if current.IPv4 != nil {
				ip = current.IPv4.String()
			}
			return writeJSON(cmd.OutOrStdout(), wifiStatusJSON{
				Connected: true,
				SSID:      current.SSID,
				BSSID:     current.BSSID,
				Interface: current.Interface,
				IPv4:      ip,
				Strength:  current.Strength,
				Frequency: current.Frequency,
				Band:      current.Band(),
			})
		}

		if current.SSID != "" {
			fmt.Fprintf(cmd.OutOrStdout(), "Conectado a: %s (Interface: %s)\n", current.SSID, current.Interface)
			if current.Strength > 0 {
				band := ""
				if b := current.Band(); b != "" {
					band = "  •  " + b
				}
				fmt.Fprintf(cmd.OutOrStdout(), "Sinal:       %s %d%%%s\n", signalBars(current.Strength), current.Strength, band)
			}
			if current.IPv4 != nil {
				fmt.Fprintf(cmd.OutOrStdout(), "IPv4:        %s\n", current.IPv4.String())
			}
			if current.BSSID != "" {
				fmt.Fprintf(cmd.OutOrStdout(), "BSSID:       %s\n", current.BSSID)
			}
		}

		fmt.Fprintln(cmd.OutOrStdout(), "\nUse 'netwatch wifi list' para ver as redes disponíveis.")
		return nil
	},
}

var wifiListCmd = &cobra.Command{
	Use:   "list",
	Short: "Lista redes Wi-Fi disponíveis",
	RunE: func(cmd *cobra.Command, args []string) error {
		mgr, err := newManager()
		if err != nil {
			fmt.Fprintf(cmd.ErrOrStderr(), "Erro ao inicializar NetworkManager: %v\n", err)
			return &exitError{code: 2}
		}

		if wifiListRescan {
			scanCtx, scanCancel := context.WithTimeout(context.Background(), 6*time.Second)
			defer scanCancel()
			if err := mgr.Scan(scanCtx); err != nil {
				fmt.Fprintf(cmd.ErrOrStderr(), "Aviso: falha ao solicitar novo scan: %v\n", err)
			}
		}

		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		aps, err := mgr.List(ctx)
		if err != nil {
			fmt.Fprintf(cmd.ErrOrStderr(), "Erro ao listar redes: %v\n", err)
			return &exitError{code: 1}
		}

		if wifiListJSON {
			out := make([]wifiAPJSON, 0, len(aps))
			for _, ap := range aps {
				out = append(out, wifiAPJSON{
					SSID:      ap.SSID,
					BSSID:     ap.BSSID,
					Strength:  ap.Strength,
					Frequency: ap.Frequency,
					Band:      ap.Band(),
					Security:  ap.SecurityLabel(),
					Secured:   ap.Secured,
					Known:     ap.Known,
				})
			}
			return writeJSON(cmd.OutOrStdout(), out)
		}

		fmt.Fprintf(cmd.OutOrStdout(), "%-25s %-11s %-8s %-11s %-8s %s\n", "SSID", "SIGNAL", "BAND", "SECURITY", "STATUS", "BSSID")
		fmt.Fprintln(cmd.OutOrStdout(), "--------------------------------------------------------------------------------------")
		for _, ap := range aps {
			band := ap.Band()
			if band == "" {
				band = "-"
			}
			status := "-"
			if ap.Known {
				status = "Salva"
			}
			fmt.Fprintf(cmd.OutOrStdout(), "%-25s %s %-3d%%  %-8s %-11s %-8s %s\n",
				ap.SSID, signalBars(ap.Strength), ap.Strength, band, ap.SecurityLabel(), status, ap.BSSID)
		}
		return nil
	},
}

var wifiConnectCmd = &cobra.Command{
	Use:   "connect [SSID]",
	Short: "Conecta a uma rede Wi-Fi",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		ssid := args[0]

		mgr, err := newManager()
		if err != nil {
			fmt.Fprintf(cmd.ErrOrStderr(), "Erro ao inicializar NetworkManager: %v\n", err)
			return &exitError{code: 2}
		}

		// Verifica se a rede já possui perfil salvo e qual seu tipo de segurança através da
		// listagem rápida de APs, com seu próprio prazo curto — nunca compartilhado com Connect().
		listCtx, listCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer listCancel()
		aps, err := mgr.List(listCtx)
		var (
			isSecured bool
			isKnown   bool
			security  wifi.SecurityType
		)
		if err == nil {
			for _, ap := range aps {
				if ap.SSID == ssid {
					isSecured = ap.Secured
					isKnown = ap.Known
					security = ap.Security
					break
				}
			}
		}

		// Redes corporativas 802.1X sem perfil salvo não podem ser conectadas só com PSK.
		if !isKnown && security == wifi.SecurityEnterprise {
			fmt.Fprintf(cmd.ErrOrStderr(), "Erro ao conectar: %v\n", wifi.ErrEnterpriseNotSupported)
			return &exitError{code: 1}
		}

		var password string
		// Redes já conhecidas conectam direto usando o perfil salvo no NetworkManager,
		// a menos que o usuário peça explicitamente para informar/atualizar a senha (--password).
		needsPrompt := (isSecured && !isKnown) || (wifiConnectForcePassword && (isSecured || isKnown))
		if needsPrompt {
			if isKnown {
				fmt.Fprintf(cmd.OutOrStdout(), "Digite a nova senha para '%s': ", ssid)
			} else {
				fmt.Fprintf(cmd.OutOrStdout(), "A rede '%s' é protegida. Digite a senha: ", ssid)
			}
			pw, err := readPassword()
			fmt.Fprintln(cmd.OutOrStdout()) // Quebra de linha após o input oculto
			if err != nil {
				fmt.Fprintf(cmd.ErrOrStderr(), "Erro ao ler senha: %v\n", err)
				return &exitError{code: 1}
			}
			password = pw
		}

		fmt.Fprintf(cmd.OutOrStdout(), "Conectando a %s...\n", ssid)
		// 45s: handshake WPA + DHCP em redes domésticas mais lentas costuma passar de 15s.
		connectCtx, connectCancel := context.WithTimeout(context.Background(), 45*time.Second)
		defer connectCancel()
		err = mgr.Connect(connectCtx, ssid, password)
		if err != nil {
			fmt.Fprintf(cmd.ErrOrStderr(), "Erro ao conectar: %v\n", err)
			return &exitError{code: 1}
		}
		fmt.Fprintln(cmd.OutOrStdout(), "Conectado com sucesso!")
		return nil
	},
}

var wifiDisconnectCmd = &cobra.Command{
	Use:   "disconnect",
	Short: "Desconecta da rede Wi-Fi atual",
	RunE: func(cmd *cobra.Command, args []string) error {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		mgr, err := newManager()
		if err != nil {
			fmt.Fprintf(cmd.ErrOrStderr(), "Erro ao inicializar NetworkManager: %v\n", err)
			return &exitError{code: 2}
		}

		err = mgr.Disconnect(ctx)
		if err != nil {
			fmt.Fprintf(cmd.ErrOrStderr(), "Erro ao desconectar: %v\n", err)
			return &exitError{code: 1}
		}
		fmt.Fprintln(cmd.OutOrStdout(), "Desconectado com sucesso.")
		return nil
	},
}

var wifiForgetCmd = &cobra.Command{
	Use:   "forget [SSID]",
	Short: "Remove o perfil salvo de uma rede Wi-Fi",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		ssid := args[0]

		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		mgr, err := newManager()
		if err != nil {
			fmt.Fprintf(cmd.ErrOrStderr(), "Erro ao inicializar NetworkManager: %v\n", err)
			return &exitError{code: 2}
		}

		if err := mgr.Forget(ctx, ssid); err != nil {
			fmt.Fprintf(cmd.ErrOrStderr(), "Erro ao esquecer rede: %v\n", err)
			return &exitError{code: 1}
		}
		fmt.Fprintf(cmd.OutOrStdout(), "Perfil salvo de '%s' removido com sucesso.\n", ssid)
		return nil
	},
}

func writeJSON(w interface{ Write([]byte) (int, error) }, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

func init() {
	wifiCmd.PersistentFlags().StringVarP(&wifiInterface, "interface", "i", "", "Interface Wi-Fi a utilizar (padrão: melhor adaptador disponível)")
	wifiCmd.Flags().BoolVar(&wifiJSON, "json", false, "Exibe o status da conexão Wi-Fi em formato JSON")

	wifiListCmd.Flags().BoolVar(&wifiListRescan, "rescan", false, "Solicita um novo escaneamento de hardware antes de listar")
	wifiListCmd.Flags().BoolVar(&wifiListJSON, "json", false, "Exibe a lista de redes em formato JSON")

	wifiConnectCmd.Flags().BoolVarP(&wifiConnectForcePassword, "password", "p", false, "Solicita nova senha mesmo para redes já salvas")

	wifiCmd.AddCommand(wifiListCmd)
	wifiCmd.AddCommand(wifiConnectCmd)
	wifiCmd.AddCommand(wifiDisconnectCmd)
	wifiCmd.AddCommand(wifiForgetCmd)
	rootCmd.AddCommand(wifiCmd)
}
