package main

import (
	"bufio"
	"crypto/rand"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const wsGUID = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"

var (
	ticketMu sync.Mutex
	tickets  = make(map[string]time.Time)

	globalHubMu   sync.Mutex
	globalHub     *wsHub
	wsListenAddr  = "127.0.0.1:8318"
)

func issueWSTicket() string {
	var raw [24]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return ""
	}
	tk := hex.EncodeToString(raw[:])
	now := time.Now()
	ticketMu.Lock()
	for k, exp := range tickets {
		if now.After(exp) {
			delete(tickets, k)
		}
	}
	tickets[tk] = now.Add(60 * time.Second)
	ticketMu.Unlock()
	return tk
}

func consumeWSTicket(tk string) bool {
	tk = strings.TrimSpace(tk)
	if tk == "" {
		return false
	}
	now := time.Now()
	ticketMu.Lock()
	defer ticketMu.Unlock()
	exp, ok := tickets[tk]
	if !ok {
		return false
	}
	delete(tickets, tk)
	return now.Before(exp)
}

type wsClient struct {
	conn    net.Conn
	writeMu sync.Mutex
	filter  LogFilter
	closed  bool
}

func (c *wsClient) sendJSON(v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return c.writeFrame(0x1, raw)
}

func (c *wsClient) writeFrame(opcode byte, payload []byte) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if c.closed {
		return errors.New("closed")
	}
	_ = c.conn.SetWriteDeadline(time.Now().Add(8 * time.Second))
	var hdr []byte
	hdr = append(hdr, 0x80|opcode)
	n := len(payload)
	switch {
	case n < 126:
		hdr = append(hdr, byte(n))
	case n <= 65535:
		hdr = append(hdr, 126, byte(n>>8), byte(n))
	default:
		hdr = append(hdr, 127)
		var b8 [8]byte
		binary.BigEndian.PutUint64(b8[:], uint64(n))
		hdr = append(hdr, b8[:]...)
	}
	if _, err := c.conn.Write(hdr); err != nil {
		return err
	}
	if n > 0 {
		if _, err := c.conn.Write(payload); err != nil {
			return err
		}
	}
	return nil
}

func (c *wsClient) closeConn() {
	c.writeMu.Lock()
	if !c.closed {
		c.closed = true
		_ = c.conn.Close()
	}
	c.writeMu.Unlock()
}

type wsHub struct {
	mu          sync.Mutex
	clients     map[*wsClient]struct{}
	knownLogIDs map[string]struct{}
	listenAddr  string
	port        int
	srv         *http.Server
	stopCh      chan struct{}
	pokeCh      chan struct{}
}

func setWSListenAddr(addr string) {
	globalHubMu.Lock()
	wsListenAddr = strings.TrimSpace(addr)
	globalHubMu.Unlock()
}

func ensureGlobalWSHub() *wsHub {
	globalHubMu.Lock()
	defer globalHubMu.Unlock()
	if wsListenAddr == "off" || wsListenAddr == "disabled" {
		return nil
	}
	if globalHub != nil {
		return globalHub
	}
	addr := wsListenAddr
	if addr == "" {
		addr = "127.0.0.1:8318"
	}
	h, _, _, err := startWSServerOn(addr, getLogsDir())
	if err == nil {
		globalHub = h
	}
	return globalHub
}

func pokeGlobalWSHub() {
	globalHubMu.Lock()
	h := globalHub
	globalHubMu.Unlock()
	if h != nil {
		h.poke()
	}
}

func stopGlobalWSHub() {
	globalHubMu.Lock()
	h := globalHub
	globalHub = nil
	globalHubMu.Unlock()
	if h != nil {
		h.stop()
	}
}

func startTestWSServer(logsDir string) (*wsHub, string, func(), error) {
	return startWSServerOn("127.0.0.1:0", logsDir)
}

