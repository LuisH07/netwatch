package wifi

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sort"
	"strings"
	"time"

	"github.com/godbus/dbus/v5"
)

// ErrNoActiveConnection indica que não há nenhuma rede Wi-Fi ativa no momento —
// não é uma falha de D-Bus/NetworkManager, apenas um estado esperado do dispositivo.
var ErrNoActiveConnection = errors.New("nenhuma rede Wi-Fi ativa encontrada")

// ErrProfileNotFound indica que não existe perfil salvo no NetworkManager para o SSID informado.
var ErrProfileNotFound = errors.New("perfil de rede salvo não encontrado")

// ErrEnterpriseNotSupported indica que a rede exige autenticação 802.1X (Enterprise)
// ainda sem perfil salvo no NetworkManager.
var ErrEnterpriseNotSupported = errors.New("redes corporativas 802.1X exigem perfil pré-configurado no NetworkManager")

const (
	nmBusName           = "org.freedesktop.NetworkManager"
	nmPath              = "/org/freedesktop/NetworkManager"
	nmInterface         = "org.freedesktop.NetworkManager"
	nmDeviceWifi        = 2   // NM_DEVICE_TYPE_WIFI
	nmStateUnavailable  = 20  // NM_DEVICE_STATE_UNAVAILABLE
	nmStateDisconnected = 30  // NM_DEVICE_STATE_DISCONNECTED
	nmStatePrepare      = 40  // NM_DEVICE_STATE_PREPARE
	nmStateActivated    = 100 // NM_DEVICE_STATE_ACTIVATED
	nmStateDeactivating = 110 // NM_DEVICE_STATE_DEACTIVATING
	nmStateFailed       = 120 // NM_DEVICE_STATE_FAILED

	// Códigos NMDeviceStateReason relevantes emitidos em Device.StateChanged.
	nmReasonIPConfigUnavailable  = 5
	nmReasonIPConfigExpired      = 6
	nmReasonNoSecrets            = 7
	nmReasonSupplicantDisconnect = 8
	nmReasonSupplicantCfgFailed  = 9
	nmReasonSupplicantFailed     = 10
	nmReasonSupplicantTimeout    = 11
	nmReasonDHCPStartFailed      = 15
	nmReasonDHCPError            = 16
	nmReasonDHCPFailed           = 17
	nmReasonUserRequested        = 39
	nmReasonSSIDNotFound         = 53
	nmReasonNewActivation        = 60

	// Bitmasks oficiais NM80211ApFlags e NM80211ApSecurityFlags da especificação do NetworkManager.
	nmApFlagPrivacy     = 0x00000001
	nmApSecKeyMgmtPSK   = 0x00000100
	nmApSecKeyMgmt8021X = 0x00000200
	nmApSecKeyMgmtSAE   = 0x00000400
	nmApSecKeyMgmtOWE   = 0x00000800
	nmApSecKeyMgmtOWETM = 0x00001000
)

// scanPollInterval controla o intervalo de checagem da propriedade LastScan após RequestScan.
// É variável de pacote para que testes unitários rodem instantaneamente.
var scanPollInterval = 200 * time.Millisecond

// dbusConn é o subconjunto de *dbus.Conn usado por NMManager, extraído para permitir
// injetar uma conexão fake em testes sem depender de um barramento D-Bus real.
type dbusConn interface {
	Object(dest string, path dbus.ObjectPath) dbus.BusObject
	AddMatchSignal(options ...dbus.MatchOption) error
	RemoveMatchSignal(options ...dbus.MatchOption) error
	Signal(ch chan<- *dbus.Signal)
	RemoveSignal(ch chan<- *dbus.Signal)
}

// NMManager implementa a interface wifi.Manager utilizando comunicação D-Bus direta.
type NMManager struct {
	conn       dbusConn
	wifiDevice dbus.ObjectPath // Cache do device Wi-Fi descoberto na inicialização
	ifaceName  string          // Nome da interface física (ex: wlan0)
}

// NewNetworkManager inicializa e retorna uma nova instância conectada ao D-Bus do sistema,
// descobrindo e armazenando o melhor dispositivo Wi-Fi disponível.
func NewNetworkManager() (*NMManager, error) {
	return NewNetworkManagerForInterface("")
}

