package cmd

import (
	"fmt"

	"github.com/spf13/cobra"
)

var (
	dnsTarget string
	tcpTarget string
	checkJSON bool
)

type checkStageJSON struct {
	Target     string   `json:"target"`
	OK         bool     `json:"ok"`
	LatencyMS  float64  `json:"latency_ms,omitempty"`
	TTL        int      `json:"ttl,omitempty"`
	Addresses  []string `json:"addresses,omitempty"`
	Error      string   `json:"error,omitempty"`
}

type checkReportJSON struct {
	Healthy   bool   `json:"healthy"`
	Degraded  bool   `json:"degraded"`
	Interface *struct {
		Name  string `json:"name,omitempty"`
		Up    bool   `json:"up"`
		IPv4  string `json:"ipv4,omitempty"`
		MAC   string `json:"mac,omitempty"`
		Error string `json:"error,omitempty"`
	} `json:"interface"`
	Route *struct {
		Gateway   string `json:"gateway,omitempty"`
		Interface string `json:"interface,omitempty"`
		Error     string `json:"error,omitempty"`
	} `json:"route,omitempty"`
	ICMP *checkStageJSON `json:"icmp,omitempty"`
	DNS  *checkStageJSON `json:"dns,omitempty"`
	TCP  *checkStageJSON `json:"tcp,omitempty"`
}

func buildCheckReportJSON(r checkReport) checkReportJSON {
	out := checkReportJSON{
		Healthy:  r.InterfaceErr == nil && r.RouteErr == nil && !r.Degraded,
		Degraded: r.Degraded,
	}

	iface := &struct {
		Name  string `json:"name,omitempty"`
		Up    bool   `json:"up"`
		IPv4  string `json:"ipv4,omitempty"`
		MAC   string `json:"mac,omitempty"`
		Error string `json:"error,omitempty"`
	}{}
	if r.InterfaceErr != nil {
		iface.Error = r.InterfaceErr.Error()
		out.Interface = iface
		return out
	}
	iface.Name = r.Interface.Name
	iface.Up = r.Interface.Up
	if r.Interface.IPv4 != nil {
		iface.IPv4 = r.Interface.IPv4.String()
	}
	iface.MAC = r.Interface.MAC
	out.Interface = iface

	route := &struct {
		Gateway   string `json:"gateway,omitempty"`
		Interface string `json:"interface,omitempty"`
		Error     string `json:"error,omitempty"`
	}{}
	if r.RouteErr != nil {
		route.Error = r.RouteErr.Error()
		out.Route = route
		return out
	}
	if r.Route.Gateway != nil {
		route.Gateway = r.Route.Gateway.String()
	}
	route.Interface = r.Route.Interface
	out.Route = route

	stageToJSON := func(target string, s checkStage) *checkStageJSON {
		js := &checkStageJSON{
			Target: target,
			OK:     s.Err == nil,
		}
		if s.Err != nil {
			js.Error = s.Err.Error()
			return js
		}
		js.LatencyMS = msOf(s.Latency)
		js.TTL = s.TTL
		for _, ip := range s.Addresses {
			js.Addresses = append(js.Addresses, ip.String())
		}
		return js
	}

	gw := ""
	if r.Route.Gateway != nil {
		gw = r.Route.Gateway.String()
	}
	out.ICMP = stageToJSON(gw, r.ICMP)
	out.DNS = stageToJSON(dnsTarget, r.DNS)
	out.TCP = stageToJSON(tcpTarget, r.TCP)
	return out
}

// checkCmd representa o comando "check"
var checkCmd = &cobra.Command{
	Use:   "check",
	Short: "Executa diagnóstico completo da rede",
	Long:  `Verifica interface de rede, gateway padrão, latência ICMP, resolução DNS e conectividade TCP.`,
	RunE: func(cmd *cobra.Command, args []string) error {
		report := runDiagnostics()
		if checkJSON {
			if err := writeJSON(cmd.OutOrStdout(), buildCheckReportJSON(report)); err != nil {
				fmt.Fprintf(cmd.ErrOrStderr(), "Erro ao serializar JSON: %v\n", err)
				return &exitError{code: 2}
			}
		} else {
			fmt.Fprint(cmd.OutOrStdout(), renderCheckReport(report))
		}

		if report.InterfaceErr != nil || report.RouteErr != nil {
			return &exitError{code: 2} // 2 = erro de execução/configuração
		}
		if report.Degraded {
			return &exitError{code: 1} // 1 = problema de rede
		}
		return nil
	},
}

// exitError encapsula um código de saída customizado sem matar o processo via os.Exit prematuro,
// permitindo a execução correta de todos os defers da aplicação.
type exitError struct {
	code int
}

func (e *exitError) Error() string {
	return fmt.Sprintf("exit code %d", e.code)
}

func init() {
	checkCmd.Flags().StringVar(&dnsTarget, "dns-target", "google.com", "Host usado para testar a resolução DNS")
	checkCmd.Flags().StringVar(&tcpTarget, "tcp-target", "9.9.9.9:443", "Endereço host:porta usado para testar conectividade TCP")
	checkCmd.Flags().BoolVar(&checkJSON, "json", false, "Exibe o resultado do diagnóstico em formato JSON")
	rootCmd.AddCommand(checkCmd)
}
