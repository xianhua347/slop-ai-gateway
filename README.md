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

文本适配器转换系统指令、历史消息、工具定义、调用结果和用量，并解析上游 SSE。具体模型支持的参数、账号区域、结构化输出和生图权限取决于厂商。千问默认使用北京站点。调用 `qwen/qwen3.8-flash` 时，网关使用 DashScope 原生 multimodal-generation 端点，支持普通文本和 SSE 流式输出。OpenAI 图片尺寸使用像素尺寸，Gemini 使用宽高比，千问遵循模型原生尺寸格式。

## Go 调用 API

业务代码导入 `github.com/xianhua347/slop-ai-gateway/ai`。在 HTTP 服务内沿用已鉴权的请求上下文。独立任务可以通过 `ai.WithMetadata` 传递租户和请求 ID；租户权限由注入的网关客户端执行。默认客户端读取上游环境变量。服务启动时使用 `gateway.WithClient(ctx, gateway.New(cfg))` 注入模型路由、租户策略和计费存储。

```go
ctx := ai.WithMetadata(context.Background(), ai.Metadata{
    TenantID: "research", RequestID: "job-42",
})
req := ai.TextRequest{Model: "openai/gpt-4.1-mini", Prompt: "解释模型路由"}
text, err := ai.GenerateText(ctx, req)
```

`Messages` 支持历史消息。同时提供 `Prompt` 时，它会作为最后一条用户消息追加。默认最多生成 1024 个 Token。流为惰性、一次性迭代器。选择 `Text()` 或 `Events()` 消费同一次调用，提前退出会关闭上游响应体。

```go
for event, err := range ai.StreamText(ctx, req).Events() {
    if err != nil { return err }
    switch event.Type {
    case "text": fmt.Print(event.Text)
    case "tool_call": log.Print(event.Call.Name)
    case "usage": log.Print(event.Usage)
    }
}
```

网关返回 `reasoning`、`text`、`tool_call` 和 `usage` 事件。Agent 执行工具后还会产生 `tool_result` 和 `step_start`。`ProviderOptions` 使用原生参数名，例如 Responses 的 `previous_response_id`、Anthropic 的 `thinking` 和 Gemini 的 `thinkingConfig`。路由、工具和输出上限由统一请求管理。多租户 HTTP 接口仅接受受支持的调优选项。

```go
type Summary struct {
    Title string   `json:"title" description:"简短标题"`
    Tags  []string `json:"tags,omitempty"`
}
summary, err := ai.GenerateObject[Summary](ctx, ai.TextRequest{
    Model: "gemini/gemini-2.5-flash", Prompt: "为 AI 网关生成标题和标签",
})

type CountInput struct { Text string `json:"text"` }
count, err := ai.NewTool("count_runes", "统计字符数",
    func(ctx context.Context, in CountInput) (int, error) {
        return utf8.RuneCountInString(in.Text), nil
    })
if err != nil { return err }
reply, err := ai.GenerateText(ctx, ai.TextRequest{
    Model: "openai/gpt-4.1-mini", Prompt: "用工具统计‘你好’的字符数",
    Tools: []ai.Tool{count}, MaxSteps: 3,
})
illustrator, err := ai.NewImage(ai.ImageConfig{Model: "openai/gpt-image-1"})
if err != nil { return err }
images, err := illustrator.Generate(ctx, "白底上的蓝色圆形")
```

结构化输出根据 Go 类型、`json` 和 `description` 标签生成 Schema，校验必填项、额外字段与类型后返回 `T`。支持基础类型、嵌套结构体和数组或切片。递归类型和嵌入字段会返回错误。千问使用 JSON 模式与本地校验。网关的 `gateway.ToolDefinition` 只描述名称、说明与输入 Schema。直接调用网关时，模型请求调用的工具通过 `Result.Calls` 返回。可执行工具由 `ai.NewTool` 创建；`ai.GenerateText` 的 `MaxSteps > 1` 开启 Agent 工具循环，每次模型调用都经过网关的权限与配额检查。

## Agent 与管理接口

`ai.NewChain` 按定义顺序在具名 Agent 之间交接结果。每个节点可以设置模型、指令、工具与步数。`ai.MCPTools` 通过 Streamable HTTP 完成 MCP 握手、发现工具与执行。后台可以为节点绑定受信任的 MCP 服务。相同租户与会话 ID 共享记忆，默认保留最近 32 条消息，按版本写入，避免并发覆盖。完整工作流成功后提交记忆。SDK 提供内存实现和 `Memory` 接口，服务使用 SQLite。

| 业务接口 | 响应 |
| --- | --- |
| `POST /v1/text` | 默认返回 JSON，`"stream": true` 返回文本与工具事件 SSE |
| `POST /v1/text/stream` | 逐事件 SSE |
| `POST /v1/images` | 默认返回图片数组，`"stream": true` 返回图片事件 SSE |
| `POST /v1/agents/run` | 默认返回编排事件 SSE，`"stream": false` 返回最终结果 JSON |