// NewNetworkManagerForInterface inicializa um NMManager selecionando explicitamente
// o adaptador Wi-Fi cujo nome de interface corresponde a ifaceName (ou o melhor disponível se vazio).
func NewNetworkManagerForInterface(ifaceName string) (*NMManager, error) {
	conn, err := dbus.SystemBus()
	if err != nil {
		return nil, fmt.Errorf("falha ao conectar ao D-Bus do sistema: %w", err)
	}

	return newNMManagerForInterface(conn, ifaceName)
}

// newNMManager constrói um NMManager a partir de uma dbusConn já estabelecida — separado
// de NewNetworkManager para permitir testes com uma conexão fake.
func newNMManager(conn dbusConn) (*NMManager, error) {
	return newNMManagerForInterface(conn, "")
}

func newNMManagerForInterface(conn dbusConn, preferredIface string) (*NMManager, error) {
	m := &NMManager{conn: conn}
	if err := m.discoverWiFiDevice(preferredIface); err != nil {
		return nil, err
	}

	return m, nil
}

// discoverWiFiDevice localiza o adaptador Wi-Fi desejado no NetworkManager e cacheia seu path.
// Quando preferredIface é vazio e há múltiplos adaptadores, prioriza o adaptador em estado
// mais ativo (ex.: conectado > desconectado > indisponível/não gerenciado).
func (m *NMManager) discoverWiFiDevice(preferredIface string) error {
	obj := m.conn.Object(nmBusName, nmPath)

	var devicePaths []dbus.ObjectPath
	err := obj.Call(nmInterface+".GetAllDevices", 0).Store(&devicePaths)
	if err != nil {
		return fmt.Errorf("falha ao listar dispositivos via GetAllDevices: %w", err)
	}

	var (
		bestPath  dbus.ObjectPath
		bestIface string
		bestState uint32
		foundAny  bool
	)

	for _, path := range devicePaths {
		devObj := m.conn.Object(nmBusName, path)

		v, err := devObj.GetProperty("org.freedesktop.NetworkManager.Device.DeviceType")
		if err != nil {
			continue
		}
		var devType uint32
		if err := v.Store(&devType); err != nil || devType != nmDeviceWifi {
			continue
		}

		var iface string
		if ifaceVar, err := devObj.GetProperty("org.freedesktop.NetworkManager.Device.Interface"); err == nil {
			_ = ifaceVar.Store(&iface)
		}

		if preferredIface != "" {
			if iface == preferredIface {
				m.wifiDevice = path
				m.ifaceName = iface
				return nil
			}
			continue
		}

		var state uint32
		if stateVar, err := devObj.GetProperty("org.freedesktop.NetworkManager.Device.State"); err == nil {
			_ = stateVar.Store(&state)
		}

		if !foundAny || state > bestState {
			foundAny = true
			bestPath = path
			bestIface = iface
			bestState = state
		}
	}

	if preferredIface != "" {
		return fmt.Errorf("adaptador Wi-Fi '%s' não encontrado no sistema", preferredIface)
	}
	if !foundAny {
		return fmt.Errorf("nenhum adaptador Wi-Fi compatível encontrado no sistema")
	}

	m.wifiDevice = bestPath
	m.ifaceName = bestIface
	return nil
}

// loadAllKnownConnections carrega todos os perfis Wi-Fi salvos agrupados por SSID,
// permitindo tanto consultas O(1) quanto remover perfis duplicados em Forget().
func (m *NMManager) loadAllKnownConnections(ctx context.Context) (map[string][]dbus.ObjectPath, error) {
	settingsObj := m.conn.Object(nmBusName, "/org/freedesktop/NetworkManager/Settings")
	var connPaths []dbus.ObjectPath
	err := settingsObj.CallWithContext(ctx, "org.freedesktop.NetworkManager.Settings.ListConnections", 0).Store(&connPaths)
	if err != nil {
		return nil, err
	}

	known := make(map[string][]dbus.ObjectPath, len(connPaths))
	for _, cp := range connPaths {
		cObj := m.conn.Object(nmBusName, cp)
		var settings map[string]map[string]dbus.Variant
		err := cObj.CallWithContext(ctx, "org.freedesktop.NetworkManager.Settings.Connection.GetSettings", 0).Store(&settings)
		if err != nil {
			continue
		}

		// GetSettings retorna a seção Wi-Fi sob a chave canônica "802-11-wireless" — "wifi"
		// é apenas um alias aceito por algumas APIs de mais alto nível (ex.: nmcli), nunca
		// o nome usado pelo D-Bus GetSettings.
		wifiSec, ok := settings["802-11-wireless"]
		if !ok {
			continue
		}
		ssidVar, exists := wifiSec["ssid"]
		if !exists {
			continue
		}
		var savedSSID []byte
		if err := ssidVar.Store(&savedSSID); err == nil && len(savedSSID) > 0 {
			key := string(savedSSID)
			known[key] = append(known[key], cp)
		}
	}

	return known, nil
}

