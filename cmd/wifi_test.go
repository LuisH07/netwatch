package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"netwatch/internal/wifi"
	"testing"
)

type fakeManager struct {
	currentResult    wifi.Connection
	currentErr       error
	listResult       []wifi.AccessPoint
	listErr          error
	scanErr          error
	scanCalls        int
	connectErr       error
	connectCalledPwd string
	disconnectErr    error
	forgetErr        error
	forgetCalledSSID string
}

func (f *fakeManager) List(context.Context) ([]wifi.AccessPoint, error) {
	return f.listResult, f.listErr
}
func (f *fakeManager) Scan(context.Context) error {
	f.scanCalls++
	return f.scanErr
}
func (f *fakeManager) Connect(_ context.Context, ssid, password string) error {
	f.connectCalledPwd = password
	return f.connectErr
}
func (f *fakeManager) Disconnect(context.Context) error { return f.disconnectErr }
func (f *fakeManager) Forget(_ context.Context, ssid string) error {
	f.forgetCalledSSID = ssid
	return f.forgetErr
}
func (f *fakeManager) Current(context.Context) (wifi.Connection, error) {
	return f.currentResult, f.currentErr
}

func withManager(t *testing.T, m wifi.Manager, mgrErr error) {
	t.Helper()
	orig := newManager
	newManager = func() (wifi.Manager, error) { return m, mgrErr }
	t.Cleanup(func() { newManager = orig })
}

func withReadPassword(t *testing.T, pw string, err error) {
	t.Helper()
	orig := readPassword
	readPassword = func() (string, error) { return pw, err }
	t.Cleanup(func() { readPassword = orig })
}

// --- wifiCmd (status) ---

func TestWifiCmd_ManagerInitError(t *testing.T) {
	withManager(t, nil, errors.New("dbus unavailable"))

	err := wifiCmd.RunE(wifiCmd, nil)
	var exitErr *exitError
	if !errors.As(err, &exitErr) || exitErr.code != 2 {
		t.Fatalf("expected exitError{code:2}, got: %v", err)
	}
}

func TestWifiCmd_NoActiveConnection(t *testing.T) {
	withManager(t, &fakeManager{currentErr: wifi.ErrNoActiveConnection}, nil)

	if err := wifiCmd.RunE(wifiCmd, nil); err != nil {
		t.Fatalf("expected nil error for ErrNoActiveConnection, got: %v", err)
	}
}

func TestWifiCmd_RealDBusError(t *testing.T) {
	withManager(t, &fakeManager{currentErr: errors.New("dbus timeout")}, nil)

	err := wifiCmd.RunE(wifiCmd, nil)
	var exitErr *exitError
	if !errors.As(err, &exitErr) || exitErr.code != 2 {
		t.Fatalf("expected exitError{code:2} for a real D-Bus error, got: %v", err)
	}
}

func TestWifiCmd_ConnectedSuccess(t *testing.T) {
	withManager(t, &fakeManager{currentResult: wifi.Connection{SSID: "MinhaRede", Interface: "wlan0"}}, nil)

	if err := wifiCmd.RunE(wifiCmd, nil); err != nil {
		t.Fatalf("expected nil error, got: %v", err)
	}
}

// --- wifiListCmd ---

func TestWifiListCmd_ManagerInitError(t *testing.T) {
	withManager(t, nil, errors.New("dbus unavailable"))

	err := wifiListCmd.RunE(wifiListCmd, nil)
	var exitErr *exitError
	if !errors.As(err, &exitErr) || exitErr.code != 2 {
		t.Fatalf("expected exitError{code:2}, got: %v", err)
	}
}

func TestWifiListCmd_ListError(t *testing.T) {
	withManager(t, &fakeManager{listErr: errors.New("scan failed")}, nil)

	err := wifiListCmd.RunE(wifiListCmd, nil)
	var exitErr *exitError
	if !errors.As(err, &exitErr) || exitErr.code != 1 {
		t.Fatalf("expected exitError{code:1}, got: %v", err)
	}
}

func TestWifiListCmd_Success(t *testing.T) {
	withManager(t, &fakeManager{listResult: []wifi.AccessPoint{{SSID: "Rede1", Secured: true}}}, nil)

	if err := wifiListCmd.RunE(wifiListCmd, nil); err != nil {
		t.Fatalf("expected nil error, got: %v", err)
	}
}

// --- wifiConnectCmd ---

