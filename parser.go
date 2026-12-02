package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

type LogFilter struct {
	APIKey string `json:"apiKey"`
	Model  string `json:"model"`
	Status string `json:"status"` // "", "all", "ok", "error"
	Date   string `json:"date"`   // "", "all", or "YYYY-MM-DD"
	Search string `json:"search"`
	Limit  int    `json:"limit"`
}

type QuotaWindowStats struct {
	Requests      int     `json:"requests"`
	PromptTokens  int     `json:"promptTokens"`
	OutputTokens  int     `json:"outputTokens"`
	ThoughtTokens int     `json:"thoughtTokens"`
	TotalTokens   int     `json:"totalTokens"`
	WeightedUSD   float64 `json:"weightedUsd"`
}

type AccountWindowStats struct {
	Account  string           `json:"account"`
	Provider string           `json:"provider,omitempty"`
	AuthType string           `json:"authType,omitempty"`
	Window5h QuotaWindowStats `json:"window5h"`
	Window7d QuotaWindowStats `json:"window7d"`
}

type QuotaSummary struct {
	Window5h      QuotaWindowStats     `json:"window5h"`
	Window7d      QuotaWindowStats     `json:"window7d"`
	ByAccount     []AccountWindowStats `json:"byAccount,omitempty"`
	AccountCount  int                  `json:"accountCount"`
	OldestLogTime string               `json:"oldestLogTime,omitempty"`
}

type LogListResponse struct {
	Items          []LogSummary     `json:"items"`
	Total          int              `json:"total"`
	Sessions       []SessionSummary `json:"sessions"`
	SessionTotal   int              `json:"sessionTotal"`
	HasMore        bool             `json:"hasMore"`
	APIKeys        []string         `json:"apiKeys"`
	Models         []string         `json:"models"`
	AvailableDates []string         `json:"availableDates,omitempty"`
	Quota          QuotaSummary     `json:"quota"`
}

type TokenUsage struct {
	PromptTokens     int `json:"promptTokens"`
	CompletionTokens int `json:"completionTokens"`
	ThoughtTokens    int `json:"thoughtTokens"`
	TotalTokens      int `json:"totalTokens"`
}

type ToolCallItem struct {
	ID   string `json:"id,omitempty"`
	Name string `json:"name"`
	Args string `json:"args"`
}

type ToolResultItem struct {
	Name   string `json:"name"`
	Output string `json:"output"`
}

type ConversationTurn struct {
	Role        string           `json:"role"` // "user", "model", "tool"
	Text        string           `json:"text,omitempty"`
	RawMeta     string           `json:"rawMeta,omitempty"`
	Thoughts    string           `json:"thoughts,omitempty"`
	ToolCalls   []ToolCallItem   `json:"toolCalls,omitempty"`
	ToolResults []ToolResultItem `json:"toolResults,omitempty"`
}

type LogSummary struct {
	ID              string     `json:"id"`
	ShortID         string     `json:"shortId"`
	Timestamp       string     `json:"timestamp"`
	DurationMs      int64      `json:"durationMs"`
	Method          string     `json:"method"`
	URL             string     `json:"url"`
	Model           string     `json:"model"`
	ServedModel     string     `json:"servedModel,omitempty"`
	ThinkingLevel   string     `json:"thinkingLevel,omitempty"`
	Status          int        `json:"status"`
	IsError         bool       `json:"isError"`
	APIKey          string     `json:"apiKey"`
	ClientIP        string     `json:"clientIp"`
	UserAgent       string     `json:"userAgent,omitempty"`
	AccountLabel    string     `json:"accountLabel,omitempty"`
	AuthProvider    string     `json:"authProvider,omitempty"`
	AuthType        string     `json:"authType,omitempty"`
	SizeBytes       int64      `json:"sizeBytes"`
	Usage           TokenUsage `json:"usage"`
	UserPreview     string     `json:"userPreview"`
	ResponsePreview string     `json:"responsePreview"`
	SessionKey      string     `json:"sessionKey,omitempty"`
	FirstTurnSig    string     `json:"firstTurnSig,omitempty"`
	HasHistory      bool       `json:"hasHistory,omitempty"`
	IsAutoStep      bool       `json:"isAutoStep,omitempty"`
	IsSafetyRater   bool       `json:"isSafetyRater,omitempty"`
}

type LogDetail struct {
	LogSummary
	Headers           map[string]string  `json:"headers"`
	SystemPrompt      string             `json:"systemPrompt,omitempty"`
	DeclaredTools     []string           `json:"declaredTools,omitempty"`
	LatestUserText    string             `json:"latestUserText"`
	LatestUserMeta    string             `json:"latestUserMeta,omitempty"`
	LatestToolResults []ToolResultItem   `json:"latestToolResults,omitempty"`
	OriginUserPrompt  string             `json:"originUserPrompt,omitempty"`
	HistoryTurns      []ConversationTurn `json:"historyTurns,omitempty"`
	ResponseThoughts  string             `json:"responseThoughts,omitempty"`
	ResponseText      string             `json:"responseText"`
	ResponseToolCalls []ToolCallItem     `json:"responseToolCalls,omitempty"`
	ErrorMessage      string             `json:"errorMessage,omitempty"`
}

var (
	reGeminiModelURL = regexp.MustCompile(`/models/([^/:?]+)`)
	reUserReqTag     = regexp.MustCompile(`(?s)<USER_REQUEST>\s*(.*?)\s*</USER_REQUEST>`)
	reJSONModel      = regexp.MustCompile(`"model"\s*:\s*"([^"]+)"`)
	reThinkingLevel  = regexp.MustCompile(`"thinkingLevel"\s*:\s*"([^"]+)"`)
	reModelVersion   = regexp.MustCompile(`"modelVersion"\s*:\s*"([^"]+)"`)
	reAuthLabel      = regexp.MustCompile(`label=([^,\r\n]+)`)
	reAuthProvider   = regexp.MustCompile(`Auth:[^\r\n]*?provider=([^,\r\n]+)`)
	reAuthType       = regexp.MustCompile(`Auth:[^\r\n]*?type=([^,\r\n\s]+)`)
	reFilenameDate   = regexp.MustCompile(`(\d{4}-\d{2}-\d{2})T`)
)

func extractCandidateDate(id string, modTime time.Time) string {
	if m := reFilenameDate.FindStringSubmatch(id); len(m) == 2 {
		return m[1]
	}
	return modTime.Format("2006-01-02")
}

func validateLogID(id string) error {
	id = strings.TrimSpace(id)
	if id == "" || id == "main" || strings.ContainsAny(id, "/\\") || strings.Contains(id, "..") {
		return errors.New("invalid log id")
	}
	return nil
}

func shortIDFromName(id string) string {
	idx := strings.LastIndexByte(id, '-')
	if idx >= 0 && idx+1 < len(id) {
		return id[idx+1:]
	}
	return id
}

type cachedSummaryEntry struct {
	size    int64
	modNano int64
	summary LogSummary
}

var (
	summaryCacheMu sync.Mutex
	summaryCache   = make(map[string]cachedSummaryEntry)
)