// loadKnownConnections retorna o primeiro perfil salvo por SSID em mapa SSID -> ObjectPath.
func (m *NMManager) loadKnownConnections(ctx context.Context) (map[string]dbus.ObjectPath, error) {
	all, err := m.loadAllKnownConnections(ctx)
	if err != nil {
		return nil, err
	}
	known := make(map[string]dbus.ObjectPath, len(all))
	for ssid, paths := range all {
		if len(paths) > 0 {
			known[ssid] = paths[0]
		}
	}
	return known, nil
}

// findKnownConnection procura um perfil salvo para o SSID fornecido.
func (m *NMManager) findKnownConnection(ctx context.Context, ssid string) (dbus.ObjectPath, bool, error) {
	known, err := m.loadKnownConnections(ctx)
	if err != nil {
		return "", false, err
	}
	cp, ok := known[ssid]
	return cp, ok, nil
}

// updateConnectionPassword sobrescreve a senha de um perfil de conexão já salvo.
// Necessário para que reativar um perfil conhecido respeite uma senha nova digitada pelo
// usuário, em vez de sempre reusar a senha antiga armazenada.
func (m *NMManager) updateConnectionPassword(ctx context.Context, connPath dbus.ObjectPath, password string, sec SecurityType) error {
	connObj := m.conn.Object(nmBusName, connPath)

	var settings map[string]map[string]dbus.Variant
	if err := connObj.CallWithContext(ctx, "org.freedesktop.NetworkManager.Settings.Connection.GetSettings", 0).Store(&settings); err != nil {
		return fmt.Errorf("falha ao ler configurações salvas: %w", err)
	}

	// Preserva o key-mgmt já salvo no perfil quando compatível, mas atualiza para "sae" se o
	// roteador passou a exigir WPA3 puro.
	keyMgmt := keyMgmtForSecurity(sec)
	if sec != SecurityWPA3 && sec != SecurityWEP {
		if secMap, ok := settings["802-11-wireless-security"]; ok {
			if kmVar, exists := secMap["key-mgmt"]; exists {
				var savedKM string
				if err := kmVar.Store(&savedKM); err == nil && savedKM != "" {
					keyMgmt = savedKM
				}
			}
		}
	}

	secSection := map[string]dbus.Variant{
		"key-mgmt": dbus.MakeVariant(keyMgmt),
		"psk":      dbus.MakeVariant(password),
	}
	if sec == SecurityWEP {
		secSection = map[string]dbus.Variant{
			"key-mgmt": dbus.MakeVariant("none"),
			"wep-key0": dbus.MakeVariant(password),
		}
	}

	// Reconstrói apenas as seções seguras em vez de reenviar o blob inteiro devolvido
	// por GetSettings: propriedades complexas (ex.: ipv6.addresses, do tipo D-Bus
	// "a(ayuay)") perdem a assinatura de tipo original ao passar por dbus.Variant genérico
	// no Go — reenviá-las via Update() faz o NetworkManager rejeitar a chamada.
	update := map[string]map[string]dbus.Variant{
		"connection":               settings["connection"],
		"802-11-wireless":          settings["802-11-wireless"],
		"802-11-wireless-security": secSection,
		"ipv4":                     {"method": dbus.MakeVariant("auto")},
		"ipv6":                     {"method": dbus.MakeVariant("auto")},
	}

	return connObj.CallWithContext(ctx, "org.freedesktop.NetworkManager.Settings.Connection.Update", 0, update).Store()
}

