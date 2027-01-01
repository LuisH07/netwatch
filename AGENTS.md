# AGENTS.md — NetWatch

Instruções de engenharia, arquitetura e invariantes do repositório **NetWatch** para agentes de código.

---

## 1. Visão Geral & Invariantes Inegociáveis

O **NetWatch** é uma CLI e TUI **exclusivamente Linux** em **Go 1.25+** para gerenciamento diário de Wi-Fi (ex.: integrado à Waybar no Arch Linux / Hyprland / Sway) e diagnóstico paralelo de rede via **Netlink**, **sockets ICMP nativos** e **NetworkManager (D-Bus)**.

1. **Zero Wrappers de Subprocessos:** Nunca invocar `exec.Command` para `ping`, `ip`, `nmcli`, `iwconfig`, `wpa_cli` ou similares. Toda comunicação com o sistema operacional e a rede deve ocorrer via sockets nativos, Netlink, bibliotecas puras em Go ou D-Bus.
2. **Sem `root` obrigatório:** Diagnósticos ICMP devem usar *unprivileged ping sockets* (`udp4`), e gerenciamento Wi-Fi ocorre via barramento de sistema D-Bus do NetworkManager.
3. **Sem `os.Exit` dentro de lógica de comandos:** Todos os subcomandos Cobra (`check`, `wifi`, `menu`, etc.) usam `RunE` e retornam `*exitError{code: N}` para que `cmd.Execute()` encerre o processo após executar todos os `defer`s.
4. **Convenção de Exit Codes & Streams:**
   - `0`: Sucesso / rede saudável (`HEALTHY`).
   - `1`: Problema de rede (`DEGRADED / OFFLINE`) ou falha operacional (ex.: falha ao conectar/desconectar/escanear/esquecer Wi-Fi).
   - `2`: Erro de sistema, configuração, inicialização do D-Bus/NetworkManager ou erro de parsing do Cobra.
   - `rootCmd` define `SilenceErrors: true` e `SilenceUsage: true`; `Execute()` imprime em `os.Stderr` apenas erros que não sejam `*exitError`. Erros operacionais da CLI devem sempre ser escritos em `cmd.ErrOrStderr()` e saídas normais/JSON em `cmd.OutOrStdout()`.
5. **Idioma e Estilo:**
   - Mensagens de interface (CLI/TUI), erros voltados ao usuário e comentários de código: **Português (pt-BR)**.
   - Nomes de testes, mensagens de falha de testes (`t.Errorf`/`t.Fatalf`), identificadores Go e `README.md`: **Inglês**.
   - Commits: **Conventional Commits** (`feat(menu):`, `fix(wifi):`, `refactor(check):`, `docs:`, `ci:`).

---

## 2. Mapa do Projeto

