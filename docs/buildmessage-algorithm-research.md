# 四个 Agent 框架的「buildmessage（消息构建）」算法调研

> 调研对象：`D:\dev\gencode\workspace\agent\grok\agent` 下的四个开源 Agent 框架
> - **grok-build**（Rust，xAI Grok 上游，含 `xai-grok-*` 系列 crate）
> - **hermes-agent**（Python，多平台 Agent 网关）
> - **codex**（Rust 核心 + TypeScript CLI，OpenAI Codex）
> - **opencode**（Bun + Turbo 管理的 TypeScript monorepo）
>
> 调研目标：对比各框架「如何把对话历史 + 系统提示 + 工具上下文装配成最终发送给 LLM 的 `messages` 数组」的算法——即「buildmessage 算法」。覆盖：核心入口函数、系统提示注入策略、历史管理与压缩（compaction）、工具调用/结果表示、多模态处理、关键数据结构。
>
> 时间：2026-09-02

---

## 1. 总体对比

| 维度 | grok-build | hermes-agent | codex | opencode |
|---|---|---|---|---|
| 语言 / 形态 | Rust（crate 拆分） | Python（扁平 `agent/`） | Rust 核心 + TS CLI | TypeScript（Effect 风格） |
| 对接的 API | Anthropic Messages（另有 Responses 旁路） | OpenAI Chat Completions（多 provider 适配） | OpenAI **Responses** API | AI SDK（OpenAI / Anthropic / 多 provider） |
| 系统提示角色 | `system`（独立 `system` 字段，不入消息流） | `system`（前置拼接） | `developer`（顶层 `instructions` 或 `developer` 消息） | `system`（前置拼接，最多 2 段） |
| 消息构建核心函数 | `build_messages_request` | `run_conversation` 内 2314–2690 段 | `build_responses_request` | `MessageV2.toModelMessagesEffect` + `request.ts` 拼装 |
| 历史载体 | `Vec<ConversationItem>` | `List[Dict]`（OpenAI 结构） | `Arc<Vec<ResponseItemEnvelope>>` | DB `WithParts[]`（每步全量重建） |
| 压缩触发 | `xai-grok-compaction`（预算/轮次驱动） | `ContextCompressor.compress()`（阈值驱动） | `compact.rs` + 远端 + token 预算 | `overflow.ts` 阈值 + compaction.ts |
| 多模态 | `ContentBlock::Image` | 三种 wire 形态由 provider 适配 | `ContentItem::InputImage` + 预处理 | `Image.normalize` + 能力矩阵 |
| 缓存断点 | `apply_cache_breakpoints` 显式标记 | 末尾统一打 prompt-cache 标记 | `prompt_cache_key` + `remove_first_item` 保前缀 | 前 2 条 system + 后 2 条非 system |

---

## 2. grok-build（Rust）

### 2.1 核心：`build_messages_request`
文件：`crates/codegen/xai-grok-sampling-types/src/conversation/messages.rs:74-355`

**输入**：`&ConversationRequest`（`conversation.rs:677-718`）—— `items: Vec<ConversationItem>`，外加 `tools` / `tool_choice` / `model` / `temperature` / `max_output_tokens` 等。

**四个累加器**（`messages.rs:80-83`）：
- `system_blocks`：所有系统提示块
- `messages`：最终消息流
- `pending_assistant`：**延迟**缓冲（assistant 文本 + tool_use 块）
- `pending_tool_results`：**延迟**缓冲（tool_result 块）

**主循环**（`messages.rs:166-274`）按 `ConversationItem` 变体分类处理：

| 变体 | 处理 |
|---|---|
| `System(s)` | 先 flush 两个 pending 缓冲，再 append `TextBlock` 到 `system_blocks` |
| `User(u)` | flush pending，push `Message{role:User, content:Blocks}` |
| `Assistant(a)` | flush 仅 `pending_tool_results`；文本→`Text`，每个 `tool_calls`→`ToolUse`，累积进 `pending_assistant`（**不立即发出**） |
| `ToolResult(t)` | flush `pending_assistant`，累积 `ToolResult` 进 `pending_tool_results` |
| `BackendToolCall(b)` | 服务端工具（web/X 搜索、代码解释器），无原生映射 → 以 `b.text_summary()` 合成 Text 注入 assistant 缓冲 |
| `Reasoning(r)` | 以 `ContentBlock::Thinking`（text + 加密 `signature`）发出 |

**关键技巧——延迟 flush 排序**（`flush_assistant` 146-154、`flush_tool_results` 156-164）：
- `ToolResult` 只 flush `pending_assistant`；`Assistant` 只 flush `pending_tool_results`。
- 因此连续的 assistant 轮及其工具调用/结果**自动聚合成正确序列**：一条 Assistant 消息 `[Text, ToolUse, ToolUse]` + 一条 User 消息 `[ToolResult, ToolResult]`。
- 末尾 `276-277` 的 `flush_*` 发出残差。

**系统提示注入**：所有 `System` 项汇集到 `system_blocks`，绝不进入消息流；`281-288` 转为 `SystemParam`：空→`None`；单 block 无缓存控制→`Text`；否则 `Blocks`。

**角色映射**：wire `MessageRole` 仅 `User|Assistant`（63-66）。工具结果强制映射为 **User** 消息（`flush_tool_results:159`）。ToolUse 在 Assistant 内，ToolResult 在 User 内。

**缓存断点**（`apply_cache_breakpoints` 43-71）：给最后一个 system 块 + 最顶端内容块（跳过 `Thinking` 反向扫描）打 `CacheControl::ephemeral()`，并在上一轮 user/assistant 边界再打一个断点，使整段 transcript 跨轮缓存。纯文本被提升为 block 以承载断点。

**输出**：`MessagesRequest`（13-39，构造于 339-354），含 `model`/`messages`/`max_tokens`/`system`/`tools`/`tool_choice`，及由 `reasoning_effort`/`json_schema` 派生的 `thinking`/`output_config`。

### 2.2 请求如何使用
`crates/codegen/xai-grok-sampler/src/client.rs`：`conversation_stream_messages`（2043-2075）先 `apply_conversation_defaults`（1894-1912 填 model/temp/top_p/max_tokens），再 `build_messages_request`（2060），包成 `MessagesRequestWrapper`（xGrok 追踪头）后发起流。`build_messages_request` 本身**不做网络 I/O、也不做截断**。

