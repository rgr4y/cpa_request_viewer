package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const sampleGeminiStreamLog = `=== REQUEST INFO ===
Version: v8.0.40-security.20261023
URL: /v1beta/models/gemini-4-neon:streamGenerateContent?alt=sse
Method: POST
Downstream Transport: http
Timestamp: 2026-11-30T10:02:30.000000000+08:00


=== HEADERS ===
Content-Type: application/json
X-Goog-Api-Key: sk-X...Qtsr
Cf-Connecting-Ip: 203.0.113.10
X-Goog-Api-Client: google-genai-sdk/1.79.1


=== REQUEST BODY ===
{"contents":[{"role":"user","parts":[{"text":"\u003cUSER_REQUEST\u003e\n第一輪問題\n\u003c/USER_REQUEST\u003e"}]},{"role":"model","parts":[{"thought":true,"text":"先想一下"},{"text":"第一輪回答"}]},{"role":"user","parts":[{"text":"\u003cUSER_REQUEST\u003e\n請幫我檢查 bootargs 為什麼開機卡住\n\u003c/USER_REQUEST\u003e\n\u003cADDITIONAL_METADATA\u003e\nThe current local time is: 2026-11-30T10:02:29+08:00.\n\u003c/ADDITIONAL_METADATA\u003e"}]}],"generationConfig":{"maxOutputTokens":65536,"thinkingConfig":{"includeThoughts":true,"thinkingLevel":"MEDIUM"}},"systemInstruction":{"parts":[{"text":"You are Antigravity."}]},"tools":[{"functionDeclarations":[{"name":"run_command"},{"name":"read_file"}]}]}


=== API REQUEST 1 ===
Timestamp: 2026-11-30T10:02:30.050000000+08:00
Upstream URL: https://daily-cloudcode-pa.googleapis.com/v1internal:streamGenerateContent?alt=sse
HTTP Method: POST
Auth: provider=antigravity, auth_id=antigravity-test.json, label=user@example.com, type=oauth

Headers:
Authorization: Bearer ya29...

Body:
{"project":"test","model":"gemini-4-neon-xhigh"}


=== API RESPONSE 1 ===
Timestamp: 2026-11-30T10:02:38.500000000+08:00

Status: 200


=== RESPONSE ===
Status: 200
Content-Type: text/event-stream

data: {"candidates":[{"content":{"role":"model","parts":[{"thought":true,"text":"檢查 bootargs 引號問題..."}]}}],"modelVersion":"gemini-4-neon"}

data: {"candidates":[{"content":{"role":"model","parts":[{"thought":true,"text":"找到原因了！"}]}}],"modelVersion":"gemini-4-neon"}

data: {"candidates":[{"content":{"role":"model","parts":[{"text":"問題出在 bootargs 多了雙引號，"}]}}],"modelVersion":"gemini-4-neon"}

data: {"candidates":[{"content":{"role":"model","parts":[{"text":"請執行 saveenv 後重開機。"},{"functionCall":{"name":"run_command","args":{"CommandLine":"echo ok"}}}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":1200,"candidatesTokenCount":45,"thoughtsTokenCount":30,"totalTokenCount":1275},"modelVersion":"gemini-4-neon"}
`

const sampleOpenAIStreamLog = `=== REQUEST INFO ===
Version: v8.0.40-security.20261023
URL: /v1/chat/completions
Method: POST
Timestamp: 2026-11-30T10:05:00.000000000+08:00


=== HEADERS ===
Authorization: Bearer sk-test...9999
X-Forwarded-For: 10.0.0.88, 172.16.0.1
User-Agent: CherryStudio/1.2


=== REQUEST BODY ===
{"model":"gpt-oss-120b-medium","stream":true,"messages":[{"role":"system","content":"Be concise."},{"role":"user","content":"Hello OpenAI proxy!"}]}


=== API RESPONSE 1 ===
Timestamp: 2026-11-30T10:05:02.200000000+08:00

Status: 200


=== RESPONSE ===
Status: 200
Content-Type: text/event-stream

data: {"id":"chatcmpl-1","model":"gpt-oss-120b-medium","choices":[{"index":0,"delta":{"role":"assistant","reasoning_content":"Thinking briefly..."}}]}

data: {"id":"chatcmpl-1","model":"gpt-oss-120b-medium","choices":[{"index":0,"delta":{"content":"Hi there! "}}]}

data: {"id":"chatcmpl-1","model":"gpt-oss-120b-medium","choices":[{"index":0,"delta":{"content":"How can I help?"}}],"usage":{"prompt_tokens":15,"completion_tokens":8,"total_tokens":23}}

data: [DONE]
`

