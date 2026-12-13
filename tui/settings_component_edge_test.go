package tui

import (
	"errors"
	"strings"
	"testing"

	"jig/workflow"
)

func TestSettingsComponentReadGenerationAndCancellation(t *testing.T) {
	component := settingsModel{}
	component.runtimeSettingsGeneration = 2
	component.runtimeSettingsLoading = true
	component.runtimeModelPendingInput = "/settings model"
	if component.Update(runtimeSettingsMsg{generation: 1, settings: RuntimeSettings{Scope: "stale"}}) {
		t.Fatal("stale read was accepted")
	}
	if !component.runtimeSettingsLoading || component.runtimeSettingsLoaded {
		t.Fatalf("stale response changed the component: %+v", component)
	}
	if !component.Update(runtimeSettingsMsg{generation: 2, err: errors.New("temporary read failure")}) {
		t.Fatal("current read error was ignored")
	}
	if component.runtimeSettingsLoading || component.runtimeSettingsError != "temporary read failure" || component.runtimeSettingsLoaded {
		t.Fatalf("read error state is inconsistent: %+v", component)
	}
	component.runtimeSettingsLoading = true
	component.runtimeModelPendingInput = "/settings model"
	oldGeneration := component.runtimeSettingsGeneration
	component.cancelRead()
	if component.runtimeSettingsLoading || component.runtimeSettingsGeneration != oldGeneration+1 || component.runtimeModelPendingInput != "" {
		t.Fatalf("cancelRead did not retire the outstanding request: %+v", component)
	}
	component.runtimeSettingsLoading = false
	oldGeneration = component.runtimeSettingsGeneration
	component.cancelRead()
	if component.runtimeSettingsGeneration != oldGeneration {
		t.Fatal("cancelRead invalidated a request when none was loading")
	}
	if !component.Update(runtimeSettingsMsg{generation: oldGeneration, settings: RuntimeSettings{Scope: "local", Supported: true}}) {
		t.Fatal("current settings response was rejected")
	}
	if !component.runtimeSettingsLoaded || component.runtimeSettings.Scope != "local" || component.runtimeSettingsError != "" {
		t.Fatalf("successful response was not projected: %+v", component)
	}
}

func TestSettingsViewDistinguishesUnreadLoadingFailureAndOldRemote(t *testing.T) {
	component := settingsModel{}
	assertContains(t, strings.Join(component.View(), "\n"), "尚未读取")
	component.runtimeSettingsLoading = true
	assertContains(t, strings.Join(component.View(), "\n"), "正在读取")
	component.runtimeSettingsLoading = false
	component.runtimeSettingsError = "offline"
	lines := strings.Join(component.View(), "\n")
	assertContains(t, lines, "运行配置读取失败")
	assertContains(t, lines, "不会回退到另一进程")

	component.runtimeSettingsLoaded = true
	component.runtimeSettingsError = ""
	component.runtimeSettings = RuntimeSettings{Scope: "服务端（只读）", ReadOnly: true, Supported: false,
		ClientValues: map[string]RuntimeValue{"server": {Value: "http://localhost:8080", Source: "argument"}},
	}
	lines = strings.Join(component.View(), "\n")
	assertContains(t, lines, "远程服务端配置未提供")
	assertContains(t, lines, "不支持/未知")
	assertNotContains(t, lines, "数据库（本地路径）")
	component.runtimeSettings.Supported = true
	assertContains(t, strings.Join(component.View(), "\n"), "服务端配置只读")
}

func TestRuntimeSettingsUnsupportedBusyFailureAndRetry(t *testing.T) {
	m := newWorkflowMessageModel(&testBackend{})
	if cmd := m.refreshRuntimeSettings(); cmd != nil || !strings.Contains(m.status, "不支持运行配置") {
		t.Fatalf("unsupported runtime settings read = %v, status=%q", cmd != nil, m.status)
	}
	if cmd := m.updateRuntimeModel(&workflow.ModelConfig{Model: "candidate"}); cmd != nil || !strings.Contains(m.status, "只读") {
		t.Fatalf("backend without model setting capability accepted update: cmd=%v status=%q", cmd != nil, m.status)
	}

	backend := newComponentSettingsBackend(RuntimeSettings{Scope: "本地进程", Supported: true, Values: map[string]RuntimeValue{"model": {Value: "old"}}})
	backend.readErr = errors.New("read failed")
	m = newWorkflowMessageModel(backend)
	first := m.refreshRuntimeSettings()
	if first == nil {
		t.Fatal("settings refresh did not produce a command")
	}
	if blocked := m.refreshRuntimeSettings(); blocked != nil || !strings.Contains(m.status, "正在进行") {
		t.Fatalf("concurrent refresh was not blocked: cmd=%v status=%q", blocked != nil, m.status)
	}
	updated, _ := m.Update(first())
	m = updated.(*model)
	if m.runtimeSettingsLoading || !strings.Contains(m.runtimeSettingsError, "read failed") {
		t.Fatalf("failed settings read did not settle: loading=%t error=%q", m.runtimeSettingsLoading, m.runtimeSettingsError)
	}
	backend.readErr = nil
	retry := m.refreshRuntimeSettings()
	updated, _ = m.Update(retry())
	m = updated.(*model)
	if !m.runtimeSettingsLoaded || m.runtimeSettingsError != "" || !strings.Contains(m.status, "已刷新") {
		t.Fatalf("settings retry did not recover: loaded=%t error=%q status=%q", m.runtimeSettingsLoaded, m.runtimeSettingsError, m.status)
	}
}