func getCachedOrExtractSummary(path, id string, size int64, modTime time.Time) (LogSummary, error) {
	modNano := modTime.UnixNano()
	summaryCacheMu.Lock()
	if hit, ok := summaryCache[path]; ok && hit.size == size && hit.modNano == modNano {
		summaryCacheMu.Unlock()
		return hit.summary, nil
	}
	summaryCacheMu.Unlock()

	sum, err := extractLogSummaryFast(path, id, size, modTime)
	if err != nil {
		return LogSummary{}, err
	}

	summaryCacheMu.Lock()
	if len(summaryCache) > 12000 {
		summaryCache = make(map[string]cachedSummaryEntry)
	}
	summaryCache[path] = cachedSummaryEntry{size: size, modNano: modNano, summary: sum}
	summaryCacheMu.Unlock()
	return sum, nil
}

func estimateRequestWeightedUSD(model string, servedModel string, u TokenUsage) float64 {
	m := strings.ToLower(servedModel + " " + model)
	// Effective cache-adjusted input $/1M + full generation (output + thought) $/1M
	inRate := 0.30
	outRate := 10.00
	switch {
	case strings.Contains(m, "neon") || strings.Contains(m, "opus"):
		inRate = 0.45
		outRate = 12.00
	case strings.Contains(m, "carbon") || strings.Contains(m, "argon") || strings.Contains(m, "sonnet") || strings.Contains(m, "pro"):
		inRate = 0.30
		outRate = 10.00
	case strings.Contains(m, "hydrogen") || strings.Contains(m, "gpt-oss"):
		inRate = 0.12
		outRate = 3.00
	case strings.Contains(m, "flash") || strings.Contains(m, "lite"):
		inRate = 0.04
		outRate = 0.50
	}
	genTokens := u.CompletionTokens + u.ThoughtTokens
	cost := (float64(u.PromptTokens)/1_000_000.0)*inRate + (float64(genTokens)/1_000_000.0)*outRate
	// Minimum tiny floor per successful request when token metadata wasn't emitted
	if cost == 0 && (u.TotalTokens > 0 || m != "") {
		cost = 0.001
	}
	return cost
}

func addToQuotaWindow(w *QuotaWindowStats, sum LogSummary, cost float64) {
	w.Requests++
	w.PromptTokens += sum.Usage.PromptTokens
	w.OutputTokens += sum.Usage.CompletionTokens
	w.ThoughtTokens += sum.Usage.ThoughtTokens
	w.TotalTokens += sum.Usage.TotalTokens
	w.WeightedUSD += cost
}

func ListLogSummaries(logsDir string, filter LogFilter) (*LogListResponse, error) {
	return ListLogSummariesAt(logsDir, filter, time.Now())
}

func ListLogSummariesAt(logsDir string, filter LogFilter, now time.Time) (*LogListResponse, error) {
	entries, err := os.ReadDir(logsDir)
	if err != nil {
		return nil, err
	}

	type fileCandidate struct {
		id      string
		path    string
		modTime time.Time
		size    int64
		dateStr string
	}

	dateSet := make(map[string]struct{})
	var allCandidates []fileCandidate
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if !strings.HasSuffix(name, ".log") || name == "main.log" {
			continue
		}
		info, errInfo := entry.Info()
		if errInfo != nil {
			continue
		}
		id := strings.TrimSuffix(name, ".log")
		dStr := extractCandidateDate(id, info.ModTime())
		dateSet[dStr] = struct{}{}
		allCandidates = append(allCandidates, fileCandidate{
			id:      id,
			path:    filepath.Join(logsDir, name),
			modTime: info.ModTime(),
			size:    info.Size(),
			dateStr: dStr,
		})
	}

	availableDates := make([]string, 0, len(dateSet))
	for d := range dateSet {
		availableDates = append(availableDates, d)
	}
	sort.Slice(availableDates, func(i, j int) bool {
		return availableDates[i] > availableDates[j]
	})

	targetDate := strings.TrimSpace(filter.Date)
	if targetDate == "all" {
		targetDate = ""
	}
	var candidates []fileCandidate
	if targetDate != "" {
		for _, c := range allCandidates {
			if c.dateStr == targetDate {
				candidates = append(candidates, c)
			}
		}
	} else {
		candidates = allCandidates
	}

	sort.Slice(candidates, func(i, j int) bool {
		return candidates[i].modTime.After(candidates[j].modTime)
	})

	limit := filter.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > 1000 {
		limit = 1000
	}

	cutoff5h := now.Add(-5 * time.Hour)
	cutoff7d := now.Add(-7 * 24 * time.Hour)

	keySet := make(map[string]struct{})
	modelSet := make(map[string]struct{})
	accountSet := make(map[string]struct{})
	accStatsMap := make(map[string]*AccountWindowStats)
	var quota QuotaSummary
	var allSummaries []LogSummary
	var matched []LogSummary

	hasActiveFilter := (filter.APIKey != "" && filter.APIKey != "all") ||
		(filter.Model != "" && filter.Model != "all") ||
		(filter.Status != "" && filter.Status != "all") ||
		strings.TrimSpace(filter.Search) != ""

	scanCap := limit * 6
	if scanCap < 300 {
		scanCap = 300
	}
	if hasActiveFilter || targetDate != "" {
		if scanCap < 1500 {
			scanCap = 1500
		}
	}
	if scanCap > 5000 {
		scanCap = 5000
	}

	maxScan := len(candidates)
	truncatedByScan := false
	if maxScan > scanCap {
		maxScan = scanCap
		truncatedByScan = true
	}

	searchLower := strings.ToLower(strings.TrimSpace(filter.Search))
	for i := 0; i < maxScan; i++ {
		c := candidates[i]
		sum, errSum := getCachedOrExtractSummary(c.path, c.id, c.size, c.modTime)
		if errSum != nil {
			continue
		}
		allSummaries = append(allSummaries, sum)
		if sum.APIKey != "" {
			keySet[sum.APIKey] = struct{}{}
		}
		if sum.Model != "" {
			modelSet[sum.Model] = struct{}{}
		}
		if sum.AccountLabel != "" && sum.AuthType != "api_key" {
			accountSet[sum.AccountLabel] = struct{}{}
		}
		if quota.OldestLogTime == "" || (sum.Timestamp != "" && sum.Timestamp < quota.OldestLogTime) {
			quota.OldestLogTime = sum.Timestamp
		}

		if filter.APIKey != "" && filter.APIKey != "all" && sum.APIKey != filter.APIKey {
			continue
		}
		if filter.Model != "" && filter.Model != "all" && sum.Model != filter.Model {
			continue
		}

		// Accumulate 5h & 7d quota on non-error (or upstream-executed) requests matching API Key & Model filters
		if !sum.IsError {
			reqTime, errT := time.Parse(time.RFC3339Nano, sum.Timestamp)
			if errT != nil {
				reqTime = c.modTime
			}
			if !reqTime.Before(cutoff7d) {
				isAPIKeyUpstream := sum.AuthType == "api_key"
				cost := 0.0
				if !isAPIKeyUpstream {
					cost = estimateRequestWeightedUSD(sum.Model, sum.ServedModel, sum.Usage)
				}
				addToQuotaWindow(&quota.Window7d, sum, cost)
				in5h := !reqTime.Before(cutoff5h)
				if in5h {
					addToQuotaWindow(&quota.Window5h, sum, cost)
				}
				accName := sum.AccountLabel
				if accName == "" {
					accName = "未標記帳號"
				}
				as, exists := accStatsMap[accName]
				if !exists {
					as = &AccountWindowStats{
						Account:  accName,
						Provider: sum.AuthProvider,
						AuthType: sum.AuthType,
					}
					accStatsMap[accName] = as
				} else {
					if as.Provider == "" && sum.AuthProvider != "" {
						as.Provider = sum.AuthProvider
					}
					if as.AuthType == "" && sum.AuthType != "" {
						as.AuthType = sum.AuthType
					}
				}
				addToQuotaWindow(&as.Window7d, sum, cost)
				if in5h {
					addToQuotaWindow(&as.Window5h, sum, cost)
				}
			}
		}

		if filter.Status == "ok" && sum.IsError {
			continue
		}
		if filter.Status == "error" && !sum.IsError {
			continue
		}
		if searchLower != "" {
			haystack := strings.ToLower(sum.ID + " " + sum.ClientIP + " " + sum.Model + " " + sum.APIKey + " " + sum.AccountLabel + " " + sum.UserPreview + " " + sum.ResponsePreview)
			if !strings.Contains(haystack, searchLower) {
				continue
			}
		}
		matched = append(matched, sum)
	}

	sort.Slice(matched, func(i, j int) bool {
		return matched[i].Timestamp > matched[j].Timestamp
	})

	total := len(matched)
	if len(matched) > limit {
		matched = matched[:limit]
	}

	quota.AccountCount = len(accountSet)
	if quota.AccountCount == 0 {
		quota.AccountCount = 1
	}
	for _, as := range accStatsMap {
		quota.ByAccount = append(quota.ByAccount, *as)
	}
	sort.Slice(quota.ByAccount, func(i, j int) bool {
		return quota.ByAccount[i].Account < quota.ByAccount[j].Account
	})

	apiKeys := make([]string, 0, len(keySet))
	for k := range keySet {
		apiKeys = append(apiKeys, k)
	}
	sort.Strings(apiKeys)

	models := make([]string, 0, len(modelSet))
	for m := range modelSet {
		models = append(models, m)
	}
	sort.Strings(models)

	sessions, sessionTotal := GroupAndFilterSessions(allSummaries, filter, limit)
	hasMore := truncatedByScan || sessionTotal > len(sessions) || total > len(matched)

	return &LogListResponse{
		Items:          matched,
		Total:          total,
		Sessions:       sessions,
		SessionTotal:   sessionTotal,
		HasMore:        hasMore,
		APIKeys:        apiKeys,
		Models:         models,
		AvailableDates: availableDates,
		Quota:          quota,
	}, nil
}