func TestParseGeminiStreamLogDetail(t *testing.T) {
	dir := t.TempDir()
	fname := "v1beta-models-gemini-4-neon-streamGenerateContent-2026-11-30T100238-3c1cdbb3.log"
	if err := os.WriteFile(filepath.Join(dir, fname), []byte(sampleGeminiStreamLog), 0644); err != nil {
		t.Fatal(err)
	}

	// Fix valid JSON on last SSE chunk in fixture
	fixed := strings.Replace(sampleGeminiStreamLog, `}]},"finishReason":"STOP"]`, `}]},"finishReason":"STOP"}]`, 1)
	if err := os.WriteFile(filepath.Join(dir, fname), []byte(fixed), 0644); err != nil {
		t.Fatal(err)
	}

	detail, err := ParseLogDetail(dir, strings.TrimSuffix(fname, ".log"))
	if err != nil {
		t.Fatalf("ParseLogDetail failed: %v", err)
	}

	if detail.ClientIP != "203.0.113.10" {
		t.Errorf("ClientIP = %q, want 203.0.113.10", detail.ClientIP)
	}
	if detail.APIKey != "sk-X...Qtsr" {
		t.Errorf("APIKey = %q, want sk-X...Qtsr", detail.APIKey)
	}
	if detail.Model != "gemini-4-neon" {
		t.Errorf("Model = %q, want gemini-4-neon", detail.Model)
	}
	if detail.ThinkingLevel != "MEDIUM" {
		t.Errorf("ThinkingLevel = %q, want MEDIUM", detail.ThinkingLevel)
	}
	if detail.AccountLabel != "user@example.com" {
		t.Errorf("AccountLabel = %q, want user@example.com", detail.AccountLabel)
	}
	if detail.LatestUserText != "請幫我檢查 bootargs 為什麼開機卡住" {
		t.Errorf("LatestUserText = %q, want clean USER_REQUEST text", detail.LatestUserText)
	}
	if detail.ResponseThoughts != "檢查 bootargs 引號問題...找到原因了！" {
		t.Errorf("ResponseThoughts = %q", detail.ResponseThoughts)
	}
	if detail.ResponseText != "問題出在 bootargs 多了雙引號，請執行 saveenv 後重開機。" {
		t.Errorf("ResponseText = %q", detail.ResponseText)
	}
	if len(detail.ResponseToolCalls) != 1 || detail.ResponseToolCalls[0].Name != "run_command" {
		t.Errorf("ResponseToolCalls = %+v, want 1 run_command call", detail.ResponseToolCalls)
	}
	if detail.Usage.PromptTokens != 1200 || detail.Usage.CompletionTokens != 45 || detail.Usage.ThoughtTokens != 30 {
		t.Errorf("Usage = %+v", detail.Usage)
	}
	if detail.DurationMs != 8500 {
		t.Errorf("DurationMs = %d, want 8500", detail.DurationMs)
	}
	if len(detail.HistoryTurns) != 2 {
		t.Errorf("HistoryTurns len = %d, want 2 prior turns", len(detail.HistoryTurns))
	}
}

func TestListSummariesAndOpenAIStream(t *testing.T) {
	dir := t.TempDir()
	fixedGemini := strings.Replace(sampleGeminiStreamLog, `}]},"finishReason":"STOP"]`, `}]},"finishReason":"STOP"}]`, 1)
	if err := os.WriteFile(filepath.Join(dir, "v1beta-models-gemini-4-neon-streamGenerateContent-2026-11-30T100238-3c1cdbb3.log"), []byte(fixedGemini), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "v1-chat-completions-2026-11-30T100502-abcd1234.log"), []byte(sampleOpenAIStreamLog), 0644); err != nil {
		t.Fatal(err)
	}
	// Should ignore main.log
	_ = os.WriteFile(filepath.Join(dir, "main.log"), []byte("internal log"), 0600)

	res, err := ListLogSummaries(dir, LogFilter{Limit: 50})
	if err != nil {
		t.Fatalf("ListLogSummaries failed: %v", err)
	}
	if len(res.Items) != 2 {
		t.Fatalf("len(Items) = %d, want 2", len(res.Items))
	}
	// Newest first -> OpenAI at 10:05:00
	if res.Items[0].ShortID != "abcd1234" {
		t.Errorf("Items[0].ShortID = %q, want abcd1234", res.Items[0].ShortID)
	}
	if res.Items[0].ClientIP != "10.0.0.88" {
		t.Errorf("Items[0].ClientIP = %q, want 10.0.0.88", res.Items[0].ClientIP)
	}
	if !strings.Contains(res.Items[1].UserPreview, "請幫我檢查 bootargs") {
		t.Errorf("Items[1].UserPreview = %q, want bootargs preview", res.Items[1].UserPreview)
	}

	detail, err := ParseLogDetail(dir, "v1-chat-completions-2026-11-30T100502-abcd1234")
	if err != nil {
		t.Fatalf("ParseLogDetail OpenAI failed: %v", err)
	}
	if detail.ResponseText != "Hi there! How can I help?" {
		t.Errorf("OpenAI ResponseText = %q", detail.ResponseText)
	}
	if detail.ResponseThoughts != "Thinking briefly..." {
		t.Errorf("OpenAI ResponseThoughts = %q", detail.ResponseThoughts)
	}

	// Path traversal must fail
	if _, err := ParseLogDetail(dir, "../config"); err == nil {
		t.Error("expected error on path traversal id, got nil")
	}
}