### 2.3 历史管理与压缩
- **rewind / `prompt_index` 截断**（`conversation.rs:1922-2058`）：`conversation_truncate_for_prompt` 返回从某 prompt 轮起丢弃的索引，支持会话回退；按策略 `legacy` / `markers_only` / `progressive` 选一。`UserItem::prompt_index`（278）与 `SyntheticReason::starts_prompt_turn()`（188-207）确保合成注入不被误算为真实轮次。
- **压缩引擎** `crates/common/xai-grok-compaction`（provider 无关，Grok 聊天与 grok-build 共用）：
  - `select_turns_to_compact`（`select.rs:60-119`）：**从后向前**累计 token 到 `target_tokens`，保留最新后缀、压缩其余。`snap_to_safe_boundary`（128-147）把切分点**向前**挪过尾部 `Tool` 结果，避免 assistant-tool 请求与其结果被拆散（防 API 400）。可压缩区 < `min_compactable` 返回 `None`。
  - 预算拟合 `keep_recent_under_budget` / `fit_turns_for_summarizer`（fit.rs）：阶梯——丢最旧历史 → 缩超长工具载荷 → 丢最旧 step → 紧急缩最新，始终保时序。
  - 轮次过滤 `filter.rs`：`filter_turns_for_basic`（18-34）丢 System 与非摘要 Developer；`filter_turns_for_inter_compaction`（47-70）丢 Tool、剥离 assistant 工具内容、保留先前压缩摘要以便**再摘要**。
  - **再摘要链**（`filter.rs:273-333`）：`separate_prior_user_queries` 把每条旧摘要拆成 `<grok_user_queries>` 块（原样保留后续前置）与其余（回喂 LLM），`assemble_user_queries_preamble` 拼 `prior\n\ncurrent\n\n`，防止用户查询元数据跨次雪崩。
  - 中段截断 `truncate_middle`（149-159）：保留首尾、中间插 `[truncated]`。

### 2.4 多模态
`content_parts_to_anthropic_blocks`（97-144）：`ContentPart::Image{url}`→`ContentBlock::Image`；`data:` URI 拆 `ImageSource::Base64`；`http(s)://`→`ImageSource::Url`；非法→`[invalid image: …]` 文本。`ToolResultItem.images`（318-329）经 `ToolResultContent::Blocks` 直接内嵌（209-241）。`ConversationRequest::strip_images` / `strip_images_where`（722-785）用 `IMAGE_STRIP_PLACEHOLDER` 替换用户图、丢弃服务端不可处理的工具结果图。

### 2.5 系统提示组装
`build_messages_request` **内部不合并** system，只拼接既有 `System` 项。真正的「静态 developer + 动态上下文」合并在上游 `xai-grok-shell`（如 `subagent/mod.rs:931` `resume_inherited_prefix_len` 仅跨 resume 保留首个 `System` 块；`ProjectInstructions`/`SystemReminder` 合成原因标记注入上下文）；压缩路径有独立 `compaction_developer_prompt`/`compaction_user_prompt`。

### 2.6 关键数据结构
| 结构 / 枚举 | 位置 | 说明 |
|---|---|---|
| `ConversationItem` | conversation.rs:70-100 | System/User/Assistant/ToolResult/BackendToolCall/Reasoning |
| `ConversationRequest` | conversation.rs:677-718 | 完整请求 |
| `UserItem` | 243-279 | content + synthetic_reason + prompt_index |
| `AssistantItem` | 291-314 | content + tool_calls + model_id + reasoning_effort |
| `ToolResultItem` | 318-329 | tool_call_id + content + images |
| `MessagesRequest` | messages.rs:13-39 | wire body |
| `Message` / `MessageRole` | 56-66 | User / Assistant |
| `ContentBlock` | 108-143 | Text/Image/ToolUse/ToolResult/Thinking/RedactedThinking |
| `SplitPlan` | select.rs:20-25 | 压缩切分点 |

**非显而易见行为**：①assistant 文本与 tool_use 缓冲、仅由下一条非 assistant 触发 flush，从而**重建**交错顺序而非照字面拼接；②工具结果强制为 User 消息；③后端工具调用变合成 Text；④压缩永不拆散 tool 对；⑤旧摘要刻意再摘要且保留用户查询块。

---

## 3. hermes-agent（Python）

### 3.1 核心消息构建
主入口 `run_conversation()`（`agent/conversation_loop.py:1899`），真实拼装 `api_messages` 在每轮 API 调用前 `2314–2690` 段。流程：

1. `api_messages = []`（2314），对每条历史消息**结构性深拷贝**（`_clone_message_for_send`，1367），避免改写持久记录。
2. 剥离内部显示字段：`api_content` / `display_kind` / `display_metadata` / `_row_id`（2316–2362）。
3. 注入瞬时上下文到当前 user 轮：优先复用 stamped 的 `api_content`，否则 `compose_user_api_content(...)`（2380，定义于 `turn_context.py:105`）。
4. 复制 `reasoning`→`reasoning_content`（多轮思维链），删 `reasoning`/`finish_reason`（2403–2413）。
5. 末尾统一加回 system：`api_messages = [{"role":"system","content":effective_system}] + api_messages`（2469）。**动态插件上下文刻意注入 user 消息而非 system**（注释 2455–2458：改 system 会破坏 prompt-cache 前缀）。
6. 依次：`_apply_context_engine_selection`（2545）、`_sanitize_api_messages`（孤儿 tool 对修复，2557）、`_drop_thinking_only_and_merge_users`（2567）、空白归一化与 `_canonicalize_api_tool_calls`（2578–2581）、surrogate 清理（2587）、最后打 prompt-cache 标记（2614–2645，因为标记会改写 content 破坏前缀稳定性）。

每条即标准 OpenAI 结构：角色 `system/user/assistant/tool`，`content` 为 `str` 或多模态 part 列表，`assistant` 带 `tool_calls`，`tool` 带 `tool_call_id`。

### 3.2 历史管理与压缩
`ContextCompressor(ContextEngine)`（`context_compressor.py:2212`），主入口 `compress()`（7474）。五阶段（docstring 7482）：

1. **Phase 1 prune**：`_prune_old_tool_results`（3918）把旧工具结果替换为单行摘要（如 `[read_file] read config.py from line 1 (3,400 chars)`），去重相同结果、截断旧 `tool_calls` 参数。
2. **保护 head**：`_protect_head_size(messages)`（6212）—— system 始终保护 + `protect_first_n`（首次压缩后衰减，见 `_effective_protect_first_n`）。
3. **tail 边界**：`_find_tail_cut_by_tokens`（**token 预算** `tail_token_budget`，非固定条数）配合 `_ensure_last_user_message_in_tail` / `_ensure_last_assistant_message_in_tail`（6334 起），确保最近可见回复不被卷进摘要。
4. **摘要中段**：LLM 结构化提示；`_generate_summary` 失败有 cooldown 防数据丢失（#29559）。
5. 重压时增量更新旧摘要。