func extractLogSummaryFast(path, id string, size int64, modTime time.Time) (LogSummary, error) {
	f, err := os.Open(path)
	if err != nil {
		return LogSummary{}, err
	}
	defer f.Close()

	sum := LogSummary{
		ID:        id,
		ShortID:   shortIDFromName(id),
		SizeBytes: size,
		IsError:   strings.HasPrefix(id, "error-"),
	}

	// Read head (up to 32 KB)
	headBuf := make([]byte, 32*1024)
	nHead, _ := f.Read(headBuf)
	headStr := string(headBuf[:nHead])

	reqInfo, headers, reqBodyHead := splitHeadSections(headStr)
	sum.URL = reqInfo["URL"]
	sum.Method = reqInfo["Method"]
	sum.Timestamp = reqInfo["Timestamp"]
	if sum.Timestamp == "" {
		sum.Timestamp = modTime.Format(time.RFC3339)
	}
	sum.APIKey = extractAPIKey(headers, sum.URL)
	sum.ClientIP = extractClientIP(headers)
	sum.UserAgent = headers["user-agent"]
	if sum.UserAgent == "" {
		sum.UserAgent = headers["x-goog-api-client"]
	}
	sum.Model = extractModelName(sum.URL, reqBodyHead)
	if m := reThinkingLevel.FindStringSubmatch(headStr); len(m) == 2 {
		sum.ThinkingLevel = strings.ToUpper(m[1])
	}

	// If entire file fits in 96 KB, read all for exact summary; otherwise read strategic chunks
	var fullBytes []byte
	if size <= 96*1024 {
		_, _ = f.Seek(0, io.SeekStart)
		fullBytes, _ = io.ReadAll(f)
	}

	if len(fullBytes) > 0 {
		fullStr := string(fullBytes)
		populateSummaryFromContent(&sum, fullStr, fullStr)
		populateSessionFingerprint(&sum, headers, reqBodyHead, fullStr)
	} else {
		// Read tail (last 64 KB) for RESPONSE, status, usage, modelVersion, response preview
		tailSize := int64(64 * 1024)
		if size < tailSize {
			tailSize = size
		}
		tailBuf := make([]byte, tailSize)
		_, _ = f.ReadAt(tailBuf, size-tailSize)
		tailStr := string(tailBuf)

		// Also locate === API REQUEST 1 === to capture Auth label & end of REQUEST BODY (where latest USER_REQUEST lives!)
		midStr := findAroundAPIRequest(f, size)
		reqSearchArea := headStr + "\n" + midStr
		populateSummaryFromContent(&sum, reqSearchArea, tailStr)
		populateSessionFingerprint(&sum, headers, reqBodyHead, reqSearchArea)
	}

	if sum.Status >= 400 {
		sum.IsError = true
	}
	return sum, nil
}

func findAroundAPIRequest(f *os.File, size int64) string {
	// In large CLIProxyAPI logs, REQUEST BODY is ~45-50% of the file and API REQUEST 1 starts right after it.
	// Scan in 256 KB chunks to find "=== API REQUEST" marker quickly, then grab 24 KB before + 2 KB after it.
	marker := []byte("=== API REQUEST")
	chunkSize := int64(256 * 1024)
	var offset int64
	buf := make([]byte, chunkSize+int64(len(marker)))
	for offset < size {
		n, err := f.ReadAt(buf, offset)
		if n <= 0 {
			break
		}
		if idx := bytes.Index(buf[:n], marker); idx >= 0 {
			absPos := offset + int64(idx)
			start := absPos - 192*1024
			if start < 0 {
				start = 0
			}
			end := absPos + 2048
			if end > size {
				end = size
			}
			win := make([]byte, end-start)
			nw, _ := f.ReadAt(win, start)
			return string(win[:nw])
		}
		if err != nil {
			break
		}
		offset += chunkSize
	}
	return ""
}

