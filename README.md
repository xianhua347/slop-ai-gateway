# Slop Gateway

Go 模块化单体，把统一模型调用和 Agent 编排放在一个服务中。React + Ant Design 管理台由同一 HTTP 服务提供，SQLite 保存配置、租户密钥摘要、用量账本、调用日志和会话记忆。

## 本地启动

需要 Go 1.23+、支持 CGO 的 C 编译器，以及 Node.js 22.12+ 和 npm。SQLite 驱动自带 SQLite 源码，无需单独启动数据库。

```sh
npm ci --prefix web
npm run build --prefix web
go test ./...
go run ./cmd/gateway
```

在浏览器访问 `http://127.0.0.1:3000/`。首次启动会在 `data/admin.token` 创建管理员登录令牌，或使用启动前设置的 `GATEWAY_ADMIN_TOKEN`（至少 24 个字符）。`GET /healthz` 返回服务状态。前端开发时可另开终端执行 `npm run dev --prefix web`，Vite 会把 API 请求代理到 3000 端口。

1. 在「模型供应商」配置要使用的上游凭证，或在启动前注入下表中的环境变量。
2. 在「模型路由」设置业务别名，例如把 `assistant` 指向 `openai/gpt-4.1-mini`。
3. 在「租户与配额」创建租户，授权实际模型 ID，例如 `openai/gpt-4.1-mini`。Agent 工作流需要单独开启执行权限。
4. 在「虚拟密钥」签发业务密钥，将一次性显示的值安全保存到业务应用。管理令牌和业务密钥分别用于后台登录和模型调用。

```sh
curl -sS http://127.0.0.1:3000/v1/text \
  -H "Authorization: Bearer $VIRTUAL_KEY" \
  -H 'Content-Type: application/json' \
  -d '{"model":"assistant","prompt":"用一句话介绍 SQLite。"}'
```

## 协议和能力

| 模型前缀 | 上游文本协议 | 生图 | 环境变量 |
| --- | --- | --- | --- |
| `openai/` | Responses API，`/v1/responses` | Images API | `OPENAI_API_KEY` |
| `openai-chat/` | Chat Completions | Images API | `OPENAI_API_KEY` |
| `anthropic/` | Messages API | 返回能力错误 | `ANTHROPIC_API_KEY` |
| `gemini/` | generateContent / streamGenerateContent | Gemini 原生图像输出、Imagen predict | `GEMINI_API_KEY` |
| `qwen/` | DashScope 原生 text-generation | 同步 multimodal-generation 生图模型 | `DASHSCOPE_API_KEY` 或 `ALY_API_KEY` |

文本适配器转换系统指令、历史消息、工具定义、调用结果和用量，并解析上游 SSE。具体模型支持的参数、账号区域、结构化输出和生图权限取决于厂商。千问默认使用北京站点。OpenAI 图片尺寸使用像素尺寸，Gemini 使用宽高比，千问遵循模型原生尺寸格式。

## Go 调用 API

业务代码导入 `github.com/xianhua347/slop-ai-gateway/gateway`。默认客户端读取上游环境变量。需要在进程内复用租户策略、别名或自定义 Provider 时，通过 `gateway.WithClient(ctx, gateway.New(cfg))` 注入。HTTP 服务会自动注入由 SQLite 配置构造的客户端。

```go
ctx := gateway.WithMetadata(context.Background(), gateway.Metadata{
    TenantID: "research", RequestID: "job-42",
})
req := gateway.TextRequest{Model: "openai/gpt-4.1-mini", Prompt: "解释模型路由"}
text, err := gateway.GenerateText(ctx, req)
```

`Messages` 支持历史消息。同时提供 `Prompt` 时，它会作为最后一条用户消息追加。默认最多生成 1024 个 Token。流为惰性、一次性迭代器。选择 `Text()` 或 `Events()` 消费同一次调用，提前退出会关闭上游响应体。

```go
for event, err := range gateway.StreamText(ctx, req).Events() {
    if err != nil { return err }
    switch event.Type {
    case "text": fmt.Print(event.Text)
    case "tool_call": log.Print(event.Call.Name)
    case "usage": log.Print(event.Usage)
    }
}
```

事件包含 `reasoning`（上游公开的推理摘要或思考片段）、`text`、`tool_call`、`tool_result`、`step_start` 和 `usage`。`ProviderOptions` 使用原生参数名，例如 Responses 的 `previous_response_id`、Anthropic 的 `thinking` 和 Gemini 的 `thinkingConfig`。路由、工具和输出上限由统一请求管理。多租户 HTTP 接口仅接受受支持的调优选项。

