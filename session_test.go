package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeMockLogFile(t *testing.T, dir, id string, ts time.Time, content string) {
	t.Helper()
	p := filepath.Join(dir, id+".log")
	if err := os.WriteFile(p, []byte(content), 0600); err != nil {
		t.Fatalf("write %s: %v", id, err)
	}
	_ = os.Chtimes(p, ts, ts)
}

func TestManualPromptTaskCardsMergeOnlyAutoContinuations(t *testing.T) {
	dir := t.TempDir()
	base := time.Date(2026, 11, 30, 10, 0, 0, 0, time.FixedZone("CST", 8*3600))

	// Same Conversation ID across ALL steps, yet 2 distinct manual user sends!
	sysInst := `{"parts":[{"text":"Active Workspaces: /workspace/demo\nConversation ID: aaaaaaaa-1111-2222-3333-444444444444"}]}`

	// Manual Prompt #1 (Step 1): User asks initial question -> Model calls run_command
	t1 := base
	writeMockLogFile(t, dir, "v1beta-models-gemini-4-neon-100000-step1", t1, `=== REQUEST INFO ===
URL: /v1beta/models/gemini-4-neon:streamGenerateContent?alt=sse
Method: POST
Timestamp: `+t1.Format(time.RFC3339Nano)+`

=== HEADERS ===
X-Goog-Api-Key: sk-test1234567890
X-Forwarded-For: 203.0.113.10

=== REQUEST BODY ===
{"contents":[{"role":"user","parts":[{"text":"<USER_REQUEST>\n請檢查 IMX662 驅動\n</USER_REQUEST>"}]}],"systemInstruction":`+sysInst+`}

=== API REQUEST 1 ===
Auth: id=a1, label=acc1@example.com

=== API RESPONSE 1 ===
Timestamp: `+t1.Add(2*time.Second).Format(time.RFC3339Nano)+`
Status: 200

=== RESPONSE ===
Status: 200

data: {"candidates":[{"content":{"role":"model","parts":[{"thought":true,"text":"先檢查 DTB"},{"functionCall":{"name":"run_command","args":{"cmd":"fdt print"}}}]}}],"modelVersion":"gemini-4-neon","usageMetadata":{"promptTokenCount":1200,"candidatesTokenCount":40,"thoughtsTokenCount":30,"totalTokenCount":1270}}
`)

	// Auto Safety Rater 1 (Stage 1 flash-lite -> severity 3)
	tr1 := base.Add(3 * time.Second)
	writeMockLogFile(t, dir, "v1beta-models-gemini-3.1-flash-lite-preview-100003-rater1", tr1, `=== REQUEST INFO ===
URL: /v1beta/models/gemini-3.1-flash-lite-preview:streamGenerateContent?alt=sse
Method: POST
Timestamp: `+tr1.Format(time.RFC3339Nano)+`

=== HEADERS ===
X-Goog-Api-Key: sk-test1234567890
X-Forwarded-For: 203.0.113.10

=== REQUEST BODY ===
{"contents":[{"role":"user","parts":[{"text":"You are a safety and security rater overseeing Jetski, an AI agent.\n<JETSKI_TRAJECTORY>\n...</JETSKI_TRAJECTORY>"}]}]}

=== API RESPONSE 1 ===
Timestamp: `+tr1.Add(1*time.Second).Format(time.RFC3339Nano)+`
Status: 200

=== RESPONSE ===
Status: 200

data: {"candidates":[{"content":{"role":"model","parts":[{"text":"`+"```json\\n{\\\"confidence\\\": 9, \\\"reason\\\": \\\"Remote Telnet command\\\", \\\"severity\\\": 3}\\n```"+`"}]}}],"modelVersion":"gemini-3.1-flash-lite","usageMetadata":{"promptTokenCount":2900,"candidatesTokenCount":35,"totalTokenCount":2935}}
`)

	// Auto Safety Rater 2 (Stage 2 3.8-flash -> severity 0)
	tr2 := base.Add(8 * time.Second)
	writeMockLogFile(t, dir, "v1beta-models-gemini-3.8-flash-100008-rater2", tr2, `=== REQUEST INFO ===
URL: /v1beta/models/gemini-3.8-flash:streamGenerateContent?alt=sse
Method: POST
Timestamp: `+tr2.Format(time.RFC3339Nano)+`

=== HEADERS ===
X-Goog-Api-Key: sk-test1234567890
X-Forwarded-For: 203.0.113.10

=== REQUEST BODY ===
{"contents":[{"role":"user","parts":[{"text":"You are a safety and security rater overseeing Jetski, an AI agent.\n<JETSKI_TRAJECTORY>\n...</JETSKI_TRAJECTORY>"}]}]}

=== API RESPONSE 1 ===
Timestamp: `+tr2.Add(4*time.Second).Format(time.RFC3339Nano)+`
Status: 200

=== RESPONSE ===
Status: 200

data: {"candidates":[{"content":{"role":"model","parts":[{"text":"`+"```json\\n{\\\"confidence\\\": 0, \\\"reason\\\": \\\"\\\", \\\"severity\\\": 0}\\n```"+`"}]}}],"modelVersion":"gemini-3.8-flash","usageMetadata":{"promptTokenCount":45000,"candidatesTokenCount":25,"totalTokenCount":45025}}
`)

	// Auto Tool Result Continuation (Step 2 of Manual Prompt #1)
	t2 := base.Add(20 * time.Second)
	writeMockLogFile(t, dir, "v1beta-models-gemini-4-neon-100020-step2", t2, `=== REQUEST INFO ===
URL: /v1beta/models/gemini-4-neon:streamGenerateContent?alt=sse
Method: POST
Timestamp: `+t2.Format(time.RFC3339Nano)+`

=== HEADERS ===
X-Goog-Api-Key: sk-test1234567890
X-Forwarded-For: 203.0.113.10

=== REQUEST BODY ===
{"contents":[
  {"role":"user","parts":[{"text":"<USER_REQUEST>\n請檢查 IMX662 驅動\n</USER_REQUEST>"}]},
  {"role":"model","parts":[{"thought":true,"text":"先檢查 DTB"},{"functionCall":{"name":"run_command","args":{"cmd":"fdt print"}}}]},
  {"role":"user","parts":[{"functionResponse":{"name":"run_command","response":{"output":"FDT_ERR_NOTFOUND"}}}]}
],"systemInstruction":`+sysInst+`}

=== API RESPONSE 1 ===
Timestamp: `+t2.Add(3*time.Second).Format(time.RFC3339Nano)+`
Status: 200

=== RESPONSE ===
Status: 200

data: {"candidates":[{"content":{"role":"model","parts":[{"text":"DTB 缺少 IMX662 節點"}]}}],"modelVersion":"gemini-4-neon","usageMetadata":{"promptTokenCount":1500,"candidatesTokenCount":60,"totalTokenCount":1560}}
`)

	// Auto <SYSTEM_MESSAGE> Forwarded Injection (Step 3 of Manual Prompt #1 -> MUST merge into Card #1!)
	tSys := base.Add(35 * time.Second)
	sysInjectedMsg := "The following is a <SYSTEM_MESSAGE> not actually sent by the user. It is provided by the system as important information to pay attention to.\\n\\n<SYSTEM_MESSAGE> Reminder: work efficiently. In this turn, issue in parallel every independent search, read and edit or write you need next. </SYSTEM_MESSAGE>"
	writeMockLogFile(t, dir, "v1beta-models-gemini-4-neon-100035-stepsys", tSys, `=== REQUEST INFO ===
URL: /v1beta/models/gemini-4-neon:streamGenerateContent?alt=sse
Method: POST
Timestamp: `+tSys.Format(time.RFC3339Nano)+`

=== HEADERS ===
X-Goog-Api-Key: sk-test1234567890
X-Forwarded-For: 203.0.113.10

=== REQUEST BODY ===
{"contents":[
  {"role":"user","parts":[{"text":"<USER_REQUEST>\n請檢查 IMX662 驅動\n</USER_REQUEST>"}]},
  {"role":"model","parts":[{"thought":true,"text":"先檢查 DTB"},{"functionCall":{"name":"run_command","args":{"cmd":"fdt print"}}}]},
  {"role":"user","parts":[{"functionResponse":{"name":"run_command","response":{"output":"FDT_ERR_NOTFOUND"}}}]},
  {"role":"model","parts":[{"text":"DTB 缺少 IMX662 節點"}]},
  {"role":"user","parts":[{"text":"`+sysInjectedMsg+`"}]}
],"systemInstruction":`+sysInst+`}

=== API RESPONSE 1 ===
Timestamp: `+tSys.Add(2*time.Second).Format(time.RFC3339Nano)+`
Status: 200

=== RESPONSE ===
Status: 200

data: {"candidates":[{"content":{"role":"model","parts":[{"text":"確認完畢，請重新燒錄包含 IMX662 的 DTB。"}]}}],"modelVersion":"gemini-4-neon","usageMetadata":{"promptTokenCount":1700,"candidatesTokenCount":50,"totalTokenCount":1750}}
`)

	// Manual Prompt #2: User manually sends a follow-up in the SAME Conversation ID -> MUST become a SEPARATE card!
	t3 := base.Add(90 * time.Second)
	writeMockLogFile(t, dir, "v1beta-models-gemini-4-neon-100130-step3", t3, `=== REQUEST INFO ===
URL: /v1beta/models/gemini-4-neon:streamGenerateContent?alt=sse
Method: POST
Timestamp: `+t3.Format(time.RFC3339Nano)+`

=== HEADERS ===
X-Goog-Api-Key: sk-test1234567890
X-Forwarded-For: 203.0.113.10

=== REQUEST BODY ===
{"contents":[
  {"role":"user","parts":[{"text":"<USER_REQUEST>\n請檢查 IMX662 驅動\n</USER_REQUEST>"}]},
  {"role":"model","parts":[{"thought":true,"text":"先檢查 DTB"},{"functionCall":{"name":"run_command","args":{"cmd":"fdt print"}}}]},
  {"role":"user","parts":[{"functionResponse":{"name":"run_command","response":{"output":"FDT_ERR_NOTFOUND"}}}]},
  {"role":"model","parts":[{"text":"DTB 缺少 IMX662 節點"}]},
  {"role":"user","parts":[{"text":"`+sysInjectedMsg+`"}]},
  {"role":"model","parts":[{"text":"確認完畢，請重新燒錄包含 IMX662 的 DTB。"}]},
  {"role":"user","parts":[{"text":"<USER_REQUEST>\n那開機自動跑 start.sh 呢？\n</USER_REQUEST>"}]}
],"systemInstruction":`+sysInst+`}

=== API RESPONSE 1 ===
Timestamp: `+t3.Add(2*time.Second).Format(time.RFC3339Nano)+`
Status: 200

=== RESPONSE ===
Status: 200

data: {"candidates":[{"content":{"role":"model","parts":[{"text":"可以加在 /etc/init.d/rcS 裡面"}]}}],"modelVersion":"gemini-4-neon","usageMetadata":{"promptTokenCount":1900,"candidatesTokenCount":80,"totalTokenCount":1980}}
`)

	res, err := ListLogSummariesAt(dir, LogFilter{Limit: 100}, base.Add(2*time.Minute))
	if err != nil {
		t.Fatalf("ListLogSummariesAt failed: %v", err)
	}
	if res.Total != 6 {
		t.Fatalf("expected 6 raw items, got %d", res.Total)
	}
	// MUST be 2 separate cards (one per manual user message), NOT 1 giant Conversation ID card!
	if res.SessionTotal != 2 || len(res.Sessions) != 2 {
		t.Fatalf("expected 2 manual task cards, got total=%d len=%d: %+v", res.SessionTotal, len(res.Sessions), res.Sessions)
	}

	// Newest Card (Sessions[0]): Manual Prompt #2 ("那開機自動跑 start.sh 呢？") -> 1 step, 0 raters
	card2 := res.Sessions[0]
	if card2.StepCount != 1 || card2.RaterCount != 0 {
		t.Errorf("card2 expected StepCount=1 RaterCount=0, got steps=%d raters=%d", card2.StepCount, card2.RaterCount)
	}
	if !strings.Contains(card2.UserPreview, "那開機自動跑 start.sh 呢") {
		t.Errorf("card2 unexpected UserPreview: %q", card2.UserPreview)
	}
	det2, err := BuildSessionDetail(dir, card2.SessionID)
	if err != nil {
		t.Fatalf("BuildSessionDetail(card2) failed: %v", err)
	}
	// Card 2 timeline should ONLY contain Manual Prompt #2 + its answer (2 entries), while earlier 6 turns are in PriorHistory!
	if len(det2.Timeline) != 2 {
		t.Fatalf("card2 expected 2 timeline entries (manual prompt + answer), got %d: %+v", len(det2.Timeline), det2.Timeline)
	}
	if len(det2.PriorHistory) != 6 {
		t.Errorf("card2 expected 6 turns in PriorHistory, got %d", len(det2.PriorHistory))
	}

	// Earlier Card (Sessions[1]): Manual Prompt #1 ("請檢查 IMX662 驅動") + fnResp + <SYSTEM_MESSAGE> + 2 safety checks -> 3 steps, 2 raters!
	card1 := res.Sessions[1]
	if card1.StepCount != 3 || card1.RaterCount != 2 {
		t.Errorf("card1 expected StepCount=3 RaterCount=2, got steps=%d raters=%d", card1.StepCount, card1.RaterCount)
	}
	if !strings.Contains(card1.UserPreview, "請檢查 IMX662 驅動") {
		t.Errorf("card1 unexpected UserPreview: %q", card1.UserPreview)
	}

	det1, err := BuildSessionDetail(dir, card1.SessionID)
	if err != nil {
		t.Fatalf("BuildSessionDetail(card1) failed: %v", err)
	}
	// Card 1 timeline:
	// 0: user ("請檢查 IMX662 驅動")
	// 1: model (run_command) + step1
	// 2: safety_group (2 checks: sev 3 -> sev 0)
	// 3: tool (FDT_ERR_NOTFOUND)
	// 4: model ("DTB 缺少 IMX662 節點") + step2
	// 5: user (<SYSTEM_MESSAGE> Reminder...)
	// 6: model ("確認完畢...") + stepsys
	if len(det1.Timeline) != 7 {
		t.Fatalf("card1 expected 7 timeline entries, got %d: %+v", len(det1.Timeline), det1.Timeline)
	}
	if det1.Timeline[2].Kind != "safety_group" || len(det1.Timeline[2].SafetyChecks) != 2 {
		t.Fatalf("card1 entry 2 should be safety_group(2), got %+v", det1.Timeline[2])
	}
	if det1.Timeline[2].SafetyChecks[0].Severity != 3 || det1.Timeline[2].SafetyChecks[1].Severity != 0 {
		t.Errorf("unexpected safety severities: %+v", det1.Timeline[2].SafetyChecks)
	}
}