// classifySecurity determina o protocolo de segurança de um Access Point a partir das
// flags oficiais do NetworkManager (Flags, WpaFlags, RsnFlags).
func classifySecurity(apFlags, wpaFlags, rsnFlags uint32) SecurityType {
	if wpaFlags&nmApSecKeyMgmt8021X != 0 || rsnFlags&nmApSecKeyMgmt8021X != 0 {
		return SecurityEnterprise
	}

	hasSAE := rsnFlags&nmApSecKeyMgmtSAE != 0
	hasPSK := wpaFlags&nmApSecKeyMgmtPSK != 0 || rsnFlags&nmApSecKeyMgmtPSK != 0
	switch {
	case hasSAE && hasPSK:
		return SecurityWPA2WPA3
	case hasSAE:
		return SecurityWPA3
	case hasPSK:
		return SecurityWPA
	}

	// Redes Enhanced Open (OWE / OWE Transition) não exigem senha.
	if wpaFlags == 0 && rsnFlags != 0 && (rsnFlags&^(nmApSecKeyMgmtOWE|nmApSecKeyMgmtOWETM)) == 0 {
		return SecurityOpen
	}

	if wpaFlags != 0 || rsnFlags != 0 {
		return SecurityWPA
	}
	if apFlags&nmApFlagPrivacy != 0 {
		return SecurityWEP
	}
	return SecurityOpen
}

// keyMgmtForSecurity retorna o valor da propriedade key-mgmt do NetworkManager para o protocolo.
func keyMgmtForSecurity(sec SecurityType) string {
	if sec == SecurityWPA3 {
		return "sae"
	}
	return "wpa-psk"
}

// isSecuredFromFlags reporta se um Access Point é protegido com base em suas flags WPA/RSN.
// Função pura, sem I/O, para poder ser testada isoladamente das chamadas D-Bus.
func isSecuredFromFlags(wpaFlags, rsnFlags uint32) bool {
	return classifySecurity(0, wpaFlags, rsnFlags) != SecurityOpen
}

// apSecurity lê e classifica as flags de segurança de um Access Point via D-Bus.
func (m *NMManager) apSecurity(apObj dbus.BusObject) SecurityType {
	var apFlags, wpaFlags, rsnFlags uint32
	if v, err := apObj.GetProperty("org.freedesktop.NetworkManager.AccessPoint.Flags"); err == nil {
		_ = v.Store(&apFlags)
	}
	if v, err := apObj.GetProperty("org.freedesktop.NetworkManager.AccessPoint.WpaFlags"); err == nil {
		_ = v.Store(&wpaFlags)
	}
	if v, err := apObj.GetProperty("org.freedesktop.NetworkManager.AccessPoint.RsnFlags"); err == nil {
		_ = v.Store(&rsnFlags)
	}
	return classifySecurity(apFlags, wpaFlags, rsnFlags)
}

// Scan solicita ao NetworkManager um novo escaneamento ativo do rádio Wi-Fi e aguarda
// brevemente pela atualização da propriedade LastScan (quando disponível).
func (m *NMManager) Scan(ctx context.Context) error {
	if m.wifiDevice == "" {
		return fmt.Errorf("dispositivo Wi-Fi não inicializado")
	}

	devObj := m.conn.Object(nmBusName, m.wifiDevice)

	var beforeScan int64
	hasLastScan := false
	if v, err := devObj.GetProperty("org.freedesktop.NetworkManager.Device.Wireless.LastScan"); err == nil {
		if err := v.Store(&beforeScan); err == nil {
			hasLastScan = true
		}
	}

	err := devObj.CallWithContext(ctx, "org.freedesktop.NetworkManager.Device.Wireless.RequestScan", 0, map[string]dbus.Variant{}).Store()
	if err != nil {
		// O NetworkManager aplica rate-limit quando um scan acabou de ser concluído;
		// nesse caso o cache já está atualizado e não deve ser tratado como falha.
		if strings.Contains(strings.ToLower(err.Error()), "scanning not allowed") {
			return nil
		}
		return fmt.Errorf("falha ao solicitar escaneamento Wi-Fi: %w", err)
	}

	if !hasLastScan {
		return nil
	}

	// Aguarda até o hardware concluir o scan (ou no máximo 4s / cancelamento de ctx).
	waitCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()

	ticker := time.NewTicker(scanPollInterval)
	defer ticker.Stop()

	for {
		select {
		case <-waitCtx.Done():
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return nil
		case <-ticker.C:
			v, err := devObj.GetProperty("org.freedesktop.NetworkManager.Device.Wireless.LastScan")
			if err != nil {
				return nil
			}
			var currentScan int64
			if err := v.Store(&currentScan); err == nil && currentScan != beforeScan {
				return nil
			}
		}
	}
}