关键对齐函数 `_align_boundary_backward(messages, idx)`（6237）：若边界落在 tool-result 组，回退到父 `assistant`（带 `tool_calls`）之前，避免拆散 tool_call/result 组产生孤儿数据。

阈值：`should_compress()`（3699）、最小消息数 `_min_for_compress = head+3+1`（7552）；`_sanitize_tool_pairs` 压缩后清理错配 tool ID。

### 3.3 工具调用与结果
- Assistant：`tool_calls: [{id, type:"function", function:{name, arguments:<json str>}}]`（context_compressor.py:3958–3969 建 `call_id→(name,args)` 索引）。
- Tool：`{"role":"tool","tool_call_id":<id>,"content":<result>}`（规范见 `evals/session_search_schema/runner.py:196`；`tool_executor.py` 内 25 处构建）。多模态工具结果用信封 `{"_multimodal":True,"content":[...],"text_summary":...}`（`tool_dispatch_helpers.py`）。
- 发送前 `_sanitize_api_messages` 修复孤儿 tool 结果、补 stub。

### 3.4 多模态
三种 wire 形态：`image_url`（OpenAI）、`image`/`source`（Anthropic）、`input_image`（Responses API），由 `anthropic_message_convert.py` / `bedrock_adapter.py` / `gemini_native_adapter.py` / `codex_responses_adapter.py` 转换。压缩器主动剔除陈旧工具结果中的图像省 token：`_strip_images_from_content`（`_IMAGE_PART_TYPES = {"image_url","input_image","image"}`），但保留 tail 中仍需要的；图像按 ~1500 token/张计费（`model_metadata.py`）。

### 3.5 系统提示组装
`build_system_prompt(agent, system_message)`（`system_prompt.py:1028`）→ `build_system_prompt_parts`（435）产出三段有序缓存层：`stable`（身份/SOUL.md/通用指导）、`context`（workspace 快照/上下文文件/用户 system_message）、`volatile`（skills 索引/记忆/用户画像/时间戳），`"\n\n"` 拼接（1046）。**每会话只构建一次**，缓存于 `agent._cached_system_prompt`（1049–1054），后续逐字复用以最大化前缀缓存命中；仅压缩或能力变更才 `invalidate_system_prompt`（1057）重建。工具清单 `format_tools_for_system_message`（1134）输出 JSON 供轨迹使用。

### 3.6 关键结构
- 消息：`Dict[str,Any]`，字段 `role/content/tool_calls/tool_call_id/reasoning/reasoning_content/api_content/display_kind/_row_id`。
- `api_messages: List[Dict]`：每轮从 `messages` 结构性克隆的发送副本。
- `_clone_message_for_send`（1367）：递归克隆容器、共享不可变叶子，避免 in-place 改写持久历史（#80498）。
- `ContextCompressor`：字段 `protect_last_n` / `tail_token_budget` / `context_length`。
- `AIAgent`：`_cached_system_prompt` / `context_compressor` / `tools` / `ephemeral_system_prompt` / `prefill_messages`。

**对比要点**：Hermes 不在「调用点」临时拼 system，而是**会话级缓存单例 + 每轮结构化克隆 + 末端前缀缓存标记**，并把压缩做成「先 prune 旧工具结果 → 头/尾 token 保护 → LLM 摘要中段」的多阶段流水线，图像只在陈旧工具结果中被剔除而非整条丢弃。

---

## 4. codex（Rust 核心 + TS CLI）

### 4.1 核心：`build_responses_request`
文件：`codex-rs/core/src/client.rs:927-1033`。消费一个 `Prompt`，产出 `ResponsesApiRequest`：

```rust
let mut input = prompt.get_formatted_input_for_request(model_info.use_responses_lite); // 936
let request = ResponsesApiRequest {
    model, instructions,  // = prompt.base_instructions.text（或 responses-lite 时空）
    input, tools, tool_choice: "auto", parallel_tool_calls,
    reasoning: Some(reasoning), store: false, stream: true,
    include: vec!["reasoning.encrypted_content"], prompt_cache_key, text, ...
};
```

两种角色注入路径（938-975）：
- **标准 Responses**：`base_instructions.text` 放顶层 `instructions`，`tools` 放顶层 JSON。
- **Responses Lite**（`use_responses_lite`）：`instructions` 置空，改为把工具包成 `ResponseItem::AdditionalTools{role:"developer",...}`，把 `base_instructions` 作为前缀 `developer` 消息 `splice(0..0, prefix)` 注入 `input`（950-968）。

> **注意**：`is_api_message`（`context_manager/history.rs:558-578`）显式排除 `system`——Codex 用 `developer` 角色承载系统提示，不用 `system`。

中间结构 `Prompt`（`client_common.rs:19-39`）：`input: Vec<ResponseItem>` / `tools` / `base_instructions: BaseInstructions{text, provenance}` / `output_schema` / `parallel_tool_calls` / `cyber_access_program`。

每个 turn 的 `Prompt` 由 `build_prompt`（`session/turn.rs:1333-1350`）组装：`input = history.for_prompt(...)`、`tools = step_context.tool_router.model_visible_specs()`、`base_instructions = sess.get_prompt_base_instructions()`。

### 4.2 历史管理与压缩
历史由 `ContextManager`（`context_manager/history.rs:47-69`）存储：`items: Arc<Vec<ResponseItemEnvelope>>`（最旧在前、最新在后）。

`ContextManager::for_prompt`（235-249）→ `normalize_history`（491-505）：
- `ensure_call_outputs_present`：每个 call 必须有对应 output；
- `remove_orphan_outputs`：删孤立 output；
- `strip_images_when_unsupported` / `strip_audio_when_unsupported`：按 `input_modalities` 剥离不支持的多模态（500-504）。

**截断**：`record_items_with_metadata`（200-230）对 `FunctionCallOutput`/`CustomToolCallOutput` 应用 `truncate_function_output_payload`，policy 来自 `model_info.truncation_policy`，元数据可覆盖 token 上限（219-223）。

