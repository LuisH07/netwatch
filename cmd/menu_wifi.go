package cmd

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/list"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"netwatch/internal/wifi"
)

// wifiSubView identifica em que passo do fluxo de conexão a página Wi-Fi está.
type wifiSubView int

const (
	wifiViewList wifiSubView = iota
	wifiViewPassword
	wifiViewConnecting
	wifiViewResult
	wifiViewConfirmForget
)

// apItem adapta wifi.AccessPoint para list.Item, com badges de status e metadados ricos.
type apItem struct {
	ap        wifi.AccessPoint
	connected bool
}

func (i apItem) Title() string {
	if i.connected {
		return i.ap.SSID + "  ● Conectada"
	}
	if i.ap.Known {
		return i.ap.SSID + "  ✓ Salva"
	}
	return i.ap.SSID
}

func (i apItem) Description() string {
	parts := []string{fmt.Sprintf("%s %d%%", signalBars(i.ap.Strength), i.ap.Strength)}
	if band := i.ap.Band(); band != "" {
		parts = append(parts, band)
	}
	parts = append(parts, i.ap.SecurityLabel())
	if i.ap.BSSID != "" {
		parts = append(parts, i.ap.BSSID)
	}
	return strings.Join(parts, "  •  ")
}

func (i apItem) FilterValue() string { return i.ap.SSID }

// wifiPageModel é a página "Wi-Fi": lista de Access Points + fluxo de conexão (auto-connect
// em redes salvas, senha quando necessário, esquecer perfil salvo, spinner e resultado).
type wifiPageModel struct {
	loaded   bool
	lastAPs  []wifi.AccessPoint
	list     list.Model
	scanning bool
	scanErr  error

	sub             wifiSubView
	pwInput         textinput.Model
	targetSSID      string
	targetSecured   bool
	targetSecurity  wifi.SecurityType
	targetKnown     bool

	connecting    bool
	forgetting    bool
	disconnecting bool
	connectGen    int
	connectCancel context.CancelFunc
	connectErr    error
	connectOK     bool
	connectedSSID string
	actionNotice  string
}

// wifiScannedMsg carrega o resultado de um escaneamento de Access Points.
type wifiScannedMsg struct {
	aps    []wifi.AccessPoint
	err    error
	manual bool
}

// wifiConnectResultMsg carrega o resultado de uma tentativa de conexão. gen identifica a
// tentativa que a originou — usado para descartar resultados de tentativas já
// canceladas/substituídas (ver wifiPageModel.connectGen).
type wifiConnectResultMsg struct {
	ssid string
	gen  int
	err  error
}

// wifiForgotMsg carrega o resultado da remoção de um perfil salvo.
type wifiForgotMsg struct {
	ssid string
	err  error
}

// wifiDisconnectDoneMsg carrega o resultado da desconexão acionada diretamente na aba Wi-Fi.
type wifiDisconnectDoneMsg struct {
	ssid string
	err  error
}

func newWifiPageModel() wifiPageModel {
	d := list.NewDefaultDelegate()
	d.Styles.SelectedTitle = lipgloss.NewStyle().
		Foreground(catGreen).
		Bold(true).
		Border(lipgloss.NormalBorder(), false, false, false, true).
		BorderForeground(catGreen).
		PaddingLeft(1)
	d.Styles.SelectedDesc = lipgloss.NewStyle().Foreground(catText).PaddingLeft(2)
	d.Styles.NormalTitle = lipgloss.NewStyle().Foreground(catText).PaddingLeft(2)
	d.Styles.NormalDesc = lipgloss.NewStyle().Foreground(catOverlay0).PaddingLeft(2)

	l := list.New(nil, d, 0, 0)
	l.Title = "Redes Wi-Fi"
	l.Styles.Title = lipgloss.NewStyle().Foreground(catBlue).Bold(true).MarginBottom(1)
	l.FilterInput.Prompt = "Filtrar: "
	l.FilterInput.Placeholder = "digite o nome da rede"
	l.SetShowStatusBar(false)
	l.SetFilteringEnabled(true)
	l.SetShowHelp(false)
	l.SetShowPagination(false)

	pw := textinput.New()
	pw.EchoMode = textinput.EchoPassword
	pw.EchoCharacter = '•'
	pw.Placeholder = "senha"
	pw.CharLimit = 128

	return wifiPageModel{list: l, pwInput: pw}
}

