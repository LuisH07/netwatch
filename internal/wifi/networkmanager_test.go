package wifi

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
)

// --- fakes: uma implementação em memória de dbusConn/dbus.BusObject, sem D-Bus real. ---

type fakeCallResult struct {
	body []any
	err  error
}

type fakeBusObject struct {
	path        dbus.ObjectPath
	properties  map[string]dbus.Variant
	propGetters map[string]func() (dbus.Variant, error)
	calls       map[string]fakeCallResult
	callArgs    map[string][]any
	callCounts  map[string]int
}

func newFakeBusObject(path dbus.ObjectPath) *fakeBusObject {
	return &fakeBusObject{
		path:        path,
		properties:  map[string]dbus.Variant{},
		propGetters: map[string]func() (dbus.Variant, error){},
		calls:       map[string]fakeCallResult{},
		callArgs:    map[string][]any{},
		callCounts:  map[string]int{},
	}
}

func (o *fakeBusObject) withProperty(name string, value any) *fakeBusObject {
	o.properties[name] = dbus.MakeVariant(value)
	return o
}

func (o *fakeBusObject) withPropertyGetter(name string, fn func() (dbus.Variant, error)) *fakeBusObject {
	o.propGetters[name] = fn
	return o
}

func (o *fakeBusObject) withCall(method string, err error, body ...any) *fakeBusObject {
	o.calls[method] = fakeCallResult{body: body, err: err}
	return o
}

func (o *fakeBusObject) Call(method string, flags dbus.Flags, args ...any) *dbus.Call {
	o.callArgs[method] = args
	o.callCounts[method]++
	res, ok := o.calls[method]
	if !ok {
		return &dbus.Call{Err: fmt.Errorf("fakeBusObject(%s): unexpected call %s", o.path, method)}
	}
	return &dbus.Call{Body: res.body, Err: res.err}
}

func (o *fakeBusObject) CallWithContext(_ context.Context, method string, flags dbus.Flags, args ...any) *dbus.Call {
	return o.Call(method, flags, args...)
}
func (o *fakeBusObject) Go(string, dbus.Flags, chan *dbus.Call, ...any) *dbus.Call {
	panic("fakeBusObject: Go not implemented")
}
func (o *fakeBusObject) GoWithContext(context.Context, string, dbus.Flags, chan *dbus.Call, ...any) *dbus.Call {
	panic("fakeBusObject: GoWithContext not implemented")
}
func (o *fakeBusObject) AddMatchSignal(string, string, ...dbus.MatchOption) *dbus.Call {
	panic("fakeBusObject: AddMatchSignal not implemented")
}
func (o *fakeBusObject) RemoveMatchSignal(string, string, ...dbus.MatchOption) *dbus.Call {
	panic("fakeBusObject: RemoveMatchSignal not implemented")
}

func (o *fakeBusObject) GetProperty(p string) (dbus.Variant, error) {
	if fn, ok := o.propGetters[p]; ok {
		return fn()
	}
	v, ok := o.properties[p]
	if !ok {
		return dbus.Variant{}, fmt.Errorf("fakeBusObject(%s): unknown property %s", o.path, p)
	}
	return v, nil
}
func (o *fakeBusObject) StoreProperty(string, any) error {
	panic("fakeBusObject: StoreProperty not implemented")
}
func (o *fakeBusObject) SetProperty(string, any) error {
	panic("fakeBusObject: SetProperty not implemented")
}
func (o *fakeBusObject) Destination() string   { return nmBusName }
func (o *fakeBusObject) Path() dbus.ObjectPath { return o.path }

type fakeConn struct {
	objects            map[dbus.ObjectPath]*fakeBusObject
	sigChan            chan<- *dbus.Signal
	onSignalRegistered func()
}

func newFakeConn() *fakeConn {
	return &fakeConn{objects: map[dbus.ObjectPath]*fakeBusObject{}}
}

func (c *fakeConn) put(obj *fakeBusObject) *fakeConn {
	c.objects[obj.path] = obj
	return c
}

func (c *fakeConn) Object(dest string, path dbus.ObjectPath) dbus.BusObject {
	if obj, ok := c.objects[path]; ok {
		return obj
	}
	return newFakeBusObject(path)
}

func (c *fakeConn) AddMatchSignal(options ...dbus.MatchOption) error    { return nil }
func (c *fakeConn) RemoveMatchSignal(options ...dbus.MatchOption) error { return nil }
func (c *fakeConn) Signal(ch chan<- *dbus.Signal) {
	c.sigChan = ch
	if c.onSignalRegistered != nil {
		c.onSignalRegistered()
	}
}
func (c *fakeConn) RemoveSignal(ch chan<- *dbus.Signal) {}

// --- helpers para montar um cenário de dispositivo Wi-Fi descoberto ---

const (
	testWifiDevicePath = dbus.ObjectPath("/org/freedesktop/NetworkManager/Devices/3")
	testSettingsPath   = dbus.ObjectPath("/org/freedesktop/NetworkManager/Settings")
)

func newDiscoveredConn() *fakeConn {
	conn := newFakeConn()
	conn.put(newFakeBusObject(nmPath).
		withCall(nmInterface+".GetAllDevices", nil, []dbus.ObjectPath{testWifiDevicePath}))
	conn.put(newFakeBusObject(testWifiDevicePath).
		withProperty("org.freedesktop.NetworkManager.Device.DeviceType", uint32(nmDeviceWifi)).
		withProperty("org.freedesktop.NetworkManager.Device.Interface", "wlan0"))
	conn.put(newFakeBusObject(testSettingsPath).
		withCall("org.freedesktop.NetworkManager.Settings.ListConnections", nil, []dbus.ObjectPath{}))
	return conn
}

// --- testes de isSecuredFromFlags (função pura) ---

func TestIsSecuredFromFlags(t *testing.T) {
	tests := []struct {
		name               string
		wpaFlags, rsnFlags uint32
		want               bool
	}{
		{"nenhuma flag", 0, 0, false},
		{"apenas wpa", 1, 0, true},
		{"apenas rsn", 0, 1, true},
		{"ambas", 1, 1, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := isSecuredFromFlags(tt.wpaFlags, tt.rsnFlags); got != tt.want {
				t.Errorf("isSecuredFromFlags(%d, %d) = %v, want %v", tt.wpaFlags, tt.rsnFlags, got, tt.want)
			}
		})
	}
}

// --- testes de discoverWiFiDevice / newNMManager ---

func TestNewNMManager_DiscoversWifiDevice(t *testing.T) {
	conn := newDiscoveredConn()

	m, err := newNMManager(conn)
	if err != nil {
		t.Fatalf("expected success, got error: %v", err)
	}
	if m.wifiDevice != testWifiDevicePath {
		t.Errorf("wifiDevice = %q, want %q", m.wifiDevice, testWifiDevicePath)
	}
	if m.ifaceName != "wlan0" {
		t.Errorf("ifaceName = %q, want wlan0", m.ifaceName)
	}
}