**压缩**：`compact.rs` 的 `run_compact_task_inner_impl`（245-340）把 `for_prompt` 后历史构 `Prompt` 调模型生成摘要再 `replace_compacted`；远端 `compact_remote_v2.rs`（`RETAINED_MESSAGE_TOKEN_BUDGET`）、`compact_token_budget.rs` 驱动自动压缩；`session/context_window.rs` / `context/token_budget_context.rs`（`AutoCompactFallbackPrompt`）做窗口预算。超限 `ContextWindowExceeded` 时 `history.remove_first_item()`（310-322，**从头部删最旧并连带其 call/output 对以保前缀缓存**）；回滚 `drop_last_n_user_turns`（357-407）。

### 4.3 工具调用与结果（含 apply_patch / shell）
模型产出：`ResponseItem::FunctionCall{id,call_id,name,arguments}`、`CustomToolCall`、`LocalShellCall`、`WebSearchCall`、`ImageGenerationCall`、`ToolSearchCall`（`stream_events_utils.rs:406-413`）。执行后 `to_response_item(call_id,payload)`（`tools/context.rs` 多处）→ `FunctionCallOutput{call_id,output}`（普通工具 / **apply_patch** / shell）；`CustomToolCallOutput` / `McpToolCallOutput` 归一为 `FunctionCallOutput`；被拒/需直答也走 `FunctionCallOutput{call_id,output:Text}`（`stream_events_utils.rs:364-384`）。`apply_patch`（`tools/handlers/apply_patch.rs`）是注册为函数工具的 `ToolName::plain("apply_patch")`，校验后以 `FunctionCallOutput` 回写。

### 4.4 多模态
`ContentItem::InputImage{image_url,detail}`。`image_preparation.rs` 的 `prepare_response_items`（100-181）对消息与工具输出中的图像做：远端 URL 拒绝、尺寸/分块重采样（`HIGH_DETAIL_LIMITS`/`UNIFIED_IMAGE_LIMITS`）、`detail` 调整，失败替换为占位文本（26-32, 211-217）。`normalize` 在模型不支持时剥离图像/音频；token 估算对 base64 图像/音频/加密输出折扣（`history.rs:623-875`，`RESIZED_IMAGE_BYTES_ESTIMATE`）。

### 4.5 系统提示组装
静态指令优先级（`session/mod.rs:678-682`）：配置覆盖 → 会话历史继承 → 模型模板（`core/gpt_5_2_prompt.md` 等）。`get_prompt_base_instructions`（1318）按需附加 plan/模型目录指令。**动态上下文**由 `build_initial_context_with_world_state`（3782-3999）生成：遍历 `context_contributors`，把插件建议/`developer_instructions`/`skills`/world state 渲染为 `developer`/`user` 片段，拼成 `ResponseItem::Message{role:"developer"}`；在 `start_new_context_window`（4095-4104）中作为**前缀**经 `replace_compacted_history` 注入历史开头，每 turn 还有 `build_turn_context_contribution_items`（3753-3780）注入 turn 级动态片段。

### 4.6 关键结构
- `ResponseItem` / `ResponseInputItem` / `ContentItem` / `FunctionCallOutputBody`（codex_protocol::models）。
- `ResponseItemEnvelope`（codex_history）：每个 `ResponseItem` 附 harness 元数据（用于截断/压缩）。
- `ContextManager`（context_manager/history.rs:47）。
- `Prompt` / `BaseInstructions`（client_common.rs:19）。
- `TurnContext` / `StepContext` / `WorldState`。
- `ToolSpec`（codex_tools，`model_visible_specs()`）。

**控制流**：事件 → `record_conversation_items` 写入 `ContextManager`（自动截断）→ 每 turn `for_prompt(modalities)` 归一化 → 与 `build_initial_context_with_world_state` 前缀 developer 合并 → `build_prompt` 组装 `Prompt` → `build_responses_request` 转 `ResponsesApiRequest` → 发送；超窗口触发 `remove_first_item`/自动压缩，手动 `/compact` 走 `compact.rs`。

---

## 5. opencode（TypeScript）

### 5.1 核心构建函数与请求形状
**V1（生产主路径）** `packages/opencode/src/session/`；**V2（Effect 重写中）** `packages/core/src/session/` + `packages/llm/`。核心链：`prompt.ts:runLoop → MessageV2.toModelMessagesEffect → processor.process → llm.ts:run → LLMRequestPrep.prepare → streamText → middleware:ProviderTransform.message`。

`runLoop`（`prompt.ts:1092`）每步都**从数据库全量重建** messages：

```ts
let msgs = yield* MessageV2.filterCompactedEffect(sessionID)  // 1092
// 并发装配五路输入
const [skills, env, instructions, mcpInstructions, modelMsgs] = yield* Effect.all([...])  // 1257-1286
const system = [...env, ...instructions, ...(mcpInstructions?[mcpInstructions]:[]), ...(skills?[skills]:[])]
if (format.type === "json_schema") system.push(STRUCTURED_OUTPUT_SYSTEM_PROMPT)
const result = yield* handle.process({ user: lastUser, agent, system,
  messages: [...modelMsgs, ...(isLastStep ? [{role:"assistant", content: MAX_STEPS_PROMPT}] : [])],
  tools, model, toolChoice, ... })
```

`MAX_STEPS_PROMPT`（`packages/core/src/session/runner/max-steps.ts:1`）以 **assistant 角色**（而非 system）追加在尾部，作为「步数耗尽，只许输出文本」硬约束。

**持久化 Part → `ModelMessage[]`**：`toModelMessagesEffect`（`message-v2.ts:131`）分两阶段把 `WithParts[]`（DB 行）映射为 AI SDK `UIMessage[]`，再交官方 `convertToModelMessages` 拆成 `ModelMessage[]`（分离 assistant 的 tool-call 与 `role:"tool"` 的 tool-result）（404-415）。顺序严格沿用 `filterCompacted` 返回顺序；空 parts 消息丢弃（196），带 error 的 assistant 整条跳过（248-256）。

**system 注入位置**：不在 `toModelMessages` 而在 provider 层最后拼装（`request.ts:58-66`），再折叠为**最多 2 段**（`request.ts:74-78`），最终物化为 message（101-112）：

```ts
const messages = isOpenaiOauth || input.isWorkflow ? input.messages
  : [...system.map((x) => ({ role: "system", content: x })), ...input.messages]
```

OpenAI OAuth 路径改走 `options.instructions`，无 `developer` 角色。

