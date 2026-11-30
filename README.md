# CLIProxyAPI Request Viewer (`request-viewer`)

A native C-ABI plugin for **CLIProxyAPI v8+** that adds a clean, chat-style **Request / Response Log Viewer** directly inside the CLIProxyAPI Management Center.

> 專為 **CLIProxyAPI v8+** 打造的原生插件，在管理後台直接以聊天室排版即時檢視透過 API Key 發送的 Request 提問、工具呼叫與模型 Response 回覆。

## Features / 核心功能

- **Chat-Style Request & Response Viewer**：Parses Gemini (`streamGenerateContent` / `generateContent`), OpenAI Chat Completions, Anthropic Messages, and OpenAI Responses logs into clean user prompts, thinking blocks, tool calls, tool results, and assistant replies.
- **Full GFM Markdown & Raw Copy**：Renders tables, code blocks, and rich Markdown with one-click **Copy Raw Markdown** (`📋 複製純 Markdown`) and raw/preview toggle.
- **Smart Task Grouping & Inline Safety Checks**：Each manual user prompt becomes its own card while automatically merging agent tool-call continuations, system forwarded messages (`<SYSTEM_MESSAGE>`), retries, and inline Antigravity/Jetski Safety Rater checks (`🛡️ 安全審查`). Switch anytime between **Merged Tasks** and **Raw Per-Request** modes.
- **Day Grouping & 5h / 7d Quota Estimation**：Organizes logs by date with expand/collapse controls and estimates rolling 5-hour and 7-day weighted quota usage per account/key/model.
- **Zero-Polling WebSocket Live Push (+ HTTP Fallback)**：Uses Linux `inotify` + WebSocket (`/ws/request-viewer`) for instant two-stage entry animations, session-only red `NEW` badges, and `< 12h` relative timestamps — and automatically falls back to lightweight HTTP polling when WebSocket is not proxied.
- **Zero External Go Dependencies**：Pure Go standard library (`CGO_ENABLED=1 -buildmode=c-shared`) with embedded UI assets.

## Prerequisites / 前置需求

Enable request logging in your CLIProxyAPI `config.yaml`:

```yaml
request-log: true
logs-max-total-size-mb: 2048

plugins:
  enabled: true
  dir: "plugins"
  configs:
    request-viewer:
      enabled: true
      # Optional: override log directory path
      # logs-dir: "/CLIProxyAPI/logs"
      # Optional: WebSocket push address (default: 127.0.0.1:8318; set "0.0.0.0:8318" in Docker or "off" to disable)
      # ws-listen: "127.0.0.1:8318"
```

## Installation / 安裝方式

### Option 1: Official CLIProxyAPI Plugin Store (Recommended)

1. Open your CLIProxyAPI Management Center (`/management.html`).
2. Go to **Plugins ➔ Plugin Store**, search for **Request Viewer** (`request-viewer`), and click **Install**.
3. Enable `request-log: true` and `plugins.enabled: true` in `config.yaml`, then restart CLIProxyAPI.
4. Click **對話紀錄檢視** in the left navigation menu (or visit `/v0/resource/plugins/request-viewer/ui`).

### Option 2: Build from Source

```bash
git clone https://github.com/sfhsu/cpa_request_viewer.git
cd cpa_request_viewer

# Linux (.so) / macOS (.dylib) / Windows (.dll)
CGO_ENABLED=1 go build -trimpath -buildmode=c-shared -o request-viewer.so .
```

Copy the compiled `request-viewer.so` (or `.dylib` / `.dll`) into your CLIProxyAPI `plugins/` directory and restart CLIProxyAPI.

## Optional: Reverse Proxy for Real-Time WebSocket Push

The plugin works out of the box over standard HTTP. If you deploy CLIProxyAPI behind Nginx / Caddy / Cloudflare Tunnel and want zero-polling WebSocket live push, set `ws-listen: "0.0.0.0:8318"` (in Docker) and route `/ws/request-viewer` to port `8318`:

```nginx
location /ws/request-viewer {
    proxy_pass http://127.0.0.1:8318/ws/request-viewer;
    proxy_http_version 1.1;
    proxy_set_header Upgrade $http_upgrade;
    proxy_set_header Connection "upgrade";
    proxy_read_timeout 3600s;
}
```

## Testing / 執行測試

```bash
go test -v ./...
```

## License

[MIT](LICENSE) © 2026 sfhsu