// scanCmd consulta a lista de APs; quando activeScan é true (tecla 'r'), aciona primeiro um
// scan real de hardware via RequestScan no NetworkManager e garante feedback visual mínimo.
func scanCmd(mgr wifi.Manager, activeScan bool) tea.Cmd {
	return func() tea.Msg {
		start := time.Now()
		if activeScan {
			scanCtx, scanCancel := context.WithTimeout(context.Background(), 6*time.Second)
			_ = mgr.Scan(scanCtx)
			scanCancel()
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		aps, err := mgr.List(ctx)
		if activeScan {
			waitMinDuration(start, minRefreshFeedback)
		}
		return wifiScannedMsg{aps: aps, err: err, manual: activeScan}
	}
}

func connectCmd(ctx context.Context, mgr wifi.Manager, ssid, password string, gen int) tea.Cmd {
	return func() tea.Msg {
		err := mgr.Connect(ctx, ssid, password)
		return wifiConnectResultMsg{ssid: ssid, gen: gen, err: err}
	}
}

func forgetCmd(mgr wifi.Manager, ssid string) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return wifiForgotMsg{ssid: ssid, err: mgr.Forget(ctx, ssid)}
	}
}

func disconnectWifiTabCmd(mgr wifi.Manager, ssid string) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return wifiDisconnectDoneMsg{ssid: ssid, err: mgr.Disconnect(ctx)}
	}
}

func (m wifiPageModel) isLoading() bool {
	return m.scanning || m.connecting || m.forgetting || m.disconnecting
}

func (m *wifiPageModel) cancelConnect() {
	if m.connectCancel != nil {
		m.connectCancel()
		m.connectCancel = nil
	}
}

func (m wifiPageModel) selectedAP() (apItem, bool) {
	item, ok := m.list.SelectedItem().(apItem)
	return item, ok
}

// canRetryWithPassword indica se a tela de resultado permite abrir diretamente o prompt de
// nova senha (útil quando a senha de uma rede salva mudou no roteador).
func (m wifiPageModel) canRetryWithPassword() bool {
	return m.sub == wifiViewResult && !m.connectOK && m.targetSecured && m.targetSecurity != wifi.SecurityEnterprise
}

// capturingInput reporta se a página está capturando entrada dedicada (filtro da lista de APs,
// campo de senha ou confirmação de esquecer rede) — usado pelo model de topo para não
// interceptar teclas globais nesse caso.
func (m wifiPageModel) capturingInput() bool {
	return m.sub == wifiViewPassword || m.sub == wifiViewConfirmForget || m.list.FilterState() == list.Filtering
}

func (m wifiPageModel) resize(width, height int) wifiPageModel {
	m.list.SetSize(width, height)
	m.pwInput.Width = width
	return m
}

// onEnter dispara a primeira carga rápida (cache do NetworkManager) ao visitar a página.
func (m wifiPageModel) onEnter(mgr wifi.Manager) (wifiPageModel, tea.Cmd) {
	if m.loaded || mgr == nil {
		return m, nil
	}
	m.loaded = true
	m.scanning = true
	return m, scanCmd(mgr, false)
}

// syncCurrentSSID atualiza o badge "● Conectada" (e mantém a rede ativa no topo) caso
// currentConnMsg chegue depois da lista de APs já ter sido preenchida.
func (m wifiPageModel) syncCurrentSSID(currentSSID string) wifiPageModel {
	if len(m.lastAPs) == 0 {
		return m
	}
	m.list.SetItems(apItemsFromAPs(m.lastAPs, currentSSID))
	return m
}

// apItemsFromAPs converte AccessPoints em itens da lista, fixando a rede atualmente
// conectada no topo da exibição.
func apItemsFromAPs(aps []wifi.AccessPoint, currentSSID string) []list.Item {
	items := make([]list.Item, 0, len(aps))
	var others []list.Item
	for _, ap := range aps {
		item := apItem{ap: ap, connected: currentSSID != "" && ap.SSID == currentSSID}
		if item.connected {
			items = append(items, item)
		} else {
			others = append(others, item)
		}
	}
	return append(items, others...)
}

func (m wifiPageModel) openPasswordPrompt() (wifiPageModel, tea.Cmd) {
	m.sub = wifiViewPassword
	m.pwInput.SetValue("")
	m.pwInput.Focus()
	return m, textinput.Blink
}

func (m wifiPageModel) startConnect(mgr wifi.Manager, password string) (wifiPageModel, tea.Cmd) {
	m.pwInput.Blur()
	m.sub = wifiViewConnecting
	m.connecting = true
	m.actionNotice = ""
	m.connectGen++
	gen := m.connectGen
	// 45s: handshake WPA + DHCP em redes domésticas mais lentas costuma passar de 15s.
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	m.connectCancel = cancel
	return m, connectCmd(ctx, mgr, m.targetSSID, password, gen)
}