### 5.2 历史管理：三层机制
1. **阈值判定** `overflow.ts:10-33`：`usable = limit.input - reserved`（`reserved = min(20_000, maxOutputTokens)`）；触发点 `prompt.ts:1161-1168` 与 `processor.ts:477-481`（按实际 usage 置 `needsCompaction`），及 `processor.ts:607-615`（捕获 `ContextOverflowError` 强制压缩）。
2. **Compaction（摘要）** `compaction.ts:319`：head 序列化为纯文本（`serialize`，tool 输出按 `TOOL_OUTPUT_MAX_CHARS = 2_000` 截断），用 `buildPrompt`（模板：Objective / Important Details / Work State / Next Move / Relevant Files）以**单条 user message** 发给 compaction agent（425-448）。保留尾部：`select`（223-269）按 turn 边界从后往前累加，预算 `preserveRecentBudget = min(15_000, max(2_000, usable*0.25))`（115-120），必要时 `splitTurn` 在 turn 内切分；结果写入 `CompactionPart.tail_start_id`。
3. **读取期重排** `filterCompacted`（`message-v2.ts:521-572`）反向扫描到最近成功压缩点后截断，重排为 `[compaction-user, summary, ...retained tail..., 后续消息]`——**数组位置已非时间序**（578-581）。
4. **Prune（原地清空旧 tool 输出）** `compaction.ts:273-317`：倒序累计 tool 输出 token，保护最近 `PRUNE_PROTECT = 40_000`，更早标记 `state.time.compacted`；累计可回收 > `PRUNE_MINIMUM = 20_000` 才落盘。之后这些输出构建时替换为字面量 `"[Old tool result content cleared]"`（`message-v2.ts:293-295`）。`skill` 工具在 `PRUNE_PROTECTED_TOOLS` 白名单内（31）。

### 5.3 工具调用 / 结果
四种 `ToolState` 全部映射为 `tool-${name}` 的 UIMessage part（290-361）：`completed`→`output-available`；`error`→`output-error`+`errorText`（若 `interrupted` 且有 output 降级为 available）；`pending`/`running`→**强制补** `output-error: "[Tool execution was interrupted]"`（Anthropic 要求每个 `tool_use` 必有 `tool_result`，349-360）。`toModelOutput`（161-193）决定 `{type:"text"|"content"|"json"}`。Provider 侧清洗 `toolCallId`：Claude 用 `[^a-zA-Z0-9_-]→_`（`transform.ts:225`），Mistral 截断 9 字符并在 `tool→user` 间插入 `"Done."` 占位 assistant（288-295）。

### 5.4 多模态
入口 `Image.normalize` 缩放（`MAX_WIDTH/HEIGHT=2000`，`MAX_BASE64_BYTES=5MB`，JPEG 质量阶梯 `[80,85,70,55,40]`，`image/image.ts:10-14`、`prompt.ts:1011-1020`）；本地文件读为 `data:${mime};base64,...`。`supportsMediaInToolResult`（`message-v2.ts:147-159`）按 `model.api.npm` 白名单判定 tool-result 能否携带媒体；不支持者把媒体抽出为合成 user message，前缀 `SYNTHETIC_ATTACHMENT_PROMPT = "Attached media from tool result:"`（382-399、46）。兜底 `unsupportedParts`（`transform.ts:409-445`）替换为 `ERROR: Cannot read ...`；`stripMedia`（`message-v2.ts:213`）降级为 `[Attached ${mime}: ${filename}]` 文本。

### 5.5 系统提示组装
| 层 | 来源 | 位置 |
|---|---|---|
| 基座人格 | `agent.prompt` **或** 按模型 ID 选 txt（anthropic/gpt/codex/gemini/kimi/beast/trinity/meta/default） | system.ts:27-49 |
| 环境 | `<env>` 块：cwd/worktree/git/platform/日期 + `<available_references>` | system.ts:67-103 |
| 项目指令 | `AGENTS.md`→`CLAUDE.md`→`CONTEXT.md`（**首个命中即停**）+ 全局 + config URL 远程抓取 | instruction.ts:110-169 |
| MCP | `<mcp_instructions>` 按权限过滤 | system.ts:119-135 |
| Skills | `<available_skills>`（含 name/description/location） | system.ts:105-117、skill/index.ts:321-346 |
| 结构化输出 | `STRUCTURED_OUTPUT_SYSTEM_PROMPT` | prompt.ts:1271 |

工具定义走 `tools` 参数（`request.ts:148-175`，按权限过滤排序），不进 system。运行期 reminder（plan 模式、plan→build 切换）作为 `synthetic:true` 的 **TextPart 追加到最后一条 user message**（reminders.ts:28-46）。

### 5.6 关键类型与最终变换
- `SessionV1.Part` 判别联合：`TextPart | SubtaskPart | ReasoningPart | FilePart | ToolPart | StepStartPart | StepFinishPart | SnapshotPart | PatchPart | AgentPart | RetryPart | CompactionPart`（`packages/schema/src/v1/session.ts:357-383`）。
- `WithParts = {info, parts}`（493-500）；`CompactionPart` 含 `auto/overflow/tail_start_id`（195-201）；`ToolStateCompleted.time.compacted` 即 prune 标记（286）。
- `LLM.StreamInput`：`{user, sessionID, model, agent, permission, system:string[], messages:ModelMessage[], tools, toolChoice, retries}`（`llm.ts:35-48`）。
- 最后变换：AI SDK middleware 内（`llm.ts:325-343`）调 `ProviderTransform.message`（`transform.ts:465`）：`unsupportedParts` → `normalizeMessages` → `applyCaching`（**前 2 条 system + 后 2 条非 system** 打 `cacheControl/cachePoint`，358-407）。

**V2 差异**：`packages/core/src/session/runner/to-llm-message.ts:115-167` 用显式 `switch` 直接产出规范化 `Message[]`，无 UIMessage 中间层；compaction 渲染为 `<conversation-checkpoint><summary>…<recent-context>…`（147-165）；token 预算用 `Token.estimate(JSON.stringify(...))`（4 字符/token，`packages/core/src/util/token.ts:5`）。

---

## 6. 横向维度对比

### 6.1 系统提示（system / developer）注入策略
| 框架 | 角色 | 注入时机 | 缓存策略 |
|---|---|---|---|
| grok-build | `system`（独立字段） | 上游 `xai-grok-shell` 合并后，仅拼接 `System` 项 | `apply_cache_breakpoints` 显式打点 |
| hermes | `system`（前置拼接） | 每轮末端 `[system]+api_messages`；动态上下文注入 user | 末端统一打 prompt-cache 标记 |
| codex | `developer`（顶层 `instructions` 或 developer 消息） | `base_instructions` + `build_initial_context_with_world_state` 前缀 developer | `prompt_cache_key` + 头部删保前缀 |
| opencode | `system`（前置拼接，≤2 段） | provider 层最后拼装 | 前 2 条 system + 后 2 条非 system 打 cachePoint |

