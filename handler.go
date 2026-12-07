package main

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
)

//go:embed ui.html
var rawUIHTML []byte

//go:embed marked.min.js
var embeddedMarkedJS []byte

var embeddedUIHTML = bytes.Replace(rawUIHTML, []byte("/*__MARKED_JS__*/"), embeddedMarkedJS, 1)

var (
	logsDirMu     sync.RWMutex
	activeLogsDir = defaultLogsDir()
)

func defaultLogsDir() string {
	if st, err := os.Stat("/CLIProxyAPI/logs"); err == nil && st.IsDir() {
		return "/CLIProxyAPI/logs"
	}
	return "logs"
}

func setLogsDir(dir string) {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return
	}
	logsDirMu.Lock()
	activeLogsDir = dir
	logsDirMu.Unlock()
}

func getLogsDir() string {
	logsDirMu.RLock()
	defer logsDirMu.RUnlock()
	return activeLogsDir
}

type envelope struct {
	OK     bool            `json:"ok"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  *envelopeError  `json:"error,omitempty"`
}

type envelopeError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

type rpcConfigField struct {
	Name        string `json:"Name"`
	Type        string `json:"Type"`
	Default     any    `json:"Default"`
	Description string `json:"Description"`
}

type rpcMetadata struct {
	Name             string           `json:"Name"`
	Version          string           `json:"Version"`
	Author           string           `json:"Author"`
	GitHubRepository string           `json:"GitHubRepository"`
	Logo             string           `json:"Logo"`
	ConfigFields     []rpcConfigField `json:"ConfigFields"`
}

type rpcRegistrationResp struct {
	SchemaVersion uint32          `json:"schema_version"`
	Metadata      rpcMetadata     `json:"metadata"`
	Capabilities  map[string]bool `json:"capabilities"`
}

type rpcRoute struct {
	Method      string `json:"Method,omitempty"`
	Path        string `json:"Path"`
	Menu        string `json:"Menu,omitempty"`
	Description string `json:"Description,omitempty"`
}

type rpcManagementRegisterResp struct {
	Routes    []rpcRoute `json:"routes,omitempty"`
	Resources []rpcRoute `json:"resources,omitempty"`
}

type rpcManagementReq struct {
	Method  string      `json:"Method"`
	Path    string      `json:"Path"`
	Headers http.Header `json:"Headers"`
	Query   url.Values  `json:"Query"`
	Body    []byte      `json:"Body"`
}

type rpcManagementResp struct {
	StatusCode int         `json:"StatusCode"`
	Headers    http.Header `json:"Headers"`
	Body       []byte      `json:"Body"`
}

const pluginLogoDataURI = "data:image/svg+xml;utf8,%3Csvg xmlns='http://www.w3.org/2000/svg' viewBox='0 0 64 64'%3E%3Crect width='64' height='64' rx='14' fill='%232563eb'/%3E%3Cpath d='M16 20h32a4 4 0 0 1 4 4v18a4 4 0 0 1-4 4H28l-10 8v-8h-2a4 4 0 0 1-4-4V24a4 4 0 0 1 4-4z' fill='%23ffffff'/%3E%3Crect x='22' y='28' width='20' height='3' rx='1.5' fill='%232563eb'/%3E%3Crect x='22' y='35' width='14' height='3' rx='1.5' fill='%232563eb'/%3E%3C/svg%3E"

var pluginVersion = "1.0.0"

func buildRegistration() ([]byte, error) {
	reg := rpcRegistrationResp{
		SchemaVersion: 6,
		Metadata: rpcMetadata{
			Name:             "request-viewer",
			Version:          pluginVersion,
			Author:           "sfhsu",
			GitHubRepository: "https://github.com/rgr4y/cpa_request_viewer",
			Logo:             pluginLogoDataURI,
			ConfigFields: []rpcConfigField{
				{
					Name:        "logs-dir",
					Type:        "string",
					Default:     "/CLIProxyAPI/logs",
					Description: "Request log directory path (defaults to /CLIProxyAPI/logs if present, otherwise ./logs)",
				},
				{
					Name:        "ws-listen",
					Type:        "string",
					Default:     "127.0.0.1:8318",
					Description: "Optional WebSocket push server address (set 0.0.0.0:8318 in Docker or 'off' to disable)",
				},
			},
		},
		Capabilities: map[string]bool{
			"management_api":           true,
			"request_lifecycle_plugin": true,
		},
	}
	raw, err := json.Marshal(reg)
	if err != nil {
		return nil, err
	}
	return json.Marshal(envelope{OK: true, Result: raw})
}

func handleRPCMethod(method string, reqPayload []byte) ([]byte, error) {
	switch method {
	case "plugin.register", "plugin.reconfigure":
		maybeUpdateConfigFromLifecycle(reqPayload)
		return buildRegistration()
	case "plugin.quiesce", "plugin.shutdown":
		stopGlobalWSHub()
		return json.Marshal(envelope{OK: true, Result: json.RawMessage(`{}`)})
	case "request.complete":
		pokeGlobalWSHub()
		return json.Marshal(envelope{OK: true, Result: json.RawMessage(`{}`)})
	case "management.register":
		ensureGlobalWSHub()
		resp := rpcManagementRegisterResp{
			Resources: []rpcRoute{
				{
					Path:        "/ui",
					Menu:        "Request Viewer",
					Description: "Real-time chat-style viewer for API key requests, tool calls, and model responses",
				},
			},
			Routes: []rpcRoute{
				{Method: http.MethodPost, Path: "/plugins/request-viewer/ws-ticket"},
				{Method: http.MethodGet, Path: "/plugins/request-viewer/logs"},
				{Method: http.MethodGet, Path: "/plugins/request-viewer/session"},
				{Method: http.MethodGet, Path: "/plugins/request-viewer/detail"},
				{Method: http.MethodGet, Path: "/plugins/request-viewer/raw"},
			},
		}
		raw, err := json.Marshal(resp)
		if err != nil {
			return nil, err
		}
		return json.Marshal(envelope{OK: true, Result: raw})
	case "management.handle":
		var mReq rpcManagementReq
		if len(reqPayload) > 0 {
			if err := json.Unmarshal(reqPayload, &mReq); err != nil {
				return errorEnvelope("bad_request", err.Error()), nil
			}
		}
		mResp := dispatchManagementHTTP(mReq)
		raw, err := json.Marshal(mResp)
		if err != nil {
			return nil, err
		}
		return json.Marshal(envelope{OK: true, Result: raw})
	default:
		return errorEnvelope("unknown_method", "unknown method: "+method), nil
	}
}

func maybeUpdateConfigFromLifecycle(reqPayload []byte) {
	if len(reqPayload) == 0 {
		return
	}
	var lc struct {
		ConfigYAML []byte `json:"config_yaml"`
	}
	if json.Unmarshal(reqPayload, &lc) != nil || len(lc.ConfigYAML) == 0 {
		return
	}
	for _, line := range strings.Split(string(lc.ConfigYAML), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "logs-dir:") {
			val := strings.Trim(strings.TrimSpace(strings.TrimPrefix(line, "logs-dir:")), `"'`)
			if val != "" {
				setLogsDir(val)
			}
		}
		if strings.HasPrefix(line, "ws-listen:") {
			val := strings.Trim(strings.TrimSpace(strings.TrimPrefix(line, "ws-listen:")), `"'`)
			if val != "" {
				setWSListenAddr(val)
			}
		}
	}
}