```text
netwatch/
├── main.go                              # Entrypoint mínimo -> cmd.Execute()
├── go.mod / go.sum                      # Módulo netwatch (Go 1.25.0)
├── install.sh                           # Instalador Linux dual-mode (build local ou download da Release)
├── README.md                            # Documentação pública em inglês
├── AGENTS.md                            # Regras e contexto de engenharia para agentes
├── assets/demo.png                      # Screenshot da TUI
├── .github/workflows/
│   ├── ci.yaml                          # CI em push/PR para main: go vet + go test -race
│   └── release.yaml                     # Vet + test -race + cross-compile linux/amd64 e arm64 em tags v*
├── cmd/                                 # Camada CLI (Cobra) + TUI (Bubble Tea / Lip Gloss / Bubbles)
│   ├── root.go / root_test.go           # rootCmd, --version (ldflags), SilenceErrors/Usage, Execute(), resolveExitCode()
│   ├── check.go / check_test.go         # `netwatch check` (--dns-target, --tcp-target, --json), exitError
│   ├── check_report.go / _test.go       # Motor compartilhado: runDiagnostics() + renderCheckReport()
│   ├── wifi.go / wifi_test.go           # `netwatch wifi` (--interface, --json), `list` (--rescan, --json), `connect` (-p), `disconnect`, `forget`
│   ├── menu.go / menu_test.go           # App TUI multipágina (`netwatch menu` --interface), paleta Catppuccin Mocha, signalBars, roteamento
│   ├── menu_status.go / _test.go        # Aba 1: Status rico da conexão (SSID, sinal, banda, BSSID, interface, IP) + refresh/disconnect
│   ├── menu_wifi.go / _test.go          # Aba 2: Lista deduplicada de APs, auto-connect em redes salvas, filtro `/`, `r` scan ativo, `p` senha, `x` esquecer
│   └── menu_diag.go / _test.go          # Aba 3: Viewport rolável (`↑/↓/j/k/PgUp/PgDn`) com saída de runDiagnostics/renderCheckReport
└── internal/
    ├── network/                         # Diagnóstico nativo de rede (sem D-Bus)
    │   ├── interface.go / _test.go      # GetDefaultInterface() via netlink.RouteGet(1.1.1.1), ErrNoActiveInterface
    │   ├── route.go / _test.go          # GetDefaultRoute() via netlink.RouteGet(1.1.1.1) + netlink.LinkByIndex
    │   ├── icmp.go / _test.go           # Ping() via golang.org/x/net/icmp ("udp4") + ipv4.FlagTTL
    │   ├── dns.go / _test.go            # Resolve() via net.Resolver{PreferGo: true} ("ip4")
    │   └── tcp.go / _test.go            # CheckTCP() via net.Dialer.DialContext("tcp", addr)
    └── wifi/                            # Integração NetworkManager via godbus/v5
        ├── wifi.go                      # Interface Manager, SecurityType, BandLabel(), AccessPoint, Connection
        └── networkmanager.go / _test.go # NMManager, ErrNoActiveConnection, ErrProfileNotFound, ErrEnterpriseNotSupported
```

---

## 3. Arquitetura & Contratos

### 3.1 Diagnóstico (`cmd/check_report.go` + `internal/network/`)
- **Compute vs Render separados:** `runDiagnostics()` computa `checkReport` sem imprimir nada; `renderCheckReport(checkReport)` renderiza o relatório com cores Catppuccin Mocha. Tanto `netwatch check` quanto a aba **Diagnóstico** da TUI reutilizam exatamente essas duas funções — nunca duplicar lógica ou formatação entre CLI e TUI.
- **Execução concorrente:** Após resolver interface padrão e rota padrão (falha em qualquer um interrompe cedo com `InterfaceErr`/`RouteErr` → exit code `2`), `runDiagnostics()` dispara **ICMP (para o gateway)**, **DNS (`dnsTarget`, padrão `google.com`)** e **TCP (`tcpTarget`, padrão `9.9.9.9:443`)** em 3 goroutines com canais bufferizados (`make(chan checkStage, 1)`) sob um `context.WithTimeout` de `5s`.
- **Interface DOWN:** Se `GetDefaultInterface()` retornar `Up: false`, não é `InterfaceErr` — marca `report.Degraded = true` (exit code `1`) e continua o diagnóstico.

### 3.2 Gerenciamento Wi-Fi (`internal/wifi/`)
- **Descoberta de adaptador:** `NewNetworkManagerForInterface(ifaceName)` permite seleção explícita (`--interface`); sem preferência, prioriza o adaptador Wi-Fi no estado mais ativo (ex.: conectado > desconectado > indisponível).
- **Contrato de `wifi.Manager`:**
  - `Current(ctx)` retorna `wifi.ErrNoActiveConnection` quando não há AP ativo (estado normal, não erro de D-Bus), e inclui `SSID`, `BSSID`, `Interface`, `IPv4`, `Strength` e `Frequency`.
  - `List(ctx)` carrega perfis salvos **uma única vez** por chamada (`loadKnownConnections`), deduplica APs por SSID mantendo o sinal mais forte (desempate por maior frequência) e ordena por `Strength` decrescente → `Known` → `SSID`.
  - `Scan(ctx)` aciona `Device.Wireless.RequestScan({})` e aguarda atualização de `LastScan` (ignorando rate-limit `"Scanning not allowed"` do NM).
  - `Connect(ctx, ssid, password)` tem **contrato síncrono estrito**: escolhe o AP de maior sinal para o SSID, classifica segurança (`Aberta`, `WEP`, `WPA/WPA2`, `WPA3`, `WPA2/WPA3`, `802.1X`), usa `key-mgmt = "sae"` para WPA3 puro e `ipv6.method = "auto"`, escuta sinais D-Bus `Device.StateChanged` e bloqueia até atingir `ACTIVATED (100)`, falhar (`FAILED (120)` ou `<= DISCONNECTED (30)`), ou expirar `ctx`.
  - `Disconnect(ctx)` valida `Device.State` (permite desconectar em estados `> DISCONNECTED`, incluindo handshake/DHCP intermediário) antes de chamar `Device.Disconnect`.
  - `Forget(ctx, ssid)` remove o perfil salvo via `Settings.Connection.Delete` ou retorna `ErrProfileNotFound`.