**共性**：都把静态系统提示与动态上下文（skills/tools/环境/记忆）分层；都把动态/易变内容尽量移出 system（注入 user/developer 或尾部 assistant）以保 prompt-cache 前缀命中。

### 6.2 历史管理与压缩
| 框架 | 触发 | 摘要形态 | 尾部保护 | 头部/旧数据 |
|---|---|---|---|---|
| grok-build | 预算/轮次（compaction crate） | 多段 re-summarize 链 | `snap_to_safe_boundary` 不拆 tool 对 | `select_turns_to_compact` 从后向前累计 |
| hermes | 阈值 `should_compress` | 5 阶段：prune→保头→保尾→LLM 摘要→增量 | `tail_token_budget` 保最近 user/assistant | `_prune_old_tool_results` 替换为单行摘要 |
| codex | 手动 `/compact` + 远端 + token 预算 | `replace_compacted` 重写历史 | 自动压缩保留前缀 developer | `remove_first_item` 删最旧并连带 call/output 对 |
| opencode | `overflow.ts` 阈值 + compaction | 单条 user message 摘要 + Prune 原地清空 | `preserveRecentBudget` turn 边界 | Prune：`[Old tool result content cleared]`；`filterCompacted` 读取期重排 |

**共性**：都采用「保最新 tail + 压缩/清空最旧 head + 不拆散 tool_call/result 对」三原则。差异在触发方式（阈值 vs 手动 vs 混合）与压缩产物形态（grok-build/hermes 保留可再摘要链，opencode 用独立 compaction message + prune 字面量）。

### 6.3 工具调用与结果表示
| 框架 | 调用表示 | 结果表示 | 孤儿处理 |
|---|---|---|---|
| grok-build | `ContentBlock::ToolUse`（assistant 内） | `ContentBlock::ToolResult`（User 消息内） | 延迟 flush 自动聚合 |
| hermes | `tool_calls[]`（assistant） | `role:"tool"` + `tool_call_id` | `_sanitize_api_messages` 补 stub |
| codex | `ResponseItem::FunctionCall` | `FunctionCallOutput{call_id,output}` | `ensure_call_outputs_present` / `remove_orphan_outputs` |
| opencode | `tool-${name}` part | `output-available` / `output-error` | pending 强制补 `output-error` |

### 6.4 多模态处理
| 框架 | 归一化 | 不支持时 | 容量估算 |
|---|---|---|---|
| grok-build | `ContentBlock::Image`（Base64/Url） | `[invalid image:…]` 文本 | `strip_images` 占位 |
| hermes | 三种 wire 形态由 adapter 转换 | 压缩时剔除陈旧工具结果图 | ~1500 token/张 |
| codex | `ContentItem::InputImage` + 预处理/重采样 | `strip_images_when_unsupported` | 折扣估算 |
| opencode | `Image.normalize` 缩放/质量阶梯 | 抽出合成 user message / `ERROR:` 文本 | `stripMedia` 降级文本 |

### 6.5 关键数据结构对照
| 概念 | grok-build | hermes | codex | opencode |
|---|---|---|---|---|
| 消息单元 | `ConversationItem` | `Dict` | `ResponseItem` (+`Envelope`) | `SessionV1.Part` / `WithParts` |
| 请求载荷 | `MessagesRequest` | `api_messages` | `ResponsesApiRequest` / `Prompt` | `LLM.StreamInput` / `ModelMessage[]` |
| 历史存储 | `Vec<ConversationItem>` | `List[Dict]` | `Arc<Vec<ResponseItemEnvelope>>` | DB `WithParts[]` |
| 工具定义 | `ToolParam` | `tool_calls` / json | `ToolSpec` / `ResponseItem` | `ToolState` part |

---

## 7. 共性与差异总结

### 共性（四个框架一致的设计哲学）
1. **分层系统提示 + 缓存前缀保护**：静态身份/指导 + 动态上下文（skills/tools/环境/记忆）严格分层；动态内容尽量不进 system（注入 user/developer 或尾部 assistant），以最大化 prompt-cache 前缀命中。
2. **保尾弃头 + 不拆 tool 对**：压缩/截断一律保留最新 tail，压缩最旧 head，且都把 tool_call 与 tool_result 作为不可分割单元（grok-build `snap_to_safe_boundary`、hermes `_align_boundary_backward`、codex 连带 call/output 对、opencode 强制补 `output-error`）。
3. **发送副本与持久历史分离**：grok-build 重新归一化；hermes `_clone_message_for_send`；codex `for_prompt` 归一化；opencode 每步全量重建——都不直接改持久记录。
4. **多模态惰性处理**：图像在模型不支持或被压缩时降级为文本/占位/合成 user message，而非整条丢弃。
5. **LLM 驱动的可再摘要链**：grok-build 与 hermes 明确支持「旧摘要回喂 LLM 再摘要」，并保留用户查询元数据避免雪崩。

### 差异
- **API 形态**：grok-build→Anthropic Messages；hermes→OpenAI Chat；codex→OpenAI Responses（developer 角色，无 system）；opencode→AI SDK 多 provider。
- **系统角色**：codex 用 `developer`；其余用 `system`。
- **压缩触发**：hermes/opencode 阈值自动；codex 手动 + 远端混合；grok-build 预算/轮次驱动。
- **压缩产物**：opencode 额外有 Prune 字面量清空 + 读取期 `filterCompacted` 重排（数组非时间序）；grok-build/hermes 保留再摘要链。
- **消息重建代价**：opencode 每步全量从 DB 重建（结构最清晰、最易调试）；codex 用 `Arc<Vec>` 共享 + 归一化（性能最优）。

---

## 8. 算法对比与最优选型

上面第 6–7 节是按「维度」横向铺陈，本节改为**按「算法优劣」做定量对比并选出最优**，给出可落地的选型结论。

### 8.1 评估维度与权重

| 维度 | 代号 | 权重 | 说明 |
|---|---|---|---|
| 系统提示缓存命中率 | C1 | 0.20 | 静态系统提示能否稳定前置以命中 prompt-cache，决定每轮 token 成本 |
| 历史压缩质量 | C2 | 0.20 | 保尾弃头、不拆 tool 对、可再摘要链、结构化摘要的完整度 |
| 工具/多模态鲁棒性 | C3 | 0.15 | 孤儿 tool 对修复、多模态降级、schema 清洗的完备性 |
| 性能/开销 | C4 | 0.15 | 每轮重建 vs 共享/复用，长会话下的 CPU/内存成本 |
| 架构解耦/可维护性 | C5 | 0.15 | compaction 是否与 provider 解耦、是否独立可单测 |
| 动态上下文注入正确性 | C6 | 0.15 | 动态内容（skills/环境/记忆）注入位置是否破坏缓存前缀 |