func TestNewNMManager_NoWifiDevice(t *testing.T) {
	conn := newFakeConn()
	conn.put(newFakeBusObject(nmPath).
		withCall(nmInterface+".GetAllDevices", nil, []dbus.ObjectPath{"/dev/eth0"}))
	conn.put(newFakeBusObject("/dev/eth0").
		withProperty("org.freedesktop.NetworkManager.Device.DeviceType", uint32(1))) // NM_DEVICE_TYPE_ETHERNET

	_, err := newNMManager(conn)
	if err == nil {
		t.Fatal("expected error when no Wi-Fi device is present, got nil")
	}
}

func TestNewNMManager_GetAllDevicesError(t *testing.T) {
	conn := newFakeConn()
	conn.put(newFakeBusObject(nmPath).
		withCall(nmInterface+".GetAllDevices", errors.New("dbus down")))

	_, err := newNMManager(conn)
	if err == nil {
		t.Fatal("expected error when GetAllDevices fails, got nil")
	}
}

// --- testes de List ---

func TestList_Success(t *testing.T) {
	conn := newDiscoveredConn()
	const apPath = dbus.ObjectPath("/org/freedesktop/NetworkManager/AccessPoint/1")
	conn.objects[testWifiDevicePath].withCall(
		"org.freedesktop.NetworkManager.Device.Wireless.GetAccessPoints", nil, []dbus.ObjectPath{apPath})
	conn.put(newFakeBusObject(apPath).
		withProperty("org.freedesktop.NetworkManager.AccessPoint.Ssid", []byte("MinhaRede")).
		withProperty("org.freedesktop.NetworkManager.AccessPoint.Strength", uint8(80)).
		withProperty("org.freedesktop.NetworkManager.AccessPoint.Frequency", uint32(2412)).
		withProperty("org.freedesktop.NetworkManager.AccessPoint.HwAddress", "AA:BB:CC:DD:EE:FF").
		withProperty("org.freedesktop.NetworkManager.AccessPoint.WpaFlags", uint32(1)).
		withProperty("org.freedesktop.NetworkManager.AccessPoint.RsnFlags", uint32(0)))

	m, err := newNMManager(conn)
	if err != nil {
		t.Fatalf("setup failed: %v", err)
	}

	aps, err := m.List(context.Background())
	if err != nil {
		t.Fatalf("expected success, got error: %v", err)
	}
	if len(aps) != 1 {
		t.Fatalf("expected 1 access point, got %d", len(aps))
	}
	ap := aps[0]
	if ap.SSID != "MinhaRede" || ap.BSSID != "AA:BB:CC:DD:EE:FF" || ap.Strength != 80 || ap.Frequency != 2412 {
		t.Errorf("unexpected AccessPoint: %+v", ap)
	}
	if !ap.Secured {
		t.Error("expected Secured = true (WpaFlags != 0)")
	}
	if ap.Known {
		t.Error("expected Known = false (no saved connections)")
	}
}

func TestList_DeviceNotInitialized(t *testing.T) {
	m := &NMManager{conn: newFakeConn()}
	_, err := m.List(context.Background())
	if err == nil {
		t.Fatal("expected error when wifiDevice is empty, got nil")
	}
}

func TestList_GetAccessPointsError(t *testing.T) {
	conn := newDiscoveredConn()
	conn.objects[testWifiDevicePath].withCall(
		"org.freedesktop.NetworkManager.Device.Wireless.GetAccessPoints", errors.New("scan failed"))

	m, err := newNMManager(conn)
	if err != nil {
		t.Fatalf("setup failed: %v", err)
	}

	_, err = m.List(context.Background())
	if err == nil {
		t.Fatal("expected error when GetAccessPoints fails, got nil")
	}
}

func TestList_SkipsAPsWithoutSSID(t *testing.T) {
	conn := newDiscoveredConn()
	const apPath = dbus.ObjectPath("/org/freedesktop/NetworkManager/AccessPoint/2")
	conn.objects[testWifiDevicePath].withCall(
		"org.freedesktop.NetworkManager.Device.Wireless.GetAccessPoints", nil, []dbus.ObjectPath{apPath})
	// AP sem a propriedade Ssid configurada — GetProperty falha, deve ser ignorado.
	conn.put(newFakeBusObject(apPath))

	m, err := newNMManager(conn)
	if err != nil {
		t.Fatalf("setup failed: %v", err)
	}

	aps, err := m.List(context.Background())
	if err != nil {
		t.Fatalf("expected success, got error: %v", err)
	}
	if len(aps) != 0 {
		t.Errorf("expected 0 access points, got %d", len(aps))
	}
}

// --- testes de Connect ---

func setupConnectScenario(t *testing.T, ssid string, secured bool) (*fakeConn, dbus.ObjectPath) {
	t.Helper()
	conn := newDiscoveredConn()
	apPath := dbus.ObjectPath("/org/freedesktop/NetworkManager/AccessPoint/9")
	conn.objects[testWifiDevicePath].withCall(
		"org.freedesktop.NetworkManager.Device.Wireless.GetAccessPoints", nil, []dbus.ObjectPath{apPath})

	var wpa uint32
	if secured {
		wpa = 1
	}
	conn.put(newFakeBusObject(apPath).
		withProperty("org.freedesktop.NetworkManager.AccessPoint.Ssid", []byte(ssid)).
		withProperty("org.freedesktop.NetworkManager.AccessPoint.WpaFlags", wpa).
		withProperty("org.freedesktop.NetworkManager.AccessPoint.RsnFlags", uint32(0)))

	return conn, apPath
}

// sendStateChanged envia, assim que Connect registra o canal de sinais, um StateChanged
// para o dispositivo Wi-Fi com o estado informado.
func sendStateChangedWhenReady(conn *fakeConn, state uint32) {
	sendStateSequenceWhenReady(conn, []stateTransition{{new: state, old: 0}})
}

type stateTransition struct {
	new, old, reason uint32
}

// sendStateSequenceWhenReady envia, em ordem, uma sequência de sinais StateChanged assim que
// Connect() registra o canal — usada para simular transições intermediárias reais do
// NetworkManager (ex.: desativar a rede anterior antes de ativar a nova).
func sendStateSequenceWhenReady(conn *fakeConn, transitions []stateTransition) {
	conn.onSignalRegistered = func() {
		go func() {
			for _, t := range transitions {
				conn.sigChan <- &dbus.Signal{
					Path: testWifiDevicePath,
					Name: "org.freedesktop.NetworkManager.Device.StateChanged",
					Body: []any{t.new, t.old, t.reason},
				}
			}
		}()
	}
}

