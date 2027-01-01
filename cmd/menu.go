package cmd

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/spinner"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/spf13/cobra"
	"netwatch/internal/wifi"
)

// Cores Oficiais Catppuccin Mocha
var (
	catBase     = lipgloss.Color("#1e1e2e")
	catSurface0 = lipgloss.Color("#313244")
	catSurface1 = lipgloss.Color("#45475a")
	catOverlay0 = lipgloss.Color("#6c7086")
	catText     = lipgloss.Color("#cdd6f4")
	catLavender = lipgloss.Color("#b4befe")
	catGreen    = lipgloss.Color("#a6e3a1")
	catMauve    = lipgloss.Color("#cba6f7")
	catBlue     = lipgloss.Color("#89b4fa")
	catRed      = lipgloss.Color("#f38ba8")
	catYellow   = lipgloss.Color("#f9e2af")
)

// Estilos de Componentes
var (
	badgeStyle = lipgloss.NewStyle().
			Background(catLavender).
			Foreground(catBase).
			Bold(true).
			Padding(0, 1)

	subHeaderStyle = lipgloss.NewStyle().
			Foreground(catOverlay0).
			MarginLeft(1)

	panelStyle = lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(catSurface1).
			Padding(1, 2)

	spinnerStyle = lipgloss.NewStyle().
			Foreground(catYellow)

	helpKeyStyle = lipgloss.NewStyle().
			Foreground(catBlue).
			Bold(true)

	helpDescStyle = lipgloss.NewStyle().
			Foreground(catOverlay0)

	tabActiveStyle = lipgloss.NewStyle().
			Foreground(catBase).
			Background(catBlue).
			Bold(true).
			Padding(0, 2)

	tabInactiveStyle = lipgloss.NewStyle().
				Foreground(catOverlay0).
				Padding(0, 2)
)

// signalBars converte a força do sinal Wi-Fi (0-100%) em um indicador visual compacto de 4 barras.
func signalBars(strength uint8) string {
	switch {
	case strength >= 75:
		return "▂▄▆█"
	case strength >= 50:
		return "▂▄▆·"
	case strength >= 25:
		return "▂▄··"
	case strength > 0:
		return "▂···"
	default:
		return "····"
	}
}

// newSpinner constrói o spinner reusado por qualquer página que precise indicar uma operação
// em andamento (scan, connect, disconnect, diagnóstico).
func newSpinner() spinner.Model {
	s := spinner.New()
	s.Spinner = spinner.Dot
	s.Style = spinnerStyle
	return s
}

// menuChromeHeight é o número de linhas fixas consumidas por tudo que não é conteúdo da
// página ativa: cabeçalho, barra de abas, bordas/padding do painel e o rodapé.
const menuChromeHeight = 12

// panelHorizontalOverhead é a largura consumida pela borda (2) + padding horizontal (4) de panelStyle.
const panelHorizontalOverhead = 6

// minRefreshFeedback garante que o usuário veja claramente a animação do spinner ao apertar
// 'r' mesmo quando o D-Bus responde em poucos milissegundos (zerado em testes unitários).
var minRefreshFeedback = 350 * time.Millisecond

// waitMinDuration aguarda o tempo restante até minDur a partir de start, respeitando o feedback visual.
func waitMinDuration(start time.Time, minDur time.Duration) {
	if remaining := minDur - time.Since(start); remaining > 0 {
		time.Sleep(remaining)
	}
}

// page identifica uma das páginas navegáveis da TUI, trocáveis a qualquer momento via
// Tab/Shift+Tab ou pelos atalhos numéricos 1/2/3.
type page int

const (
	pageStatus page = iota
	pageWifi
	pageDiag
)

var pageOrder = []page{pageStatus, pageWifi, pageDiag}

func (p page) title() string {
	switch p {
	case pageStatus:
		return "Status"
	case pageWifi:
		return "Wi-Fi"
	case pageDiag:
		return "Diagnóstico"
	}
	return "?"
}

func (p page) next() page {
	for i, cur := range pageOrder {
		if cur == p {
			return pageOrder[(i+1)%len(pageOrder)]
		}
	}
	return pageStatus
}