// List consulta o NetworkManager via D-Bus para obter os Access Points disponíveis,
// deduplicados por SSID (mantendo o AP de melhor sinal) e ordenados por força de sinal.
func (m *NMManager) List(ctx context.Context) ([]AccessPoint, error) {
	if m.wifiDevice == "" {
		return nil, fmt.Errorf("dispositivo Wi-Fi não inicializado")
	}

	devObj := m.conn.Object(nmBusName, m.wifiDevice)

	var apPaths []dbus.ObjectPath
	err := devObj.CallWithContext(ctx, "org.freedesktop.NetworkManager.Device.Wireless.GetAccessPoints", 0).Store(&apPaths)
	if err != nil {
		return nil, fmt.Errorf("falha ao consultar Access Points do dispositivo Wi-Fi: %w", err)
	}

	// Carrega perfis salvos uma única vez em vez de consultar o D-Bus para cada AP.
	knownMap, _ := m.loadKnownConnections(ctx)

	bySSID := make(map[string]AccessPoint, len(apPaths))

	for _, apPath := range apPaths {
		apObj := m.conn.Object(nmBusName, apPath)

		vSsid, err := apObj.GetProperty("org.freedesktop.NetworkManager.AccessPoint.Ssid")
		if err != nil {
			continue
		}
		var ssidBytes []byte
		if err := vSsid.Store(&ssidBytes); err != nil || len(ssidBytes) == 0 {
			continue
		}
		ssidStr := string(ssidBytes)

		vStrength, err := apObj.GetProperty("org.freedesktop.NetworkManager.AccessPoint.Strength")
		if err != nil {
			continue
		}
		var strength uint8
		if err := vStrength.Store(&strength); err != nil {
			continue
		}

		var frequency uint32
		if vFreq, err := apObj.GetProperty("org.freedesktop.NetworkManager.AccessPoint.Frequency"); err == nil {
			_ = vFreq.Store(&frequency)
		}

		var hwAddress string
		if vHw, err := apObj.GetProperty("org.freedesktop.NetworkManager.AccessPoint.HwAddress"); err == nil {
			_ = vHw.Store(&hwAddress)
		}

		security := m.apSecurity(apObj)
		_, known := knownMap[ssidStr]

		candidate := AccessPoint{
			SSID:      ssidStr,
			BSSID:     hwAddress,
			Strength:  strength,
			Frequency: frequency,
			Secured:   security != SecurityOpen,
			Security:  security,
			Known:     known,
		}

		if existing, exists := bySSID[ssidStr]; !exists ||
			candidate.Strength > existing.Strength ||
			(candidate.Strength == existing.Strength && candidate.Frequency > existing.Frequency) {
			bySSID[ssidStr] = candidate
		}
	}

	accessPoints := make([]AccessPoint, 0, len(bySSID))
	for _, ap := range bySSID {
		accessPoints = append(accessPoints, ap)
	}

	sort.Slice(accessPoints, func(i, j int) bool {
		if accessPoints[i].Strength != accessPoints[j].Strength {
			return accessPoints[i].Strength > accessPoints[j].Strength
		}
		if accessPoints[i].Known != accessPoints[j].Known {
			return accessPoints[i].Known
		}
		return accessPoints[i].SSID < accessPoints[j].SSID
	})

	return accessPoints, nil
}