func startWSServerOn(listenAddr string, logsDir string) (*wsHub, string, func(), error) {
	ln, err := net.Listen("tcp", listenAddr)
	if err != nil {
		return nil, "", nil, err
	}
	tcpAddr, _ := ln.Addr().(*net.TCPAddr)
	port := 0
	if tcpAddr != nil {
		port = tcpAddr.Port
	}

	h := &wsHub{
		clients:     make(map[*wsClient]struct{}),
		knownLogIDs: snapshotExistingLogIDs(logsDir),
		listenAddr:  ln.Addr().String(),
		port:        port,
		stopCh:      make(chan struct{}),
		pokeCh:      make(chan struct{}, 4),
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/ws", h.handleUpgrade)
	mux.HandleFunc("/ws/request-viewer", h.handleUpgrade)
	h.srv = &http.Server{Handler: mux}

	go func() {
		_ = h.srv.Serve(ln)
	}()
	go watchLogsDirectory(logsDir, h.stopCh, h.pokeCh, h.onFSChange)

	cleanup := func() {
		h.stop()
	}
	return h, ln.Addr().String(), cleanup, nil
}

func (h *wsHub) stop() {
	select {
	case <-h.stopCh:
		return
	default:
		close(h.stopCh)
	}
	if h.srv != nil {
		_ = h.srv.Close()
	}
	h.mu.Lock()
	for c := range h.clients {
		c.closeConn()
	}
	h.clients = make(map[*wsClient]struct{})
	h.mu.Unlock()
}

func (h *wsHub) poke() {
	if h == nil {
		return
	}
	select {
	case h.pokeCh <- struct{}{}:
	default:
	}
}

func snapshotExistingLogIDs(logsDir string) map[string]struct{} {
	out := make(map[string]struct{})
	entries, err := os.ReadDir(logsDir)
	if err != nil {
		return out
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if strings.HasSuffix(name, ".log") && name != "main.log" {
			out[strings.TrimSuffix(name, ".log")] = struct{}{}
		}
	}
	return out
}

func (h *wsHub) onFSChange(logsDir string) {
	entries, err := os.ReadDir(logsDir)
	if err != nil {
		return
	}

	var newIDs []string
	h.mu.Lock()
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if !strings.HasSuffix(name, ".log") || name == "main.log" {
			continue
		}
		id := strings.TrimSuffix(name, ".log")
		if _, seen := h.knownLogIDs[id]; !seen {
			info, errI := e.Info()
			if errI == nil && info.Size() > 0 {
				h.knownLogIDs[id] = struct{}{}
				newIDs = append(newIDs, id)
			}
		}
	}
	clients := make([]*wsClient, 0, len(h.clients))
	for c := range h.clients {
		clients = append(clients, c)
	}
	h.mu.Unlock()

	if len(newIDs) == 0 || len(clients) == 0 {
		return
	}

	for _, id := range newIDs {
		fullPath := filepath.Join(logsDir, id+".log")
		info, errStat := os.Stat(fullPath)
		if errStat != nil {
			continue
		}
		sum, errSum := getCachedOrExtractSummary(fullPath, id, info.Size(), info.ModTime())
		if errSum != nil {
			continue
		}
		for _, c := range clients {
			c.writeMu.Lock()
			flt := c.filter
			c.writeMu.Unlock()

			listResp, errList := ListLogSummaries(logsDir, flt)
			if errList != nil {
				continue
			}

			var matchedSession *SessionSummary
			for i := range listResp.Sessions {
				for _, lid := range listResp.Sessions[i].LogIDs {
					if lid == id {
						matchedSession = &listResp.Sessions[i]
						break
					}
				}
				if matchedSession != nil {
					break
				}
			}

			rawMatch := matchesFilter(sum, flt)
			if !rawMatch && matchedSession == nil {
				continue
			}

			payload := map[string]any{
				"type":           "log_added",
				"item":           sum,
				"rawMatched":     rawMatch,
				"total":          listResp.Total,
				"sessionTotal":   listResp.SessionTotal,
				"hasMore":        listResp.HasMore,
				"apiKeys":        listResp.APIKeys,
				"models":         listResp.Models,
				"availableDates": listResp.AvailableDates,
				"quota":          listResp.Quota,
			}
			if matchedSession != nil {
				payload["session"] = matchedSession
			}
			_ = c.sendJSON(payload)
		}
	}
}

func matchesFilter(sum LogSummary, filter LogFilter) bool {
	if filter.Date != "" && filter.Date != "all" {
		sumDate := ""
		if len(sum.Timestamp) >= 10 {
			sumDate = sum.Timestamp[:10]
		} else if m := reFilenameDate.FindStringSubmatch(sum.ID); len(m) == 2 {
			sumDate = m[1]
		}
		if sumDate != "" && sumDate != filter.Date {
			return false
		}
	}
	if filter.APIKey != "" && filter.APIKey != "all" && sum.APIKey != filter.APIKey {
		return false
	}
	if filter.Model != "" && filter.Model != "all" && sum.Model != filter.Model {
		return false
	}
	if filter.Status == "ok" && sum.IsError {
		return false
	}
	if filter.Status == "error" && !sum.IsError {
		return false
	}
	s := strings.ToLower(strings.TrimSpace(filter.Search))
	if s != "" {
		haystack := strings.ToLower(sum.ID + " " + sum.ClientIP + " " + sum.Model + " " + sum.APIKey + " " + sum.AccountLabel + " " + sum.UserPreview + " " + sum.ResponsePreview)
		if !strings.Contains(haystack, s) {
			return false
		}
	}
	return true
}