func populateSummaryFromContent(sum *LogSummary, reqSearchArea string, tailArea string) {
	if m := reAuthLabel.FindStringSubmatch(reqSearchArea); len(m) == 2 {
		sum.AccountLabel = strings.TrimSpace(m[1])
	} else if m := reAuthLabel.FindStringSubmatch(tailArea); len(m) == 2 {
		sum.AccountLabel = strings.TrimSpace(m[1])
	}
	if m := reAuthProvider.FindStringSubmatch(reqSearchArea); len(m) == 2 {
		sum.AuthProvider = strings.TrimSpace(m[1])
	} else if m := reAuthProvider.FindStringSubmatch(tailArea); len(m) == 2 {
		sum.AuthProvider = strings.TrimSpace(m[1])
	}
	if m := reAuthType.FindStringSubmatch(reqSearchArea); len(m) == 2 {
		sum.AuthType = strings.TrimSpace(m[1])
	} else if m := reAuthType.FindStringSubmatch(tailArea); len(m) == 2 {
		sum.AuthType = strings.TrimSpace(m[1])
	}
	if sum.ThinkingLevel == "" {
		if m := reThinkingLevel.FindStringSubmatch(reqSearchArea); len(m) == 2 {
			sum.ThinkingLevel = strings.ToUpper(m[1])
		}
	}

	// Extract latest user preview from reqSearchArea
	sum.UserPreview = extractQuickUserPreview(reqSearchArea)

	// Extract status, duration, usage, servedModel, response preview from tailArea
	respIdx := strings.LastIndex(tailArea, "=== RESPONSE ===")
	respSection := tailArea
	if respIdx >= 0 {
		respSection = tailArea[respIdx:]
	}
	for _, line := range strings.Split(respSection, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "Status:") {
			code, _ := strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(line, "Status:")))
			if code > 0 {
				sum.Status = code
			}
			break
		}
	}

	// Duration from API RESPONSE Timestamp vs REQUEST Timestamp
	if startT, err1 := time.Parse(time.RFC3339Nano, sum.Timestamp); err1 == nil {
		if endT := findLatestAPITimestamp(tailArea); !endT.IsZero() && endT.After(startT) {
			sum.DurationMs = endT.Sub(startT).Milliseconds()
		}
	}

	if m := reModelVersion.FindStringSubmatch(respSection); len(m) == 2 {
		sum.ServedModel = m[1]
	}

	_, respText, _, errMsg, usage := parseResponseSection(respSection)
	sum.Usage = usage
	previewCap := 160
	if strings.Contains(respText, `"severity"`) {
		previewCap = 600
	}
	if errMsg != "" {
		sum.ResponsePreview = truncatePreview(errMsg, previewCap)
	} else if respText != "" {
		sum.ResponsePreview = truncatePreview(respText, previewCap)
	}
}

func findLatestAPITimestamp(s string) time.Time {
	var latest time.Time
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "Timestamp:") {
			raw := strings.TrimSpace(strings.TrimPrefix(line, "Timestamp:"))
			if t, err := time.Parse(time.RFC3339Nano, raw); err == nil {
				latest = t
			}
		}
	}
	return latest
}

func extractQuickUserPreview(s string) string {
	// Unescape common JSON unicode angle brackets first for tag matching
	normalized := strings.ReplaceAll(s, `\u003c`, "<")
	normalized = strings.ReplaceAll(normalized, `\u003e`, ">")
	matches := reUserReqTag.FindAllStringSubmatch(normalized, -1)
	if len(matches) > 0 {
		last := matches[len(matches)-1][1]
		last = strings.ReplaceAll(last, `\n`, " ")
		last = strings.ReplaceAll(last, `\"`, `"`)
		return truncatePreview(last, 120)
	}
	// Try simple JSON "content" or "text" near end of REQUEST BODY
	reqBody := extractBetween(s, "=== REQUEST BODY ===", "=== API REQUEST")
	if reqBody == "" {
		reqBody = extractBetween(s, "=== REQUEST BODY ===", "=== API RESPONSE")
	}
	if reqBody == "" {
		reqBody = extractBetween(s, "=== REQUEST BODY ===", "=== RESPONSE ===")
	}
	reqBody = strings.TrimSpace(reqBody)
	if len(reqBody) > 0 && len(reqBody) < 64*1024 {
		var obj map[string]any
		if json.Unmarshal([]byte(reqBody), &obj) == nil {
			turns, _, _, _ := parseRequestPayload(obj)
			for i := len(turns) - 1; i >= 0; i-- {
				if turns[i].Role == "user" && turns[i].Text != "" {
					return truncatePreview(turns[i].Text, 120)
				}
			}
		}
	}
	return ""
}

func ParseLogDetail(logsDir, id string) (*LogDetail, error) {
	if err := validateLogID(id); err != nil {
		return nil, err
	}
	fullPath := filepath.Join(logsDir, id+".log")
	info, err := os.Stat(fullPath)
	if err != nil {
		return nil, err
	}

	sections, err := readLogSections(fullPath)
	if err != nil {
		return nil, err
	}

	reqInfo := parseKeyValueLines(sections["REQUEST INFO"])
	headers, rawHeaders := parseHeadersMap(sections["HEADERS"])

	detail := &LogDetail{
		LogSummary: LogSummary{
			ID:        id,
			ShortID:   shortIDFromName(id),
			Timestamp: reqInfo["Timestamp"],
			Method:    reqInfo["Method"],
			URL:       reqInfo["URL"],
			SizeBytes: info.Size(),
			IsError:   strings.HasPrefix(id, "error-"),
		},
		Headers: rawHeaders,
	}
	if detail.Timestamp == "" {
		detail.Timestamp = info.ModTime().Format(time.RFC3339)
	}
	detail.APIKey = extractAPIKey(headers, detail.URL)
	detail.ClientIP = extractClientIP(headers)
	detail.UserAgent = headers["user-agent"]
	if detail.UserAgent == "" {
		detail.UserAgent = headers["x-goog-api-client"]
	}

	apiReqMeta := sections["API REQUEST META"]
	if m := reAuthLabel.FindStringSubmatch(apiReqMeta); len(m) == 2 {
		detail.AccountLabel = strings.TrimSpace(m[1])
	}

	reqBodyRaw := strings.TrimSpace(sections["REQUEST BODY"])
	detail.Model = extractModelName(detail.URL, sliceHead(reqBodyRaw, 4096))

	// Parse request JSON
	if reqBodyRaw != "" {
		// Strip trailing "[REQUEST BODY CAPTURE INCOMPLETE...]" notice if present
		if cutIdx := strings.LastIndex(reqBodyRaw, "\n[REQUEST BODY CAPTURE INCOMPLETE"); cutIdx > 0 {
			reqBodyRaw = strings.TrimSpace(reqBodyRaw[:cutIdx])
		}
		var payload map[string]any
		if errJSON := json.Unmarshal([]byte(reqBodyRaw), &payload); errJSON == nil {
			turns, sysPrompt, thinkingLvl, tools := parseRequestPayload(payload)
			detail.SystemPrompt = sysPrompt
			if thinkingLvl != "" {
				detail.ThinkingLevel = strings.ToUpper(thinkingLvl)
			}
			detail.DeclaredTools = tools
			if detail.Model == "" {
				if m, ok := payload["model"].(string); ok {
					detail.Model = m
				}
			}

			// Find latest real human user prompt (skipping CONTEXT_SUMMARY / SYSTEM_MESSAGE) & split latest turn vs history turns
			for i := len(turns) - 1; i >= 0; i-- {
				txt := strings.TrimSpace(turns[i].Text)
				if turns[i].Role == "user" && txt != "" &&
					!strings.HasPrefix(txt, "<CONTEXT_SUMMARY>") &&
					!strings.HasPrefix(txt, "The following is a <SYSTEM_MESSAGE>") {
					detail.OriginUserPrompt = turns[i].Text
					break
				}
			}
			if len(turns) > 0 {
				last := turns[len(turns)-1]
				detail.LatestUserText = last.Text
				detail.LatestUserMeta = last.RawMeta
				detail.LatestToolResults = last.ToolResults
				detail.HistoryTurns = turns[:len(turns)-1]
			}
		} else {
			// Fallback if request body was truncated mid-stream
			detail.LatestUserText = extractQuickUserPreview(reqBodyRaw)
		}
	}

	// Parse response section (prefer RESPONSE, fallback to API RESPONSE)
	respSection := sections["RESPONSE"]
	if strings.TrimSpace(respSection) == "" {
		respSection = sections["API RESPONSE"]
	}
	for _, line := range strings.Split(respSection, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "Status:") {
			detail.Status, _ = strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(line, "Status:")))
			break
		}
	}
	if detail.Status >= 400 {
		detail.IsError = true
	}
	if m := reModelVersion.FindStringSubmatch(respSection); len(m) == 2 {
		detail.ServedModel = m[1]
	}

	if startT, err1 := time.Parse(time.RFC3339Nano, detail.Timestamp); err1 == nil {
		if endT := findLatestAPITimestamp(sections["API RESPONSE META"]); !endT.IsZero() && endT.After(startT) {
			detail.DurationMs = endT.Sub(startT).Milliseconds()
		}
	}

	thoughts, text, toolCalls, errMsg, usage := parseResponseSection(respSection)
	detail.ResponseThoughts = thoughts
	detail.ResponseText = text
	detail.ResponseToolCalls = toolCalls
	detail.ErrorMessage = errMsg
	detail.Usage = usage
	detail.UserPreview = truncatePreview(detail.LatestUserText, 120)
	if errMsg != "" {
		detail.ResponsePreview = truncatePreview(errMsg, 120)
	} else {
		detail.ResponsePreview = truncatePreview(text, 120)
	}

	return detail, nil
}