func (p page) prev() page {
	for i, cur := range pageOrder {
		if cur == p {
			return pageOrder[(i-1+len(pageOrder))%len(pageOrder)]
		}
	}
	return pageStatus
}

// managerReadyMsg carrega o resultado (uma única vez, disparado em Init) da inicialização do
// wifi.Manager compartilhado por todas as páginas.
type managerReadyMsg struct {
	mgr wifi.Manager
	err error
}

// currentConnMsg carrega o resultado de uma consulta à conexão Wi-Fi atual — estado
// compartilhado entre as páginas Status e Wi-Fi (ex.: para o badge "Conectada" na lista de
// APs), evitando duas fontes de verdade divergentes.
type currentConnMsg struct {
	conn   wifi.Connection
	err    error
	manual bool
}

func initManagerCmd() tea.Cmd {
	return func() tea.Msg {
		mgr, err := newManager()
		return managerReadyMsg{mgr: mgr, err: err}
	}
}

func fetchCurrentConnCmd(mgr wifi.Manager) tea.Cmd {
	return fetchCurrentConnWithFeedbackCmd(mgr, false)
}

func fetchCurrentConnWithFeedbackCmd(mgr wifi.Manager, manual bool) tea.Cmd {
	return func() tea.Msg {
		start := time.Now()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		conn, err := mgr.Current(ctx)
		if manual {
			waitMinDuration(start, minRefreshFeedback)
		}
		return currentConnMsg{conn: conn, err: err, manual: manual}
	}
}

type model struct {
	page   page
	width  int
	height int

	spinner       spinner.Model
	spinnerActive bool

	mgr    wifi.Manager
	mgrErr error

	currentConn       wifi.Connection
	currentConnErr    error
	currentConnLoaded bool

	status statusPageModel
	wifi   wifiPageModel
	diag   diagPageModel
}

var menuCmd = &cobra.Command{
	Use:   "menu",
	Short: "Painel interativo profissional do NetWatch",
	RunE: func(cmd *cobra.Command, args []string) error {
		m := model{
			spinner: newSpinner(),
			status:  newStatusPageModel(),
			wifi:    newWifiPageModel(),
			diag:    newDiagPageModel(),
		}

		p := tea.NewProgram(m, tea.WithAltScreen())
		if _, err := p.Run(); err != nil {
			fmt.Fprintf(cmd.ErrOrStderr(), "Erro ao rodar TUI: %v\n", err)
			return &exitError{code: 2}
		}
		return nil
	},
}

func init() {
	menuCmd.Flags().StringVarP(&wifiInterface, "interface", "i", "", "Interface Wi-Fi a utilizar (padrão: melhor adaptador disponível)")
	rootCmd.AddCommand(menuCmd)
}

func (m model) Init() tea.Cmd {
	return initManagerCmd()
}

// capturingInput reporta se a página ativa está capturando entrada de texto livre (filtro de
// lista, campo de senha ou diálogo de confirmação) — nesse caso, teclas globais (trocar de
// aba, sair com "q", dígitos) não podem ser interceptadas.
func (m model) capturingInput() bool {
	return m.page == pageWifi && m.wifi.capturingInput()
}

// isLoading reporta se alguma operação em segundo plano está em andamento em qualquer
// página, para manter o spinner animando independentemente de qual página está ativa no
// momento (ex.: trocar de aba durante um scan não deve parar a animação).
func (m model) isLoading() bool {
	initialLoad := !m.currentConnLoaded && m.mgrErr == nil
	return initialLoad || m.status.isLoading() || m.wifi.isLoading() || m.diag.running
}