func TestWifiConnectCmd_ManagerInitError(t *testing.T) {
	withManager(t, nil, errors.New("dbus unavailable"))

	err := wifiConnectCmd.RunE(wifiConnectCmd, []string{"MinhaRede"})
	var exitErr *exitError
	if !errors.As(err, &exitErr) || exitErr.code != 2 {
		t.Fatalf("expected exitError{code:2}, got: %v", err)
	}
}

func TestWifiConnectCmd_OpenNetwork_Success(t *testing.T) {
	mgr := &fakeManager{listResult: []wifi.AccessPoint{{SSID: "RedeAberta", Secured: false}}}
	withManager(t, mgr, nil)

	if err := wifiConnectCmd.RunE(wifiConnectCmd, []string{"RedeAberta"}); err != nil {
		t.Fatalf("expected nil error, got: %v", err)
	}
	if mgr.connectCalledPwd != "" {
		t.Errorf("expected empty password for open network, got %q", mgr.connectCalledPwd)
	}
}

func TestWifiConnectCmd_SecuredNetwork_PromptsAndUsesPassword(t *testing.T) {
	mgr := &fakeManager{listResult: []wifi.AccessPoint{{SSID: "RedeSegura", Secured: true}}}
	withManager(t, mgr, nil)
	withReadPassword(t, "senha123", nil)

	if err := wifiConnectCmd.RunE(wifiConnectCmd, []string{"RedeSegura"}); err != nil {
		t.Fatalf("expected nil error, got: %v", err)
	}
	if mgr.connectCalledPwd != "senha123" {
		t.Errorf("expected password to be forwarded to Connect, got %q", mgr.connectCalledPwd)
	}
}

func TestWifiConnectCmd_PasswordReadError(t *testing.T) {
	mgr := &fakeManager{listResult: []wifi.AccessPoint{{SSID: "RedeSegura", Secured: true}}}
	withManager(t, mgr, nil)
	withReadPassword(t, "", errors.New("tty error"))

	err := wifiConnectCmd.RunE(wifiConnectCmd, []string{"RedeSegura"})
	var exitErr *exitError
	if !errors.As(err, &exitErr) || exitErr.code != 1 {
		t.Fatalf("expected exitError{code:1} when password read fails, got: %v", err)
	}
}

func TestWifiConnectCmd_ConnectFails(t *testing.T) {
	mgr := &fakeManager{
		listResult: []wifi.AccessPoint{{SSID: "RedeAberta", Secured: false}},
		connectErr: errors.New("auth failed"),
	}
	withManager(t, mgr, nil)

	err := wifiConnectCmd.RunE(wifiConnectCmd, []string{"RedeAberta"})
	var exitErr *exitError
	if !errors.As(err, &exitErr) || exitErr.code != 1 {
		t.Fatalf("expected exitError{code:1}, got: %v", err)
	}
}

// --- wifiDisconnectCmd ---

func TestWifiDisconnectCmd_ManagerInitError(t *testing.T) {
	withManager(t, nil, errors.New("dbus unavailable"))

	err := wifiDisconnectCmd.RunE(wifiDisconnectCmd, nil)
	var exitErr *exitError
	if !errors.As(err, &exitErr) || exitErr.code != 2 {
		t.Fatalf("expected exitError{code:2}, got: %v", err)
	}
}

func TestWifiDisconnectCmd_Success(t *testing.T) {
	withManager(t, &fakeManager{}, nil)

	if err := wifiDisconnectCmd.RunE(wifiDisconnectCmd, nil); err != nil {
		t.Fatalf("expected nil error, got: %v", err)
	}
}

func TestWifiDisconnectCmd_Fails(t *testing.T) {
	withManager(t, &fakeManager{disconnectErr: errors.New("already down")}, nil)

	err := wifiDisconnectCmd.RunE(wifiDisconnectCmd, nil)
	var exitErr *exitError
	if !errors.As(err, &exitErr) || exitErr.code != 1 {
		t.Fatalf("expected exitError{code:1}, got: %v", err)
	}
}