// readLogSections streams the log file line-by-line so we skip reading multi-MB duplicated upstream Body in API REQUEST / API RESPONSE when RESPONSE exists.
func readLogSections(path string) (map[string]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	out := make(map[string]string)
	var builders = make(map[string]*strings.Builder)
	getBuilder := func(k string) *strings.Builder {
		b, ok := builders[k]
		if !ok {
			b = &strings.Builder{}
			builders[k] = b
		}
		return b
	}

	reader := bufio.NewReaderSize(f, 128*1024)
	current := ""
	skipAPIReqBody := false

	for {
		line, errRead := reader.ReadString('\n')
		trimmed := strings.TrimRight(line, "\r\n")

		if strings.HasPrefix(trimmed, "=== ") && strings.HasSuffix(trimmed, " ===") {
			header := strings.TrimSuffix(strings.TrimPrefix(trimmed, "=== "), " ===")
			skipAPIReqBody = false
			switch {
			case header == "REQUEST INFO" || header == "HEADERS" || header == "REQUEST BODY" || header == "RESPONSE":
				current = header
			case strings.HasPrefix(header, "API REQUEST"):
				current = "API REQUEST META"
			case strings.HasPrefix(header, "API RESPONSE"):
				current = "API RESPONSE"
			default:
				current = ""
			}
		} else if current != "" {
			if current == "API REQUEST META" {
				if trimmed == "Body:" {
					skipAPIReqBody = true
				}
				if !skipAPIReqBody {
					getBuilder(current).WriteString(line)
				}
			} else if current == "API RESPONSE" {
				if strings.HasPrefix(trimmed, "Timestamp:") || strings.HasPrefix(trimmed, "Status:") {
					getBuilder("API RESPONSE META").WriteString(line)
				}
				// Keep up to 512 KB of API RESPONSE as fallback
				b := getBuilder("API RESPONSE")
				if b.Len() < 512*1024 {
					b.WriteString(line)
				}
			} else {
				getBuilder(current).WriteString(line)
			}
		}

		if errRead != nil {
			if errors.Is(errRead, io.EOF) {
				break
			}
			return nil, errRead
		}
	}

	for k, b := range builders {
		out[k] = b.String()
	}
	return out, nil
}

