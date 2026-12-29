package kvm

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/jetkvm/kvm/internal/native"
	"github.com/prometheus/client_golang/prometheus"
)

func writeFixtureFile(t *testing.T, root string, rel string, content string) {
	t.Helper()
	full := filepath.Join(root, rel)
	if err := os.MkdirAll(filepath.Dir(full), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
}

func TestQ1HardwareTelemetryAndDisplayReconnect(t *testing.T) {
	useQ1Pro(t)
	oldSys, oldProc := q1SysRoot, q1ProcRoot
	oldReconnectAt, oldNative, oldAdvertised, oldVideo := q1DisplayReconnectAt, nativeInstance, hostDisplayAdvertised, lastVideoState
	t.Cleanup(func() {
		q1SysRoot, q1ProcRoot = oldSys, oldProc
		q1DisplayReconnectAt, nativeInstance, hostDisplayAdvertised, lastVideoState = oldReconnectAt, oldNative, oldAdvertised, oldVideo
	})

	sysRoot := t.TempDir()
	procRoot := t.TempDir()
	q1SysRoot = sysRoot
	q1ProcRoot = procRoot
	q1DisplayReconnectAt = time.Time{}
	lastVideoState = native.VideoState{Ready: true, Width: 1920, Height: 1080, FramePerSecond: 59.94}

	writeFixtureFile(t, sysRoot, "class/thermal/thermal_zone0/temp", "46386\n")
	writeFixtureFile(t, sysRoot, "devices/platform/ff3e0000.usb2-phy/otg_mode", "peripheral\n")
	writeFixtureFile(t, sysRoot, "class/udc/ffb00000.usb/state", "configured\n")
	writeFixtureFile(t, sysRoot, "class/udc/ffb00000.usb/current_speed", "high-speed\n")
	writeFixtureFile(t, procRoot, "meminfo", "MemTotal: 251352 kB\nMemAvailable: 192896 kB\nCmaTotal: 40960 kB\nCmaFree: 22800 kB\n")

	st, err := rpcGetQ1HardwareStatus()
	if err != nil {
		t.Fatal(err)
	}
	if st.CPUTempC == nil || *st.CPUTempC != 46.4 {
		t.Fatalf("CPUTempC = %v, want 46.4", st.CPUTempC)
	}
	if st.MemTotalKiB != 251352 || st.MemAvailableKiB != 192896 || st.CmaTotalKiB != 40960 || st.CmaFreeKiB != 22800 {
		t.Fatalf("unexpected memory stats: %+v", st)
	}
	if !st.VideoReady || st.VideoWidth != 1920 || st.VideoHeight != 1080 || st.VideoFPS != 59.9 {
		t.Fatalf("unexpected HDMI input: %+v", st)
	}
	if st.USBOtgMode != "peripheral" || st.USBState != "configured" || st.USBSpeed != "high-speed" {
		t.Fatalf("unexpected USB stats: %+v", st)
	}

	// The same EDID must reach the bridge again, and only once within the cooldown.
	bridge := &edidRecordingNative{current: q1DefaultEDID}
	nativeInstance = bridge
	if err := rpcReconnectQ1Display(); err != nil {
		t.Fatal(err)
	}
	if err := rpcReconnectQ1Display(); err == nil {
		t.Fatal("expected cooldown rejection on immediate second reconnect")
	}
	if len(bridge.writes) != 1 || bridge.writes[0] != q1DefaultEDID || !isHostDisplayAdvertised() {
		t.Fatalf("unexpected EDID writes: %v", bridge.writes)
	}

	lastVideoState = native.VideoState{Error: "no_signal", Width: 1920, Height: 1080}
	st, err = rpcGetQ1HardwareStatus()
	if err != nil {
		t.Fatal(err)
	}
	if st.VideoReady || st.VideoError != "no_signal" || st.VideoWidth != 0 {
		t.Fatalf("unexpected HDMI input without a source: %+v", st)
	}
}

func TestQ1ProLedModeExtendedTelemetryAndMetrics(t *testing.T) {
	useQ1Pro(t)
	oldSys, oldProc, oldStorage, oldLedPath := q1SysRoot, q1ProcRoot, q1StoragePath, q1LedModeStatePath
	t.Cleanup(func() {
		q1SysRoot, q1ProcRoot, q1StoragePath, q1LedModeStatePath = oldSys, oldProc, oldStorage, oldLedPath
		audioInputRateHz.Store(0)
		audioResamplingOn.Store(false)
	})

	sysRoot := t.TempDir()
	procRoot := t.TempDir()
	runDir := t.TempDir()
	q1SysRoot = sysRoot
	q1ProcRoot = procRoot
	q1StoragePath = runDir
	q1LedModeStatePath = filepath.Join(runDir, "q1-led-mode")

	writeFixtureFile(t, procRoot, "meminfo", "MemTotal: 251352 kB\nMemAvailable: 190000 kB\nCmaTotal: 40960 kB\nCmaAllocated: 112 kB\nCmaReleased: 40848 kB\nCmaFree: 11148 kB\n")
	writeFixtureFile(t, procRoot, "stat", "cpu  100 0 100 800 0 0 0 0 0 0\n")
	writeFixtureFile(t, procRoot, "uptime", "1234.56 1000.00\n")
	writeFixtureFile(t, procRoot, "loadavg", "0.42 0.30 0.25 1/90 456\n")
	writeFixtureFile(t, sysRoot, "class/thermal/thermal_zone0/temp", "38500\n")
	for _, gpio := range []string{"gpio66", "gpio67", "gpio68"} {
		writeFixtureFile(t, sysRoot, "class/gpio/"+gpio+"/value", "0\n")
	}
	for _, led := range []string{"eth:link", "eth:act"} {
		writeFixtureFile(t, sysRoot, "class/leds/"+led+"/trigger", "default-on\n")
		writeFixtureFile(t, sysRoot, "class/leds/"+led+"/brightness", "255\n")
	}

	audioInputRateHz.Store(44100)
	audioResamplingOn.Store(true)

	if err := rpcSetQ1LedMode("invalid"); err == nil {
		t.Fatal("expected error for invalid LED mode")
	}
	if err := rpcSetQ1LedMode(Q1LedModeOff); err != nil {
		t.Fatalf("rpcSetQ1LedMode(off): %v", err)
	}
	if got, err := rpcGetQ1LedMode(); err != nil || got != Q1LedModeOff {
		t.Fatalf("rpcGetQ1LedMode = %q, err=%v", got, err)
	}
	if raw, err := os.ReadFile(q1LedModeStatePath); err != nil || strings.TrimSpace(string(raw)) != Q1LedModeOff {
		t.Fatalf("led mode file = %q, err=%v", string(raw), err)
	}
	for _, gpio := range []string{"gpio66", "gpio67", "gpio68"} {
		if b, err := os.ReadFile(filepath.Join(sysRoot, "class/gpio", gpio, "value")); err != nil || strings.TrimSpace(string(b)) != "1" {
			t.Fatalf("%s = %q, want 1 (off)", gpio, string(b))
		}
	}
	for _, led := range []string{"eth:link", "eth:act"} {
		if b, err := os.ReadFile(filepath.Join(sysRoot, "class/leds", led, "brightness")); err != nil || strings.TrimSpace(string(b)) != "0" {
			t.Fatalf("led %s brightness = %q, want 0", led, string(b))
		}
	}

	st, err := rpcGetQ1HardwareStatus()
	if err != nil {
		t.Fatal(err)
	}
	if st.UptimeSec != 1234 || st.LoadAvg1m == nil || *st.LoadAvg1m != 0.42 {
		t.Fatalf("unexpected uptime/load: %+v", st)
	}
	if st.CPUUsagePct == nil || *st.CPUUsagePct != 20.0 {
		t.Fatalf("expected initial CPUUsagePct=20.0, got %+v", st.CPUUsagePct)
	}
	if st.CmaAllocatedKiB != 112 || st.CmaFreeKiB != 40848 {
		t.Fatalf("expected Rockchip CmaAllocated=112 CmaFree=40848, got alloc=%d free=%d", st.CmaAllocatedKiB, st.CmaFreeKiB)
	}
	// A tiny 1-jiffy back-to-back read must NOT spike to 100% — keep cached 20.0%.
	writeFixtureFile(t, procRoot, "stat", "cpu  101 0 100 800 0 0 0 0 0 0\n")
	stSpike, err := rpcGetQ1HardwareStatus()
	if err != nil {
		t.Fatal(err)
	}
	if stSpike.CPUUsagePct == nil || *stSpike.CPUUsagePct != 20.0 {
		t.Fatalf("expected 1-jiffy poll to reuse cached CPUUsagePct=20.0, got %+v", stSpike.CPUUsagePct)
	}
	// Advance /proc/stat by 100 jiffies with 5 busy -> 5.0% delta CPU usage.
	writeFixtureFile(t, procRoot, "stat", "cpu  102 0 103 895 0 0 0 0 0 0\n")
	st2, err := rpcGetQ1HardwareStatus()
	if err != nil {
		t.Fatal(err)
	}
	if st2.CPUUsagePct == nil || *st2.CPUUsagePct != 5.0 {
		t.Fatalf("expected delta CPUUsagePct=5.0, got %+v", st2.CPUUsagePct)
	}
	if st.StorageTotalKiB == 0 || st.LEDMode != Q1LedModeOff {
		t.Fatalf("unexpected storage/led: %+v", st)
	}
	if st.AudioInputRateHz != 44100 || !st.AudioResampling {
		t.Fatalf("unexpected audio telemetry: %+v", st)
	}

	// Verify Prometheus collector gathers Q1 metrics cleanly without panicking.
	reg := prometheus.NewRegistry()
	reg.MustRegister(newQ1HardwareCollector())
	mfs, err := reg.Gather()
	if err != nil {
		t.Fatalf("prometheus gather: %v", err)
	}
	names := map[string]bool{}
	for _, mf := range mfs {
		names[mf.GetName()] = true
	}
	for _, want := range []string{"jetkvm_q1_cpu_temp_celsius", "jetkvm_q1_cpu_usage_percent", "jetkvm_q1_cma_free_bytes", "jetkvm_q1_audio_input_rate_hz", "jetkvm_q1_uptime_seconds"} {
		if !names[want] {
			t.Fatalf("missing Prometheus metric %q in %v", want, names)
		}
	}
}

func TestConfigExportImportPreservesSecrets(t *testing.T) {
	useQ1Pro(t)
	gin.SetMode(gin.TestMode)

	config.HashedPassword = "$2a$10$secret-hash-must-not-leak"
	config.LocalAuthToken = "secret-local-token"
	config.CloudToken = "secret-cloud-token"
	config.VideoQualityFactor = 1.5
	config.VideoCodecPreference = "h265"
	config.Q1LedMode = Q1LedModeStatusOnly
	config.KeyboardMacros = []KeyboardMacro{{
		ID:        "cad",
		Name:      "Ctrl+Alt+Del",
		Steps:     []KeyboardMacroStep{{Keys: []string{"Delete"}, Modifiers: []string{"ControlLeft", "AltLeft"}, Delay: 50}},
		SortOrder: 1,
	}}

	// Export must contain preferences and NEVER leak auth secrets.
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/device/config/export", nil)
	handleConfigExport(c)
	if w.Code != http.StatusOK {
		t.Fatalf("export status = %d, body=%s", w.Code, w.Body.String())
	}
	exported := w.Body.String()
	for _, secret := range []string{"secret-hash", "secret-local-token", "secret-cloud-token"} {
		if strings.Contains(exported, secret) {
			t.Fatalf("exported config leaked secret %q", secret)
		}
	}

	// Reset fields, then import and verify restoration while secrets stay intact.
	config.VideoQualityFactor = 0.5
	config.VideoCodecPreference = "h264"
	config.Q1LedMode = Q1LedModeNormal
	config.KeyboardMacros = nil
	oldLedPath := q1LedModeStatePath
	q1LedModeStatePath = filepath.Join(t.TempDir(), "q1-led-mode")
	t.Cleanup(func() { q1LedModeStatePath = oldLedPath })

	w2 := httptest.NewRecorder()
	c2, _ := gin.CreateTestContext(w2)
	c2.Request = httptest.NewRequest(http.MethodPost, "/device/config/import", bytes.NewBufferString(exported))
	handleConfigImport(c2)
	if w2.Code != http.StatusOK {
		t.Fatalf("import status = %d, body=%s", w2.Code, w2.Body.String())
	}
	if config.VideoQualityFactor != 1.5 || config.VideoCodecPreference != "h265" || config.Q1LedMode != Q1LedModeStatusOnly {
		t.Fatalf("import did not restore settings: q=%v codec=%q led=%q", config.VideoQualityFactor, config.VideoCodecPreference, config.Q1LedMode)
	}
	if len(config.KeyboardMacros) != 1 || config.KeyboardMacros[0].Name != "Ctrl+Alt+Del" {
		t.Fatalf("import did not restore macros: %+v", config.KeyboardMacros)
	}
	if config.HashedPassword != "$2a$10$secret-hash-must-not-leak" || config.LocalAuthToken != "secret-local-token" {
		t.Fatalf("import clobbered auth secrets")
	}

	// Reject invalid quality factor cleanly.
	badPayload, _ := json.Marshal(map[string]any{"format": 1, "video_quality_factor": 99.0})
	w3 := httptest.NewRecorder()
	c3, _ := gin.CreateTestContext(w3)
	c3.Request = httptest.NewRequest(http.MethodPost, "/device/config/import", bytes.NewReader(badPayload))
	handleConfigImport(c3)
	if w3.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on bad quality factor, got %d", w3.Code)
	}
}