func TestRuntimeModelUpdateValidatesCapabilityReadOnlyAndBusyState(t *testing.T) {
	readOnly := newComponentSettingsBackend(RuntimeSettings{Scope: "服务端（只读）", ReadOnly: true, Supported: true})
	m := newWorkflowMessageModel(readOnly)
	m.Update(m.refreshRuntimeSettings()())
	if cmd := m.updateRuntimeModel(nil); cmd != nil || !strings.Contains(m.status, "只读") || len(readOnly.written) != 0 {
		t.Fatalf("read-only settings accepted an update: cmd=%v status=%q writes=%d", cmd != nil, m.status, len(readOnly.written))
	}

	local := newComponentSettingsBackend(RuntimeSettings{Scope: "本地进程", Supported: true})
	m = newWorkflowMessageModel(local)
	m.Update(m.refreshRuntimeSettings()())
	m.runtimeSettingsBusy = true
	if cmd := m.updateRuntimeModel(&workflow.ModelConfig{Model: "candidate"}); cmd != nil || len(local.written) != 0 {
		t.Fatalf("busy settings operation accepted a concurrent update: cmd=%v writes=%d", cmd != nil, len(local.written))
	}
	m.runtimeSettingsBusy = false
	local.writeErr = errors.New("store failed")
	cmd := m.updateRuntimeModel(&workflow.ModelConfig{Model: "candidate"})
	if cmd == nil {
		t.Fatal("runtime model update did not produce a command")
	}
	updated, _ := m.Update(cmd())
	m = updated.(*model)
	if len(local.written) != 1 || !strings.Contains(m.runtimeSettingsError, "store failed") || !m.runtimeSettingsLoaded {
		t.Fatalf("write failure did not retain the last settings snapshot: writes=%d error=%q loaded=%t", len(local.written), m.runtimeSettingsError, m.runtimeSettingsLoaded)
	}
}

func TestRuntimeModelCommandWaitsForCurrentSettingsBeforeUpdating(t *testing.T) {
	backend := newComponentSettingsBackend(RuntimeSettings{Scope: "本地进程", Supported: true, Values: map[string]RuntimeValue{
		"model":            {Value: "old", Source: "JIG_MODEL"},
		"model-base-url":   {Value: "https://models.example/v1", Source: "JIG_MODEL_BASE_URL"},
		"api-key-env":      {Value: "JIG_MODEL_KEY", Source: "JIG_API_KEY_ENV"},
		"model-timeout-ms": {Value: "45000", Source: "JIG_MODEL_TIMEOUT_MS"},
	}})
	m := newWorkflowMessageModel(backend)
	h := newComponentHarness(t, m)
	read := m.submitSettings(`/settings model {"model":"next","base_url":"https://models.example/v2"}`)
	if read == nil || m.runtimeModelPendingInput == "" || m.runtimeSettingsLoaded {
		t.Fatalf("model update skipped its required read: command=%t pending=%q loaded=%t", read != nil, m.runtimeModelPendingInput, m.runtimeSettingsLoaded)
	}
	readResult := read()
	write := h.send(readResult)
	if write == nil || m.runtimeModelPendingInput != "" || len(backend.written) != 0 {
		t.Fatalf("read result did not start the deferred write: command=%t pending=%q writes=%d", write != nil, m.runtimeModelPendingInput, len(backend.written))
	}
	h.fire(write)
	if len(backend.written) != 1 || backend.written[0].APIKeyEnv != "JIG_MODEL_KEY" || backend.written[0].TimeoutMS != 45000 {
		t.Fatalf("deferred model update lost optional settings: %+v", backend.written)
	}
}

func TestParseSettingsCommandRejectsMalformedTrailingAndIncompleteModelJSON(t *testing.T) {
	current := RuntimeSettings{Values: map[string]RuntimeValue{"api-key-env": {Value: "KEY_REF"}, "model-timeout-ms": {Value: "45000"}}}
	for _, text := range []string{
		"/settings mystery", "/settings model {", "/settings model {}",
		`/settings model {"model":"x","base_url":"https://example/v1"} {}`,
		`/settings model {"model":"x","base_url":"https://example/v1"} trailing`,
	} {
		if _, _, err := parseSettingsCommand(text, current); err == nil {
			t.Errorf("parseSettingsCommand(%q) succeeded", text)
		}
	}
	if got := credentialLabel("JIG_LOCAL_KEY_12"); got != "系统凭据库" {
		t.Errorf("system credential label=%q", got)
	}
	if got := credentialLabel("JIG_LOCAL_KEY_12_ABCD"); got != "本次进程临时 Key" {
		t.Errorf("temporary credential label=%q", got)
	}
	if got := credentialLabel("JIG_MODEL_KEY"); got != "环境变量名 JIG_MODEL_KEY" {
		t.Errorf("environment credential label=%q", got)
	}
}

func assertContains(t *testing.T, value, want string) {
	t.Helper()
	if !strings.Contains(value, want) {
		t.Fatalf("%q does not contain %q", value, want)
	}
}

func assertNotContains(t *testing.T, value, unwanted string) {
	t.Helper()
	if strings.Contains(value, unwanted) {
		t.Fatalf("%q unexpectedly contains %q", value, unwanted)
	}
}