// onPageEntered dispara a carga automática de uma página ao entrar/trocar para ela: o scan
// de Wi-Fi e o diagnóstico rodam só na primeira visita (ver onEnter de cada sub-model), mas
// a conexão atual é sempre reconsultada — sem isso, Status/Wi-Fi ficam mostrando uma rede
// como conectada indefinidamente mesmo depois dela cair por qualquer motivo externo à TUI.
func (m *model) onPageEntered() tea.Cmd {
	var cmd tea.Cmd
	if m.mgr != nil && (m.page == pageStatus || m.page == pageWifi) {
		cmd = fetchCurrentConnCmd(m.mgr)
	}

	switch m.page {
	case pageWifi:
		var wifiCmd tea.Cmd
		m.wifi, wifiCmd = m.wifi.onEnter(m.mgr)
		cmd = tea.Batch(cmd, wifiCmd)
	case pageDiag:
		var diagCmd tea.Cmd
		m.diag, diagCmd = m.diag.onEnter()
		cmd = tea.Batch(cmd, diagCmd)
	}
	return cmd
}

// dispatchToPage repassa msg para o Update da página atualmente ativa.
func (m *model) dispatchToPage(msg tea.Msg) tea.Cmd {
	switch m.page {
	case pageStatus:
		var cmd tea.Cmd
		m.status, cmd = m.status.Update(msg, m.mgr, m.currentConn)
		return cmd
	case pageWifi:
		var cmd tea.Cmd
		m.wifi, cmd = m.wifi.Update(msg, m.mgr, m.currentConn.SSID)
		return cmd
	case pageDiag:
		var cmd tea.Cmd
		m.diag, cmd = m.diag.Update(msg)
		return cmd
	}
	return nil
}

func (m model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if keyMsg, ok := msg.(tea.KeyMsg); ok && keyMsg.String() == "ctrl+c" {
		m.wifi.cancelConnect()
		return m, tea.Quit
	}

	var cmd tea.Cmd

	switch msg := msg.(type) {
	case managerReadyMsg:
		m.mgr = msg.mgr
		m.mgrErr = msg.err
		if msg.err == nil {
			cmd = fetchCurrentConnCmd(m.mgr)
		}

	case currentConnMsg:
		m.currentConn = msg.conn
		m.currentConnErr = msg.err
		m.currentConnLoaded = true
		m.status = m.status.handleRefreshed(msg.manual)
		// Mantém o badge "● Conectada" da lista Wi-Fi sincronizado mesmo se currentConnMsg
		// chegar depois de wifiScannedMsg.
		m.wifi = m.wifi.syncCurrentSSID(m.currentConn.SSID)

	case statusDisconnectDoneMsg:
		m.status, cmd = m.status.handleDisconnectDone(msg)
		if msg.err == nil && m.mgr != nil {
			cmd = tea.Batch(cmd, fetchCurrentConnCmd(m.mgr))
		}

	case wifiScannedMsg:
		m.wifi, cmd = m.wifi.Update(msg, m.mgr, m.currentConn.SSID)

	case wifiConnectResultMsg:
		wasCurrentGen := msg.gen == m.wifi.connectGen
		m.wifi, cmd = m.wifi.Update(msg, m.mgr, m.currentConn.SSID)
		if wasCurrentGen && msg.err == nil && m.mgr != nil {
			cmd = tea.Batch(cmd, fetchCurrentConnCmd(m.mgr))
		}

	case wifiForgotMsg:
		m.wifi, cmd = m.wifi.Update(msg, m.mgr, m.currentConn.SSID)
		if msg.err == nil && m.mgr != nil {
			cmd = tea.Batch(cmd, fetchCurrentConnCmd(m.mgr))
		}

	case wifiDisconnectDoneMsg:
		m.wifi, cmd = m.wifi.Update(msg, m.mgr, m.currentConn.SSID)
		if msg.err == nil && m.mgr != nil {
			cmd = tea.Batch(cmd, fetchCurrentConnCmd(m.mgr))
		}

	case diagRanMsg:
		m.diag, cmd = m.diag.Update(msg)

	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		panelW := msg.Width - 2
		if panelW < 20 {
			panelW = 20
		}
		contentW := panelW - panelHorizontalOverhead
		if contentW < 14 {
			contentW = 14
		}
		contentH := msg.Height - menuChromeHeight
		if contentH < 3 {
			contentH = 3
		}
		m.status = m.status.resize(contentW, contentH)
		m.wifi = m.wifi.resize(contentW, contentH)
		m.diag = m.diag.resize(contentW, contentH)

	case spinner.TickMsg:
		if !m.isLoading() {
			m.spinnerActive = false
		} else {
			m.spinner, cmd = m.spinner.Update(msg)
		}

	case tea.KeyMsg:
		if !m.capturingInput() {
			switch msg.String() {
			case "q":
				m.wifi.cancelConnect()
				return m, tea.Quit
			case "tab":
				m.page = m.page.next()
				cmd = m.onPageEntered()
			case "shift+tab":
				m.page = m.page.prev()
				cmd = m.onPageEntered()
			case "1":
				m.page = pageStatus
				cmd = m.onPageEntered()
			case "2":
				m.page = pageWifi
				cmd = m.onPageEntered()
			case "3":
				m.page = pageDiag
				cmd = m.onPageEntered()
			default:
				cmd = m.dispatchToPage(msg)
			}
		} else {
			cmd = m.dispatchToPage(msg)
		}

	default:
		// Outras mensagens (ex.: piscar do cursor do textinput) — repassa para a página ativa.
		cmd = m.dispatchToPage(msg)
	}

	if m.isLoading() && !m.spinnerActive {
		m.spinnerActive = true
		cmd = tea.Batch(cmd, spinner.Tick)
	}
	return m, cmd
}