func (m wifiPageModel) Update(msg tea.Msg, mgr wifi.Manager, currentSSID string) (wifiPageModel, tea.Cmd) {
	switch msg := msg.(type) {
	case wifiScannedMsg:
		m.scanning = false
		m.scanErr = msg.err
		if msg.err == nil {
			m.lastAPs = msg.aps
			m.list.SetItems(apItemsFromAPs(msg.aps, currentSSID))
			if msg.manual {
				m.actionNotice = "Lista atualizada às " + time.Now().Format("15:04:05")
			}
		}
		return m, nil

	case wifiConnectResultMsg:
		if msg.gen != m.connectGen {
			// Resultado de uma tentativa já cancelada/substituída — ignora.
			return m, nil
		}
		m.cancelConnect()
		m.connecting = false
		m.connectErr = msg.err
		m.connectOK = msg.err == nil
		m.connectedSSID = msg.ssid
		m.sub = wifiViewResult
		return m, nil

	case wifiForgotMsg:
		m.forgetting = false
		m.sub = wifiViewList
		if msg.err != nil {
			m.scanErr = msg.err
			return m, nil
		}
		m.scanErr = nil
		m.actionNotice = fmt.Sprintf("Perfil de '%s' removido.", msg.ssid)
		if mgr != nil {
			m.scanning = true
			return m, scanCmd(mgr, false)
		}
		return m, nil

	case wifiDisconnectDoneMsg:
		m.disconnecting = false
		if msg.err != nil {
			m.scanErr = msg.err
			return m, nil
		}
		m.scanErr = nil
		m.actionNotice = fmt.Sprintf("Desconectado de '%s'.", msg.ssid)
		return m, nil

	case tea.KeyMsg:
		switch m.sub {
		case wifiViewPassword:
			switch msg.String() {
			case "esc":
				m.sub = wifiViewList
				m.pwInput.Blur()
				return m, nil
			case "enter":
				if strings.TrimSpace(m.pwInput.Value()) == "" {
					return m, nil
				}
				return m.startConnect(mgr, m.pwInput.Value())
			}
			var cmd tea.Cmd
			m.pwInput, cmd = m.pwInput.Update(msg)
			return m, cmd

		case wifiViewConfirmForget:
			switch msg.String() {
			case "y", "Y", "s", "S", "enter":
				if mgr == nil || m.forgetting {
					m.sub = wifiViewList
					return m, nil
				}
				m.forgetting = true
				m.sub = wifiViewList
				return m, forgetCmd(mgr, m.targetSSID)
			case "n", "N", "esc":
				m.sub = wifiViewList
				return m, nil
			}
			return m, nil

		case wifiViewConnecting:
			if msg.String() == "esc" && m.connectCancel != nil {
				m.connectCancel()
				m.connectCancel = nil
				m.connecting = false
				m.connectGen++ // invalida qualquer resultado que ainda chegue dessa tentativa
				m.sub = wifiViewList
			}
			return m, nil

		case wifiViewResult:
			switch msg.String() {
			case "d":
				item, ok := m.selectedAP()
				if !ok || mgr == nil || !item.connected || m.disconnecting {
					return m, nil
				}
				m.disconnecting = true
				m.scanErr = nil
				m.actionNotice = ""
				return m, disconnectWifiTabCmd(mgr, item.ap.SSID)
			case "p":
				if m.canRetryWithPassword() && mgr != nil {
					return m.openPasswordPrompt()
				}
			case "enter", "esc":
				m.sub = wifiViewList
				if mgr != nil {
					m.scanning = true
					return m, scanCmd(mgr, false)
				}
			}
			return m, nil

		default: // wifiViewList
			if m.list.FilterState() == list.Filtering {
				var cmd tea.Cmd
				m.list, cmd = m.list.Update(msg)
				return m, cmd
			}
			switch msg.String() {
			case "r":
				if mgr == nil || m.scanning {
					return m, nil
				}
				m.scanning = true
				m.scanErr = nil
				m.actionNotice = ""
				return m, scanCmd(mgr, true)
			case "d":
				item, ok := m.selectedAP()
				if !ok || mgr == nil || !item.connected || m.disconnecting {
					return m, nil
				}
				m.disconnecting = true
				m.scanErr = nil
				m.actionNotice = ""
				return m, disconnectWifiTabCmd(mgr, item.ap.SSID)
			case "p":
				item, ok := m.selectedAP()
				if !ok || mgr == nil || !item.ap.Known || !item.ap.Secured || item.ap.Security == wifi.SecurityEnterprise {
					return m, nil
				}
				m.targetSSID = item.ap.SSID
				m.targetSecured = item.ap.Secured
				m.targetSecurity = item.ap.Security
				m.targetKnown = item.ap.Known
				return m.openPasswordPrompt()
			case "x":
				item, ok := m.selectedAP()
				if !ok || mgr == nil || !item.ap.Known || m.forgetting {
					return m, nil
				}
				m.targetSSID = item.ap.SSID
				m.targetSecured = item.ap.Secured
				m.targetSecurity = item.ap.Security
				m.targetKnown = item.ap.Known
				m.actionNotice = ""
				m.sub = wifiViewConfirmForget
				return m, nil
			case "enter":
				item, ok := m.selectedAP()
				if !ok || mgr == nil || item.connected {
					return m, nil
				}
				m.targetSSID = item.ap.SSID
				m.targetSecured = item.ap.Secured
				m.targetSecurity = item.ap.Security
				m.targetKnown = item.ap.Known
				// Redes já conhecidas conectam direto usando o perfil salvo no NetworkManager.
				if item.ap.Known {
					return m.startConnect(mgr, "")
				}
				if item.ap.Security == wifi.SecurityEnterprise {
					m.connectOK = false
					m.connectedSSID = item.ap.SSID
					m.connectErr = wifi.ErrEnterpriseNotSupported
					m.sub = wifiViewResult
					return m, nil
				}
				if item.ap.Secured {
					return m.openPasswordPrompt()
				}
				return m.startConnect(mgr, "")
			}
			var cmd tea.Cmd
			m.list, cmd = m.list.Update(msg)
			return m, cmd
		}

	default:
		// Mensagens internas de componentes (ex.: list.FilterMatchesMsg, que aplica o
		// resultado assíncrono da filtragem, ou o piscar do cursor do textinput de senha)
		// precisam ser repassadas ao componente ativo — sem isso, o filtro da lista nunca
		// chega a estreitar os itens visíveis.
		switch m.sub {
		case wifiViewList:
			var cmd tea.Cmd
			m.list, cmd = m.list.Update(msg)
			return m, cmd
		case wifiViewPassword:
			var cmd tea.Cmd
			m.pwInput, cmd = m.pwInput.Update(msg)
			return m, cmd
		}
	}
	return m, nil
}