```go
type Summary struct {
    Title string   `json:"title" description:"简短标题"`
    Tags  []string `json:"tags,omitempty"`
}
summary, err := gateway.GenerateObject[Summary](ctx, gateway.TextRequest{
    Model: "gemini/gemini-2.5-flash", Prompt: "为 AI 网关生成标题和标签",
})

type CountInput struct { Text string `json:"text"` }
count, err := gateway.NewTool("count_runes", "统计字符数",
    func(ctx context.Context, in CountInput) (int, error) {
        return utf8.RuneCountInString(in.Text), nil
    })
if err != nil { return err }
reply, err := gateway.GenerateText(ctx, gateway.TextRequest{
    Model: "openai/gpt-4.1-mini", Prompt: "用工具统计‘你好’的字符数",
    Tools: []gateway.Tool{count}, MaxSteps: 3,
})
images, err := gateway.GenerateImage(ctx, gateway.ImageRequest{
    Model: "openai/gpt-image-1", Prompt: "白底上的蓝色圆形",
})
```

结构化输出根据 Go 类型、`json` 和 `description` 标签生成 Schema，校验必填项、额外字段与类型后返回 `T`。支持基础类型、嵌套结构体和数组或切片。递归类型和嵌入字段会返回错误。千问使用 JSON 模式与本地校验。工具默认只返回待处理调用，设置 `MaxSteps > 1` 开启执行循环，每个模型步骤都会重新检查配额。

## Agent 与管理接口

`agent.Workflow` 按定义顺序在具名 Agent 之间交接结果。每个节点可以设置模型、指令、工具与步数。`agent.MCPTools` 通过 Streamable HTTP 完成 MCP 握手、发现工具与执行。后台可以为节点绑定受信任的 MCP 服务。相同租户与会话 ID 共享记忆，默认保留最近 32 条消息，按版本写入，避免并发覆盖。完整工作流成功后提交记忆。SDK 提供内存实现和 `Memory` 接口，服务使用 SQLite。

| 业务接口 | 响应 |
| --- | --- |
| `POST /v1/text` | 文本、工具调用和用量 |
| `POST /v1/text/stream` | 逐事件 SSE |
| `POST /v1/images` | URL 或 Base64 图像数组 |
| `POST /v1/agents/run` | 输入 `{"session":"s1","prompt":"..."}`，输出节点、工具与模型事件 |

`/admin/api/` 提供管理台接口。控制台可查看流量趋势和调用明细，配置凭证、模型别名、租户限额、虚拟密钥、缓存和 Agent 顺序。配置修改带版本检查，新请求立即使用新配置。日志记录请求 ID、租户、模型、Agent、耗时、Token、缓存命中、估算费用与状态。会话记忆会存储对话文本。

## 计量与存储

- Token 限流使用分钟窗口。每次上游调用前按输入字节估算与最大输出量预留配额，完成后按上游用量结算。缺失用量、中途断流或进程中断时保留预估。流式与非流式工具调用共用账本。
- 成本以 USD 估算，租户可设置输入、输出及每张图像的价格。预算为累计预算。单价由管理员提供，模型实际账单以厂商为准。
- 缓存默认关闭。开启后，进程内最多保留 256 条带 TTL 的文本响应。缓存按租户和请求内容隔离，命中时不产生上游费用。
- `GATEWAY_DATA` 指定数据目录（默认 `data/`）。管理台输入的上游凭证使用 AES-GCM 加密，`vault.key` 与数据库需要一同备份。签发的业务密钥仅保存 SHA-256 摘要。环境变量凭证在进程启动时读取。
- `GATEWAY_ADDR` 默认 `127.0.0.1:3000`。`GATEWAY_WEB_DIR` 默认 `web/dist`。`GATEWAY_CONFIG` 可提供首次建库用的 JSON 配置，已有数据库继续使用已保存的配置。

## 验证

```sh
go vet ./...
go test -race ./...
npm ci --prefix web && npm run build --prefix web
```

默认测试使用本地 HTTP 上游覆盖五种文本路径、流式工具往返、图片响应、MCP、租户隔离、预算、缓存、后台鉴权与重启恢复。真实上游测试单独启用，会使用账号额度。

```sh
SLOP_TEST_LIVE=1 go test -count=1 -v ./integration -run TestLiveText
SLOP_TEST_IMAGE_MODEL=openai/gpt-image-1 go test -count=1 -v ./integration -run TestLiveImage
```

第一版面向单实例。缓存与正在运行的 Agent 不跨进程恢复，SQLite 会保留已完成的会话和账本。当前编排支持顺序交接和有界工具循环。