### 3.3 TUI Multipágina (`cmd/menu*.go`)
- **Arquitetura Elm (Bubble Tea):**
  - `model` (`cmd/menu.go`) é o coordenador de topo: mantém uma única instância de `wifi.Manager` (inicializada em `Init()`), `currentConn` compartilhado entre **Status** e **Wi-Fi**, `spinner` global e o roteamento das 3 abas (`Tab`/`Shift+Tab` ou `1`/`2`/`3`).
  - `statusPageModel`, `wifiPageModel` e `diagPageModel` são sub-models isolados com `resize(w, h)`, `Update(...)` e `View(...)`.
  - **Auto-connect em redes salvas:** na aba Wi-Fi (e em `netwatch wifi connect`), selecionar rede com `Known: true` conecta diretamente sem pedir senha. `p` abre prompt de nova senha (na lista ou na tela de falha de conexão); `x` abre confirmação `wifiViewConfirmForget` para esquecer o perfil salvo; `r` dispara scan ativo de hardware (`mgr.Scan` + `mgr.List`), enquanto `onEnter` usa leitura rápida do cache para abertura instantânea na Waybar.
  - **Identidade visual & Layout:** Paleta **Catppuccin Mocha** centralizada em `cmd/menu.go` e reutilizada por `cmd/check_report.go`. `menuChromeHeight = 12` e `panelHorizontalOverhead = 6` ajustam o tamanho interno dos componentes para janelas flutuantes compactas.

---

## 4. Armadilhas Conhecidas & Regressões (Não Reintroduzir)

Ao editar o código, preserve obrigatoriamente estas soluções de bugs reais já corrigidos e cobertos por testes de regressão:

1. **D-Bus `GetSettings` usa `"802-11-wireless"`, nunca `"wifi"`:** `"wifi"` é alias de CLI (`nmcli`); via D-Bus a seção é sempre `"802-11-wireless"`.
2. **D-Bus `Settings.Connection.Update` não pode reenviar o mapa bruto de `GetSettings`:** Propriedades complexas (ex.: `ipv6.addresses` com assinatura D-Bus `a(ayuay)`) perdem a assinatura original ao passar por `dbus.Variant` genérico em Go. `updateConnectionPassword()` deve reconstruir apenas seções seguras (`connection`, `802-11-wireless`, `802-11-wireless-security`, `ipv4`, `ipv6`), preservando `key-mgmt` salvo e usando `ipv6.method = "auto"`.
3. **Aridade de `ActivateConnection`:** O método D-Bus retorna 1 parâmetro de saída (`dbus.ObjectPath`); sempre chamar `.Store(&activatedConn)`, nunca `.Store()` vazio.
4. **Teardown de rede anterior em `Connect()`:** Ao trocar de rede já estando conectado a outra, o NetworkManager emite `StateChanged` com `ACTIVATED (100)` → `DEACTIVATING (110)` → `DISCONNECTED (30)` (geralmente com `reason = 60 / NEW_ACTIVATION`) antes de iniciar `PREPARE (40)` na nova rede. Rastrear `seenActivating` e ignorar esse teardown (`reason == 60`, `old == 100`, ou `old == 110 && !seenActivating`) para não reportar falso erro de estado 30.
5. **Timeouts em `Connect()`:** Usar `45s` para conexão (handshake WPA + DHCP frequentemente ultrapassa `15s`) e **nunca** compartilhar o contexto curto (`5s`) de listagem de APs com a chamada de `Connect()`.
6. **ICMP unprivileged Echo ID e goroutine única:** Em *ping sockets* Linux (`udp4`), o kernel reescreve o Echo ID para a porta local do socket — validar respostas usando `conn.LocalPort()`. Manter uma única goroutine leitora em `ping()` para evitar vazamento em pacotes espúrios/cancelamento.
7. **Gate `capturingInput()` na TUI:** Enquanto `wifiViewPassword`, `wifiViewConfirmForget` ou `list.Filtering` estiverem ativos, `model.Update` NÃO pode interceptar teclas globais (`q`, `1-3`, `tab`).
8. **Forwarding de mensagens em `wifiPageModel.Update`:** O `default:` do switch de mensagens DEVE encaminhar mensagens desconhecidas para `m.list.Update(msg)` (em `wifiViewList`) e `m.pwInput.Update(msg)` (em `wifiViewPassword`). Sem isso, `list.FilterMatchesMsg` (assíncrono) é descartado e a filtragem `/` nunca estreita a lista.
9. **Geração de conexão (`connectGen`):** Cancelar conexão com `Esc` incrementa `connectGen` e chama `connectCancel()`. Resultados tardios com `msg.gen != m.connectGen` devem ser descartados.
10. **Sincronização de `currentConn` na TUI:** `onPageEntered()` sempre dispara `fetchCurrentConnCmd` ao entrar em **Status** ou **Wi-Fi**, e `currentConnMsg` chama `m.wifi.syncCurrentSSID(...)` para manter o badge `● Conectada` e a fixação no topo atualizados mesmo fora de ordem.