func (m wifiPageModel) View(mgrErr error, spinnerView string) string {
	if mgrErr != nil {
		return checkErrText.Render("Erro ao inicializar NetworkManager: "+mgrErr.Error()) +
			"\n\n" + helpDescStyle.Render("Corrija e reinicie a TUI para tentar novamente.")
	}

	switch m.sub {
	case wifiViewPassword:
		var b strings.Builder
		if m.targetKnown {
			b.WriteString(fmt.Sprintf("Atualizar senha da rede salva: %s\n\n", m.targetSSID))
		} else {
			b.WriteString(fmt.Sprintf("Rede protegida: %s\n\n", m.targetSSID))
		}
		b.WriteString("Senha: ")
		b.WriteString(m.pwInput.View())
		return b.String()

	case wifiViewConfirmForget:
		return fmt.Sprintf("Esquecer perfil salvo de %s?\n\n%s",
			checkSection.Render(m.targetSSID),
			helpDescStyle.Render("Pressione y para confirmar ou n/Esc para cancelar."))

	case wifiViewConnecting:
		return fmt.Sprintf("%s Conectando a %s...", spinnerView, m.targetSSID)

	case wifiViewResult:
		if m.connectOK {
			return checkOKMark + " Conectado a " + m.connectedSSID + " com sucesso!"
		}
		msg := checkFailMark + " Falha ao conectar a " + m.connectedSSID + ": " + m.connectErr.Error()
		if m.canRetryWithPassword() {
			msg += "\n\n" + helpDescStyle.Render("Dica: pressione p para informar uma nova senha.")
		}
		return msg
	}

	// wifiViewList
	if m.disconnecting {
		return spinnerView + " Desconectando..."
	}
	if m.forgetting {
		return spinnerView + " Removendo perfil salvo..."
	}
	if m.scanning && len(m.list.Items()) == 0 {
		return spinnerView + " Escaneando redes Wi-Fi..."
	}
	var b strings.Builder
	if m.scanning {
		b.WriteString(spinnerView)
		b.WriteString(" Atualizando lista...\n\n")
	}
	if m.actionNotice != "" {
		b.WriteString(checkOKMark + " " + helpDescStyle.Render(m.actionNotice) + "\n\n")
	}
	if m.scanErr != nil {
		b.WriteString(checkErrText.Render("Erro ao escanear: " + m.scanErr.Error()))
		b.WriteString("\n\n")
	}
	if !m.scanning && len(m.list.Items()) == 0 {
		b.WriteString(helpDescStyle.Render("Nenhuma rede Wi-Fi encontrada no alcance.\nPressione r para escanear novamente."))
		return b.String()
	}
	b.WriteString(m.list.View())
	return b.String()
}