func TestWifiConnectCmd_KnownSecuredNetwork_SkipsPasswordPrompt(t *testing.T) {
	mgr := &fakeManager{listResult: []wifi.AccessPoint{{SSID: "RedeSalva", Secured: true, Known: true}}}
	withManager(t, mgr, nil)
	origForce := wifiConnectForcePassword
	wifiConnectForcePassword = false
	t.Cleanup(func() { wifiConnectForcePassword = origForce })

	// Se readPassword for chamado por engano, o teste falha imediatamente.
	origRead := readPassword
	readPassword = func() (string, error) {
		t.Fatal("readPassword should NOT be called for a known saved network")
		return "", nil
	}
	t.Cleanup(func() { readPassword = origRead })

	if err := wifiConnectCmd.RunE(wifiConnectCmd, []string{"RedeSalva"}); err != nil {
		t.Fatalf("expected nil error connecting to known network, got: %v", err)
	}
	if mgr.connectCalledPwd != "" {
		t.Errorf("expected empty password (saved NM profile), got %q", mgr.connectCalledPwd)
	}
}

func TestWifiConnectCmd_KnownSecuredNetwork_ForcePasswordFlagPrompts(t *testing.T) {
	mgr := &fakeManager{listResult: []wifi.AccessPoint{{SSID: "RedeSalva", Secured: true, Known: true}}}
	withManager(t, mgr, nil)
	withReadPassword(t, "nova-senha", nil)

	origForce := wifiConnectForcePassword
	wifiConnectForcePassword = true
	t.Cleanup(func() { wifiConnectForcePassword = origForce })

	if err := wifiConnectCmd.RunE(wifiConnectCmd, []string{"RedeSalva"}); err != nil {
		t.Fatalf("expected nil error, got: %v", err)
	}
	if mgr.connectCalledPwd != "nova-senha" {
		t.Errorf("expected new password to be passed to Connect, got %q", mgr.connectCalledPwd)
	}
}

func TestWifiListCmd_RescanInvokesScan(t *testing.T) {
	mgr := &fakeManager{listResult: []wifi.AccessPoint{{SSID: "Rede1", Strength: 80, Frequency: 5180, Security: wifi.SecurityWPA3}}}
	withManager(t, mgr, nil)

	origRescan := wifiListRescan
	wifiListRescan = true
	t.Cleanup(func() { wifiListRescan = origRescan })

	if err := wifiListCmd.RunE(wifiListCmd, nil); err != nil {
		t.Fatalf("expected nil error, got: %v", err)
	}
	if mgr.scanCalls != 1 {
		t.Errorf("expected Scan to be called once with --rescan, got %d", mgr.scanCalls)
	}
}

func TestWifiForgetCmd_SuccessAndFailure(t *testing.T) {
	mgr := &fakeManager{}
	withManager(t, mgr, nil)

	if err := wifiForgetCmd.RunE(wifiForgetCmd, []string{"RedeSalva"}); err != nil {
		t.Fatalf("expected nil error, got: %v", err)
	}
	if mgr.forgetCalledSSID != "RedeSalva" {
		t.Errorf("forgetCalledSSID = %q, want RedeSalva", mgr.forgetCalledSSID)
	}

	withManager(t, &fakeManager{forgetErr: wifi.ErrProfileNotFound}, nil)
	err := wifiForgetCmd.RunE(wifiForgetCmd, []string{"Inexistente"})
	var exitErr *exitError
	if !errors.As(err, &exitErr) || exitErr.code != 1 {
		t.Fatalf("expected exitError{code:1}, got: %v", err)
	}
}


func TestWifiCmd_JSONOutput(t *testing.T) {
	mgr := &fakeManager{currentResult: wifi.Connection{
		SSID:      "Casa5G",
		BSSID:     "AA:BB:CC:DD:EE:FF",
		Interface: "wlan0",
		IPv4:      net.ParseIP("192.168.1.42"),
		Strength:  88,
		Frequency: 5180,
	}}
	withManager(t, mgr, nil)

	origJSON := wifiJSON
	wifiJSON = true
	t.Cleanup(func() { wifiJSON = origJSON })

	var buf bytes.Buffer
	wifiCmd.SetOut(&buf)
	t.Cleanup(func() { wifiCmd.SetOut(nil) })

	if err := wifiCmd.RunE(wifiCmd, nil); err != nil {
		t.Fatalf("expected nil error, got: %v", err)
	}

	var parsed wifiStatusJSON
	if err := json.Unmarshal(buf.Bytes(), &parsed); err != nil {
		t.Fatalf("expected valid JSON output, got error %v (raw=%q)", err, buf.String())
	}
	if !parsed.Connected || parsed.SSID != "Casa5G" || parsed.Band != "5 GHz" || parsed.IPv4 != "192.168.1.42" {
		t.Errorf("unexpected JSON payload: %+v", parsed)
	}
}
