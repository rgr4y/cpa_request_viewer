package main

import (
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPluginRPCMethods(t *testing.T) {
	dir := t.TempDir()
	fixedGemini := strings.Replace(sampleGeminiStreamLog, `}]},"finishReason":"STOP"]`, `}]},"finishReason":"STOP"}]`, 1)
	logID := "v1beta-models-gemini-4-neon-streamGenerateContent-2026-11-30T100238-3c1cdbb3"
	if err := os.WriteFile(filepath.Join(dir, logID+".log"), []byte(fixedGemini), 0644); err != nil {
		t.Fatal(err)
	}
	setLogsDir(dir)
	setWSListenAddr("127.0.0.1:0")
	defer stopGlobalWSHub()

	// 1. plugin.register
	regRaw, err := handleRPCMethod("plugin.register", nil)
	if err != nil {
		t.Fatalf("plugin.register failed: %v", err)
	}
	var regEnv envelope
	if err := json.Unmarshal(regRaw, &regEnv); err != nil || !regEnv.OK {
		t.Fatalf("invalid register envelope: %s", string(regRaw))
	}
	if !strings.Contains(string(regEnv.Result), `"schema_version":6`) {
		t.Errorf("expected schema_version 6, got %s", string(regEnv.Result))
	}
	var registration rpcRegistrationResp
	if err := json.Unmarshal(regEnv.Result, &registration); err != nil {
		t.Fatalf("invalid registration metadata: %v", err)
	}
	if registration.Metadata.GitHubRepository != "https://github.com/rgr4y/cpa_request_viewer" {
		t.Errorf("unexpected GitHub repository URL: %s", registration.Metadata.GitHubRepository)
	}

	// 2. management.register
	mRegRaw, err := handleRPCMethod("management.register", nil)
	if err != nil {
		t.Fatalf("management.register failed: %v", err)
	}
	if !strings.Contains(string(mRegRaw), `"/plugins/request-viewer/logs"`) || !strings.Contains(string(mRegRaw), `"/ui"`) {
		t.Errorf("unexpected management.register response: %s", string(mRegRaw))
	}

	// 3. management.handle UI resource
	uiReq, _ := json.Marshal(rpcManagementReq{
		Method: http.MethodGet,
		Path:   "/v0/resource/plugins/request-viewer/ui",
	})
	uiRaw, err := handleRPCMethod("management.handle", uiReq)
	if err != nil {
		t.Fatalf("UI handle failed: %v", err)
	}
	var uiEnv struct {
		OK     bool              `json:"ok"`
		Result rpcManagementResp `json:"result"`
	}
	if err := json.Unmarshal(uiRaw, &uiEnv); err != nil || !uiEnv.OK {
		t.Fatalf("bad UI envelope: %v", err)
	}
	if uiEnv.Result.StatusCode != 200 || !strings.Contains(string(uiEnv.Result.Body), "<!DOCTYPE html>") {
		t.Errorf("unexpected UI response status=%d len=%d", uiEnv.Result.StatusCode, len(uiEnv.Result.Body))
	}
	uiHTML := string(uiEnv.Result.Body)
	if strings.Contains(uiHTML, `type="password"`) {
		t.Errorf("UI should not contain type=\"password\" which triggers browser username autofill into search box")
	}
	if !strings.Contains(uiHTML, `id="searchInput"`) || !strings.Contains(uiHTML, `autocomplete="off"`) {
		t.Errorf("searchInput must disable autocomplete")
	}
	if !strings.Contains(uiHTML, "複製純 Markdown") || !strings.Contains(uiHTML, ".md-content table") {
		t.Errorf("UI must support full GFM Markdown rendering (tables, etc.) and explicit copy-raw-markdown buttons")
	}
	if !strings.Contains(uiHTML, "day-group") || !strings.Contains(uiHTML, "5 小時") {
		t.Errorf("UI must support grouping logs by day and 5h/7d quota estimation panel")
	}
	if !strings.Contains(uiHTML, "badge-new") || !strings.Contains(uiHTML, "req-slot") || !strings.Contains(uiHTML, "unreadNewIds") || !strings.Contains(uiHTML, "43200") {
		t.Errorf("UI must support two-stage req-slot entry animation, session-only NEW badge, and 12h (43200s) relative time cutoff")
	}
	if !strings.Contains(uiHTML, "linear-gradient(135deg, #ef4444, #dc2626)") {
		t.Errorf("badge-new must use red styling")
	}
	if !strings.Contains(uiHTML, "grid-template-columns: minmax(0, 1fr)") || !strings.Contains(uiHTML, "overflow-wrap: anywhere") {
		t.Errorf("sidebar cards and req-slot grid must constrain horizontal min-content width to prevent card overflow")
	}
	if !strings.Contains(uiHTML, "const viewMode = 'merged'") || !strings.Contains(uiHTML, "safety-inline") || !strings.Contains(uiHTML, "get_session") || !strings.Contains(uiHTML, "unreadNewSessions") {
		t.Errorf("UI must default to merged session mode, inline safety check folding, get_session WS RPC, and session unread badges")
	}
	if !strings.Contains(uiHTML, "cli-proxy-language") || !strings.Contains(uiHTML, `'zh-CN'`) || !strings.Contains(uiHTML, `'zh-TW'`) {
		t.Errorf("UI must support en / zh-TW / zh-CN i18n synced with cli-proxy-language")
	}
	if strings.Contains(uiHTML, `id="langBtn"`) || strings.Contains(uiHTML, "cpa-rv-lang") {
		t.Errorf("UI must follow CLIProxyAPI system language without an independent language switcher")
	}
	if !strings.Contains(uiHTML, `id="bootMask"`) {
		t.Errorf("UI must include boot loading mask")
	}
	if !strings.Contains(uiHTML, "auth-files") || !strings.Contains(uiHTML, "'api-call'") || !strings.Contains(uiHTML, "retrieveUserQuotaSummary") {
		t.Errorf("UI must support live per-account OAuth quota fetching via CLIProxyAPI management APIs")
	}
	if !strings.Contains(uiHTML, `id="dateFilter"`) || !strings.Contains(uiHTML, `id="loadMoreLogsBtn"`) {
		t.Errorf("UI must include date filter and load more pagination button")
	}
	for _, removedID := range []string{`id="toggleDaysBtn"`, `id="mergeModeBtn"`, `id="rawModeBtn"`, `id="totalBadge"`} {
		if strings.Contains(uiHTML, removedID) {
			t.Errorf("UI must not include removed control %s", removedID)
		}
	}

	// 4. management.handle /logs & /detail
	logsReq, _ := json.Marshal(rpcManagementReq{
		Method: http.MethodGet,
		Path:   "/v0/management/plugins/request-viewer/logs",
		Query:  url.Values{"limit": []string{"10"}},
	})
	logsRaw, err := handleRPCMethod("management.handle", logsReq)
	if err != nil {
		t.Fatalf("logs handle failed: %v", err)
	}
	var logsEnv struct {
		OK     bool              `json:"ok"`
		Result rpcManagementResp `json:"result"`
	}
	_ = json.Unmarshal(logsRaw, &logsEnv)
	if logsEnv.Result.StatusCode != 200 || !strings.Contains(string(logsEnv.Result.Body), "3c1cdbb3") {
		t.Errorf("unexpected logs body: %s", string(logsEnv.Result.Body))
	}

	detailReq, _ := json.Marshal(rpcManagementReq{
		Method: http.MethodGet,
		Path:   "/v0/management/plugins/request-viewer/detail",
		Query:  url.Values{"id": []string{logID}},
	})
	detailRaw, err := handleRPCMethod("management.handle", detailReq)
	if err != nil {
		t.Fatalf("detail handle failed: %v", err)
	}
	var detailEnv struct {
		OK     bool              `json:"ok"`
		Result rpcManagementResp `json:"result"`
	}
	_ = json.Unmarshal(detailRaw, &detailEnv)
	if detailEnv.Result.StatusCode != 200 || !strings.Contains(string(detailEnv.Result.Body), "請幫我檢查 bootargs") {
		t.Errorf("unexpected detail body: %s", string(detailEnv.Result.Body))
	}

	// 5. management.handle /session (merged thread detail)
	var listDecoded LogListResponse
	_ = json.Unmarshal(logsEnv.Result.Body, &listDecoded)
	if len(listDecoded.Sessions) == 0 {
		t.Fatalf("expected non-empty sessions in /logs response")
	}
	sessReq, _ := json.Marshal(rpcManagementReq{
		Method: http.MethodGet,
		Path:   "/v0/management/plugins/request-viewer/session",
		Query:  url.Values{"id": []string{listDecoded.Sessions[0].SessionID}},
	})
	sessRaw, err := handleRPCMethod("management.handle", sessReq)
	if err != nil {
		t.Fatalf("session handle failed: %v", err)
	}
	var sessEnv struct {
		OK     bool              `json:"ok"`
		Result rpcManagementResp `json:"result"`
	}
	_ = json.Unmarshal(sessRaw, &sessEnv)
	if sessEnv.Result.StatusCode != 200 || !strings.Contains(string(sessEnv.Result.Body), `"timeline"`) {
		t.Errorf("unexpected session detail body (status=%d): %s", sessEnv.Result.StatusCode, string(sessEnv.Result.Body))
	}
}