func (m model) View() string {
	var s strings.Builder

	s.WriteString(badgeStyle.Render(" NETWATCH "))
	s.WriteString(subHeaderStyle.Render("Network Manager Console"))
	s.WriteString("\n\n")

	for _, p := range pageOrder {
		style := tabInactiveStyle
		if p == m.page {
			style = tabActiveStyle
		}
		s.WriteString(style.Render(p.title()))
		s.WriteString(" ")
	}
	s.WriteString("\n\n")

	spinnerView := m.spinner.View()

	var content string
	switch m.page {
	case pageStatus:
		content = m.status.View(m.currentConn, m.currentConnErr, m.mgrErr, spinnerView)
	case pageWifi:
		content = m.wifi.View(m.mgrErr, spinnerView)
	case pageDiag:
		content = m.diag.View(spinnerView)
	}

	panel := panelStyle
	if m.width > 2 {
		panel = panel.Width(m.width - 2)
	}
	s.WriteString(panel.Render(content))
	s.WriteString("\n\n")

	s.WriteString(m.footerHints())

	return s.String()
}

func (m model) footerHints() string {
	var parts []string
	addHint := func(key, desc string) {
		parts = append(parts, helpKeyStyle.Render(key)+helpDescStyle.Render(" "+desc))
	}

	switch m.page {
	case pageStatus:
		addHint("r", "Atualizar")
		if m.currentConn.SSID != "" {
			addHint("d", "Desconectar")
		}
	case pageWifi:
		switch m.wifi.sub {
		case wifiViewList:
			addHint("↑/↓", "Navegar")
			addHint("Enter", "Conectar")
			addHint("r", "Escanear")
			addHint("/", "Filtrar")
			if item, ok := m.wifi.selectedAP(); ok {
				if item.connected {
					addHint("d", "Desconectar")
				}
				if item.ap.Known {
					if item.ap.Secured && item.ap.Security != wifi.SecurityEnterprise {
						addHint("p", "Senha")
					}
					addHint("x", "Esquecer")
				}
			}
		case wifiViewPassword:
			addHint("Enter", "Confirmar")
			addHint("Esc", "Cancelar")
		case wifiViewConfirmForget:
			addHint("y", "Confirmar")
			addHint("n/Esc", "Cancelar")
		case wifiViewConnecting:
			addHint("Esc", "Cancelar")
		case wifiViewResult:
			if m.wifi.canRetryWithPassword() {
				addHint("p", "Nova senha")
			}
			addHint("Enter/Esc", "Voltar")
		}
	case pageDiag:
		addHint("r", "Reexecutar")
		addHint("↑/↓/PgUp/PgDn", "Rolar")
	}
	addHint("1-3/Tab", "Abas")
	addHint("q", "Sair")

	return strings.Join(parts, helpDescStyle.Render("  •  "))
}
