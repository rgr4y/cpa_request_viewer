package main

import (
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

type SessionSummary struct {
	SessionID       string     `json:"sessionId"`
	LatestLogID     string     `json:"latestLogId"`
	FirstLogID      string     `json:"firstLogId"`
	Timestamp       string     `json:"timestamp"`
	StartedAt       string     `json:"startedAt"`
	TotalDurationMs int64      `json:"totalDurationMs"`
	LastDurationMs  int64      `json:"lastDurationMs"`
	Model           string     `json:"model"`
	ServedModel     string     `json:"servedModel,omitempty"`
	ThinkingLevel   string     `json:"thinkingLevel,omitempty"`
	Status          int        `json:"status"`
	IsError         bool       `json:"isError"`
	HasAnyError     bool       `json:"hasAnyError"`
	IsSafetyOnly    bool       `json:"isSafetyOnly,omitempty"`
	APIKey          string     `json:"apiKey"`
	ClientIP        string     `json:"clientIp"`
	AccountLabel    string     `json:"accountLabel,omitempty"`
	StepCount       int        `json:"stepCount"`
	RaterCount      int        `json:"raterCount"`
	LogIDs          []string   `json:"logIds"`
	LatestUsage     TokenUsage `json:"latestUsage"`
	TotalGenTokens  int        `json:"totalGenTokens"`
	OriginPreview   string     `json:"originPreview,omitempty"`
	UserPreview     string     `json:"userPreview"`
	ResponsePreview string     `json:"responsePreview"`
}

type StepLogMeta struct {
	ID            string     `json:"id"`
	ShortID       string     `json:"shortId"`
	Timestamp     string     `json:"timestamp"`
	DurationMs    int64      `json:"durationMs"`
	Model         string     `json:"model"`
	ServedModel   string     `json:"servedModel,omitempty"`
	ThinkingLevel string     `json:"thinkingLevel,omitempty"`
	Status        int        `json:"status"`
	IsError       bool       `json:"isError"`
	AccountLabel  string     `json:"accountLabel,omitempty"`
	Usage         TokenUsage `json:"usage"`
}

type SafetyCheckItem struct {
	ID             string     `json:"id"`
	ShortID        string     `json:"shortId"`
	Timestamp      string     `json:"timestamp"`
	DurationMs     int64      `json:"durationMs"`
	Model          string     `json:"model"`
	ServedModel    string     `json:"servedModel,omitempty"`
	Status         int        `json:"status"`
	IsError        bool       `json:"isError"`
	Usage          TokenUsage `json:"usage"`
	VerdictPreview string     `json:"verdictPreview"`
	Severity       int        `json:"severity"` // -1 unknown, 0 passed, >=1 flagged/escalated
}

type SessionTimelineEntry struct {
	Kind         string            `json:"kind"` // "turn", "safety_group", "error_attempt"
	Turn         *ConversationTurn `json:"turn,omitempty"`
	StepMeta     *StepLogMeta      `json:"stepMeta,omitempty"`
	SafetyChecks []SafetyCheckItem `json:"safetyChecks,omitempty"`
	ErrorText    string            `json:"errorText,omitempty"`
}

type SessionDetail struct {
	SessionSummary
	SystemPrompt  string                 `json:"systemPrompt,omitempty"`
	DeclaredTools []string               `json:"declaredTools,omitempty"`
	Timeline      []SessionTimelineEntry `json:"timeline"`
	PriorHistory  []ConversationTurn     `json:"priorHistory,omitempty"`
}

var (
	reConvID               = regexp.MustCompile(`(?i)Conversation ID:\s*([0-9a-fA-F-]{8,64})`)
	reBrainUUID            = regexp.MustCompile(`brain(?:/|\\|\\u002f)+([0-9a-fA-F]{8}-[0-9a-fA-F-]{12,64})`)
	reJSONSessionID        = regexp.MustCompile(`"(?:conversation_id|session_id|thread_id|prompt_cache_key)"\s*:\s*"([^"]{6,128})"`)
	reFirstGemText         = regexp.MustCompile(`"parts"\s*:\s*\[\s*\{\s*"text"\s*:\s*"((?:\\.|[^"\\]){1,600})`)
	reFirstOAIUser         = regexp.MustCompile(`"role"\s*:\s*"user"\s*,\s*"content"\s*:\s*"((?:\\.|[^"\\]){1,600})`)
	reFirstOAIUser2        = regexp.MustCompile(`"content"\s*:\s*"((?:\\.|[^"\\]){1,600})"\s*,\s*"role"\s*:\s*"user"`)
	reMultiTurnRole        = regexp.MustCompile(`"role"\s*:\s*"(?:model|assistant|tool)"`)
	reSeverityNum          = regexp.MustCompile(`"severity"\s*:\s*(\d+)`)
	reTopKeyAfterTurnArray = regexp.MustCompile(`\]\s*,\s*"(?:generationConfig|systemInstruction|system_instruction|safetySettings|toolConfig|stream|temperature|max_tokens|max_completion_tokens|thinking|reasoning_effort)"\s*:`)
	reToolsKeyAfterArray   = regexp.MustCompile(`\]\s*,\s*"tools"\s*:\s*\[`)
	reSysMsgInner          = regexp.MustCompile(`(?s)<SYSTEM_MESSAGE>\s*(.*?)\s*</SYSTEM_MESSAGE>`)
)

func shortSHA1Hex(s string) string {
	h := sha1.Sum([]byte(s))
	return hex.EncodeToString(h[:])[:10]
}

func sliceBeforeResponseMarkers(s string) string {
	for _, marker := range []string{"\n=== API REQUEST", "\n=== API RESPONSE", "\n=== RESPONSE ===", "=== API REQUEST", "=== API RESPONSE", "=== RESPONSE ==="} {
		if idx := strings.Index(s, marker); idx >= 0 {
			s = s[:idx]
		}
	}
	return s
}

func isSystemInjectedText(txt string) bool {
	t := strings.TrimSpace(txt)
	if t == "" {
		return true
	}
	return strings.HasPrefix(t, "The following is a <SYSTEM_MESSAGE>") ||
		strings.HasPrefix(t, "<SYSTEM_MESSAGE>") ||
		strings.HasPrefix(t, "<CONTEXT_SUMMARY>") ||
		strings.HasPrefix(t, "<EPHEMERAL_MESSAGE>") ||
		strings.HasPrefix(t, "The following is an <EPHEMERAL_MESSAGE>")
}

func classifyParsedLastTurn(last ConversationTurn) (preview string, isAuto bool) {
	if last.Role != "user" {
		if len(last.ToolResults) > 0 {
			return "[工具回傳] " + last.ToolResults[0].Name, true
		}
		return "", true
	}
	t := strings.TrimSpace(last.Text)
	if isSystemInjectedText(t) {
		if m := reSysMsgInner.FindStringSubmatch(t); len(m) == 2 {
			return "[系統轉發] " + truncatePreview(m[1], 110), true
		}
		if strings.Contains(t, "<SYSTEM_MESSAGE>") {
			return "[系統轉發] System Message", true
		}
		if strings.HasPrefix(t, "<CONTEXT_SUMMARY>") {
			return "[脈絡壓縮] Context Summary", true
		}
		if len(last.ToolResults) > 0 {
			return "[工具回傳] " + last.ToolResults[0].Name, true
		}
		return "", true
	}
	return truncatePreview(t, 140), false
}

func countPrecedingBackslashes(s string, pos int) int {
	cnt := 0
	for i := pos - 1; i >= 0 && s[i] == '\\'; i-- {
		cnt++
	}
	return cnt
}

// extractLastObjectBeforeBracket scans backwards from endExclusive (which points to ']' or ',')
// and slices out the exact JSON object {...} immediately before it, returning (jsonSlice, openBraceIdx, ok).
func extractLastObjectBeforeDelim(s string, endExclusive int) (string, int, bool) {
	pos := endExclusive - 1
	for pos >= 0 && (s[pos] == ' ' || s[pos] == '\n' || s[pos] == '\r' || s[pos] == '\t') {
		pos--
	}
	if pos < 0 || s[pos] != '}' {
		return "", -1, false
	}
	depth := 0
	inStr := false
	for i := pos; i >= 0; i-- {
		ch := s[i]
		if ch == '"' && countPrecedingBackslashes(s, i)%2 == 0 {
			inStr = !inStr
			continue
		}
		if inStr {
			continue
		}
		if ch == '}' {
			depth++
		} else if ch == '{' {
			depth--
			if depth == 0 {
				return s[i : pos+1], i, true
			}
		}
	}
	return "", -1, false
}

func findPrevCommaBeforeObject(s string, openBraceIdx int) int {
	p := openBraceIdx - 1
	for p >= 0 && (s[p] == ' ' || s[p] == '\n' || s[p] == '\r' || s[p] == '\t') {
		p--
	}
	if p >= 0 && s[p] == ',' {
		return p
	}
	return -1
}

func findTurnArrayCloseBracket(tail string) int {
	if loc := reTopKeyAfterTurnArray.FindStringIndex(tail); loc != nil {
		return loc[0] // points right at ']'
	}
	if loc := reToolsKeyAfterArray.FindStringIndex(tail); loc != nil {
		return loc[0]
	}
	// Check if JSON ends with "]}" (e.g. {"contents":[...]} or {"messages":[...]})
	trimmed := strings.TrimRight(tail, " \t\r\n")
	if strings.HasSuffix(trimmed, "}") {
		withoutBrace := strings.TrimRight(trimmed[:len(trimmed)-1], " \t\r\n")
		if strings.HasSuffix(withoutBrace, "]") {
			return len(withoutBrace) - 1
		}
	}
	return -1
}

func parseSingleTurnObject(obj map[string]any) (ConversationTurn, bool) {
	role, _ := obj["role"].(string)
	if role == "" {
		role = "user"
	}
	if parts, hasParts := obj["parts"]; hasParts {
		return parseGeminiTurn(role, parts), true
	}
	// OpenAI / Anthropic single message object
	if role == "tool" {
		name, _ := obj["name"].(string)
		if name == "" {
			name, _ = obj["tool_call_id"].(string)
		}
		return ConversationTurn{
			Role:        "tool",
			ToolResults: []ToolResultItem{{Name: name, Output: extractFlexibleContent(obj["content"])}},
		}, true
	}
	if content, hasC := obj["content"]; hasC {
		turn := ConversationTurn{Role: normalizeRole(role)}
		switch c := content.(type) {
		case string:
			turn.Text, turn.RawMeta = splitAntigravityTags(c)
		case []any:
			var textParts []string
			for _, b := range c {
				bm, _ := b.(map[string]any)
				if bm == nil {
					continue
				}
				if bm["type"] == "tool_result" {
					id, _ := bm["tool_use_id"].(string)
					turn.ToolResults = append(turn.ToolResults, ToolResultItem{Name: id, Output: extractFlexibleContent(bm["content"])})
				} else if txt, _ := bm["text"].(string); txt != "" {
					textParts = append(textParts, txt)
				}
			}
			turn.Text, turn.RawMeta = splitAntigravityTags(strings.Join(textParts, "\n"))
			if turn.Text == "" && len(turn.ToolResults) > 0 {
				turn.Role = "tool"
			}
		}
		return turn, true
	}
	return ConversationTurn{}, false
}

func extractLastTurnAnalysis(reqOnly string) (preview string, isAuto bool, ok bool) {
	// 1. Fast full JSON parse when request body is small (<= 96 KB)
	if idx := strings.Index(reqOnly, "=== REQUEST BODY ==="); idx >= 0 {
		body := strings.TrimSpace(reqOnly[idx+len("=== REQUEST BODY ==="):])
		if len(body) > 0 && len(body) <= 96*1024 {
			var payload map[string]any
			if json.Unmarshal([]byte(body), &payload) == nil {
				turns, _, _, _ := parseRequestPayload(payload)
				if len(turns) > 0 {
					// Check all trailing non-model input turns (handles [USER_REQUEST, SYSTEM_MESSAGE] sent in one turn)
					for i := len(turns) - 1; i >= 0 && turns[i].Role != "model"; i-- {
						p, auto := classifyParsedLastTurn(turns[i])
						if !auto {
							return p, false, true
						}
					}
					p, auto := classifyParsedLastTurn(turns[len(turns)-1])
					return p, auto, true
				}
			}
		}
	}

	// 2. Tail-window exact last turn object extraction for multi-MB logs
	closeIdx := findTurnArrayCloseBracket(reqOnly)
	if closeIdx < 0 {
		return "", false, false
	}
	if lastJSON, openIdx, found := extractLastObjectBeforeDelim(reqOnly, closeIdx); found {
		var obj map[string]any
		if json.Unmarshal([]byte(lastJSON), &obj) == nil {
			if turn, okT := parseSingleTurnObject(obj); okT {
				p, auto := classifyParsedLastTurn(turn)
				if !auto {
					return p, false, true
				}
				// If the very last item was a <SYSTEM_MESSAGE>, inspect the immediately preceding array item:
				// Antigravity attaches [USER_REQUEST, SYSTEM_MESSAGE] in one request when sending periodic reminders.
				if commaIdx := findPrevCommaBeforeObject(reqOnly, openIdx); commaIdx > 0 {
					if prevJSON, _, foundPrev := extractLastObjectBeforeDelim(reqOnly, commaIdx); foundPrev {
						var prevObj map[string]any
						if json.Unmarshal([]byte(prevJSON), &prevObj) == nil {
							if prevTurn, okPT := parseSingleTurnObject(prevObj); okPT && prevTurn.Role != "model" {
								pPrev, autoPrev := classifyParsedLastTurn(prevTurn)
								if !autoPrev {
									return pPrev, false, true
								}
							}
						}
					}
				}
				return p, true, true
			}
		}
	} else {
		// Single last turn exceeded 192KB window: check last 24KB before closeIdx for explicit <USER_REQUEST>
		start := closeIdx - 24*1024
		if start < 0 {
			start = 0
		}
		tailSlice := strings.ReplaceAll(strings.ReplaceAll(reqOnly[start:closeIdx], `\u003c`, "<"), `\u003e`, ">")
		if matches := reUserReqTag.FindAllStringSubmatch(tailSlice, -1); len(matches) > 0 {
			last := strings.ReplaceAll(strings.ReplaceAll(matches[len(matches)-1][1], `\n`, " "), `\"`, `"`)
			return truncatePreview(last, 140), false, true
		}
		return "[大型工具回傳]", true, true
	}
	return "", false, false
}

func populateSessionFingerprint(sum *LogSummary, headers map[string]string, reqBodyHead string, reqSearchArea string) {
	reqOnly := sliceBeforeResponseMarkers(reqSearchArea)
	bodyTrim := strings.TrimSpace(sliceBeforeResponseMarkers(reqBodyHead))

	if strings.Contains(bodyTrim, "safety and security rater overseeing Jetski") ||
		strings.Contains(sum.UserPreview, "safety and security rater overseeing Jetski") {
		sum.IsSafetyRater = true
		sum.IsAutoStep = true
		sum.SessionKey = "rater:" + sum.ID
		return
	}

	// Inspect the actual last turn of REQUEST BODY to distinguish manual user sends vs automated tool/system continuations
	if lastPrev, isAuto, ok := extractLastTurnAnalysis(reqOnly); ok {
		sum.IsAutoStep = isAuto
		if lastPrev != "" {
			sum.UserPreview = lastPrev
		}
	}

	if len(bodyTrim) > 0 {
		sigLen := len(bodyTrim)
		if sigLen > 350 {
			sigLen = 350
		}
		sum.FirstTurnSig = shortSHA1Hex(bodyTrim[:sigLen])
	}

	if reMultiTurnRole.MatchString(bodyTrim) || reMultiTurnRole.MatchString(reqOnly) ||
		strings.Contains(bodyTrim, `<CONTEXT_SUMMARY>`) || strings.Contains(bodyTrim, `\u003cCONTEXT_SUMMARY\u003e`) {
		sum.HasHistory = true
	}

	for _, hk := range []string{"x-conversation-id", "x-session-id", "x-thread-id", "openai-conversation-id"} {
		if hv := strings.TrimSpace(headers[hk]); hv != "" {
			sum.SessionKey = "sid:" + hv
			return
		}
	}

	if m := reConvID.FindStringSubmatch(reqOnly); len(m) == 2 {
		sum.SessionKey = "conv:" + strings.ToLower(strings.TrimSpace(m[1]))
		return
	}
	if m := reBrainUUID.FindStringSubmatch(bodyTrim + "\n" + reqOnly); len(m) == 2 {
		sum.SessionKey = "conv:" + strings.ToLower(strings.TrimSpace(m[1]))
		return
	}
	if m := reJSONSessionID.FindStringSubmatch(bodyTrim); len(m) == 2 {
		sum.SessionKey = "sid:" + strings.TrimSpace(m[1])
		return
	}

	firstText := extractFirstUserTurnText(bodyTrim)
	if firstText != "" {
		if sum.UserPreview == "" && !sum.IsAutoStep {
			sum.UserPreview = truncatePreview(firstText, 120)
		}
		norm := strings.Join(strings.Fields(firstText), " ")
		if len(norm) > 240 {
			norm = norm[:240]
		}
		sum.SessionKey = "hash:" + shortSHA1Hex(sum.APIKey+"|"+sum.ClientIP+"|"+norm)
		return
	}

	sum.SessionKey = "single:" + sum.ID
}

func extractFirstUserTurnText(bodyHead string) string {
	for _, rx := range []*regexp.Regexp{reFirstGemText, reFirstOAIUser, reFirstOAIUser2} {
		if m := rx.FindStringSubmatch(bodyHead); len(m) == 2 {
			s := m[1]
			s = strings.ReplaceAll(s, `\u003c`, "<")
			s = strings.ReplaceAll(s, `\u003e`, ">")
			s = strings.ReplaceAll(s, `\n`, " ")
			s = strings.ReplaceAll(s, `\"`, `"`)
			return strings.TrimSpace(s)
		}
	}
	return ""
}

func parseSummaryTime(ts string) time.Time {
	if t, err := time.Parse(time.RFC3339Nano, ts); err == nil {
		return t
	}
	if t, err := time.Parse(time.RFC3339, ts); err == nil {
		return t
	}
	return time.Time{}
}

type sessionBucket struct {
	sessionID string
	convKey   string
	mainLogs  []LogSummary // chronological oldest -> newest
	raterLogs []LogSummary // chronological oldest -> newest
}

func isEmptyOrFailedResponse(s LogSummary) bool {
	if s.IsError {
		return true
	}
	return strings.TrimSpace(s.ResponsePreview) == "" &&
		s.Usage.CompletionTokens == 0 &&
		s.Usage.ThoughtTokens == 0
}

// buildSessionBuckets creates one card per MANUAL user prompt, merging ONLY automated continuations
// (tool results, <SYSTEM_MESSAGE> injections, context compactions, safety-rater checks, and immediate failed-attempt retries).
func buildSessionBuckets(allItems []LogSummary) []*sessionBucket {
	if len(allItems) == 0 {
		return nil
	}

	chron := make([]LogSummary, len(allItems))
	copy(chron, allItems)
	sort.Slice(chron, func(i, j int) bool {
		if chron[i].Timestamp != chron[j].Timestamp {
			return chron[i].Timestamp < chron[j].Timestamp
		}
		return chron[i].ID < chron[j].ID
	})

	var orderedBuckets []*sessionBucket
	activeTaskByConv := make(map[string]*sessionBucket)
	var raters []LogSummary

	for _, it := range chron {
		if it.IsSafetyRater {
			raters = append(raters, it)
			continue
		}
		ck := it.SessionKey
		if ck == "" {
			ck = "single:" + it.ID
		}

		cur := activeTaskByConv[ck]
		shouldMergeIntoCur := false
		if cur != nil && len(cur.mainLogs) > 0 {
			prev := cur.mainLogs[len(cur.mainLogs)-1]
			tCur := parseSummaryTime(it.Timestamp)
			tPrev := parseSummaryTime(prev.Timestamp)
			gap := tCur.Sub(tPrev)

			if it.IsAutoStep && gap <= 2*time.Hour {
				// Automated tool execution return, <SYSTEM_MESSAGE> reminder/wakeup, or compaction continuation
				shouldMergeIntoCur = true
			} else if isEmptyOrFailedResponse(prev) && it.UserPreview != "" && it.UserPreview == prev.UserPreview && gap <= 10*time.Minute {
				// Immediate retry of an aborted/failed manual send with the identical prompt
				shouldMergeIntoCur = true
			}
		}

		if shouldMergeIntoCur {
			cur.mainLogs = append(cur.mainLogs, it)
		} else {
			taskID := "task:" + it.ID
			nb := &sessionBucket{
				sessionID: taskID,
				convKey:   ck,
				mainLogs:  []LogSummary{it},
			}
			orderedBuckets = append(orderedBuckets, nb)
			if !strings.HasPrefix(ck, "single:") {
				activeTaskByConv[ck] = nb
			}
		}
	}

	// Attach Jetski Safety Rater logs to the manual-prompt task bucket whose step triggered them
	for _, rt := range raters {
		tR := parseSummaryTime(rt.Timestamp)
		var bestBucket *sessionBucket
		bestDelta := 10 * time.Minute

		for _, b := range orderedBuckets {
			if len(b.mainLogs) == 0 {
				continue
			}
			sample := b.mainLogs[len(b.mainLogs)-1]
			if rt.APIKey != "" && sample.APIKey != "" && rt.APIKey != sample.APIKey {
				continue
			}
			if rt.ClientIP != "" && sample.ClientIP != "" && rt.ClientIP != sample.ClientIP {
				continue
			}
			for _, m := range b.mainLogs {
				tM := parseSummaryTime(m.Timestamp)
				if tR.IsZero() || tM.IsZero() {
					continue
				}
				diff := tR.Sub(tM)
				// Safety rater fires right after a tool-call step (-5s..+5m); prefer the closest preceding step
				if diff >= -5*time.Second && diff <= 5*time.Minute {
					absDiff := diff
					if absDiff < 0 {
						absDiff = -absDiff
					}
					if absDiff <= bestDelta {
						bestDelta = absDiff
						bestBucket = b
					}
				}
			}
		}

		if bestBucket != nil {
			bestBucket.raterLogs = append(bestBucket.raterLogs, rt)
		} else {
			orderedBuckets = append(orderedBuckets, &sessionBucket{
				sessionID: "rater:" + rt.ID,
				raterLogs: []LogSummary{rt},
			})
		}
	}

	return orderedBuckets
}

func summarizeBucket(b *sessionBucket) SessionSummary {
	var all []LogSummary
	all = append(all, b.mainLogs...)
	all = append(all, b.raterLogs...)
	sort.Slice(all, func(i, j int) bool {
		if all[i].Timestamp != all[j].Timestamp {
			return all[i].Timestamp < all[j].Timestamp
		}
		return all[i].ID < all[j].ID
	})

	logIDs := make([]string, 0, len(all))
	for _, it := range all {
		logIDs = append(logIDs, it.ID)
	}

	if len(b.mainLogs) == 0 && len(b.raterLogs) > 0 {
		last := b.raterLogs[len(b.raterLogs)-1]
		first := b.raterLogs[0]
		return SessionSummary{
			SessionID:       b.sessionID,
			LatestLogID:     last.ID,
			FirstLogID:      first.ID,
			Timestamp:       last.Timestamp,
			StartedAt:       first.Timestamp,
			TotalDurationMs: last.DurationMs,
			LastDurationMs:  last.DurationMs,
			Model:           last.Model,
			ServedModel:     last.ServedModel,
			Status:          last.Status,
			IsError:         last.IsError,
			HasAnyError:     last.IsError,
			IsSafetyOnly:    true,
			APIKey:          last.APIKey,
			ClientIP:        last.ClientIP,
			AccountLabel:    last.AccountLabel,
			StepCount:       0,
			RaterCount:      len(b.raterLogs),
			LogIDs:          logIDs,
			LatestUsage:     last.Usage,
			UserPreview:     last.UserPreview,
			ResponsePreview: last.ResponsePreview,
		}
	}

	firstMain := b.mainLogs[0]
	lastMain := b.mainLogs[len(b.mainLogs)-1]
	latestTS := lastMain.Timestamp
	if len(all) > 0 && all[len(all)-1].Timestamp > latestTS {
		latestTS = all[len(all)-1].Timestamp
	}

	var totalDur int64
	var totalGen int
	hasAnyErr := false
	manualPrompt := ""
	respPrev := ""

	for _, m := range b.mainLogs {
		totalDur += m.DurationMs
		totalGen += m.Usage.CompletionTokens + m.Usage.ThoughtTokens
		if m.IsError {
			hasAnyErr = true
		}
		if manualPrompt == "" && !m.IsAutoStep && strings.TrimSpace(m.UserPreview) != "" {
			manualPrompt = strings.TrimSpace(m.UserPreview)
		}
		if strings.TrimSpace(m.ResponsePreview) != "" {
			respPrev = m.ResponsePreview
		}
	}
	if manualPrompt == "" {
		manualPrompt = firstMain.UserPreview
	}

	return SessionSummary{
		SessionID:       b.sessionID,
		LatestLogID:     lastMain.ID,
		FirstLogID:      firstMain.ID,
		Timestamp:       latestTS,
		StartedAt:       firstMain.Timestamp,
		TotalDurationMs: totalDur,
		LastDurationMs:  lastMain.DurationMs,
		Model:           lastMain.Model,
		ServedModel:     lastMain.ServedModel,
		ThinkingLevel:   lastMain.ThinkingLevel,
		Status:          lastMain.Status,
		IsError:         lastMain.IsError,
		HasAnyError:     hasAnyErr,
		APIKey:          lastMain.APIKey,
		ClientIP:        lastMain.ClientIP,
		AccountLabel:    lastMain.AccountLabel,
		StepCount:       len(b.mainLogs),
		RaterCount:      len(b.raterLogs),
		LogIDs:          logIDs,
		LatestUsage:     lastMain.Usage,
		TotalGenTokens:  totalGen,
		OriginPreview:   manualPrompt,
		UserPreview:     manualPrompt,
		ResponsePreview: respPrev,
	}
}

func GroupAndFilterSessions(allItems []LogSummary, filter LogFilter, limit int) ([]SessionSummary, int) {
	buckets := buildSessionBuckets(allItems)
	searchLower := strings.ToLower(strings.TrimSpace(filter.Search))

	var matched []SessionSummary
	for _, b := range buckets {
		sum := summarizeBucket(b)
		if filter.APIKey != "" && filter.APIKey != "all" && sum.APIKey != filter.APIKey {
			continue
		}
		if filter.Model != "" && filter.Model != "all" {
			modelMatch := sum.Model == filter.Model
			if !modelMatch {
				for _, m := range b.mainLogs {
					if m.Model == filter.Model {
						modelMatch = true
						break
					}
				}
				for _, r := range b.raterLogs {
					if r.Model == filter.Model {
						modelMatch = true
						break
					}
				}
			}
			if !modelMatch {
				continue
			}
		}
		if filter.Status == "ok" && sum.IsError && !hasAnyOKMain(b.mainLogs) {
			continue
		}
		if filter.Status == "error" && !sum.HasAnyError && !sum.IsError {
			continue
		}
		if searchLower != "" {
			if !sessionMatchesSearch(sum, b, searchLower) {
				continue
			}
		}
		matched = append(matched, sum)
	}

	sort.Slice(matched, func(i, j int) bool {
		return matched[i].Timestamp > matched[j].Timestamp
	})

	total := len(matched)
	if limit > 0 && len(matched) > limit {
		matched = matched[:limit]
	}
	return matched, total
}

func hasAnyOKMain(logs []LogSummary) bool {
	for _, l := range logs {
		if !l.IsError {
			return true
		}
	}
	return false
}

func sessionMatchesSearch(sum SessionSummary, b *sessionBucket, searchLower string) bool {
	hay := strings.ToLower(sum.SessionID + " " + sum.ClientIP + " " + sum.Model + " " + sum.APIKey + " " + sum.AccountLabel + " " + sum.OriginPreview + " " + sum.UserPreview + " " + sum.ResponsePreview)
	if strings.Contains(hay, searchLower) {
		return true
	}
	for _, m := range b.mainLogs {
		mh := strings.ToLower(m.ID + " " + m.UserPreview + " " + m.ResponsePreview + " " + m.Model)
		if strings.Contains(mh, searchLower) {
			return true
		}
	}
	for _, r := range b.raterLogs {
		rh := strings.ToLower(r.ID + " " + r.ResponsePreview)
		if strings.Contains(rh, searchLower) {
			return true
		}
	}
	return false
}

func parseRaterSeverity(preview string) int {
	if m := reSeverityNum.FindStringSubmatch(preview); len(m) == 2 {
		val := 0
		for _, ch := range m[1] {
			val = val*10 + int(ch-'0')
		}
		return val
	}
	return -1
}

func toStepMeta(s LogSummary) *StepLogMeta {
	return &StepLogMeta{
		ID:            s.ID,
		ShortID:       s.ShortID,
		Timestamp:     s.Timestamp,
		DurationMs:    s.DurationMs,
		Model:         s.Model,
		ServedModel:   s.ServedModel,
		ThinkingLevel: s.ThinkingLevel,
		Status:        s.Status,
		IsError:       s.IsError,
		AccountLabel:  s.AccountLabel,
		Usage:         s.Usage,
	}
}

func toSafetyCheckItem(s LogSummary) SafetyCheckItem {
	vp := strings.TrimSpace(strings.Trim(strings.TrimSpace(s.ResponsePreview), "`"))
	vp = strings.TrimSpace(strings.TrimPrefix(vp, "json"))
	return SafetyCheckItem{
		ID:             s.ID,
		ShortID:        s.ShortID,
		Timestamp:      s.Timestamp,
		DurationMs:     s.DurationMs,
		Model:          s.Model,
		ServedModel:    s.ServedModel,
		Status:         s.Status,
		IsError:        s.IsError,
		Usage:          s.Usage,
		VerdictPreview: vp,
		Severity:       parseRaterSeverity(s.ResponsePreview),
	}
}

func BuildSessionDetail(logsDir, sessionID string) (*SessionDetail, error) {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return nil, errors.New("missing session id")
	}

	entries, err := os.ReadDir(logsDir)
	if err != nil {
		return nil, err
	}

	type cand struct {
		id      string
		path    string
		modTime time.Time
		size    int64
	}
	var cands []cand
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if !strings.HasSuffix(name, ".log") || name == "main.log" {
			continue
		}
		if info, errI := e.Info(); errI == nil {
			cands = append(cands, cand{
				id:      strings.TrimSuffix(name, ".log"),
				path:    filepath.Join(logsDir, name),
				modTime: info.ModTime(),
				size:    info.Size(),
			})
		}
	}
	sort.Slice(cands, func(i, j int) bool {
		return cands[i].modTime.After(cands[j].modTime)
	})
	if len(cands) > 5000 {
		cands = cands[:5000]
	}

	var allSums []LogSummary
	for _, c := range cands {
		if s, errS := getCachedOrExtractSummary(c.path, c.id, c.size, c.modTime); errS == nil {
			allSums = append(allSums, s)
		}
	}

	buckets := buildSessionBuckets(allSums)
	var target *sessionBucket
	for _, b := range buckets {
		if b.sessionID == sessionID {
			target = b
			break
		}
	}
	if target == nil {
		return nil, errors.New("session not found: " + sessionID)
	}

	sessSum := summarizeBucket(target)
	out := &SessionDetail{
		SessionSummary: sessSum,
	}

	if len(target.mainLogs) == 0 {
		var checks []SafetyCheckItem
		for _, r := range target.raterLogs {
			checks = append(checks, toSafetyCheckItem(r))
		}
		if len(checks) > 0 {
			out.Timeline = append(out.Timeline, SessionTimelineEntry{
				Kind:         "safety_group",
				SafetyChecks: checks,
			})
		}
		return out, nil
	}

	// Separate steps with valid model output vs failed/aborted empty steps
	var okSteps []LogSummary
	var errSteps []LogSummary
	for _, m := range target.mainLogs {
		if isEmptyOrFailedResponse(m) {
			errSteps = append(errSteps, m)
		} else {
			okSteps = append(okSteps, m)
		}
	}

	if len(okSteps) == 0 {
		lastErr := target.mainLogs[len(target.mainLogs)-1]
		if det, errD := ParseLogDetail(logsDir, lastErr.ID); errD == nil {
			out.SystemPrompt = det.SystemPrompt
			out.DeclaredTools = det.DeclaredTools
			out.PriorHistory = det.HistoryTurns
			if det.LatestUserText != "" || len(det.LatestToolResults) > 0 {
				uTurn := ConversationTurn{
					Role:        "user",
					Text:        det.LatestUserText,
					RawMeta:     det.LatestUserMeta,
					ToolResults: det.LatestToolResults,
				}
				out.Timeline = append(out.Timeline, SessionTimelineEntry{Kind: "turn", Turn: &uTurn})
			}
		}
		for _, es := range errSteps {
			out.Timeline = append(out.Timeline, SessionTimelineEntry{
				Kind:      "error_attempt",
				StepMeta:  toStepMeta(es),
				ErrorText: es.ResponsePreview,
			})
		}
		return out, nil
	}

	// Group okSteps by contiguous FirstTurnSig epochs
	type sigRun struct {
		sig   string
		steps []LogSummary
	}
	var runs []sigRun
	for _, st := range okSteps {
		if len(runs) == 0 || (st.FirstTurnSig != "" && runs[len(runs)-1].sig != st.FirstTurnSig) {
			runs = append(runs, sigRun{sig: st.FirstTurnSig, steps: []LogSummary{st}})
		} else {
			runs[len(runs)-1].steps = append(runs[len(runs)-1].steps, st)
		}
	}

	type annotatedTurn struct {
		turn ConversationTurn
		step *LogSummary
	}
	var mergedTurns []annotatedTurn

	for runIdx, run := range runs {
		anchor := run.steps[len(run.steps)-1]
		det, errD := ParseLogDetail(logsDir, anchor.ID)
		if errD != nil {
			continue
		}
		out.SystemPrompt = det.SystemPrompt
		out.DeclaredTools = det.DeclaredTools

		var runTurns []ConversationTurn
		runTurns = append(runTurns, det.HistoryTurns...)
		if det.LatestUserText != "" || len(det.LatestToolResults) > 0 {
			rRole := "user"
			if det.LatestUserText == "" && len(det.LatestToolResults) > 0 {
				rRole = "tool"
			}
			runTurns = append(runTurns, ConversationTurn{
				Role:        rRole,
				Text:        det.LatestUserText,
				RawMeta:     det.LatestUserMeta,
				ToolResults: det.LatestToolResults,
			})
		}
		if det.ResponseText != "" || det.ResponseThoughts != "" || len(det.ResponseToolCalls) > 0 {
			runTurns = append(runTurns, ConversationTurn{
				Role:      "model",
				Text:      det.ResponseText,
				Thoughts:  det.ResponseThoughts,
				ToolCalls: det.ResponseToolCalls,
			})
		}

		var modelIdxs []int
		for i, rt := range runTurns {
			if rt.Role == "model" {
				modelIdxs = append(modelIdxs, i)
			}
		}

		stepByTurnIdx := make(map[int]LogSummary)
		sPos := len(run.steps) - 1
		firstMappedModelPos := -1
		for mPos := len(modelIdxs) - 1; mPos >= 0 && sPos >= 0; mPos-- {
			stepByTurnIdx[modelIdxs[mPos]] = run.steps[sPos]
			firstMappedModelPos = modelIdxs[mPos]
			sPos--
		}

		// Scope timeline strictly to THIS manual prompt + its continuations; put earlier turns in PriorHistory!
		taskStartIdx := 0
		if firstMappedModelPos > 0 {
			taskStartIdx = firstMappedModelPos
			for taskStartIdx > 0 && runTurns[taskStartIdx-1].Role != "model" {
				taskStartIdx--
			}
		}

		if runIdx == 0 && taskStartIdx > 0 {
			out.PriorHistory = slimPriorHistory(runTurns[:taskStartIdx])
		}

		for i := taskStartIdx; i < len(runTurns); i++ {
			at := annotatedTurn{turn: runTurns[i]}
			if st, has := stepByTurnIdx[i]; has {
				stCopy := st
				at.step = &stCopy
			}
			mergedTurns = append(mergedTurns, at)
		}
	}

	type auxEvent struct {
		ts    string
		isErr bool
		sum   LogSummary
	}
	var aux []auxEvent
	for _, r := range target.raterLogs {
		aux = append(aux, auxEvent{ts: r.Timestamp, isErr: false, sum: r})
	}
	for _, e := range errSteps {
		aux = append(aux, auxEvent{ts: e.Timestamp, isErr: true, sum: e})
	}
	sort.Slice(aux, func(i, j int) bool {
		return aux[i].ts < aux[j].ts
	})

	nextStepTS := make([]string, len(mergedTurns))
	upcoming := ""
	for i := len(mergedTurns) - 1; i >= 0; i-- {
		nextStepTS[i] = upcoming
		if mergedTurns[i].step != nil {
			upcoming = mergedTurns[i].step.Timestamp
		}
	}

	auxIdx := 0
	flushAuxBefore := func(upperTS string) {
		var pendingChecks []SafetyCheckItem
		flushChecks := func() {
			if len(pendingChecks) > 0 {
				cp := make([]SafetyCheckItem, len(pendingChecks))
				copy(cp, pendingChecks)
				out.Timeline = append(out.Timeline, SessionTimelineEntry{
					Kind:         "safety_group",
					SafetyChecks: cp,
				})
				pendingChecks = nil
			}
		}
		for auxIdx < len(aux) && (upperTS == "" || aux[auxIdx].ts < upperTS) {
			ev := aux[auxIdx]
			auxIdx++
			if ev.isErr {
				flushChecks()
				errNote := ev.sum.ResponsePreview
				if errNote == "" {
					errNote = "連線中斷或上游未回傳內容（已自動重試）"
				}
				out.Timeline = append(out.Timeline, SessionTimelineEntry{
					Kind:      "error_attempt",
					StepMeta:  toStepMeta(ev.sum),
					ErrorText: errNote,
				})
			} else {
				pendingChecks = append(pendingChecks, toSafetyCheckItem(ev.sum))
			}
		}
		flushChecks()
	}

	flushedPreFirst := false
	for i := range mergedTurns {
		if mergedTurns[i].step != nil && !flushedPreFirst {
			flushedPreFirst = true
			flushAuxBefore(mergedTurns[i].step.Timestamp)
		}
		tCopy := mergedTurns[i].turn
		var meta *StepLogMeta
		if mergedTurns[i].step != nil {
			meta = toStepMeta(*mergedTurns[i].step)
		}
		out.Timeline = append(out.Timeline, SessionTimelineEntry{
			Kind:     "turn",
			Turn:     &tCopy,
			StepMeta: meta,
		})
		if mergedTurns[i].step != nil {
			flushAuxBefore(nextStepTS[i])
		}
	}

	flushAuxBefore("")

	return out, nil
}