> 打分 1–5（5 最优），加权总分归一化到 100。

### 8.2 七维评分表

| 框架 | C1 缓存 | C2 压缩 | C3 鲁棒 | C4 性能 | C5 解耦 | C6 注入 | **加权总分** |
|---|---|---|---|---|---|---|---|
| **grok-build** | 5 | 5 | 5 | 4 | 5 | 4 | **94** |
| **codex** | 4 | 4 | 5 | 5 | 4 | 4 | **86** |
| **hermes-agent** | 5 | 4 | 4 | 3 | 3 | 5 | **81** |
| **opencode** | 4 | 4 | 4 | 3 | 4 | 4 | **77** |

加权计算示例（grok-build）：`5×0.2 + 5×0.2 + 5×0.15 + 4×0.15 + 5×0.15 + 4×0.15 = 4.70 → 94`。

### 8.3 逐项对比结论

- **C1 缓存命中（grok-build / hermes 并列最优）**
  - grok-build 把 system 抽成**独立字段**并显式 `apply_cache_breakpoints` 打缓存断点，语义最干净；
  - hermes 用**会话级缓存单例系统提示**逐字复用 + 末端打 prompt-cache 标记，命中率同样最高，但标记逻辑依赖「最后再打」的时序约束，较脆弱；
  - codex/opencode 用「保前缀删除最旧项 / 固定前 2 后 2 打点」，稳定但精细度略低。
- **C2 压缩质量（grok-build 最优）**
  - 唯一做到 **provider-无关 + 可再摘要链**（`separate_prior_user_queries` 保留 `<grok_user_queries>` 块防止元数据雪崩）+ `snap_to_safe_boundary` 不拆 tool 对 + `select_turns_to_compact` 从后向前预算累计；
  - hermes 的 5 阶段（prune→保头→保尾→LLM 摘要→增量）也强，但再摘要链弱于 grok-build；
  - codex 的 `replace_compacted` + 远端压缩强，但再摘要链不明显；
  - opencode 的 compaction+prune 双机制最实用，但读取期 `filterCompacted` 重排使数组非时间序，调试心智负担大。
- **C3 鲁棒性（grok-build / codex 并列最优）**
  - grok-build 的**延迟 flush**自动把连续 assistant/tool 聚合成正确序列，从结构上杜绝孤儿工具对；
  - codex 用 `ensure_call_outputs_present` / `remove_orphan_outputs` / `normalize` 做显式修复，最严谨；
  - hermes/opencode 靠 `_sanitize_api_messages` / 强制补 `output-error` 事后修补，有效但属「补救」而非「结构保证」。
- **C4 性能（codex 最优）**
  - codex 用 `Arc<Vec<ResponseItemEnvelope>>` 共享 + `for_prompt` 惰性归一化，长会话几乎零拷贝；
  - grok-build 每轮重新归一化但 Rust 下开销可控（4 分）；
  - hermes 每轮 `_clone_message_for_send` 全量深拷贝、opencode 每步全量从 DB 重建，长会话成本最高（3 分）。
- **C5 解耦（grok-build 最优）**
  - 唯一把 compaction 抽成**独立 provider-无关 crate**（`xai-grok-compaction`），可单测、可换 provider；其余三者压缩逻辑与各自协议耦合。
- **C6 动态注入（hermes 最优）**
  - hermes 明确把动态上下文注入 **user 消息**而非 system（注释点明改 system 会破缓存前缀），把「缓存不可破坏」作为硬约束；
  - grok-build 上游合并、codex developer 前缀、opencode reminder 追加到最后 user，均正确但约束不如 hermes 显式。

### 8.4 最优选型结论

**综合最优：grok-build 的消息构建 + 压缩算法。**

理由：在权重最高的 C1（缓存）、C2（压缩）两项均拿满分，C3/C5 也并列最优，仅在 C4（性能，Rust 下可接受）与 C6（注入）略逊于 codex/hermes，整体加权 94 分明显领先。其「`build_messages_request` 只做纯函数式归一化（无 I/O、无截断）+ 独立 compaction crate 做历史管理」的两层分离，是四者中最清晰、最可移植、最易对齐到 mowen 的架构。

**分场景亚军**：
- 若**极致性能/长会话**优先 → 选 **codex**（Arc 共享 + 惰性归一化，C4=5），代价是 Responses API 与 `developer` 角色的协议绑定；
- 若**缓存命中率极致追求** + 易调试 → 选 **hermes**（会话级系统提示单例），代价是每轮深拷贝性能与单体压缩器；
- 若**落地清晰度/可调试**优先 → 选 **opencode**（每步全量重建、AI SDK 中间件链最直观），代价是性能与读取期重排的心智负担。

### 8.5 推荐落地架构（给 mowen）

不必只抄一家，建议取各家之长组成混合最优：

1. **消息构建层**（对齐 grok-build）：`build_messages_request` 做成**纯函数**——输入持久消息 → 输出 wire `messages`，不做 I/O、不做截断；tool 对用「延迟 flush」思路聚合，从结构上杜绝孤儿。
2. **压缩引擎层**（对齐 grok-build）：抽成**独立、provider 无关的 compaction 模块**，支持 `select_turns_to_compact`（从后向前预算）+ `snap_to_safe_boundary`（不拆 tool 对）+ **可再摘要链**（保留用户查询块防雪崩）。
3. **系统提示层**（对齐 hermes）：**会话级缓存单例**系统提示（静态 identity+通用指导恒定前置），动态内容（skills/环境/记忆）注入 **user/developer** 而非 system，保 prompt-cache 前缀命中。
4. **历史存储层**（对齐 codex）：用共享引用 + 惰性 `for_prompt` 归一化，避免每轮深拷贝；超窗口时「删最旧并连带其 tool 对」保前缀。
5. **多模态层**（四家共性）：模型不支持/压缩时降级为占位文本或合成 user 消息，不整条丢弃。

> 一句话：**grok-build 的架构为骨，hermes 的缓存策略为魂，codex 的性能手法为筋**——三者组合即当前四框架中的最优 buildmessage 算法。

---

## 9. 对 mowen 系列的启示（参考）

结合 `docs/feature-gap-grok-build.md` 的对齐目标，可借鉴：