func TestConnect_NewOpenNetwork_Success(t *testing.T) {
	conn, _ := setupConnectScenario(t, "RedeAberta", false)
	conn.objects[nmPath].withCall(
		"org.freedesktop.NetworkManager.AddAndActivateConnection", nil,
		dbus.ObjectPath("/active/1"), dbus.ObjectPath("/added/1"))
	sendStateChangedWhenReady(conn, nmStateActivated)

	m, err := newNMManager(conn)
	if err != nil {
		t.Fatalf("setup failed: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	if err := m.Connect(ctx, "RedeAberta", ""); err != nil {
		t.Fatalf("expected success, got error: %v", err)
	}
}

func TestConnect_NewSecuredNetwork_RequiresPassword(t *testing.T) {
	conn, _ := setupConnectScenario(t, "RedeSegura", true)

	m, err := newNMManager(conn)
	if err != nil {
		t.Fatalf("setup failed: %v", err)
	}

	err = m.Connect(context.Background(), "RedeSegura", "")
	if err == nil {
		t.Fatal("expected error when connecting to a secured network without a password, got nil")
	}
}

func TestConnect_NewSecuredNetwork_Success(t *testing.T) {
	conn, _ := setupConnectScenario(t, "RedeSegura", true)
	conn.objects[nmPath].withCall(
		"org.freedesktop.NetworkManager.AddAndActivateConnection", nil,
		dbus.ObjectPath("/active/2"), dbus.ObjectPath("/added/2"))
	sendStateChangedWhenReady(conn, nmStateActivated)

	m, err := newNMManager(conn)
	if err != nil {
		t.Fatalf("setup failed: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	if err := m.Connect(ctx, "RedeSegura", "senha-correta"); err != nil {
		t.Fatalf("expected success, got error: %v", err)
	}
}

func TestConnect_KnownProfile_ActivatesExisting(t *testing.T) {
	conn, _ := setupConnectScenario(t, "RedeConhecida", false)
	const savedConnPath = dbus.ObjectPath("/org/freedesktop/NetworkManager/Settings/5")
	conn.objects[testSettingsPath].withCall(
		"org.freedesktop.NetworkManager.Settings.ListConnections", nil, []dbus.ObjectPath{savedConnPath})
	settings := map[string]map[string]dbus.Variant{
		"802-11-wireless": {"ssid": dbus.MakeVariant([]byte("RedeConhecida"))},
	}
	conn.put(newFakeBusObject(savedConnPath).
		withCall("org.freedesktop.NetworkManager.Settings.Connection.GetSettings", nil, settings))
	conn.objects[nmPath].withCall("org.freedesktop.NetworkManager.ActivateConnection", nil, dbus.ObjectPath("/active/known"))
	sendStateChangedWhenReady(conn, nmStateActivated)

	m, err := newNMManager(conn)
	if err != nil {
		t.Fatalf("setup failed: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	if err := m.Connect(ctx, "RedeConhecida", ""); err != nil {
		t.Fatalf("expected success activating known profile, got error: %v", err)
	}
}

// TestConnect_KnownProfile_UpdatesPasswordWhenProvided é uma regressão do bug em que
// reativar um perfil salvo ignorava silenciosamente uma senha nova digitada pelo usuário,
// fazendo "wifi connect" falhar indefinidamente após a senha da rede mudar.
func TestConnect_KnownProfile_UpdatesPasswordWhenProvided(t *testing.T) {
	conn, _ := setupConnectScenario(t, "RedeConhecida", true)
	const savedConnPath = dbus.ObjectPath("/org/freedesktop/NetworkManager/Settings/5")
	conn.objects[testSettingsPath].withCall(
		"org.freedesktop.NetworkManager.Settings.ListConnections", nil, []dbus.ObjectPath{savedConnPath})
	settings := map[string]map[string]dbus.Variant{
		"802-11-wireless": {"ssid": dbus.MakeVariant([]byte("RedeConhecida"))},
	}
	savedConnObj := newFakeBusObject(savedConnPath).
		withCall("org.freedesktop.NetworkManager.Settings.Connection.GetSettings", nil, settings).
		withCall("org.freedesktop.NetworkManager.Settings.Connection.Update", nil)
	conn.put(savedConnObj)
	conn.objects[nmPath].withCall("org.freedesktop.NetworkManager.ActivateConnection", nil, dbus.ObjectPath("/active/known"))
	sendStateChangedWhenReady(conn, nmStateActivated)

	m, err := newNMManager(conn)
	if err != nil {
		t.Fatalf("setup failed: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	if err := m.Connect(ctx, "RedeConhecida", "senha-nova"); err != nil {
		t.Fatalf("expected success, got error: %v", err)
	}

	args, called := savedConnObj.callArgs["org.freedesktop.NetworkManager.Settings.Connection.Update"]
	if !called {
		t.Fatal("expected Settings.Connection.Update to be called with the new password")
	}
	updatedSettings, ok := args[0].(map[string]map[string]dbus.Variant)
	if !ok {
		t.Fatalf("expected Update's argument to be a settings map, got %T", args[0])
	}
	var psk string
	if err := updatedSettings["802-11-wireless-security"]["psk"].Store(&psk); err != nil || psk != "senha-nova" {
		t.Errorf("expected updated psk = %q, got %q (err=%v)", "senha-nova", psk, err)
	}
}

// TestUpdateConnectionPassword_DropsComplexSections é uma regressão de um bug real observado
// em produção: passar de volta o blob inteiro devolvido por GetSettings (incluindo seções
// como ipv6, cujas propriedades complexas — ex. "addresses" do tipo D-Bus "a(ayuay)" — perdem
// a assinatura de tipo original ao passar por dbus.Variant genérico no Go) faz o
// NetworkManager rejeitar a chamada Update com um erro como "can't set property of type
// 'a(ayuay)' from value of type 'aav'". updateConnectionPassword deve reconstruir apenas as
// seções necessárias, nunca repassar ipv4/ipv6/outras seções complexas de GetSettings.
func TestUpdateConnectionPassword_DropsComplexSections(t *testing.T) {
	const connPath = dbus.ObjectPath("/org/freedesktop/NetworkManager/Settings/9")
	conn := newFakeConn()
	settings := map[string]map[string]dbus.Variant{
		"connection":      {"id": dbus.MakeVariant("RedeConhecida")},
		"802-11-wireless": {"ssid": dbus.MakeVariant([]byte("RedeConhecida"))},
		// Simula uma seção com propriedade complexa que, se repassada verbatim, causaria o
		// erro real do NetworkManager descrito acima.
		"ipv6": {"addresses": dbus.MakeVariant([]interface{}{})},
	}
	connObj := newFakeBusObject(connPath).
		withCall("org.freedesktop.NetworkManager.Settings.Connection.GetSettings", nil, settings).
		withCall("org.freedesktop.NetworkManager.Settings.Connection.Update", nil)
	conn.put(connObj)

	m := &NMManager{conn: conn}
	if err := m.updateConnectionPassword(context.Background(), connPath, "senha-nova", SecurityWPA); err != nil {
		t.Fatalf("expected success, got error: %v", err)
	}

	args := connObj.callArgs["org.freedesktop.NetworkManager.Settings.Connection.Update"]
	updated := args[0].(map[string]map[string]dbus.Variant)

	if _, ok := updated["ipv6"]["addresses"]; ok {
		t.Error("expected the complex ipv6.addresses property to NOT be passed through")
	}
	if _, ok := updated["ipv4"]; !ok {
		t.Error("expected a freshly-constructed ipv4 section (method=auto)")
	}
	var ipv6Method string
	if err := updated["ipv6"]["method"].Store(&ipv6Method); err != nil || ipv6Method != "auto" {
		t.Errorf("expected ipv6.method = auto, got %q (err=%v)", ipv6Method, err)
	}
	if _, ok := updated["connection"]; !ok {
		t.Error("expected the (safe, scalar) connection section to be preserved")
	}
}

// TestConnect_DisconnectedDuringAttemptIsFailure cobre o caso em que o NetworkManager volta
// para "disconnected" (sem nunca emitir explicitamente NM_DEVICE_STATE_FAILED) após rejeitar
// a conexão — antes tratado apenas pelo timeout de 15s do contexto, com mensagem genérica.
func TestConnect_DisconnectedDuringAttemptIsFailure(t *testing.T) {
	conn, _ := setupConnectScenario(t, "RedeAberta", false)
	conn.objects[nmPath].withCall(
		"org.freedesktop.NetworkManager.AddAndActivateConnection", nil,
		dbus.ObjectPath("/active/5"), dbus.ObjectPath("/added/5"))
	sendStateChangedWhenReady(conn, nmStateDisconnected)

	m, err := newNMManager(conn)
	if err != nil {
		t.Fatalf("setup failed: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	start := time.Now()
	err = m.Connect(ctx, "RedeAberta", "")
	elapsed := time.Since(start)

	if err == nil {
		t.Fatal("expected error when NetworkManager reverts to DISCONNECTED during a connect attempt, got nil")
	}
	if elapsed > time.Second {
		t.Errorf("expected fast failure detection, took %v (should not wait for the 2s context timeout)", elapsed)
	}
}

// TestConnect_TeardownOfPreviousNetworkIsNotFailure é uma regressão: ao trocar de rede
// enquanto já conectado a outra, o NetworkManager primeiro desativa a rede anterior
// (StateChanged ACTIVATED -> DISCONNECTED) antes de sequer começar a ativar a nova. Esse
// teardown esperado não pode ser reportado como falha da nova tentativa de conexão.
func TestConnect_TeardownOfPreviousNetworkIsNotFailure(t *testing.T) {
	conn, _ := setupConnectScenario(t, "RedeNova", false)
	conn.objects[nmPath].withCall(
		"org.freedesktop.NetworkManager.AddAndActivateConnection", nil,
		dbus.ObjectPath("/active/6"), dbus.ObjectPath("/added/6"))
	sendStateSequenceWhenReady(conn, []stateTransition{
		{new: nmStateDisconnected, old: nmStateActivated}, // desativando a rede anterior
		{new: nmStateActivated, old: nmStateDisconnected}, // rede nova efetivamente ativada
	})

	m, err := newNMManager(conn)
	if err != nil {
		t.Fatalf("setup failed: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	if err := m.Connect(ctx, "RedeNova", ""); err != nil {
		t.Fatalf("expected success (previous-network teardown should be ignored), got error: %v", err)
	}
}

func TestConnect_APNotFound(t *testing.T) {
	conn := newDiscoveredConn()
	conn.objects[testWifiDevicePath].withCall(
		"org.freedesktop.NetworkManager.Device.Wireless.GetAccessPoints", nil, []dbus.ObjectPath{})

	m, err := newNMManager(conn)
	if err != nil {
		t.Fatalf("setup failed: %v", err)
	}

	err = m.Connect(context.Background(), "RedeInexistente", "")
	if err == nil {
		t.Fatal("expected error when target AP is not found, got nil")
	}
}

func TestConnect_StateChangedFailed(t *testing.T) {
	conn, _ := setupConnectScenario(t, "RedeAberta", false)
	conn.objects[nmPath].withCall(
		"org.freedesktop.NetworkManager.AddAndActivateConnection", nil,
		dbus.ObjectPath("/active/3"), dbus.ObjectPath("/added/3"))
	sendStateChangedWhenReady(conn, nmStateFailed)

	m, err := newNMManager(conn)
	if err != nil {
		t.Fatalf("setup failed: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	err = m.Connect(ctx, "RedeAberta", "")
	if err == nil {
		t.Fatal("expected error when NetworkManager reports NM_DEVICE_STATE_FAILED, got nil")
	}
}

func TestConnect_ContextTimeout(t *testing.T) {
	conn, _ := setupConnectScenario(t, "RedeAberta", false)
	conn.objects[nmPath].withCall(
		"org.freedesktop.NetworkManager.AddAndActivateConnection", nil,
		dbus.ObjectPath("/active/4"), dbus.ObjectPath("/added/4"))
	// Nenhum sinal é enviado — o contexto deve expirar primeiro.

	m, err := newNMManager(conn)
	if err != nil {
		t.Fatalf("setup failed: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()

	err = m.Connect(ctx, "RedeAberta", "")
	if err == nil {
		t.Fatal("expected timeout error, got nil")
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("expected wrapped context.DeadlineExceeded, got: %v", err)
	}
}

// --- testes de Disconnect ---

func TestDisconnect_Success(t *testing.T) {
	conn := newDiscoveredConn()
	conn.objects[testWifiDevicePath].
		withProperty("org.freedesktop.NetworkManager.Device.State", uint32(nmStateActivated)).
		withCall("org.freedesktop.NetworkManager.Device.Disconnect", nil)

	m, err := newNMManager(conn)
	if err != nil {
		t.Fatalf("setup failed: %v", err)
	}

	if err := m.Disconnect(context.Background()); err != nil {
		t.Fatalf("expected success, got error: %v", err)
	}
}

func TestDisconnect_DeviceUnavailable(t *testing.T) {
	conn := newDiscoveredConn()
	conn.objects[testWifiDevicePath].
		withProperty("org.freedesktop.NetworkManager.Device.State", uint32(nmStateUnavailable))

	m, err := newNMManager(conn)
	if err != nil {
		t.Fatalf("setup failed: %v", err)
	}

	if err := m.Disconnect(context.Background()); err == nil {
		t.Fatal("expected error when device is unavailable, got nil")
	}
}

func TestDisconnect_AlreadyDisconnected(t *testing.T) {
	conn := newDiscoveredConn()
	// Entre "unavailable" (20) e "activated" (100): já desconectado, mas disponível.
	conn.objects[testWifiDevicePath].
		withProperty("org.freedesktop.NetworkManager.Device.State", uint32(30))

	m, err := newNMManager(conn)
	if err != nil {
		t.Fatalf("setup failed: %v", err)
	}

	if err := m.Disconnect(context.Background()); err == nil {
		t.Fatal("expected error when already disconnected, got nil")
	}
}

func TestDisconnect_NotInitialized(t *testing.T) {
	m := &NMManager{conn: newFakeConn()}
	if err := m.Disconnect(context.Background()); err == nil {
		t.Fatal("expected error when wifiDevice is empty, got nil")
	}
}

func TestDisconnect_CallFails(t *testing.T) {
	conn := newDiscoveredConn()
	conn.objects[testWifiDevicePath].
		withProperty("org.freedesktop.NetworkManager.Device.State", uint32(nmStateActivated)).
		withCall("org.freedesktop.NetworkManager.Device.Disconnect", errors.New("dbus rejected"))

	m, err := newNMManager(conn)
	if err != nil {
		t.Fatalf("setup failed: %v", err)
	}

	if err := m.Disconnect(context.Background()); err == nil {
		t.Fatal("expected error when Disconnect D-Bus call fails, got nil")
	}
}

// --- testes de Current ---

func TestCurrent_NoActiveConnection(t *testing.T) {
	conn := newDiscoveredConn()
	conn.objects[testWifiDevicePath].
		withProperty("org.freedesktop.NetworkManager.Device.Wireless.ActiveAccessPoint", dbus.ObjectPath("/"))

	m, err := newNMManager(conn)
	if err != nil {
		t.Fatalf("setup failed: %v", err)
	}

	_, err = m.Current(context.Background())
	if !errors.Is(err, ErrNoActiveConnection) {
		t.Fatalf("expected ErrNoActiveConnection, got: %v", err)
	}
}

func TestCurrent_Success(t *testing.T) {
	conn := newDiscoveredConn()
	const apPath = dbus.ObjectPath("/org/freedesktop/NetworkManager/AccessPoint/7")
	const ip4ConfigPath = dbus.ObjectPath("/org/freedesktop/NetworkManager/IP4Config/1")

	conn.objects[testWifiDevicePath].
		withProperty("org.freedesktop.NetworkManager.Device.Wireless.ActiveAccessPoint", apPath).
		withProperty("org.freedesktop.NetworkManager.Device.Ip4Config", ip4ConfigPath)

	conn.put(newFakeBusObject(apPath).
		withProperty("org.freedesktop.NetworkManager.AccessPoint.Ssid", []byte("RedeAtual")).
		withProperty("org.freedesktop.NetworkManager.AccessPoint.HwAddress", "11:22:33:44:55:66").
		withProperty("org.freedesktop.NetworkManager.AccessPoint.Strength", uint8(74)).
		withProperty("org.freedesktop.NetworkManager.AccessPoint.Frequency", uint32(5180)))

	addresses := []map[string]dbus.Variant{
		{"address": dbus.MakeVariant("192.168.1.50")},
	}
	conn.put(newFakeBusObject(ip4ConfigPath).
		withProperty("org.freedesktop.NetworkManager.IP4Config.AddressData", addresses))

	m, err := newNMManager(conn)
	if err != nil {
		t.Fatalf("setup failed: %v", err)
	}

	current, err := m.Current(context.Background())
	if err != nil {
		t.Fatalf("expected success, got error: %v", err)
	}
	if current.SSID != "RedeAtual" {
		t.Errorf("SSID = %q, want RedeAtual", current.SSID)
	}
	if current.BSSID != "11:22:33:44:55:66" {
		t.Errorf("BSSID = %q, want 11:22:33:44:55:66", current.BSSID)
	}
	if current.Strength != 74 {
		t.Errorf("Strength = %d, want 74", current.Strength)
	}
	if current.Frequency != 5180 || current.Band() != "5 GHz" {
		t.Errorf("Frequency/Band = %d/%q, want 5180/5 GHz", current.Frequency, current.Band())
	}
	if current.Interface != "wlan0" {
		t.Errorf("Interface = %q, want wlan0", current.Interface)
	}
	if current.IPv4.String() != "192.168.1.50" {
		t.Errorf("IPv4 = %v, want 192.168.1.50", current.IPv4)
	}
}

func TestCurrent_NotInitialized(t *testing.T) {
	m := &NMManager{conn: newFakeConn()}
	_, err := m.Current(context.Background())
	if err == nil {
		t.Fatal("expected error when wifiDevice is empty, got nil")
	}
}

func TestCurrent_CorruptSSID(t *testing.T) {
	conn := newDiscoveredConn()
	const apPath = dbus.ObjectPath("/org/freedesktop/NetworkManager/AccessPoint/8")
	conn.objects[testWifiDevicePath].
		withProperty("org.freedesktop.NetworkManager.Device.Wireless.ActiveAccessPoint", apPath)
	conn.put(newFakeBusObject(apPath).
		withProperty("org.freedesktop.NetworkManager.AccessPoint.Ssid", []byte{}))

	m, err := newNMManager(conn)
	if err != nil {
		t.Fatalf("setup failed: %v", err)
	}

	_, err = m.Current(context.Background())
	if err == nil {
		t.Fatal("expected error for empty SSID, got nil")
	}
}


// --- testes da Fase 2: segurança, bandas, multi-adaptador, deduplicação, Scan, Forget, WPA3/IPv6 ---

func TestBandLabel(t *testing.T) {
	tests := []struct {
		freq uint32
		want string
	}{
		{0, ""},
		{2412, "2.4 GHz"},
		{2484, "2.4 GHz"},
		{5180, "5 GHz"},
		{5825, "5 GHz"},
		{5955, "6 GHz"},
	}
	for _, tt := range tests {
		if got := BandLabel(tt.freq); got != tt.want {
			t.Errorf("BandLabel(%d) = %q, want %q", tt.freq, got, tt.want)
		}
	}
}

func TestClassifySecurity(t *testing.T) {
	tests := []struct {
		name              string
		ap, wpa, rsn      uint32
		want              SecurityType
	}{
		{"open", 0, 0, 0, SecurityOpen},
		{"owe enhanced open", 0, 0, nmApSecKeyMgmtOWE, SecurityOpen},
		{"wep", nmApFlagPrivacy, 0, 0, SecurityWEP},
		{"wpa2 psk", nmApFlagPrivacy, 0, nmApSecKeyMgmtPSK, SecurityWPA},
		{"wpa3 sae only", nmApFlagPrivacy, 0, nmApSecKeyMgmtSAE, SecurityWPA3},
		{"wpa2/wpa3 transition", nmApFlagPrivacy, 0, nmApSecKeyMgmtPSK | nmApSecKeyMgmtSAE, SecurityWPA2WPA3},
		{"enterprise 802.1x", nmApFlagPrivacy, 0, nmApSecKeyMgmt8021X, SecurityEnterprise},
		{"legacy nonzero fallback", 0, 1, 0, SecurityWPA},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := classifySecurity(tt.ap, tt.wpa, tt.rsn); got != tt.want {
				t.Errorf("classifySecurity(%d,%d,%d) = %q, want %q", tt.ap, tt.wpa, tt.rsn, got, tt.want)
			}
		})
	}
}

func TestNewNMManager_PrefersMostActiveWiFiAdapter(t *testing.T) {
	conn := newFakeConn()
	const dev1 = dbus.ObjectPath("/org/freedesktop/NetworkManager/Devices/1")
	const dev2 = dbus.ObjectPath("/org/freedesktop/NetworkManager/Devices/2")
	conn.put(newFakeBusObject(nmPath).
		withCall(nmInterface+".GetAllDevices", nil, []dbus.ObjectPath{dev1, dev2}))
	conn.put(newFakeBusObject(dev1).
		withProperty("org.freedesktop.NetworkManager.Device.DeviceType", uint32(nmDeviceWifi)).
		withProperty("org.freedesktop.NetworkManager.Device.Interface", "wlan0").
		withProperty("org.freedesktop.NetworkManager.Device.State", uint32(nmStateUnavailable)))
	conn.put(newFakeBusObject(dev2).
		withProperty("org.freedesktop.NetworkManager.Device.DeviceType", uint32(nmDeviceWifi)).
		withProperty("org.freedesktop.NetworkManager.Device.Interface", "wlan1").
		withProperty("org.freedesktop.NetworkManager.Device.State", uint32(nmStateActivated)))

	m, err := newNMManager(conn)
	if err != nil {
		t.Fatalf("expected success, got error: %v", err)
	}
	if m.ifaceName != "wlan1" || m.wifiDevice != dev2 {
		t.Errorf("selected adapter = %s (%s), want wlan1 (%s)", m.ifaceName, m.wifiDevice, dev2)
	}
}

func TestNewNMManagerForInterface_ExplicitSelectionAndNotFound(t *testing.T) {
	conn := newFakeConn()
	const dev1 = dbus.ObjectPath("/org/freedesktop/NetworkManager/Devices/1")
	const dev2 = dbus.ObjectPath("/org/freedesktop/NetworkManager/Devices/2")
	conn.put(newFakeBusObject(nmPath).
		withCall(nmInterface+".GetAllDevices", nil, []dbus.ObjectPath{dev1, dev2}))
	conn.put(newFakeBusObject(dev1).
		withProperty("org.freedesktop.NetworkManager.Device.DeviceType", uint32(nmDeviceWifi)).
		withProperty("org.freedesktop.NetworkManager.Device.Interface", "wlan0").
		withProperty("org.freedesktop.NetworkManager.Device.State", uint32(nmStateActivated)))
	conn.put(newFakeBusObject(dev2).
		withProperty("org.freedesktop.NetworkManager.Device.DeviceType", uint32(nmDeviceWifi)).
		withProperty("org.freedesktop.NetworkManager.Device.Interface", "wlan1").
		withProperty("org.freedesktop.NetworkManager.Device.State", uint32(nmStateDisconnected)))

	m, err := newNMManagerForInterface(conn, "wlan1")
	if err != nil {
		t.Fatalf("expected success selecting wlan1, got: %v", err)
	}
	if m.ifaceName != "wlan1" {
		t.Errorf("ifaceName = %q, want wlan1", m.ifaceName)
	}

	if _, err := newNMManagerForInterface(conn, "wlan99"); err == nil {
		t.Fatal("expected error for unknown interface wlan99, got nil")
	}
}

func TestList_DeduplicatesSortsAndPreloadsKnownConnectionsOnce(t *testing.T) {
	conn := newDiscoveredConn()
	const (
		ap24   = dbus.ObjectPath("/ap/1")
		ap5    = dbus.ObjectPath("/ap/2")
		apWeak = dbus.ObjectPath("/ap/3")
		saved  = dbus.ObjectPath("/org/freedesktop/NetworkManager/Settings/1")
	)
	conn.objects[testSettingsPath].withCall(
		"org.freedesktop.NetworkManager.Settings.ListConnections", nil, []dbus.ObjectPath{saved})
	conn.put(newFakeBusObject(saved).withCall(
		"org.freedesktop.NetworkManager.Settings.Connection.GetSettings", nil,
		map[string]map[string]dbus.Variant{
			"802-11-wireless": {"ssid": dbus.MakeVariant([]byte("Casa"))},
		}))

	conn.objects[testWifiDevicePath].withCall(
		"org.freedesktop.NetworkManager.Device.Wireless.GetAccessPoints", nil,
		[]dbus.ObjectPath{apWeak, ap24, ap5})

	conn.put(newFakeBusObject(apWeak).
		withProperty("org.freedesktop.NetworkManager.AccessPoint.Ssid", []byte("Vizinho")).
		withProperty("org.freedesktop.NetworkManager.AccessPoint.Strength", uint8(35)).
		withProperty("org.freedesktop.NetworkManager.AccessPoint.Frequency", uint32(2437)).
		withProperty("org.freedesktop.NetworkManager.AccessPoint.HwAddress", "AA:00:00:00:00:01"))
	conn.put(newFakeBusObject(ap24).
		withProperty("org.freedesktop.NetworkManager.AccessPoint.Ssid", []byte("Casa")).
		withProperty("org.freedesktop.NetworkManager.AccessPoint.Strength", uint8(75)).
		withProperty("org.freedesktop.NetworkManager.AccessPoint.Frequency", uint32(2412)).
		withProperty("org.freedesktop.NetworkManager.AccessPoint.HwAddress", "AA:00:00:00:00:02").
		withProperty("org.freedesktop.NetworkManager.AccessPoint.RsnFlags", uint32(nmApSecKeyMgmtSAE)))
	conn.put(newFakeBusObject(ap5).
		withProperty("org.freedesktop.NetworkManager.AccessPoint.Ssid", []byte("Casa")).
		withProperty("org.freedesktop.NetworkManager.AccessPoint.Strength", uint8(75)).
		withProperty("org.freedesktop.NetworkManager.AccessPoint.Frequency", uint32(5180)).
		withProperty("org.freedesktop.NetworkManager.AccessPoint.HwAddress", "AA:00:00:00:00:03").
		withProperty("org.freedesktop.NetworkManager.AccessPoint.RsnFlags", uint32(nmApSecKeyMgmtSAE)))

	m, err := newNMManager(conn)
	if err != nil {
		t.Fatalf("setup failed: %v", err)
	}

	aps, err := m.List(context.Background())
	if err != nil {
		t.Fatalf("expected success, got: %v", err)
	}
	if len(aps) != 2 {
		t.Fatalf("expected 2 deduplicated APs, got %d: %+v", len(aps), aps)
	}
	if aps[0].SSID != "Casa" || aps[0].Frequency != 5180 || aps[0].Security != SecurityWPA3 || !aps[0].Known {
		t.Errorf("expected strongest 5 GHz WPA3 known AP first, got %+v", aps[0])
	}
	if aps[1].SSID != "Vizinho" {
		t.Errorf("expected Vizinho second, got %+v", aps[1])
	}

	// Garante que ListConnections foi chamado exatamente uma vez (sem gargalo N×M).
	if got := conn.objects[testSettingsPath].callCounts["org.freedesktop.NetworkManager.Settings.ListConnections"]; got != 1 {
		t.Errorf("ListConnections called %d times, want 1", got)
	}
}

func TestScan_SuccessWaitsForLastScan(t *testing.T) {
	origInterval := scanPollInterval
	scanPollInterval = time.Millisecond
	t.Cleanup(func() { scanPollInterval = origInterval })

	conn := newDiscoveredConn()
	reads := 0
	conn.objects[testWifiDevicePath].
		withCall("org.freedesktop.NetworkManager.Device.Wireless.RequestScan", nil).
		withPropertyGetter("org.freedesktop.NetworkManager.Device.Wireless.LastScan", func() (dbus.Variant, error) {
			reads++
			if reads == 1 {
				return dbus.MakeVariant(int64(1000)), nil
			}
			return dbus.MakeVariant(int64(2000)), nil
		})

	m, err := newNMManager(conn)
	if err != nil {
		t.Fatalf("setup failed: %v", err)
	}

	if err := m.Scan(context.Background()); err != nil {
		t.Fatalf("expected Scan to succeed, got: %v", err)
	}
	if reads < 2 {
		t.Errorf("expected LastScan to be polled after RequestScan, got %d reads", reads)
	}
}

func TestScan_IgnoresRateLimitError(t *testing.T) {
	conn := newDiscoveredConn()
	conn.objects[testWifiDevicePath].withCall(
		"org.freedesktop.NetworkManager.Device.Wireless.RequestScan",
		errors.New("Scanning not allowed immediately following previous scan"),
	)

	m, err := newNMManager(conn)
	if err != nil {
		t.Fatalf("setup failed: %v", err)
	}

	if err := m.Scan(context.Background()); err != nil {
		t.Fatalf("expected rate-limited Scan to succeed gracefully, got: %v", err)
	}
}

func TestConnect_WPA3_UsesSAEAndIPv6Auto(t *testing.T) {
	conn := newDiscoveredConn()
	apPath := dbus.ObjectPath("/org/freedesktop/NetworkManager/AccessPoint/wpa3")
	conn.objects[testWifiDevicePath].withCall(
		"org.freedesktop.NetworkManager.Device.Wireless.GetAccessPoints", nil, []dbus.ObjectPath{apPath})
	conn.put(newFakeBusObject(apPath).
		withProperty("org.freedesktop.NetworkManager.AccessPoint.Ssid", []byte("RedeWPA3")).
		withProperty("org.freedesktop.NetworkManager.AccessPoint.RsnFlags", uint32(nmApSecKeyMgmtSAE)))
	conn.objects[nmPath].withCall(
		"org.freedesktop.NetworkManager.AddAndActivateConnection", nil,
		dbus.ObjectPath("/active/wpa3"), dbus.ObjectPath("/added/wpa3"))
	sendStateChangedWhenReady(conn, nmStateActivated)

	m, err := newNMManager(conn)
	if err != nil {
		t.Fatalf("setup failed: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	if err := m.Connect(ctx, "RedeWPA3", "super-secret"); err != nil {
		t.Fatalf("expected WPA3 connect success, got: %v", err)
	}

	profile := conn.objects[nmPath].callArgs["org.freedesktop.NetworkManager.AddAndActivateConnection"][0].(map[string]map[string]dbus.Variant)
	var km, ipv6Method string
	_ = profile["802-11-wireless-security"]["key-mgmt"].Store(&km)
	_ = profile["ipv6"]["method"].Store(&ipv6Method)
	if km != "sae" {
		t.Errorf("key-mgmt = %q, want sae", km)
	}
	if ipv6Method != "auto" {
		t.Errorf("ipv6.method = %q, want auto", ipv6Method)
	}
}

func TestConnect_EnterpriseUnknown_ReturnsSentinel(t *testing.T) {
	conn := newDiscoveredConn()
	apPath := dbus.ObjectPath("/org/freedesktop/NetworkManager/AccessPoint/ent")
	conn.objects[testWifiDevicePath].withCall(
		"org.freedesktop.NetworkManager.Device.Wireless.GetAccessPoints", nil, []dbus.ObjectPath{apPath})
	conn.put(newFakeBusObject(apPath).
		withProperty("org.freedesktop.NetworkManager.AccessPoint.Ssid", []byte("eduroam")).
		withProperty("org.freedesktop.NetworkManager.AccessPoint.RsnFlags", uint32(nmApSecKeyMgmt8021X)))

	m, err := newNMManager(conn)
	if err != nil {
		t.Fatalf("setup failed: %v", err)
	}

	err = m.Connect(context.Background(), "eduroam", "anything")
	if !errors.Is(err, ErrEnterpriseNotSupported) {
		t.Fatalf("expected ErrEnterpriseNotSupported, got: %v", err)
	}
}

func TestDisconnect_AllowsMidHandshakeState(t *testing.T) {
	conn := newDiscoveredConn()
	// Estado 70 = NM_DEVICE_STATE_IP_CONFIG (conectando / negociando DHCP).
	conn.objects[testWifiDevicePath].
		withProperty("org.freedesktop.NetworkManager.Device.State", uint32(70)).
		withCall("org.freedesktop.NetworkManager.Device.Disconnect", nil)

	m, err := newNMManager(conn)
	if err != nil {
		t.Fatalf("setup failed: %v", err)
	}

	if err := m.Disconnect(context.Background()); err != nil {
		t.Fatalf("expected Disconnect to succeed while in mid-handshake state, got: %v", err)
	}
}

func TestForget_SuccessAndNotFound(t *testing.T) {
	conn := newDiscoveredConn()
	const savedConnPath = dbus.ObjectPath("/org/freedesktop/NetworkManager/Settings/42")
	conn.objects[testSettingsPath].withCall(
		"org.freedesktop.NetworkManager.Settings.ListConnections", nil, []dbus.ObjectPath{savedConnPath})
	savedObj := newFakeBusObject(savedConnPath).
		withCall("org.freedesktop.NetworkManager.Settings.Connection.GetSettings", nil,
			map[string]map[string]dbus.Variant{
				"802-11-wireless": {"ssid": dbus.MakeVariant([]byte("RedeSalva"))},
			}).
		withCall("org.freedesktop.NetworkManager.Settings.Connection.Delete", nil)
	conn.put(savedObj)

	m, err := newNMManager(conn)
	if err != nil {
		t.Fatalf("setup failed: %v", err)
	}

	if err := m.Forget(context.Background(), "RedeSalva"); err != nil {
		t.Fatalf("expected Forget to succeed, got: %v", err)
	}
	if got := savedObj.callCounts["org.freedesktop.NetworkManager.Settings.Connection.Delete"]; got != 1 {
		t.Errorf("Delete called %d times, want 1", got)
	}

	err = m.Forget(context.Background(), "Desconhecida")
	if !errors.Is(err, ErrProfileNotFound) {
		t.Fatalf("expected ErrProfileNotFound, got: %v", err)
	}
}


// TestConnect_SwitchThroughDeactivatingState_IsNotFailure é uma regressão de um bug real
// observado no Arch Linux ao trocar de uma rede Wi-Fi ativa para um hotspot (Redmi Note 12):
// o NetworkManager emite ACTIVATED (100) -> DEACTIVATING (110) -> DISCONNECTED (30) com
// reason NEW_ACTIVATION (60) antes de entrar em PREPARE (40) na nova rede. Esse teardown
// intermediário não pode abortar Connect() prematuramente com falso erro de estado 30.
func TestConnect_SwitchThroughDeactivatingState_IsNotFailure(t *testing.T) {
	conn, _ := setupConnectScenario(t, "Redmi Note 12", true)
	conn.objects[nmPath].withCall(
		"org.freedesktop.NetworkManager.AddAndActivateConnection", nil,
		dbus.ObjectPath("/active/hotspot"), dbus.ObjectPath("/added/hotspot"))
	sendStateSequenceWhenReady(conn, []stateTransition{
		{new: nmStateDeactivating, old: nmStateActivated, reason: nmReasonNewActivation},
		{new: nmStateDisconnected, old: nmStateDeactivating, reason: nmReasonNewActivation},
		{new: nmStatePrepare, old: nmStateDisconnected, reason: 0},
		{new: 50, old: nmStatePrepare, reason: 0}, // CONFIG
		{new: 70, old: 50, reason: 0},             // IP_CONFIG
		{new: nmStateActivated, old: 90, reason: 0},
	})

	m, err := newNMManager(conn)
	if err != nil {
		t.Fatalf("setup failed: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	if err := m.Connect(ctx, "Redmi Note 12", "hotspot-pass"); err != nil {
		t.Fatalf("expected success when switching via DEACTIVATING -> DISCONNECTED, got error: %v", err)
	}
}

// TestConnect_AuthFailureAfterPrepare_ReportsClearReason garante que uma desconexão real
// APÓS o início da nova tentativa (PREPARE -> DISCONNECTED com NO_SECRETS) continua falhando
// imediatamente com mensagem clara de autenticação.
func TestConnect_AuthFailureAfterPrepare_ReportsClearReason(t *testing.T) {
	conn, _ := setupConnectScenario(t, "RedeProtegida", true)
	conn.objects[nmPath].withCall(
		"org.freedesktop.NetworkManager.AddAndActivateConnection", nil,
		dbus.ObjectPath("/active/fail"), dbus.ObjectPath("/added/fail"))
	sendStateSequenceWhenReady(conn, []stateTransition{
		{new: nmStateDeactivating, old: nmStateActivated, reason: nmReasonNewActivation},
		{new: nmStateDisconnected, old: nmStateDeactivating, reason: nmReasonNewActivation},
		{new: nmStatePrepare, old: nmStateDisconnected, reason: 0},
		{new: nmStateDisconnected, old: 50, reason: nmReasonNoSecrets},
	})

	m, err := newNMManager(conn)
	if err != nil {
		t.Fatalf("setup failed: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	err = m.Connect(ctx, "RedeProtegida", "senha-errada")
	if err == nil {
		t.Fatal("expected auth failure error, got nil")
	}
	if !containsAll(err.Error(), "senha incorreta") {
		t.Errorf("expected clear auth error message, got: %v", err)
	}
}

func containsAll(s string, subs ...string) bool {
	for _, sub := range subs {
		found := false
		for i := 0; i+len(sub) <= len(s); i++ {
			if s[i:i+len(sub)] == sub {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

func TestForget_DeletesAllDuplicateProfilesForSameSSID(t *testing.T) {
	conn := newDiscoveredConn()
	const (
		saved1 = dbus.ObjectPath("/org/freedesktop/NetworkManager/Settings/10")
		saved2 = dbus.ObjectPath("/org/freedesktop/NetworkManager/Settings/11")
	)
	conn.objects[testSettingsPath].withCall(
		"org.freedesktop.NetworkManager.Settings.ListConnections", nil, []dbus.ObjectPath{saved1, saved2})

	obj1 := newFakeBusObject(saved1).
		withCall("org.freedesktop.NetworkManager.Settings.Connection.GetSettings", nil,
			map[string]map[string]dbus.Variant{"802-11-wireless": {"ssid": dbus.MakeVariant([]byte("Dup"))}}).
		withCall("org.freedesktop.NetworkManager.Settings.Connection.Delete", nil)
	obj2 := newFakeBusObject(saved2).
		withCall("org.freedesktop.NetworkManager.Settings.Connection.GetSettings", nil,
			map[string]map[string]dbus.Variant{"802-11-wireless": {"ssid": dbus.MakeVariant([]byte("Dup"))}}).
		withCall("org.freedesktop.NetworkManager.Settings.Connection.Delete", nil)
	conn.put(obj1).put(obj2)

	m, err := newNMManager(conn)
	if err != nil {
		t.Fatalf("setup failed: %v", err)
	}

	if err := m.Forget(context.Background(), "Dup"); err != nil {
		t.Fatalf("expected Forget to succeed, got: %v", err)
	}
	if obj1.callCounts["org.freedesktop.NetworkManager.Settings.Connection.Delete"] != 1 ||
		obj2.callCounts["org.freedesktop.NetworkManager.Settings.Connection.Delete"] != 1 {
		t.Errorf("expected both duplicate profiles to be deleted, counts=(%d, %d)",
			obj1.callCounts["org.freedesktop.NetworkManager.Settings.Connection.Delete"],
			obj2.callCounts["org.freedesktop.NetworkManager.Settings.Connection.Delete"])
	}
}