func TestLargeToolsSuffixUserPreviewAndContextSummary(t *testing.T) {
	dir := t.TempDir()
	priorPad := strings.Repeat("y", 48*1024)
	padding := strings.Repeat("x", 100*1024) // > 96KB file & > 24KB systemInstruction/tools suffix
	largeLog := "=== REQUEST INFO ===\nURL: /v1beta/models/gemini-4-neon:streamGenerateContent\nMethod: POST\nTimestamp: 2026-11-30T10:10:00Z\n\n=== HEADERS ===\nX-Goog-Api-Key: sk-1...2\n\n=== REQUEST BODY ===\n" +
		`{"contents":[{"role":"user","parts":[{"text":"\u003cCONTEXT_SUMMARY\u003e` + priorPad + `\u003c/CONTEXT_SUMMARY\u003e"}]},{"role":"user","parts":[{"text":"\u003cUSER_REQUEST\u003e早期問題\u003c/USER_REQUEST\u003e"}]},{"role":"user","parts":[{"text":"\u003cUSER_REQUEST\u003e真正最後一輪提問 tar chvf\u003c/USER_REQUEST\u003e"}]}],"systemInstruction":{"parts":[{"text":"` + padding + `"}]}}` +
		"\n\n=== API REQUEST 1 ===\nTimestamp: 2026-11-30T10:10:01Z\nBody:\n{}\n\n=== RESPONSE ===\nStatus: 200\n\n{\"candidates\":[{\"content\":{\"role\":\"model\",\"parts\":[{\"text\":\"OK\"}]}}]}\n"

	id := "v1beta-models-gemini-4-neon-2026-11-30T101001-ff001122"
	if err := os.WriteFile(filepath.Join(dir, id+".log"), []byte(largeLog), 0644); err != nil {
		t.Fatal(err)
	}
	list, err := ListLogSummaries(dir, LogFilter{Limit: 10})
	if err != nil || len(list.Items) != 1 {
		t.Fatalf("list failed: %v", err)
	}
	if !strings.Contains(list.Items[0].UserPreview, "真正最後一輪提問 tar chvf") {
		t.Errorf("UserPreview = %q, want latest USER_REQUEST before 100KB systemInstruction", list.Items[0].UserPreview)
	}
	detail, err := ParseLogDetail(dir, id)
	if err != nil {
		t.Fatalf("detail failed: %v", err)
	}
	if detail.OriginUserPrompt != "真正最後一輪提問 tar chvf" {
		t.Errorf("OriginUserPrompt = %q, want latest human prompt skipping CONTEXT_SUMMARY", detail.OriginUserPrompt)
	}
}