// Connect realiza a conexão com uma rede Wi-Fi, aguardando o estado de ativação real (Activated).
func (m *NMManager) Connect(ctx context.Context, ssid string, password string) error {
	if m.wifiDevice == "" {
		return fmt.Errorf("dispositivo Wi-Fi não inicializado")
	}

	devObj := m.conn.Object(nmBusName, m.wifiDevice)
	var apPaths []dbus.ObjectPath
	if err := devObj.CallWithContext(ctx, "org.freedesktop.NetworkManager.Device.Wireless.GetAccessPoints", 0).Store(&apPaths); err != nil {
		return fmt.Errorf("falha ao escanear APs para conexão: %w", err)
	}

	var (
		targetAPPath dbus.ObjectPath
		targetSec    SecurityType
		bestStrength uint8
		foundAP      bool
	)
	for _, apPath := range apPaths {
		apObj := m.conn.Object(nmBusName, apPath)
		vSsid, err := apObj.GetProperty("org.freedesktop.NetworkManager.AccessPoint.Ssid")
		if err != nil {
			continue
		}
		var ssidBytes []byte
		if err := vSsid.Store(&ssidBytes); err == nil && string(ssidBytes) == ssid {
			var strength uint8
			if vStr, err := apObj.GetProperty("org.freedesktop.NetworkManager.AccessPoint.Strength"); err == nil {
				_ = vStr.Store(&strength)
			}
			if !foundAP || strength > bestStrength {
				foundAP = true
				bestStrength = strength
				targetAPPath = apPath
				targetSec = m.apSecurity(apObj)
			}
		}
	}

	if targetAPPath == "" {
		return fmt.Errorf("rede Wi-Fi '%s' não encontrada no alcance atual", ssid)
	}

	// Subscrição e registro de sinais D-Bus usando os métodos nativos corretos do godbus/v5
	if err := m.conn.AddMatchSignal(
		dbus.WithMatchInterface("org.freedesktop.NetworkManager.Device"),
		dbus.WithMatchObjectPath(m.wifiDevice),
		dbus.WithMatchMember("StateChanged"),
	); err != nil {
		return fmt.Errorf("falha ao registrar listener de eventos D-Bus: %w", err)
	}
	defer m.conn.RemoveMatchSignal(
		dbus.WithMatchInterface("org.freedesktop.NetworkManager.Device"),
		dbus.WithMatchObjectPath(m.wifiDevice),
		dbus.WithMatchMember("StateChanged"),
	)

	sigChan := make(chan *dbus.Signal, 32)
	m.conn.Signal(sigChan)
	defer m.conn.RemoveSignal(sigChan)

	nmObj := m.conn.Object(nmBusName, nmPath)

	// Busca unificada se já existe perfil salvo
	savedConnPath, known, err := m.findKnownConnection(ctx, ssid)
	if err != nil {
		return fmt.Errorf("falha ao consultar perfis salvos: %w", err)
	}

	if known {
		// Se uma senha foi fornecida, atualiza as credenciais do perfil salvo antes de
		// ativar — sem isso, reativar um perfil existente ignorava silenciosamente
		// qualquer senha nova digitada pelo usuário.
		if password != "" {
			if err := m.updateConnectionPassword(ctx, savedConnPath, password, targetSec); err != nil {
				return fmt.Errorf("falha ao atualizar credenciais salvas: %w", err)
			}
		}
		// ActivateConnection retorna um parâmetro de saída (o path da conexão ativa) —
		// Store(&activatedConn) é obrigatório para não falhar com "length mismatch".
		var activatedConn dbus.ObjectPath
		if err := nmObj.CallWithContext(ctx, "org.freedesktop.NetworkManager.ActivateConnection", 0, savedConnPath, m.wifiDevice, dbus.ObjectPath("/")).Store(&activatedConn); err != nil {
			return fmt.Errorf("falha ao ativar conexão existente: %w", err)
		}
	} else {
		if targetSec == SecurityEnterprise {
			return fmt.Errorf("não foi possível conectar a '%s': %w", ssid, ErrEnterpriseNotSupported)
		}

		// Perfil novo: suporta redes abertas, WPA/WPA2, WPA3 (SAE) e WEP, com IPv4/IPv6 automáticos.
		profile := map[string]map[string]dbus.Variant{
			"connection": {
				"id":   dbus.MakeVariant(ssid),
				"type": dbus.MakeVariant("802-11-wireless"),
			},
			"802-11-wireless": {
				"ssid": dbus.MakeVariant([]byte(ssid)),
				"mode": dbus.MakeVariant("infrastructure"),
			},
			"ipv4": {
				"method": dbus.MakeVariant("auto"),
			},
			"ipv6": {
				"method": dbus.MakeVariant("auto"),
			},
		}

		if targetSec != SecurityOpen {
			if password == "" {
				return fmt.Errorf("a rede '%s' é protegida por senha, mas nenhuma senha foi fornecida", ssid)
			}
			if targetSec == SecurityWEP {
				profile["802-11-wireless-security"] = map[string]dbus.Variant{
					"key-mgmt": dbus.MakeVariant("none"),
					"wep-key0": dbus.MakeVariant(password),
				}
			} else {
				profile["802-11-wireless-security"] = map[string]dbus.Variant{
					"key-mgmt": dbus.MakeVariant(keyMgmtForSecurity(targetSec)),
					"psk":      dbus.MakeVariant(password),
				}
			}
		}

		var activeConn, addedConn dbus.ObjectPath
		if err := nmObj.CallWithContext(ctx, "org.freedesktop.NetworkManager.AddAndActivateConnection", 0, profile, m.wifiDevice, targetAPPath).Store(&activeConn, &addedConn); err != nil {
			return fmt.Errorf("falha ao adicionar e ativar perfil de rede: %w", err)
		}
	}

	// Loop de confirmação síncrona com checagem rigorosa do Path e contexto.
	// seenActivating registra se a nova tentativa já entrou em fase ativa (PREPARE..SECONDARIES),
	// evitando confundir o teardown da rede anterior (ACTIVATED -> DEACTIVATING -> DISCONNECTED
	// com reason NEW_ACTIVATION) com uma falha da conexão recém-solicitada.
	seenActivating := false
	for {
		select {
		case <-ctx.Done():
			return fmt.Errorf("tempo limite esgotado ou operação cancelada ao aguardar conexão: %w", ctx.Err())
		case sig := <-sigChan:
			if sig.Path != m.wifiDevice {
				continue
			}
			if sig.Name == "org.freedesktop.NetworkManager.Device.StateChanged" && len(sig.Body) >= 2 {
				newState, ok := sig.Body[0].(uint32)
				if !ok {
					continue
				}
				oldState, _ := sig.Body[1].(uint32)
				var reason uint32
				if len(sig.Body) >= 3 {
					reason, _ = sig.Body[2].(uint32)
				}

				if newState == nmStateActivated {
					return nil
				}
				if newState >= nmStatePrepare && newState < nmStateActivated {
					seenActivating = true
					continue
				}
				if newState == nmStateFailed {
					if !seenActivating && reason == nmReasonNewActivation {
						continue
					}
					return fmt.Errorf("%s", formatConnectFailure(newState, reason))
				}
				// Ao trocar de rede estando conectado a outra, o NetworkManager primeiro
				// desativa a rede anterior (100 ACTIVATED -> 110 DEACTIVATING -> 30 DISCONNECTED,
				// geralmente com reason 60 = NEW_ACTIVATION) antes de iniciar PREPARE (40) na
				// nova rede. Ignoramos esse teardown esperado para não reportar falso erro.
				if newState <= nmStateDisconnected {
					if reason == nmReasonNewActivation ||
						oldState == nmStateActivated ||
						(oldState == nmStateDeactivating && !seenActivating) {
						continue
					}
					return fmt.Errorf("%s", formatConnectFailure(newState, reason))
				}
			}
		}
	}
}