func parseRequestPayload(payload map[string]any) (turns []ConversationTurn, sysPrompt string, thinkingLvl string, declaredTools []string) {
	// 1. Gemini format: contents + systemInstruction + generationConfig + tools
	if rawContents, ok := payload["contents"].([]any); ok {
		if sysObj, okSys := payload["systemInstruction"].(map[string]any); okSys {
			sysPrompt = extractGeminiPartsText(sysObj["parts"])
		} else if sysObj, okSys2 := payload["system_instruction"].(map[string]any); okSys2 {
			sysPrompt = extractGeminiPartsText(sysObj["parts"])
		}
		if genCfg, okGen := payload["generationConfig"].(map[string]any); okGen {
			if tc, okTC := genCfg["thinkingConfig"].(map[string]any); okTC {
				if tl, okTL := tc["thinkingLevel"].(string); okTL {
					thinkingLvl = tl
				}
			}
		}
		if rawTools, okT := payload["tools"].([]any); okT {
			for _, tItem := range rawTools {
				tm, _ := tItem.(map[string]any)
				if tm == nil {
					continue
				}
				if _, hasGS := tm["googleSearch"]; hasGS {
					declaredTools = append(declaredTools, "googleSearch")
				}
				for _, key := range []string{"functionDeclarations", "function_declarations"} {
					if decls, okD := tm[key].([]any); okD {
						for _, d := range decls {
							if dm, okDM := d.(map[string]any); okDM {
								if name, _ := dm["name"].(string); name != "" {
									declaredTools = append(declaredTools, name)
								}
							}
						}
					}
				}
			}
		}

		for _, cItem := range rawContents {
			cm, _ := cItem.(map[string]any)
			if cm == nil {
				continue
			}
			role, _ := cm["role"].(string)
			if role == "" {
				role = "user"
			}
			turn := parseGeminiTurn(role, cm["parts"])
			turns = append(turns, turn)
		}
		return
	}

	// 2. OpenAI Chat Completions / Anthropic Messages: messages[]
	if sysStr, ok := payload["system"].(string); ok {
		sysPrompt = sysStr
	} else if sysArr, ok := payload["system"].([]any); ok {
		var sb strings.Builder
		for _, item := range sysArr {
			if im, ok := item.(map[string]any); ok {
				if txt, _ := im["text"].(string); txt != "" {
					sb.WriteString(txt + "\n")
				}
			}
		}
		sysPrompt = strings.TrimSpace(sb.String())
	}

	if rawMsgs, ok := payload["messages"].([]any); ok {
		var sysParts []string
		if sysPrompt != "" {
			sysParts = append(sysParts, sysPrompt)
		}
		for _, mItem := range rawMsgs {
			mm, _ := mItem.(map[string]any)
			if mm == nil {
				continue
			}
			role, _ := mm["role"].(string)
			if role == "system" || role == "developer" {
				sysParts = append(sysParts, extractFlexibleContent(mm["content"]))
				continue
			}
			turn := ConversationTurn{Role: normalizeRole(role)}
			if role == "tool" {
				name, _ := mm["name"].(string)
				if name == "" {
					name, _ = mm["tool_call_id"].(string)
				}
				turn.ToolResults = append(turn.ToolResults, ToolResultItem{
					Name:   name,
					Output: extractFlexibleContent(mm["content"]),
				})
				turns = append(turns, turn)
				continue
			}

			// Handle content (string or Anthropic/OpenAI block array)
			switch content := mm["content"].(type) {
			case string:
				clean, meta := splitAntigravityTags(content)
				turn.Text = clean
				turn.RawMeta = meta
			case []any:
				var textParts, thoughtParts []string
				for _, b := range content {
					bm, _ := b.(map[string]any)
					if bm == nil {
						continue
					}
					bType, _ := bm["type"].(string)
					switch bType {
					case "thinking":
						if th, _ := bm["thinking"].(string); th != "" {
							thoughtParts = append(thoughtParts, th)
						}
					case "tool_use":
						name, _ := bm["name"].(string)
						id, _ := bm["id"].(string)
						argsBytes, _ := json.MarshalIndent(bm["input"], "", "  ")
						turn.ToolCalls = append(turn.ToolCalls, ToolCallItem{ID: id, Name: name, Args: string(argsBytes)})
					case "tool_result":
						id, _ := bm["tool_use_id"].(string)
						turn.ToolResults = append(turn.ToolResults, ToolResultItem{Name: id, Output: extractFlexibleContent(bm["content"])})
					default:
						if txt, _ := bm["text"].(string); txt != "" {
							textParts = append(textParts, txt)
						}
					}
				}
				rawJoined := strings.Join(textParts, "\n")
				turn.Text, turn.RawMeta = splitAntigravityTags(rawJoined)
				turn.Thoughts = strings.Join(thoughtParts, "\n")
			}

			if rc, _ := mm["reasoning_content"].(string); rc != "" {
				turn.Thoughts = rc
			}
			if tcs, okTC := mm["tool_calls"].([]any); okTC {
				for _, tc := range tcs {
					if tcm, ok := tc.(map[string]any); ok {
						id, _ := tcm["id"].(string)
						fn, _ := tcm["function"].(map[string]any)
						name, _ := fn["name"].(string)
						args, _ := fn["arguments"].(string)
						turn.ToolCalls = append(turn.ToolCalls, ToolCallItem{ID: id, Name: name, Args: prettyJSONIfValid(args)})
					}
				}
			}
			turns = append(turns, turn)
		}
		sysPrompt = strings.Join(sysParts, "\n\n")
		return
	}

	// 3. OpenAI Responses API: instructions + input
	if inst, _ := payload["instructions"].(string); inst != "" {
		sysPrompt = inst
	}
	if inp, ok := payload["input"].(string); ok {
		clean, meta := splitAntigravityTags(inp)
		turns = append(turns, ConversationTurn{Role: "user", Text: clean, RawMeta: meta})
	} else if inpArr, ok := payload["input"].([]any); ok {
		for _, item := range inpArr {
			if im, ok := item.(map[string]any); ok {
				role, _ := im["role"].(string)
				txt := extractFlexibleContent(im["content"])
				clean, meta := splitAntigravityTags(txt)
				turns = append(turns, ConversationTurn{Role: normalizeRole(role), Text: clean, RawMeta: meta})
			}
		}
	}
	return
}

func parseGeminiTurn(role string, rawParts any) ConversationTurn {
	turn := ConversationTurn{Role: normalizeRole(role)}
	parts, _ := rawParts.([]any)
	var textChunks []string
	var thoughtChunks []string

	for _, p := range parts {
		pm, _ := p.(map[string]any)
		if pm == nil {
			continue
		}
		isThought, _ := pm["thought"].(bool)
		if txt, ok := pm["text"].(string); ok && txt != "" {
			if isThought {
				thoughtChunks = append(thoughtChunks, txt)
			} else {
				textChunks = append(textChunks, txt)
			}
		}
		if fc, ok := pm["functionCall"].(map[string]any); ok {
			name, _ := fc["name"].(string)
			argsBytes, _ := json.MarshalIndent(fc["args"], "", "  ")
			turn.ToolCalls = append(turn.ToolCalls, ToolCallItem{Name: name, Args: string(argsBytes)})
		}
		if fr, ok := pm["functionResponse"].(map[string]any); ok {
			name, _ := fr["name"].(string)
			outStr := ""
			if respMap, okR := fr["response"].(map[string]any); okR {
				if outVal, okO := respMap["output"].(string); okO {
					outStr = outVal
				} else {
					b, _ := json.MarshalIndent(respMap, "", "  ")
					outStr = string(b)
				}
			}
			turn.ToolResults = append(turn.ToolResults, ToolResultItem{Name: name, Output: outStr})
		}
	}

	joinedText := strings.Join(textChunks, "\n")
	if turn.Role == "user" {
		turn.Text, turn.RawMeta = splitAntigravityTags(joinedText)
	} else {
		turn.Text = joinedText
	}
	turn.Thoughts = strings.Join(thoughtChunks, "")
	if turn.Text == "" && len(turn.ToolResults) > 0 && len(turn.ToolCalls) == 0 {
		turn.Role = "tool"
	}
	return turn
}

func splitAntigravityTags(raw string) (clean string, meta string) {
	if raw == "" {
		return "", ""
	}
	if m := reUserReqTag.FindStringSubmatch(raw); len(m) == 2 {
		clean = strings.TrimSpace(m[1])
		rest := strings.TrimSpace(reUserReqTag.ReplaceAllString(raw, ""))
		return clean, rest
	}
	return strings.TrimSpace(raw), ""
}