`/admin/api/` 提供管理台接口。控制台可查看流量趋势和调用明细，配置凭证、模型别名、租户限额、虚拟密钥、缓存和 Agent 顺序。配置修改带版本检查，新请求立即使用新配置。日志记录请求 ID、租户、模型、Agent、耗时、Token、缓存命中、估算费用与状态。会话记忆会存储对话文本。

## 声明式 Go SDK

导入 `github.com/xianhua347/slop-ai-gateway/ai`。回调使用 `ai.Event`，显式声明返回值时可使用 `ai.Result`、`ai.Stream` 和 `[]ai.GeneratedImage`。可通过 `errors.Is(err, ai.ErrDenied)` 或 `errors.Is(err, ai.ErrLimit)` 判断网关拒绝或额度不足。每种模式都有独立构造函数，接收对应配置。执行时传入调用方的 `context.Context`。在服务内调用时，请沿用已绑定网关客户端和租户身份的请求上下文。

| 构造函数 | 业务语义 | 常用方法 |
| --- | --- | --- |
| `ai.NewAgent` | 模型按指令选择工具，逐步读取执行结果，直至完成或达到步数上限 | `Run`、`Stream`、`ai.RunObject[T]` |
| `ai.NewChain` | 模型步骤与 Go 函数按声明顺序交接输出，可配置回调和会话记忆 | `Run`、`Stream`、`RunSession`、`StreamSession` |
| `ai.NewGraph` | Go 节点读写类型为 S 的状态，条件边决定后继，支持循环 | `Run`、`Stream`、`Resume` |
| `ai.NewChat` | 同一租户和会话内的多轮对话，按版本提交完整轮次 | `Send`、`Stream`、`History`、`Regenerate`、`StreamRegenerate`、`Reset` |
| `ai.NewImage` | 通过网关独立生成图片，或把图片模型作为 Agent 工具 | `Generate`、`Stream`、`Tool` |

### 配置流式输出

五个构造函数的配置都有 `Stream bool`，默认值为 `false`。设置 `Stream: true` 后，原有的 `Run`、`Send` 或 `Generate` 仍返回完整结果，执行期间可通过 `OnEvent` 接收事件。需要逐次拉取、提前停止时，直接迭代实例的 `Stream`，该方法总是启用流式输出。

```go
writer, err := ai.NewAgent(ai.AgentConfig{
    Model:  "openai/gpt-4.1-mini",
    Stream: true,
    OnEvent: func(_ context.Context, e ai.Event) {
        if e.Type == "text" {
            fmt.Print(e.Text)
        }
    },
})
if err != nil { return err }
reply, err := writer.Run(ctx, "写一句关于桂花的诗")
```

| 模式 | 回调事件 | 配置生效范围 |
| --- | --- | --- |
| Agent、Chat | `ai.Event` | 模型增量和用量。Agent 的工具循环、结构化生成，以及 Chat 的重新生成均沿用配置 |
| Chain | `ai.ChainEvent` | Chain 统一选择各模型步骤的传输方式。原有生命周期回调在两种模式均可用 |
| Graph | `ai.Progress[S]` | 每个成功节点产生一个检查点，包含状态和下一节点。节点内部发起的模型调用使用该调用自己的配置 |
| Image | `ai.ImageEvent` | OpenAI GPT Image 的原生 SSE 可产生 `image_preview`，成功后每张成图产生一个 `image_completed`。同步图片适配器仅在上游完成后发送成图事件 |

图片预览不会计入最终图片数组或图片张数。内置 `generate_image` 工具沿用其图片实例的配置，图片回调可接收预览，Agent 的工具结果包含成图。

**Agent。** 工具沿用 `ai.NewTool` 或 `ai.MCPTools` 的返回值。带工具时，新的 SDK Agent 默认最多调用模型 8 次，显式设置 `MaxSteps: 1` 可以单步获取工具调用。流的 `Text()` 给出文本片段，`Events()` 同时提供工具调用、工具结果和用量。

```go
assistant, err := ai.NewAgent(ai.AgentConfig{
    Name: "todo", Model: "openai/gpt-4.1-mini",
    Instructions: "用 todo 工具管理待办，并根据执行结果回答。",
    Tools: []ai.Tool{todo}, MaxSteps: 5,
})
if err != nil { return err }
reply, err := assistant.Run(ctx, "添加一项待办：检查网关日志")
```

**Chain。** 直接列出步骤。Go 函数收到上一步的文本，模型步骤收到经过长度限制的消息历史。`Run` 返回最后一步的结果，Usage 累计所有模型步骤；`Stream` 的事件带步骤名。配置 `Memory` 后，通过 `RunSession(ctx, sessionID, prompt)` 复用对话。整条链成功才提交会话，工具已经产生的外部副作用由工具自身管理。