// formatConnectFailure traduz os códigos NMDeviceStateReason em mensagens claras ao usuário.
func formatConnectFailure(state, reason uint32) string {
	switch reason {
	case nmReasonNoSecrets, nmReasonSupplicantDisconnect, nmReasonSupplicantCfgFailed, nmReasonSupplicantFailed, nmReasonSupplicantTimeout:
		return fmt.Sprintf("senha incorreta ou falha na autenticação Wi-Fi (estado %d, motivo %d)", state, reason)
	case nmReasonIPConfigUnavailable, nmReasonIPConfigExpired, nmReasonDHCPStartFailed, nmReasonDHCPError, nmReasonDHCPFailed:
		return fmt.Sprintf("falha ao obter endereço IP (DHCP) (estado %d, motivo %d)", state, reason)
	case nmReasonSSIDNotFound:
		return fmt.Sprintf("rede Wi-Fi não encontrada durante a conexão (estado %d, motivo %d)", state, reason)
	case nmReasonUserRequested:
		return fmt.Sprintf("conexão interrompida pelo usuário (estado %d, motivo %d)", state, reason)
	default:
		return fmt.Sprintf("falha na autenticação ou estabelecimento da conexão Wi-Fi (estado NetworkManager: %d)", state)
	}
}

// Disconnect desconecta a interface Wi-Fi ativa (ou em processo de conexão).
func (m *NMManager) Disconnect(ctx context.Context) error {
	if m.wifiDevice == "" {
		return fmt.Errorf("dispositivo Wi-Fi não inicializado")
	}

	devObj := m.conn.Object(nmBusName, m.wifiDevice)

	var state uint32
	if v, err := devObj.GetProperty("org.freedesktop.NetworkManager.Device.State"); err == nil {
		_ = v.Store(&state)
		if state <= nmStateUnavailable {
			return fmt.Errorf("dispositivo Wi-Fi indisponível ou desativado")
		}
		if state <= nmStateDisconnected {
			return fmt.Errorf("o Wi-Fi já se encontra desconectado")
		}
	}

	err := devObj.CallWithContext(ctx, "org.freedesktop.NetworkManager.Device.Disconnect", 0).Store()
	if err != nil {
		return fmt.Errorf("falha ao desconectar dispositivo Wi-Fi: %w", err)
	}

	return nil
}