1. **发送副本 vs 持久历史分离**：mowen MessageBuilder 应坚持「只读持久消息 → 归一化副本 → 发给模型」模式，避免 in-place 改写。
2. **不拆 tool 对**：压缩/截断时优先保护 tool_call↔tool_result 的完整性（grok-build `snap_to_safe_boundary` / hermes `_align_boundary_backward` 思路）。
3. **缓存前缀保护**：动态上下文（skills/环境/记忆）注入 user/developer 或尾部 assistant，静态系统提示恒定前置以保 prompt-cache 命中率。
4. **可再摘要链**：历史压缩产物应可被再次压缩（grok-build `separate_prior_user_queries` 保留 `<user_queries>` 块），防止元数据跨次膨胀。
5. **多模态降级**：模型不支持或压缩时，图像降级为占位文本/合成用户消息，而非整条丢弃或报错。
6. **代码组织**：grok-build 把「压缩」抽成独立 provider-无关 crate（`xai-grok-compaction`），mowen 可类比把 compaction 与具体 provider 的 messages 组装解耦。

---

## 10. 落地状态（mowen-go 已实现 ✅）

最优算法已落地为本项目 `src/internal/buildmessage` 独立包，代码规范：**独立包 + 接口 + 实现类 + 工厂类**。

| 层 | 文件 | 对应 |
|---|---|---|
| 独立包 | `src/internal/buildmessage/` | grok-build 独立 crate |
| 接口 | `builder.go` `MessageBuilder`（BuildContext / BuildRequest 两方法） | grok-build 压缩/组装分离 |
| 实现类 | `optimized_builder.go` `OptimizedBuilder` | 综合最优（grok-build+hermes+codex） |
| 工厂类 | `factory.go` `BuilderFactory` + `Default()` + `WithCompactor(...)` | 隐藏构造细节、可注入替换 |
| 压缩引擎（独立） | `compactor.go` `Compactor` 接口 + `DefaultCompactor` | grok-build xai-grok-compaction |
| 纯函数归一化 | `normalize.go` `repairOrphanToolPairs` / `mergeConsecutiveUsers` / `multimodalDowngrade` | grok-build snap_to_safe_boundary / hermes |
| 会话级系统提示缓存 | `system_cache.go` `SystemPromptCache` | hermes 缓存单例 |

**已接入全部 LLM 调用点（对齐收敛完成 ✅）**：

| 调用点 | 文件 | 接入方式 |
|---|---|---|
| 主 agent 循环（流式） | `src/internal/agent/impl/default_agent.go` | `prepareContext`→`BuildContext`；`buildChatRequest`→`BuildRequest` |
| 主 agent 循环（非流式 `callSync`） | 同上 | 复用 `BuildRequest` 产物 `cr` |
| **评审员 agent 循环（多轮工具）** | `src/internal/reviewer/impl/default_reviewer_agent.go` | 每轮 `builder.BuildRequest(messages, …)`（孤儿工具对修复覆盖多轮 tool 循环） |
| **自动评审员推荐（单发）** | `src/internal/web/handler/review_auto_reviewers.go` | `BuildRequest` 统一装配，`ToolChoice:"required"` 经 `Request.ToolChoice` 透传 |

- 旧 `memory/services.BuildDetailed` 及其 `Build/BuildB/Trim` 包装 **已整体退役删除**（零外部调用方，由 `buildmessage` 完全取代）；仅留 `sqlite_memory_store.go:40` 注释指向新包。
- `Request` 新增 `ToolChoice` 字段（默认空串=下游序列化 `auto`），向后兼容主 agent 路径。

### 10.1 压缩算法对齐补全（token 预算 + 可再摘要链）

早期「已接入」仅完成**结构对齐**（独立 `Compactor`），算法本身仍是 mowen 旧逻辑：字符预算 + 单次可选摘要。现已补齐 grok-build 最优压缩的两块缺失（§6.2 / §8.3-C2 满分项）：

1. **token 预算（对齐 grok-build/hermes）**：
   - `Request.TokenBudget` 新增；`TokenBudget>0` 时压缩以 **token 估算**尺寸（经可插拔 `TokenEstimator`，默认 `len/4` 启发式，对齐 opencode `Token.estimate`），否则回退 `CharBudget` 字符预算（向后兼容）。
   - `ConfigService` 新增 `ContextTokenBudget()`（接口 `config_service.go` / 实现 `aimgmt.go` / 算子覆盖 `merged.go`）；未显式配置 `ai.context.tokenBudget` 时默认取字符预算 `1/4`。
   - `DefaultAgent.prepareContext` 已接入 `TokenBudget: a.config.ContextTokenBudget()`；压缩诊断日志按模式输出「估算尺寸=…token / 预算=…」或「…字符」。
   - 工厂 `WithTokenEstimator(...)` 可注入自定义估算器（与 `WithCompactor` 互斥：注入自定义引擎时跟随其自身构造参数）。
2. **可再摘要链（对齐 grok-build `separate_prior_user_queries`）**：
   - `splitForResummary(middle)` 把中段拆为 `(旧摘要文本, 用户查询, 待摘要 feed)`；旧 `[历史摘要]` 回喂 LLM 再摘要（摘要的摘要），user 查询抽离为 `<user_queries>` 块保留，防止元数据雪崩。
   - 仅在 `Summarizer != nil` 且 `len(feed)+len(prior) >= 2` 时触发；摘要产出后中段清空、折叠为单条 `[历史摘要]`；摘要器返回空则放弃摘要、中段原样保留（assembly 照常使用）。

**验证**：`go build ./...` 通过；`go vet ./...` 全绿；`buildmessage` 包单测全绿，新增：
- `TestDefaultCompactor_TokenBudgetMode` / `TestDefaultCompactor_TokenEstimatorWired`：token 预算模式生效（与默认 len/4 估算临界行为相反，证明确实走 token 估算）。
- `TestDefaultCompactor_ReSummaryChain`：旧摘要回喂摘要器、user 查询保留为 `<user_queries>`、输出仅一条 `[历史摘要]`（旧摘要被消费而非重复）。
- `TestFactory_WithTokenEstimator`：工厂注入的估算器真实生效。`config` 包单测全绿。
> 说明：完整「起服务 + 真实模型端点」e2e 需可用模型服务（当前内网 `192.168.8.223:8883` 偶发挂起），未在此环境实跑；算法正确性已由单测覆盖。

---

*注：本文所有 `file:line` 引用均来自 2026-09-02 各仓库当前快照（`agent/grok/agent` 下 grok-build / hermes-agent / codex / opencode），具体行号随版本演进可能漂移，引用时请结合上下文确认。*