```go
chain, err := ai.NewChain(ai.ChainConfig{
    Memory: &ai.LocalMemory{},
    Steps: []ai.ChainStep{
        ai.Transform{Name: "清理输入", Run: func(_ context.Context, s string) (string, error) {
            return strings.TrimSpace(s), nil
        }},
        ai.AgentConfig{Name: "起草", Model: "openai/gpt-4.1-mini", Instructions: "写初稿。"},
        ai.AgentConfig{Name: "校对", Model: "openai/gpt-4.1-mini", Instructions: "输出修订后的正文。"},
    },
})
if err != nil { return err }
article, err := chain.Run(ctx, "写一篇关于模型路由的短文")
```

**Graph。** 每个节点旁声明运行函数、条件出口和默认出口。下面的 `writeDraft` 与 `reviewDraft` 均为 `func(context.Context, *Draft) error`。构造时检查入口、目标、回退边和可达性；运行时按声明顺序取第一条命中的条件边，否则走 `Next`。省略 `Next` 表示结束。

```go
plan, err := ai.NewGraph(ai.GraphConfig[Draft]{
    Entry: "write", MaxSteps: 6,
    Nodes: map[string]ai.Node[Draft]{
        "write":  {Run: writeDraft, Next: "review"},
        "review": {Run: reviewDraft, Next: "write", Branches: []ai.Branch[Draft]{
            {When: func(s Draft) bool { return s.Approved }, To: ai.End},
        }},
    },
})
if err != nil { return err }
draft, err := plan.Run(ctx, Draft{Task: "介绍 AI 网关"})
```

图默认最多执行 64 个节点，循环重访计入上限。`Stream` 在每个成功节点后给出进度（状态、已完成节点、下一节点、已用步数）；提前退出后可将该进度传给同一图的 `Resume(ctx, progress)`。检查点由调用方保存，状态含切片、映射或指针时，长期保存前应复制或序列化。运行时错误和取消会返回当时的状态，超限可用 `errors.Is(err, ai.ErrGraphStepLimit)` 判断。

**Chat。** 默认采用内存会话，也可传入实现 `ai.Memory` 的存储。`HistoryLimit` 按完整问答轮次计算，默认 16 轮。系统指令每轮生效，独立于会话历史。

```go
chat, err := ai.NewChat(ai.ChatConfig{
    Model: "openai/gpt-4.1-mini", Instructions: "用简洁中文回答。", HistoryLimit: 8,
})
if err != nil { return err }
if _, err := chat.Send(ctx, "thread-42", "我把项目叫作青禾。"); err != nil { return err }
for event, err := range chat.Stream(ctx, "thread-42", "项目叫什么？") {
    if err != nil { return err }
    if event.Type == "text" { fmt.Print(event.Text) }
}
```

重新生成会替换最后一条助手回复；上游出错、取消或提前结束流时，保留上一次已提交的历史。同一租户和会话并发写入时，版本冲突返回 `ai.ErrConflict`。

**Image。** 使用同一个实例直接生成图片，或通过 `Tool()` 注册内置的 `generate_image` 工具。工具只接收提示词，模型和尺寸由业务配置决定。租户需要拥有所调用模型的访问权限。

```go
illustrator, err := ai.NewImage(ai.ImageConfig{
    Model: "openai/gpt-image-1", Size: "1024x1024",
})
if err != nil { return err }
images, err := illustrator.Generate(ctx, "水彩风格的桂花树")
if err != nil { return err }

designer, err := ai.NewAgent(ai.AgentConfig{
    Model: "openai/gpt-4.1-mini",
    Instructions: "用户要求画图时，调用 generate_image。",
    Tools: []ai.Tool{illustrator.Tool()},
})
if err != nil { return err }
reply, err := designer.Run(ctx, "帮我画一张秋日桂花的海报")
if err != nil { return err }
// images 是直接生成的图片，reply.Images 是 Agent 在本次运行中生成的图片。
```

每张图通过 `ai.GeneratedImage` 返回上游提供的 URL 或 Base64 数据。流式调用可在 `tool_result` 事件的 `Images` 字段读取图片。后续文本模型收到生成数量，图片数据保留在业务侧结果中。

**服务端编排。** `/v1/agents/run` 使用管理台配置创建 Chain，按租户与会话执行。流式响应以 `chain_done` 结束。SQLite 保存已提交的会话。

模式划分参考了工具循环、固定工作流、图状态和聊天交互的官方文档。[Vercel AI SDK Agents](https://ai-sdk.dev/docs/agents/overview) · [LangGraph Workflows and agents](https://docs.langchain.com/oss/python/langgraph/workflows-agents) · [LangGraph Graph API](https://docs.langchain.com/oss/python/langgraph/graph-api) · [AI SDK Chatbot](https://ai-sdk.dev/docs/ai-sdk-ui/chatbot)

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

第一版面向单实例。缓存与正在运行的 Agent 不跨进程恢复，SQLite 会保留已完成的会话和账本。Go SDK 支持顺序工作流、带条件边的状态图和有界工具循环。