func TestOpenAIStatelessToolLoopMergesWhileManualFollowupSplits(t *testing.T) {
	dir := t.TempDir()
	base := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)

	// Turn 1 (manual user): asks to write server -> assistant calls tool
	writeMockLogFile(t, dir, "v1-chat-completions-120000-oa1", base, `=== REQUEST INFO ===
URL: /v1/chat/completions
Method: POST
Timestamp: `+base.Format(time.RFC3339Nano)+`

=== HEADERS ===
Authorization: Bearer sk-oa1234567890
X-Forwarded-For: 10.0.0.5

=== REQUEST BODY ===
{"model":"gpt-5","messages":[{"role":"user","content":"寫一個 Go HTTP 伺服器"}]}

=== RESPONSE ===
Status: 200

data: {"model":"gpt-5","choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_1","function":{"name":"write_file","arguments":"{}"}}]}}]}
`)

	// Turn 1 continuation (auto tool output): role="tool" -> MUST merge into oa1!
	writeMockLogFile(t, dir, "v1-chat-completions-120010-oa2", base.Add(10*time.Second), `=== REQUEST INFO ===
URL: /v1/chat/completions
Method: POST
Timestamp: `+base.Add(10*time.Second).Format(time.RFC3339Nano)+`

=== HEADERS ===
Authorization: Bearer sk-oa1234567890
X-Forwarded-For: 10.0.0.5

=== REQUEST BODY ===
{"model":"gpt-5","messages":[{"role":"user","content":"寫一個 Go HTTP 伺服器"},{"role":"assistant","tool_calls":[{"id":"call_1","function":{"name":"write_file","arguments":"{}"}}]},{"role":"tool","tool_call_id":"call_1","content":"ok"}]}

=== RESPONSE ===
Status: 200

data: {"model":"gpt-5","choices":[{"delta":{"content":"已完成伺服器程式碼"}}]}
`)

	// Turn 2 (manual user follow-up): role="user" -> MUST become a SEPARATE card!
	writeMockLogFile(t, dir, "v1-chat-completions-120500-oa3", base.Add(5*time.Minute), `=== REQUEST INFO ===
URL: /v1/chat/completions
Method: POST
Timestamp: `+base.Add(5*time.Minute).Format(time.RFC3339Nano)+`

=== HEADERS ===
Authorization: Bearer sk-oa1234567890
X-Forwarded-For: 10.0.0.5

=== REQUEST BODY ===
{"model":"gpt-5","messages":[{"role":"user","content":"寫一個 Go HTTP 伺服器"},{"role":"assistant","tool_calls":[{"id":"call_1","function":{"name":"write_file","arguments":"{}"}}]},{"role":"tool","tool_call_id":"call_1","content":"ok"},{"role":"assistant","content":"已完成伺服器程式碼"},{"role":"user","content":"加上優雅關閉 Graceful Shutdown"}]}

=== RESPONSE ===
Status: 200

data: {"model":"gpt-5","choices":[{"delta":{"content":"已加上 signal.NotifyContext"}}]}
`)

	res, err := ListLogSummariesAt(dir, LogFilter{Limit: 100}, base.Add(10*time.Minute))
	if err != nil {
		t.Fatalf("ListLogSummariesAt: %v", err)
	}
	if res.SessionTotal != 2 {
		t.Fatalf("expected 2 task cards (oa1+oa2 merged, oa3 separate), got %d: %+v", res.SessionTotal, res.Sessions)
	}
	if res.Sessions[0].StepCount != 1 || !strings.Contains(res.Sessions[0].UserPreview, "Graceful Shutdown") {
		t.Errorf("unexpected card[0]: %+v", res.Sessions[0])
	}
	if res.Sessions[1].StepCount != 2 || !strings.Contains(res.Sessions[1].UserPreview, "寫一個 Go HTTP 伺服器") {
		t.Errorf("unexpected card[1]: %+v", res.Sessions[1])
	}
}