func parseResponseSection(section string) (thoughts string, text string, toolCalls []ToolCallItem, errMsg string, usage TokenUsage) {
	if strings.TrimSpace(section) == "" {
		return
	}

	// Separate headers from body inside RESPONSE / API RESPONSE
	body := extractHTTPBodyFromSection(section)
	if body == "" {
		return
	}

	// Case 1: SSE stream ("data: ...")
	if strings.Contains(body, "\ndata:") || strings.HasPrefix(body, "data:") {
		var thoughtBuf, textBuf strings.Builder
		openAIToolArgs := make(map[int]*ToolCallItem)
		var openAIToolOrder []int

		for _, line := range strings.Split(body, "\n") {
			line = strings.TrimSpace(line)
			if !strings.HasPrefix(line, "data:") {
				continue
			}
			payloadStr := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
			if payloadStr == "" || payloadStr == "[DONE]" {
				continue
			}
			var chunk map[string]any
			if json.Unmarshal([]byte(payloadStr), &chunk) != nil {
				continue
			}
			// Unwrap Antigravity upstream envelope {"response": {...}} if present
			if inner, ok := chunk["response"].(map[string]any); ok {
				chunk = inner
			}
			extractUsageFromMap(chunk, &usage)

			// Gemini candidates
			if cands, ok := chunk["candidates"].([]any); ok && len(cands) > 0 {
				if c0, ok := cands[0].(map[string]any); ok {
					if content, ok := c0["content"].(map[string]any); ok {
						if parts, ok := content["parts"].([]any); ok {
							for _, p := range parts {
								pm, _ := p.(map[string]any)
								if pm == nil {
									continue
								}
								isThought, _ := pm["thought"].(bool)
								if t, ok := pm["text"].(string); ok && t != "" {
									if isThought {
										thoughtBuf.WriteString(t)
									} else {
										textBuf.WriteString(t)
									}
								}
								if fc, ok := pm["functionCall"].(map[string]any); ok {
									name, _ := fc["name"].(string)
									argsBytes, _ := json.MarshalIndent(fc["args"], "", "  ")
									toolCalls = append(toolCalls, ToolCallItem{Name: name, Args: string(argsBytes)})
								}
							}
						}
					}
				}
			}

			// OpenAI Chat Completions delta
			if choices, ok := chunk["choices"].([]any); ok && len(choices) > 0 {
				if ch0, ok := choices[0].(map[string]any); ok {
					if delta, ok := ch0["delta"].(map[string]any); ok {
						if rc, _ := delta["reasoning_content"].(string); rc != "" {
							thoughtBuf.WriteString(rc)
						}
						if c, _ := delta["content"].(string); c != "" {
							textBuf.WriteString(c)
						}
						if tcs, ok := delta["tool_calls"].([]any); ok {
							for _, tc := range tcs {
								tcm, _ := tc.(map[string]any)
								if tcm == nil {
									continue
								}
								idxFloat, _ := tcm["index"].(float64)
								idx := int(idxFloat)
								item, exists := openAIToolArgs[idx]
								if !exists {
									item = &ToolCallItem{}
									openAIToolArgs[idx] = item
									openAIToolOrder = append(openAIToolOrder, idx)
								}
								if id, _ := tcm["id"].(string); id != "" {
									item.ID = id
								}
								if fn, ok := tcm["function"].(map[string]any); ok {
									if name, _ := fn["name"].(string); name != "" {
										item.Name = name
									}
									if args, _ := fn["arguments"].(string); args != "" {
										item.Args += args
									}
								}
							}
						}
					}
				}
			}

			// Anthropic SSE delta
			if delta, ok := chunk["delta"].(map[string]any); ok {
				dType, _ := delta["type"].(string)
				if dType == "thinking_delta" {
					if th, _ := delta["thinking"].(string); th != "" {
						thoughtBuf.WriteString(th)
					}
				} else if dType == "text_delta" {
					if tx, _ := delta["text"].(string); tx != "" {
						textBuf.WriteString(tx)
					}
				}
			}
		}

		for _, idx := range openAIToolOrder {
			it := openAIToolArgs[idx]
			it.Args = prettyJSONIfValid(it.Args)
			toolCalls = append(toolCalls, *it)
		}
		thoughts = thoughtBuf.String()
		text = textBuf.String()
		return
	}

	// Case 2: Single JSON response (non-streaming or error)
	var obj map[string]any
	if json.Unmarshal([]byte(body), &obj) != nil {
		return "", "", nil, strings.TrimSpace(sliceHead(body, 2000)), usage
	}
	if inner, ok := obj["response"].(map[string]any); ok {
		obj = inner
	}
	extractUsageFromMap(obj, &usage)

	if errVal, ok := obj["error"]; ok {
		switch ev := errVal.(type) {
		case string:
			errMsg = ev
		case map[string]any:
			if m, _ := ev["message"].(string); m != "" {
				errMsg = m
			} else {
				b, _ := json.Marshal(ev)
				errMsg = string(b)
			}
		}
		return
	}

	if cands, ok := obj["candidates"].([]any); ok && len(cands) > 0 {
		if c0, ok := cands[0].(map[string]any); ok {
			if content, ok := c0["content"].(map[string]any); ok {
				turn := parseGeminiTurn("model", content["parts"])
				thoughts = turn.Thoughts
				text = turn.Text
				toolCalls = turn.ToolCalls
				return
			}
		}
	}

	if choices, ok := obj["choices"].([]any); ok && len(choices) > 0 {
		if ch0, ok := choices[0].(map[string]any); ok {
			if msg, ok := ch0["message"].(map[string]any); ok {
				text = extractFlexibleContent(msg["content"])
				thoughts, _ = msg["reasoning_content"].(string)
				if tcs, ok := msg["tool_calls"].([]any); ok {
					for _, tc := range tcs {
						if tcm, ok := tc.(map[string]any); ok {
							id, _ := tcm["id"].(string)
							fn, _ := tcm["function"].(map[string]any)
							name, _ := fn["name"].(string)
							args, _ := fn["arguments"].(string)
							toolCalls = append(toolCalls, ToolCallItem{ID: id, Name: name, Args: prettyJSONIfValid(args)})
						}
					}
				}
				return
			}
		}
	}

	if contentArr, ok := obj["content"].([]any); ok {
		var tParts, thParts []string
		for _, b := range contentArr {
			if bm, ok := b.(map[string]any); ok {
				switch bm["type"] {
				case "thinking":
					if th, _ := bm["thinking"].(string); th != "" {
						thParts = append(thParts, th)
					}
				case "tool_use":
					name, _ := bm["name"].(string)
					argsB, _ := json.MarshalIndent(bm["input"], "", "  ")
					toolCalls = append(toolCalls, ToolCallItem{Name: name, Args: string(argsB)})
				default:
					if tx, _ := bm["text"].(string); tx != "" {
						tParts = append(tParts, tx)
					}
				}
			}
		}
		thoughts = strings.Join(thParts, "\n")
		text = strings.Join(tParts, "\n")
	}
	return
}

func extractUsageFromMap(m map[string]any, u *TokenUsage) {
	if um, ok := m["usageMetadata"].(map[string]any); ok {
		if v, ok := toInt(um["promptTokenCount"]); ok && v > 0 {
			u.PromptTokens = v
		}
		if v, ok := toInt(um["candidatesTokenCount"]); ok && v > 0 {
			u.CompletionTokens = v
		}
		if v, ok := toInt(um["thoughtsTokenCount"]); ok && v > 0 {
			u.ThoughtTokens = v
		}
		if v, ok := toInt(um["totalTokenCount"]); ok && v > 0 {
			u.TotalTokens = v
		}
	}
	if uo, ok := m["usage"].(map[string]any); ok {
		if v, ok := toInt(uo["prompt_tokens"]); ok && v > 0 {
			u.PromptTokens = v
		}
		if v, ok := toInt(uo["input_tokens"]); ok && v > 0 {
			u.PromptTokens = v
		}
		if v, ok := toInt(uo["completion_tokens"]); ok && v > 0 {
			u.CompletionTokens = v
		}
		if v, ok := toInt(uo["output_tokens"]); ok && v > 0 {
			u.CompletionTokens = v
		}
		if v, ok := toInt(uo["total_tokens"]); ok && v > 0 {
			u.TotalTokens = v
		}
	}
	if u.TotalTokens == 0 && (u.PromptTokens > 0 || u.CompletionTokens > 0) {
		u.TotalTokens = u.PromptTokens + u.CompletionTokens + u.ThoughtTokens
	}
}