func (h *wsHub) handleUpgrade(w http.ResponseWriter, r *http.Request) {
	ticket := r.URL.Query().Get("ticket")
	if !consumeWSTicket(ticket) {
		http.Error(w, "unauthorized websocket ticket", http.StatusUnauthorized)
		return
	}
	if !strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
		http.Error(w, "upgrade required", http.StatusUpgradeRequired)
		return
	}
	wsKey := strings.TrimSpace(r.Header.Get("Sec-WebSocket-Key"))
	if wsKey == "" {
		http.Error(w, "missing Sec-WebSocket-Key", http.StatusBadRequest)
		return
	}
	hj, ok := w.(http.Hijacker)
	if !ok {
		http.Error(w, "hijacking unsupported", http.StatusInternalServerError)
		return
	}
	conn, rw, err := hj.Hijack()
	if err != nil {
		return
	}

	sum := sha1.Sum([]byte(wsKey + wsGUID))
	accept := base64.StdEncoding.EncodeToString(sum[:])

	resp := "HTTP/1.1 101 Switching Protocols\r\n" +
		"Upgrade: websocket\r\n" +
		"Connection: Upgrade\r\n" +
		"Sec-WebSocket-Accept: " + accept + "\r\n\r\n"
	if _, err := rw.WriteString(resp); err != nil {
		_ = conn.Close()
		return
	}
	if err := rw.Flush(); err != nil {
		_ = conn.Close()
		return
	}

	client := &wsClient{
		conn:   conn,
		filter: LogFilter{Limit: 400},
	}
	h.mu.Lock()
	h.clients[client] = struct{}{}
	h.mu.Unlock()

	defer func() {
		h.mu.Lock()
		delete(h.clients, client)
		h.mu.Unlock()
		client.closeConn()
	}()

	h.readLoop(client, rw.Reader)
}

func (h *wsHub) readLoop(c *wsClient, br *bufio.Reader) {
	for {
		_ = c.conn.SetReadDeadline(time.Now().Add(90 * time.Second))
		opcode, payload, err := readClientWSFrame(br)
		if err != nil {
			return
		}
		switch opcode {
		case 0x8: // Close
			_ = c.writeFrame(0x8, nil)
			return
		case 0x9: // Ping
			_ = c.writeFrame(0xA, payload)
		case 0xA: // Pong
			continue
		case 0x1: // Text JSON message
			h.handleClientMessage(c, payload)
		}
	}
}

func (h *wsHub) handleClientMessage(c *wsClient, payload []byte) {
	var msg struct {
		Type   string `json:"type"`
		ReqID  string `json:"reqId"`
		ID     string `json:"id"`
		Filter struct {
			APIKey string `json:"apiKey"`
			Model  string `json:"model"`
			Status string `json:"status"`
			Search string `json:"search"`
			Limit  int    `json:"limit"`
		} `json:"filter"`
	}
	if json.Unmarshal(payload, &msg) != nil {
		return
	}
	logsDir := getLogsDir()
	switch msg.Type {
	case "ping":
		_ = c.sendJSON(map[string]any{"type": "pong", "ts": time.Now().UnixMilli()})
	case "subscribe":
		flt := LogFilter{
			APIKey: msg.Filter.APIKey,
			Model:  msg.Filter.Model,
			Status: msg.Filter.Status,
			Search: msg.Filter.Search,
			Limit:  msg.Filter.Limit,
		}
		c.writeMu.Lock()
		c.filter = flt
		c.writeMu.Unlock()

		res, err := ListLogSummaries(logsDir, flt)
		if err != nil {
			_ = c.sendJSON(map[string]any{"type": "error", "message": err.Error()})
			return
		}
		_ = c.sendJSON(map[string]any{"type": "snapshot", "data": res})
	case "get_session":
		sessDetail, err := BuildSessionDetail(logsDir, msg.ID)
		if err != nil {
			_ = c.sendJSON(map[string]any{"type": "detail_error", "reqId": msg.ReqID, "message": err.Error()})
			return
		}
		_ = c.sendJSON(map[string]any{"type": "session", "reqId": msg.ReqID, "data": sessDetail})
	case "get_detail":
		detail, err := ParseLogDetail(logsDir, msg.ID)
		if err != nil {
			_ = c.sendJSON(map[string]any{"type": "detail_error", "reqId": msg.ReqID, "message": err.Error()})
			return
		}
		_ = c.sendJSON(map[string]any{"type": "detail", "reqId": msg.ReqID, "data": detail})
	}
}

func readClientWSFrame(br *bufio.Reader) (byte, []byte, error) {
	b0, err := br.ReadByte()
	if err != nil {
		return 0, nil, err
	}
	opcode := b0 & 0x0f
	b1, err := br.ReadByte()
	if err != nil {
		return 0, nil, err
	}
	masked := (b1 & 0x80) != 0
	length := int64(b1 & 0x7f)
	if length == 126 {
		var ext [2]byte
		if _, err := io.ReadFull(br, ext[:]); err != nil {
			return 0, nil, err
		}
		length = int64(binary.BigEndian.Uint16(ext[:]))
	} else if length == 127 {
		var ext [8]byte
		if _, err := io.ReadFull(br, ext[:]); err != nil {
			return 0, nil, err
		}
		length = int64(binary.BigEndian.Uint64(ext[:]))
	}
	if length > 2*1024*1024 {
		return 0, nil, errors.New("ws frame too large")
	}
	var maskKey [4]byte
	if masked {
		if _, err := io.ReadFull(br, maskKey[:]); err != nil {
			return 0, nil, err
		}
	}
	data := make([]byte, length)
	if length > 0 {
		if _, err := io.ReadFull(br, data); err != nil {
			return 0, nil, err
		}
		if masked {
			for i := range data {
				data[i] ^= maskKey[i%4]
			}
		}
	}
	return opcode, data, nil
}