func TestQuotaEstimationWindows5hAnd7d(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.FixedZone("CST", 8*3600))

	makeLog := func(ts time.Time, model string, promptTok, outTok, thoughtTok int) string {
		return "=== REQUEST INFO ===\nURL: /v1beta/models/" + model + ":streamGenerateContent\nMethod: POST\nTimestamp: " + ts.Format(time.RFC3339Nano) + "\n\n=== HEADERS ===\nX-Goog-Api-Key: sk-X...Qtsr\n\n=== REQUEST BODY ===\n{\"contents\":[{\"role\":\"user\",\"parts\":[{\"text\":\"hi\"}]}]}\n\n=== API REQUEST 1 ===\nTimestamp: " + ts.Format(time.RFC3339Nano) + "\nAuth: provider=antigravity, label=acc1@example.com\nBody:\n{}\n\n=== RESPONSE ===\nStatus: 200\n\ndata: {\"candidates\":[{\"content\":{\"role\":\"model\",\"parts\":[{\"text\":\"ok\"}]}}],\"usageMetadata\":{\"promptTokenCount\":" +
			itoa(promptTok) + ",\"candidatesTokenCount\":" + itoa(outTok) + ",\"thoughtsTokenCount\":" + itoa(thoughtTok) + ",\"totalTokenCount\":" + itoa(promptTok+outTok+thoughtTok) + "}}\n"
	}

	// 1) 2 hours ago (inside 5h AND 7d)
	t1 := now.Add(-2 * time.Hour)
	_ = os.WriteFile(filepath.Join(dir, "req-1-11111111.log"), []byte(makeLog(t1, "gemini-4-neon", 100000, 1000, 2000)), 0644)

	// 2) 3 days ago (outside 5h, inside 7d)
	t2 := now.Add(-72 * time.Hour)
	_ = os.WriteFile(filepath.Join(dir, "req-2-22222222.log"), []byte(makeLog(t2, "gemini-4-neon", 200000, 3000, 1000)), 0644)

	// 3) 9 days ago (outside both 5h and 7d)
	t3 := now.Add(-9 * 24 * time.Hour)
	p3 := filepath.Join(dir, "req-3-33333333.log")
	_ = os.WriteFile(p3, []byte(makeLog(t3, "gemini-4-neon", 500000, 5000, 5000)), 0644)
	_ = os.Chtimes(p3, t3, t3)

	res, err := ListLogSummariesAt(dir, LogFilter{Limit: 50}, now)
	if err != nil {
		t.Fatalf("ListLogSummariesAt failed: %v", err)
	}
	if res.Quota.Window5h.Requests != 1 {
		t.Errorf("Window5h.Requests = %d, want 1", res.Quota.Window5h.Requests)
	}
	if res.Quota.Window7d.Requests != 2 {
		t.Errorf("Window7d.Requests = %d, want 2", res.Quota.Window7d.Requests)
	}
	if res.Quota.Window5h.OutputTokens != 1000 || res.Quota.Window5h.ThoughtTokens != 2000 {
		t.Errorf("Window5h tokens = %+v", res.Quota.Window5h)
	}
	if res.Quota.Window7d.OutputTokens != 4000 || res.Quota.Window7d.ThoughtTokens != 3000 {
		t.Errorf("Window7d tokens = %+v", res.Quota.Window7d)
	}
	if res.Quota.Window5h.WeightedUSD <= 0 || res.Quota.Window7d.WeightedUSD <= res.Quota.Window5h.WeightedUSD {
		t.Errorf("unexpected WeightedUSD: 5h=%f 7d=%f", res.Quota.Window5h.WeightedUSD, res.Quota.Window7d.WeightedUSD)
	}
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}

func TestRealLogsDirectoryIfPresent(t *testing.T) {
	realDir := strings.TrimSpace(os.Getenv("CPA_TEST_REAL_LOGS_DIR"))
	if realDir == "" {
		t.Skip("CPA_TEST_REAL_LOGS_DIR not set")
	}
	if _, err := os.Stat(realDir); err != nil {
		t.Skip("real logs dir not available")
	}
	res, err := ListLogSummaries(realDir, LogFilter{Limit: 10})
	if err != nil {
		t.Fatalf("ListLogSummaries real failed: %v", err)
	}
	if len(res.Items) == 0 {
		t.Fatal("expected at least 1 log item in real dir")
	}
	t.Logf("Latest item: id=%s model=%s->%s ip=%s key=%s status=%d dur=%dms tok=%+v userPreview=%q respPreview=%q",
		res.Items[0].ShortID, res.Items[0].Model, res.Items[0].ServedModel, res.Items[0].ClientIP, res.Items[0].APIKey,
		res.Items[0].Status, res.Items[0].DurationMs, res.Items[0].Usage, res.Items[0].UserPreview, res.Items[0].ResponsePreview)

	detail, err := ParseLogDetail(realDir, res.Items[0].ID)
	if err != nil {
		t.Fatalf("ParseLogDetail real failed: %v", err)
	}
	t.Logf("Detail: historyTurns=%d latestUser=%q originPrompt=%q respLen=%d thoughtLen=%d tools=%d",
		len(detail.HistoryTurns), truncatePreview(detail.LatestUserText, 80), truncatePreview(detail.OriginUserPrompt, 80),
		len(detail.ResponseText), len(detail.ResponseThoughts), len(detail.DeclaredTools))
}