---

## 5. Estratégia de Testes & Pontos de Injeção

Toda a suíte de testes roda sem `root`, sem acesso à rede externa e sem daemon D-Bus/NetworkManager real. Ao adicionar funcionalidades, siga os padrões de injeção existentes:

- **`internal/network/`:**
  - `pingConn` (interface em `icmp.go`) + `fakePingConn` em `icmp_test.go`. Testes com socket real (`TestICMPConn_RealSocket`, `TestPing_RealLoopback`) devem usar `t.Skipf` se `newICMPConn()` falhar por restrição de `net.ipv4.ping_group_range`.
  - Variáveis de função em `interface.go`: `netlinkRouteGet`, `netlinkLinkByIndex`, `netInterfaceByIndex`, `ifaceAddrs` (restauradas via `t.Cleanup`).
  - `CheckTCP` testado contra `net.Listen("tcp", "127.0.0.1:0")` local; `Resolve` contra `localhost` e `.invalid`.
- **`internal/wifi/`:**
  - `dbusConn` (interface em `networkmanager.go`) + `fakeConn`/`fakeBusObject` em `networkmanager_test.go`, injetados via `newNMManager(conn)` / `newNMManagerForInterface(conn, iface)`. `scanPollInterval` é ajustável em testes.
- **`cmd/`:**
  - Diagnóstico: `getDefaultInterface`, `getDefaultRoute`, `pingFn`, `resolveFn`, `checkTCPFn` (`withCheckStubs`).
  - Wi-Fi CLI e TUI: `newManager`, `readPassword` (`withManager`, `withReadPassword`, `fakeManager`).
  - TUI: testar `Update`/`View` diretamente sobre `model` e sub-models sem iniciar `tea.Program` (usando `findMsgOfType[T]` para inspecionar `tea.BatchMsg`).

---

## 6. Comandos de Desenvolvimento, Build & Release

```bash
# Testes unitários (rápidos, sem root/D-Bus)
go test ./...

# Testes com detector de race conditions e cobertura (obrigatório após alterar goroutines/canais/TUI)
go test -race -cover ./...

# Análise estática
go vet ./...

# Build local otimizado com versão injetada (binário `netwatch` está no .gitignore)
go build -ldflags="-s -w -X netwatch/cmd.version=dev" -o netwatch .

# Instalação local via script (detecta go.mod + go instalado)
./install.sh

# Release oficial (dispara .github/workflows/release.yaml -> vet, test -race, build amd64/arm64)
git tag vX.Y.Z && git push origin vX.Y.Z
```