// Forget remove todos os perfis salvos do NetworkManager correspondentes ao SSID informado.
func (m *NMManager) Forget(ctx context.Context, ssid string) error {
	if m.wifiDevice == "" {
		return fmt.Errorf("dispositivo Wi-Fi não inicializado")
	}

	allKnown, err := m.loadAllKnownConnections(ctx)
	if err != nil {
		return fmt.Errorf("falha ao consultar perfis salvos: %w", err)
	}
	paths := allKnown[ssid]
	if len(paths) == 0 {
		return fmt.Errorf("%w: '%s'", ErrProfileNotFound, ssid)
	}

	for _, savedConnPath := range paths {
		connObj := m.conn.Object(nmBusName, savedConnPath)
		if err := connObj.CallWithContext(ctx, "org.freedesktop.NetworkManager.Settings.Connection.Delete", 0).Store(); err != nil {
			return fmt.Errorf("falha ao remover perfil salvo de '%s': %w", ssid, err)
		}
	}

	return nil
}

// Current retorna as informações da conexão Wi-Fi ativa.
func (m *NMManager) Current(ctx context.Context) (Connection, error) {
	if m.wifiDevice == "" {
		return Connection{}, fmt.Errorf("dispositivo Wi-Fi não inicializado")
	}

	devObj := m.conn.Object(nmBusName, m.wifiDevice)

	var activeAPPath dbus.ObjectPath
	if v, err := devObj.GetProperty("org.freedesktop.NetworkManager.Device.Wireless.ActiveAccessPoint"); err == nil {
		_ = v.Store(&activeAPPath)
	}

	if activeAPPath == "/" || activeAPPath == "" {
		return Connection{}, ErrNoActiveConnection
	}

	apObj := m.conn.Object(nmBusName, activeAPPath)
	vSsid, err := apObj.GetProperty("org.freedesktop.NetworkManager.AccessPoint.Ssid")
	if err != nil {
		return Connection{}, fmt.Errorf("falha ao ler SSID do AP ativo: %w", err)
	}
	var ssidBytes []byte
	if err := vSsid.Store(&ssidBytes); err != nil || len(ssidBytes) == 0 {
		return Connection{}, fmt.Errorf("SSID ativo corrompido ou vazio")
	}

	var bssid string
	if vHw, err := apObj.GetProperty("org.freedesktop.NetworkManager.AccessPoint.HwAddress"); err == nil {
		_ = vHw.Store(&bssid)
	}

	var strength uint8
	if vStr, err := apObj.GetProperty("org.freedesktop.NetworkManager.AccessPoint.Strength"); err == nil {
		_ = vStr.Store(&strength)
	}

	var frequency uint32
	if vFreq, err := apObj.GetProperty("org.freedesktop.NetworkManager.AccessPoint.Frequency"); err == nil {
		_ = vFreq.Store(&frequency)
	}

	var ipAddr net.IP
	var ip4ConfigPath dbus.ObjectPath
	if vIp4, err := devObj.GetProperty("org.freedesktop.NetworkManager.Device.Ip4Config"); err == nil {
		if err := vIp4.Store(&ip4ConfigPath); err == nil && ip4ConfigPath != "/" && ip4ConfigPath != "" {
			ip4Obj := m.conn.Object(nmBusName, ip4ConfigPath)
			if vAddresses, err := ip4Obj.GetProperty("org.freedesktop.NetworkManager.IP4Config.AddressData"); err == nil {
				var addresses []map[string]dbus.Variant
				if err := vAddresses.Store(&addresses); err == nil && len(addresses) > 0 {
					if addrVar, ok := addresses[0]["address"]; ok {
						var ipStr string
						if err := addrVar.Store(&ipStr); err == nil {
							ipAddr = net.ParseIP(ipStr)
						}
					}
				}
			}
		}
	}

	return Connection{
		SSID:      string(ssidBytes),
		BSSID:     bssid,
		Interface: m.ifaceName,
		IPv4:      ipAddr,
		Strength:  strength,
		Frequency: frequency,
	}, nil
}
