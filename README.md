# CLIProxyAPI Request Viewer (`request-viewer`)

A native C-ABI plugin for **CLIProxyAPI v8+** that adds a clean, chat-style **Request / Response Log Viewer** and **Live OAuth Quota & API Key Traffic Monitor** directly inside the CLIProxyAPI Management Center.

> 專為 **CLIProxyAPI v8+** 打造的原生插件，直接在管理後台以聊天室排版即時檢視 Request 提問、模型思考過程、工具呼叫與 Response 回覆，並整合 OAuth 即時額度與 API Key 流量統計。

---

## Screenshots / 介面預覽

### Chat-Style Log Viewer (Dark Mode · English)
*Smart task grouping, collapsible Thinking blocks, Tool Calls & outputs, inline Safety Checks, GFM Markdown tables/code, date filter, and 50-item pagination.*

![Request Viewer Overview (Dark Mode)](docs/screenshots/overview-en-dark.png)

### Live OAuth Quotas & Local Traffic Breakdown
*Queries real-time 5h / 7d quotas for active **Antigravity**, **Claude**, and **Codex** OAuth accounts via Management API, while tracking **OAuth** vs **API Key / self-hosted** local log traffic separately.*

![Live OAuth Quota & Local Traffic Panel](docs/screenshots/quota-panel-en.png)

### Automatic Theme & Multi-Language Sync (Light Mode · 繁體中文)
*Automatically follows CLIProxyAPI Management Center's Light/Dark theme (`cli-proxy-theme`) and language (`en` / `zh-TW` / `zh-CN` via `cli-proxy-language`).*

![Request Viewer Overview (Light Mode, Traditional Chinese)](docs/screenshots/overview-zh-tw-light.png)

---

## Features / 核心功能

- **Chat-Style Request & Response Viewer**：Parses Gemini (`streamGenerateContent` / `generateContent`), OpenAI Chat Completions, OpenAI Responses, and Anthropic Messages logs into clean user prompts, collapsible thinking blocks, tool calls, tool results, and assistant replies.
- **Full GFM Markdown & Raw Inspection**：Renders tables, code blocks, and rich Markdown with one-click **Copy Markdown**, **Raw / Preview toggle**, and full **Raw Log** modal inspection.
- **Smart Task Grouping & Inline Safety Checks**：Each user prompt becomes a clean session card that automatically merges multi-step agent tool-call continuations, retries, and inline safety-rater checks (`🛡️ Safety Check`).
- **Live OAuth Quotas & Separated API Key Traffic**：Fetches real-time 5-hour and 7-day quota utilization (with reset timers) for active Antigravity, Claude, and Codex OAuth accounts, while separately summarizing local log traffic for OAuth and API-key / self-hosted providers.
- **Fast Pagination & Date Filter**：Loads the latest 50 sessions per batch with a **Load More (+50)** button and a zero-I/O **Date Filter** (`YYYY-MM-DD`) so large log directories stay fast and responsive.
- **Seamless Host Integration**：Automatically syncs Light/Dark theme and `en` / `zh-TW` / `zh-CN` localization directly with the CLIProxyAPI Management Center.
- **Zero-Polling WebSocket Live Push (+ HTTP Fallback)**：Uses Linux `inotify` + WebSocket (`/ws/request-viewer`) for instant live updates and relative timestamps, with automatic lightweight HTTP polling fallback when WebSocket is not proxied.
- **Zero External Go Dependencies**：Pure Go standard library (`CGO_ENABLED=1 -buildmode=c-shared`) with embedded UI assets and prebuilt binaries for all 6 platforms (`linux/darwin/windows` × `amd64/arm64`).

---

## Prerequisites / 前置需求

Enable request logging and plugins in your CLIProxyAPI `config.yaml`:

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

---

## Installation / 安裝方式

### Option 1: Official CLIProxyAPI Plugin Store (Recommended)

1. Open your CLIProxyAPI Management Center (`/management.html`).
2. Go to **Plugins ➔ Plugin Store**, search for **Request Viewer** (`request-viewer`), and click **Install**.
3. Ensure `request-log: true` and `plugins.enabled: true` are set in `config.yaml`, then restart CLIProxyAPI.
4. Click **Request Viewer** in the left navigation menu (or visit `/v0/resource/plugins/request-viewer/ui`).

### Option 2: Prebuilt Releases

Download the archive for your OS/architecture (`linux`, `darwin`, `windows` × `amd64`, `arm64`) from [GitHub Releases](https://github.com/sfhsu/cpa_request_viewer/releases), extract `request-viewer.so` (or `.dylib` / `.dll`) into your CLIProxyAPI `plugins/` directory, and restart CLIProxyAPI.

### Option 3: Build from Source

```bash
git clone https://github.com/sfhsu/cpa_request_viewer.git
cd cpa_request_viewer

# Linux (.so) / macOS (.dylib) / Windows (.dll)
CGO_ENABLED=1 go build -trimpath -buildmode=c-shared -o request-viewer.so .
```

Copy the compiled `request-viewer.so` (or `.dylib` / `.dll`) into your CLIProxyAPI `plugins/` directory and restart CLIProxyAPI.

---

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