func extractHTTPBodyFromSection(section string) string {
	// In API RESPONSE, there is "Body:\n{...}". In RESPONSE, headers are followed by "\n\n" then body.
	if idx := strings.Index(section, "\nBody:\n"); idx >= 0 {
		return strings.TrimSpace(section[idx+len("\nBody:\n"):])
	}
	normalized := strings.ReplaceAll(section, "\r\n", "\n")
	normalized = strings.TrimPrefix(normalized, "=== RESPONSE ===\n")
	normalized = strings.TrimLeft(normalized, "\n")
	if idx := strings.Index(normalized, "\n\n"); idx >= 0 {
		return strings.TrimSpace(normalized[idx+2:])
	}
	return ""
}

func splitHeadSections(head string) (reqInfo map[string]string, lowerHeaders map[string]string, reqBodyHead string) {
	infoBlock := extractBetween(head, "=== REQUEST INFO ===", "=== HEADERS ===")
	headersBlock := extractBetween(head, "=== HEADERS ===", "=== REQUEST BODY ===")
	bodyIdx := strings.Index(head, "=== REQUEST BODY ===")
	if bodyIdx >= 0 {
		reqBodyHead = head[bodyIdx+len("=== REQUEST BODY ==="):]
	}
	reqInfo = parseKeyValueLines(infoBlock)
	lowerHeaders, _ = parseHeadersMap(headersBlock)
	return
}

func parseKeyValueLines(block string) map[string]string {
	out := make(map[string]string)
	for _, line := range strings.Split(block, "\n") {
		line = strings.TrimSpace(line)
		if idx := strings.IndexByte(line, ':'); idx > 0 {
			out[strings.TrimSpace(line[:idx])] = strings.TrimSpace(line[idx+1:])
		}
	}
	return out
}

func parseHeadersMap(block string) (lower map[string]string, original map[string]string) {
	lower = make(map[string]string)
	original = make(map[string]string)
	for _, line := range strings.Split(block, "\n") {
		line = strings.TrimSpace(line)
		if idx := strings.IndexByte(line, ':'); idx > 0 {
			k := strings.TrimSpace(line[:idx])
			v := strings.TrimSpace(line[idx+1:])
			lower[strings.ToLower(k)] = v
			original[k] = v
		}
	}
	return
}

func extractAPIKey(lowerHeaders map[string]string, rawURL string) string {
	for _, h := range []string{"x-goog-api-key", "x-api-key", "authorization"} {
		if v := strings.TrimSpace(lowerHeaders[h]); v != "" {
			if strings.HasPrefix(strings.ToLower(v), "bearer ") {
				v = strings.TrimSpace(v[7:])
			}
			return maskKeyIfNeeded(v)
		}
	}
	if u, err := url.Parse(rawURL); err == nil {
		if k := u.Query().Get("key"); k != "" {
			return maskKeyIfNeeded(k)
		}
	}
	return ""
}

func maskKeyIfNeeded(k string) string {
	if strings.Contains(k, "...") || len(k) <= 12 {
		return k
	}
	return k[:6] + "..." + k[len(k)-4:]
}

func extractClientIP(lowerHeaders map[string]string) string {
	if ip := strings.TrimSpace(lowerHeaders["cf-connecting-ip"]); ip != "" {
		return ip
	}
	if xff := strings.TrimSpace(lowerHeaders["x-forwarded-for"]); xff != "" {
		parts := strings.Split(xff, ",")
		return strings.TrimSpace(parts[0])
	}
	if rip := strings.TrimSpace(lowerHeaders["x-real-ip"]); rip != "" {
		return rip
	}
	return ""
}

func extractModelName(rawURL, bodyHead string) string {
	if m := reGeminiModelURL.FindStringSubmatch(rawURL); len(m) == 2 {
		return m[1]
	}
	if m := reJSONModel.FindStringSubmatch(bodyHead); len(m) == 2 {
		return m[1]
	}
	return ""
}

func extractGeminiPartsText(rawParts any) string {
	parts, _ := rawParts.([]any)
	var out []string
	for _, p := range parts {
		if pm, ok := p.(map[string]any); ok {
			if txt, _ := pm["text"].(string); txt != "" {
				out = append(out, txt)
			}
		}
	}
	return strings.Join(out, "\n")
}

func extractFlexibleContent(v any) string {
	switch c := v.(type) {
	case string:
		return c
	case []any:
		var out []string
		for _, item := range c {
			if im, ok := item.(map[string]any); ok {
				if txt, _ := im["text"].(string); txt != "" {
					out = append(out, txt)
				}
			}
		}
		return strings.Join(out, "\n")
	default:
		if v == nil {
			return ""
		}
		b, _ := json.Marshal(v)
		return string(b)
	}
}

func normalizeRole(r string) string {
	switch strings.ToLower(strings.TrimSpace(r)) {
	case "assistant", "model":
		return "model"
	case "tool", "function":
		return "tool"
	default:
		return "user"
	}
}

func prettyJSONIfValid(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	var v any
	if json.Unmarshal([]byte(s), &v) == nil {
		if b, err := json.MarshalIndent(v, "", "  "); err == nil {
			return string(b)
		}
	}
	return s
}

func extractBetween(s, startMarker, endMarker string) string {
	i := strings.Index(s, startMarker)
	if i < 0 {
		return ""
	}
	sub := s[i+len(startMarker):]
	if endMarker != "" {
		if j := strings.Index(sub, endMarker); j >= 0 {
			return sub[:j]
		}
	}
	return sub
}

func truncatePreview(s string, maxRunes int) string {
	s = strings.Join(strings.Fields(s), " ")
	r := []rune(s)
	if len(r) <= maxRunes {
		return s
	}
	return string(r[:maxRunes]) + "…"
}

func sliceHead(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}

func toInt(v any) (int, bool) {
	switch x := v.(type) {
	case float64:
		return int(x), true
	case int:
		return x, true
	}
	return 0, false
}

func ReadRawLogExcerpt(logsDir, id string, full bool) (string, error) {
	if err := validateLogID(id); err != nil {
		return "", err
	}
	p := filepath.Join(logsDir, id+".log")
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return "", err
	}
	const maxExcerpt = 512 * 1024
	if full || info.Size() <= maxExcerpt {
		b, errRead := io.ReadAll(io.LimitReader(f, 8*1024*1024))
		return string(b), errRead
	}
	head := make([]byte, maxExcerpt/2)
	tail := make([]byte, maxExcerpt/2)
	nh, _ := f.ReadAt(head, 0)
	nt, _ := f.ReadAt(tail, info.Size()-int64(len(tail)))
	return fmt.Sprintf("%s\n\n... [中間已省略 %d KB 原始內容，點擊「載入完整原始檔」可檢視全部] ...\n\n%s",
		string(head[:nh]), (info.Size()-maxExcerpt)/1024, string(tail[:nt])), nil
}
