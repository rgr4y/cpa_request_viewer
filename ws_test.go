package main

import (
	"bufio"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestTicketSingleUse(t *testing.T) {
	tk := issueWSTicket()
	if tk == "" {
		t.Fatal("expected non-empty ticket")
	}
	if !consumeWSTicket(tk) {
		t.Fatal("expected first consumeWSTicket to succeed")
	}
	if consumeWSTicket(tk) {
		t.Fatal("expected replay consumeWSTicket to fail")
	}
	if consumeWSTicket("invalid-ticket") {
		t.Fatal("expected invalid ticket to fail")
	}
}

func TestWebSocketBidirectionalAndLiveLogPush(t *testing.T) {
	dir := t.TempDir()
	setLogsDir(dir)

	fixedGemini := strings.Replace(sampleGeminiStreamLog, `}]},"finishReason":"STOP"]`, `}]},"finishReason":"STOP"}]`, 1)
	logID1 := "v1beta-models-gemini-4-neon-2026-11-30T100238-3c1cdbb3"
	if err := os.WriteFile(filepath.Join(dir, logID1+".log"), []byte(fixedGemini), 0644); err != nil {
		t.Fatal(err)
	}

	hub, addr, cleanup, err := startTestWSServer(dir)
	if err != nil {
		t.Fatalf("startTestWSServer failed: %v", err)
	}
	defer cleanup()
	_ = hub

	// 1. Unauthorized connection without valid ticket must get 401
	connBad, err := net.DialTimeout("tcp", addr, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = connBad.Write([]byte("GET /ws?ticket=bad HTTP/1.1\r\nHost: " + addr + "\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\nSec-WebSocket-Version: 13\r\n\r\n"))
	brBad := bufio.NewReader(connBad)
	statusLine, _ := brBad.ReadString('\n')
	_ = connBad.Close()
	if !strings.Contains(statusLine, "401") {
		t.Fatalf("expected 401 for bad ticket, got %q", statusLine)
	}

	// 2. Valid ticket upgrades to 101 Switching Protocols
	ticket := issueWSTicket()
	conn, br := dialTestWS(t, addr, "/ws/request-viewer?ticket="+ticket)
	defer conn.Close()

	// Send subscribe message (masked client frame per RFC 6455)
	sendMaskedWSFrame(t, conn, `{"type":"subscribe","filter":{"limit":50}}`)
	msg1 := readServerWSFrame(t, br)
	if !strings.Contains(msg1, `"type":"snapshot"`) || !strings.Contains(msg1, "3c1cdbb3") {
		t.Fatalf("expected snapshot with 3c1cdbb3, got %s", msg1)
	}

	// 3. Request detail & merged session over WebSocket bidirectional channel
	sendMaskedWSFrame(t, conn, `{"type":"get_detail","reqId":"r1","id":"`+logID1+`"}`)
	msg2 := readServerWSFrame(t, br)
	if !strings.Contains(msg2, `"type":"detail"`) || !strings.Contains(msg2, "請幫我檢查 bootargs") {
		t.Fatalf("expected detail response over WS, got %s", msg2)
	}

	var snapEnv struct {
		Data LogListResponse `json:"data"`
	}
	_ = json.Unmarshal([]byte(msg1), &snapEnv)
	if len(snapEnv.Data.Sessions) == 0 {
		t.Fatalf("expected sessions in WS snapshot")
	}
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	sendMaskedWSFrame(t, conn, `{"type":"get_session","reqId":"s1","id":"`+snapEnv.Data.Sessions[0].SessionID+`"}`)
	msgSess := readServerWSFrame(t, br)
	if !strings.Contains(msgSess, `"type":"session"`) || !strings.Contains(msgSess, `"timeline"`) {
		t.Fatalf("expected session timeline response over WS, got %s", msgSess)
	}

	// 4. Write a brand-new .log file -> server MUST push log_added (with session summary) automatically without client polling!
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	logID2 := "v1-chat-completions-2026-11-30T110500-99887766"
	if err := os.WriteFile(filepath.Join(dir, logID2+".log"), []byte(sampleOpenAIStreamLog), 0644); err != nil {
		t.Fatal(err)
	}
	msgPush := readServerWSFrame(t, br)
	if !strings.Contains(msgPush, `"type":"log_added"`) || !strings.Contains(msgPush, "99887766") || !strings.Contains(msgPush, `"session"`) {
		t.Fatalf("expected automatic log_added push with session summary for 99887766, got %s", msgPush)
	}
}

func dialTestWS(t *testing.T, addr, path string) (net.Conn, *bufio.Reader) {
	t.Helper()
	conn, err := net.DialTimeout("tcp", addr, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	keyBytes := make([]byte, 16)
	_, _ = rand.Read(keyBytes)
	wsKey := base64.StdEncoding.EncodeToString(keyBytes)
	req := "GET " + path + " HTTP/1.1\r\n" +
		"Host: " + addr + "\r\n" +
		"Upgrade: websocket\r\n" +
		"Connection: Upgrade\r\n" +
		"Sec-WebSocket-Key: " + wsKey + "\r\n" +
		"Sec-WebSocket-Version: 13\r\n\r\n"
	if _, err := conn.Write([]byte(req)); err != nil {
		t.Fatal(err)
	}
	br := bufio.NewReader(conn)
	status, err := br.ReadString('\n')
	if err != nil || !strings.Contains(status, "101") {
		t.Fatalf("WS handshake failed: %q err=%v", status, err)
	}
	for {
		line, err := br.ReadString('\n')
		if err != nil || line == "\r\n" {
			break
		}
	}
	return conn, br
}

func sendMaskedWSFrame(t *testing.T, w io.Writer, text string) {
	t.Helper()
	payload := []byte(text)
	var hdr []byte
	hdr = append(hdr, 0x81) // FIN + Text opcode
	n := len(payload)
	switch {
	case n < 126:
		hdr = append(hdr, byte(0x80|n))
	case n <= 65535:
		hdr = append(hdr, 0x80|126, byte(n>>8), byte(n))
	default:
		hdr = append(hdr, 0x80|127)
		var b8 [8]byte
		binary.BigEndian.PutUint64(b8[:], uint64(n))
		hdr = append(hdr, b8[:]...)
	}
	mask := []byte{0x12, 0x34, 0x56, 0x78}
	hdr = append(hdr, mask...)
	masked := make([]byte, n)
	for i := range payload {
		masked[i] = payload[i] ^ mask[i%4]
	}
	if _, err := w.Write(append(hdr, masked...)); err != nil {
		t.Fatal(err)
	}
}

func readServerWSFrame(t *testing.T, br *bufio.Reader) string {
	t.Helper()
	b0, err := br.ReadByte()
	if err != nil {
		t.Fatalf("read ws opcode failed: %v", err)
	}
	_ = b0
	b1, err := br.ReadByte()
	if err != nil {
		t.Fatalf("read ws len failed: %v", err)
	}
	length := int64(b1 & 0x7f)
	if length == 126 {
		var ext [2]byte
		if _, err := io.ReadFull(br, ext[:]); err != nil {
			t.Fatal(err)
		}
		length = int64(binary.BigEndian.Uint16(ext[:]))
	} else if length == 127 {
		var ext [8]byte
		if _, err := io.ReadFull(br, ext[:]); err != nil {
			t.Fatal(err)
		}
		length = int64(binary.BigEndian.Uint64(ext[:]))
	}
	data := make([]byte, length)
	if _, err := io.ReadFull(br, data); err != nil {
		t.Fatal(err)
	}
	// Validate valid JSON
	var tmp map[string]any
	if err := json.Unmarshal(data, &tmp); err != nil {
		t.Fatalf("invalid ws JSON frame: %v (%s)", err, string(data))
	}
	return string(data)
}