func dispatchManagementHTTP(req rpcManagementReq) rpcManagementResp {
	p := req.Path
	switch {
	case strings.HasSuffix(p, "/ui"):
		return rpcManagementResp{
			StatusCode: http.StatusOK,
			Headers: http.Header{
				"Content-Type":  []string{"text/html; charset=utf-8"},
				"Cache-Control": []string{"no-store"},
			},
			Body: embeddedUIHTML,
		}
	case strings.HasSuffix(p, "/plugins/request-viewer/ws-ticket"):
		h := ensureGlobalWSHub()
		if h == nil {
			return jsonErrorResp(http.StatusServiceUnavailable, "websocket push server disabled")
		}
		tk := issueWSTicket()
		return jsonOKResp(map[string]any{
			"ticket": tk,
			"wsPort": h.port,
		})
	case strings.HasSuffix(p, "/plugins/request-viewer/logs"):
		limit, _ := strconv.Atoi(req.Query.Get("limit"))
		res, err := ListLogSummaries(getLogsDir(), LogFilter{
			APIKey: req.Query.Get("apiKey"),
			Model:  req.Query.Get("model"),
			Status: req.Query.Get("status"),
			Date:   req.Query.Get("date"),
			Search: req.Query.Get("search"),
			Limit:  limit,
		})
		if err != nil {
			return jsonErrorResp(http.StatusInternalServerError, err.Error())
		}
		return jsonOKResp(res)
	case strings.HasSuffix(p, "/plugins/request-viewer/session"):
		id := req.Query.Get("id")
		sessDetail, err := BuildSessionDetail(getLogsDir(), id)
		if err != nil {
			return jsonErrorResp(http.StatusNotFound, err.Error())
		}
		return jsonOKResp(sessDetail)
	case strings.HasSuffix(p, "/plugins/request-viewer/detail"):
		id := req.Query.Get("id")
		detail, err := ParseLogDetail(getLogsDir(), id)
		if err != nil {
			return jsonErrorResp(http.StatusNotFound, err.Error())
		}
		return jsonOKResp(detail)
	case strings.HasSuffix(p, "/plugins/request-viewer/raw"):
		id := req.Query.Get("id")
		full := req.Query.Get("full") == "1"
		rawText, err := ReadRawLogExcerpt(getLogsDir(), id, full)
		if err != nil {
			return jsonErrorResp(http.StatusNotFound, err.Error())
		}
		return rpcManagementResp{
			StatusCode: http.StatusOK,
			Headers:    http.Header{"Content-Type": []string{"text/plain; charset=utf-8"}},
			Body:       []byte(rawText),
		}
	default:
		return jsonErrorResp(http.StatusNotFound, "route not found: "+p)
	}
}

func jsonOKResp(v any) rpcManagementResp {
	b, _ := json.Marshal(v)
	return rpcManagementResp{
		StatusCode: http.StatusOK,
		Headers:    http.Header{"Content-Type": []string{"application/json; charset=utf-8"}},
		Body:       b,
	}
}

func jsonErrorResp(status int, msg string) rpcManagementResp {
	b, _ := json.Marshal(map[string]string{"error": msg})
	return rpcManagementResp{
		StatusCode: status,
		Headers:    http.Header{"Content-Type": []string{"application/json; charset=utf-8"}},
		Body:       b,
	}
}

func errorEnvelope(code, message string) []byte {
	raw, _ := json.Marshal(envelope{OK: false, Error: &envelopeError{Code: code, Message: message}})
	return raw
}