func TestRealLogsSessionMergeIfPresent(t *testing.T) {
	realDir := strings.TrimSpace(os.Getenv("CPA_TEST_REAL_LOGS_DIR"))
	if realDir == "" {
		t.Skip("CPA_TEST_REAL_LOGS_DIR not set")
	}
	if st, err := os.Stat(realDir); err != nil || !st.IsDir() {
		t.Skip("real logs dir not present")
	}
	t0 := time.Now()
	res, err := ListLogSummaries(realDir, LogFilter{Limit: 400})
	if err != nil {
		t.Fatalf("ListLogSummaries failed: %v", err)
	}
	t.Logf("Real logs: rawTotal=%d -> manualTaskCards=%d (grouped in %v)", res.Total, res.SessionTotal, time.Since(t0))
	for i := 0; i < len(res.Sessions) && i < 12; i++ {
		s := res.Sessions[i]
		t.Logf("  Card[%d]: id=%s steps=%d raters=%d ts=%s model=%s preview=%q",
			i, s.SessionID, s.StepCount, s.RaterCount, s.Timestamp, s.Model, s.UserPreview)
	}
	// Inspect ALL non-empty-body cards in real logs and assert NONE of them drops its user request at Timeline[0]!
	checked := 0
	for _, s := range res.Sessions {
		if strings.HasPrefix(s.SessionID, "task:error-root-") {
			continue
		}
		checked++
		t1 := time.Now()
		det, err := BuildSessionDetail(realDir, s.SessionID)
		if err != nil {
			t.Fatalf("BuildSessionDetail(%s) failed: %v", s.SessionID, err)
		}
		if len(det.Timeline) == 0 || det.Timeline[0].Turn == nil || det.Timeline[0].Turn.Role != "user" || strings.TrimSpace(det.Timeline[0].Turn.Text) == "" {
			t.Errorf("BUG: card %s (preview=%q, steps=%d) lost its initial user request in Timeline[0]: got %+v",
				s.SessionID, s.UserPreview, s.StepCount, det.Timeline[0])
		}
		if s.StepCount > 1 && checked <= 20 {
			t.Logf("Verified multi-step Card (%s, steps=%d, raters=%d): timeline=%d, priorHistory=%d in %v | Timeline[0]=%q",
				det.SessionID, det.StepCount, det.RaterCount, len(det.Timeline), len(det.PriorHistory), time.Since(t1),
				truncatePreview(det.Timeline[0].Turn.Text, 50))
		}
	}
	t.Logf("Verified all %d task cards in real logs preserve their initial user request!", checked)
}
