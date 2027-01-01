package wifi

import (
	"context"
	"net"
)

// SecurityType classifica o protocolo de segurança anunciado por um Access Point.
type SecurityType string

const (
	SecurityOpen       SecurityType = "Aberta"
	SecurityWEP        SecurityType = "WEP"
	SecurityWPA        SecurityType = "WPA/WPA2"
	SecurityWPA3       SecurityType = "WPA3"
	SecurityWPA2WPA3   SecurityType = "WPA2/WPA3"
	SecurityEnterprise SecurityType = "802.1X"
)

// BandLabel retorna o rótulo legível da faixa de frequência em MHz (ex.: "2.4 GHz", "5 GHz", "6 GHz").
func BandLabel(freqMHz uint32) string {
	switch {
	case freqMHz >= 5925:
		return "6 GHz"
	case freqMHz >= 4900:
		return "5 GHz"
	case freqMHz >= 2400:
		return "2.4 GHz"
	default:
		return ""
	}
}

// AccessPoint representa uma rede Wi-Fi disponível identificada durante um scan.
type AccessPoint struct {
	SSID      string
	BSSID     string
	Strength  uint8
	Frequency uint32
	Secured   bool
	Security  SecurityType
	Known     bool // Indica se a rede já possui perfil salvo no NetworkManager
}

// Band retorna a banda de frequência formatada do Access Point (ex.: "5 GHz").
func (a AccessPoint) Band() string {
	return BandLabel(a.Frequency)
}

// SecurityLabel retorna o rótulo de segurança do Access Point, com fallback para Secured.
func (a AccessPoint) SecurityLabel() string {
	if a.Security != "" {
		return string(a.Security)
	}
	if a.Secured {
		return string(SecurityWPA)
	}
	return string(SecurityOpen)
}

// Connection representa o estado e os dados da rede Wi-Fi atualmente conectada.
type Connection struct {
	SSID      string
	BSSID     string
	Interface string
	IPv4      net.IP
	Strength  uint8
	Frequency uint32
}

// Band retorna a banda de frequência formatada da conexão ativa.
func (c Connection) Band() string {
	return BandLabel(c.Frequency)
}

// Manager define o contrato para operações de gerenciamento Wi-Fi.
// Qualquer implementação (ex: NetworkManager via D-Bus) deve satisfazer esta interface.
type Manager interface {
	List(ctx context.Context) ([]AccessPoint, error)

	// Scan solicita um novo escaneamento de hardware ao NetworkManager.
	Scan(ctx context.Context) error

	// Connect tenta conectar a um Access Point.
	// Contrato estrito: Deve bloquear (aguardar) até que a conexão seja efetivamente
	// estabelecida (Activated) ou falhe por timeout/erro, evitando retorno prematuro
	// de sucesso baseando-se apenas na aceitação do comando D-Bus.
	Connect(ctx context.Context, ssid string, password string) error

	Disconnect(ctx context.Context) error

	// Forget remove o perfil salvo do NetworkManager para o SSID informado.
	Forget(ctx context.Context, ssid string) error

	Current(ctx context.Context) (Connection, error)
}