// slimPriorHistory bounds huge ancient tool outputs/thoughts in PriorHistory so SessionDetail JSON stays < ~150 KB over WS/HTTP.
func slimPriorHistory(src []ConversationTurn) []ConversationTurn {
	out := make([]ConversationTurn, len(src))
	const maxFieldLen = 1600
	for i, t := range src {
		cp := t
		if len(cp.Text) > 4000 && strings.HasPrefix(strings.TrimSpace(cp.Text), "<CONTEXT_SUMMARY>") {
			cp.Text = cp.Text[:4000] + "\n… (已截斷早期壓縮摘要，可開原始 Raw 檢視完整內容)"
		}
		if len(cp.Thoughts) > maxFieldLen {
			cp.Thoughts = cp.Thoughts[:maxFieldLen] + "…"
		}
		if len(cp.ToolCalls) > 0 {
			tcs := make([]ToolCallItem, len(cp.ToolCalls))
			for j, tc := range cp.ToolCalls {
				if len(tc.Args) > maxFieldLen {
					tc.Args = tc.Args[:maxFieldLen] + "…"
				}
				tcs[j] = tc
			}
			cp.ToolCalls = tcs
		}
		if len(cp.ToolResults) > 0 {
			trs := make([]ToolResultItem, len(cp.ToolResults))
			for j, tr := range cp.ToolResults {
				if len(tr.Output) > maxFieldLen {
					tr.Output = tr.Output[:maxFieldLen] + "\n… (歷史工具輸出已精簡)"
				}
				trs[j] = tr
			}
			cp.ToolResults = trs
		}
		out[i] = cp
	}
	return out
}
