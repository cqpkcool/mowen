# 文本编辑 Function Calling 函数实现对比调研

> 调研对象：`D:\dev\gencode\workspace\agent\grok\agent` 下的四个项目
> - `codex`
> - `grok-build`
> - `hermes-agent`
> - `opencode`
>
> 调研焦点：各项目里「AI agent 编辑文件文本」的 function calling 工具，其**定位文本、匹配方式、唯一性/歧义处理、写回策略**的实现逻辑与优缺点。

---

## 一、各项目编辑工具概览

| 项目 | 主编辑工具 | 输入范式 | 匹配粒度 | 是否模糊 |
|------|-----------|---------|---------|---------|
| codex | `apply_patch` | 自定义补丁 DSL（`*** Begin/Update File:` + `@@` hunk） | 行级连续块 | 是（4 级渐宽） |
| grok-build | `search_replace`（主力）+ `hashline_edit` + `apply_patch` | `old_string`/`new_string` 子串替换 + 行号锚点 + 补丁 | 字节子串 / 行锚点 | 否（精确 + 混淆字符兜底） |
| hermes-agent | `patch`（`replace` 默认 / `patch` V4A 模式）+ `write_file` | `old_string`/`new_string` 替换 + 多文件补丁 | 字符偏移 | 是（9 级渐宽） |
| opencode | `edit`（模糊，现行）+ `apply_patch`（4 级行匹配）+ `write`；v2 `core` 为精确 `edit` + CAS 写 | `oldString`/`newString` 替换 + 补丁 DSL | 字符偏移 / 行 | 是（9 级）/ 否（v2） |

---

## 二、核心实现逻辑对比表

| 维度 | codex · `apply_patch` | grok-build · `search_replace` | hermes-agent · `patch` | opencode · `edit` |
|------|----------------------|------------------------------|------------------------|-------------------|
| **定位方式** | 行序列中搜索 `old_lines` 连续块（`seek_sequence`） | 字节级精确 `match_indices` 子串（`old_string`） | 字符偏移，9 策略链（`fuzzy_find_and_replace`） | 字符偏移，9 个 replacer 级联（`replace`） |
| **模糊匹配层级** | 4 级：精确 → rstrip → trim → Unicode 归一化 | 0 级模糊；仅精确匹配 + Unicode 混淆字符兜底（带 roundtrip 校验） | 9 级：exact → line_trimmed → whitespace → indentation_flexible → escape → trimmed_boundary → unicode → block_anchor(Levenshtein) → context_aware | 9 级：Simple → LineTrimmed → BlockAnchor(Levenshtein 0.65) → WhitespaceNormalized → IndentationFlexible → EscapeNormalized → TrimmedBoundary → ContextAware → MultiOccurrence |
| **唯一性处理** | **不校验**，取第一个命中（静默误改风险） | **强制唯一**：多次命中且非 `replace_all` → 报错；`replace_all` 全替换 | **强制唯一**：>1 命中非 `replace_all` → 报错并给行号片段；模糊策略下禁 `replace_all` | 歧义时**升级到更模糊的策略**继续找唯一块；找不到才报错 |
| **失配行为** | 完全找不到 → 报 `Failed to find expected lines` | 无匹配 → `NoMatchesFound` + 混淆字符提示；相等 → 拒 | `Could not find...` + `Did you mean?`（空白可视化）+ 已应用检测转空操作 | `Could not find...` + 过大匹配 `isDisproportionateMatch` 拒绝 |
| **过大/越界保护** | `pattern.len()>lines.len()` 边界保护；EOF 哨兵重试 | 拒绝 `old==new`；空 `old` 视为新建文件 | 拒绝空白-only、全等字符串；**转义漂移阻断**；**JSON/YAML/TOML 失败即拒** | `isDisproportionateMatch`：匹配块远大于 `oldString` 时拒绝 |
| **写回策略** | `fs.write_file`；NormalizeToLf 或保行尾；自动建父目录 | CRLF→LF 归一化匹配，写回还原 CRLF；`fs.write_file` | 经 shell 子进程：原子写（临时文件+rename）、BOM/CRLF 保留、**写后读回校验** | `writeWithDirs` + BOM/CRLF 保留 + 可选 formatter + LSP；v2 用 `writeIfUnchanged` CAS |
| **多文件/补丁** | 原生支持 Add/Move/Delete/Update | `apply_patch` 同 codex 4 级 | `patch` V4A 模式：两阶段（先整体校验再应用）overlay 处理 MOVE/UPDATE 依赖 | `apply_patch` 4 级行匹配；v2 `core` 暂不支持 move |
| **并发/安全** | 单文件内串行；无外部修改检测 | 无读前校验（仅建议，不运行时强制） | 多文件按排序加 per-path 锁防死锁；path security / approval / staleness 层 | 现行版**无 staleness 守卫**（读后即写）；v2 `core` 有 CAS |

---

## 三、逐项优缺点分析

### 1. codex · `apply_patch`
- **优点**
  - 4 级模糊 + Unicode 标点归一化，对 LLM 常见的尾随空白、花体引号、dash 极宽容，鲁棒性高。
  - EOF/尾部换行哨兵重试，避免「差一个换行符」整补丁失败。
  - 流式解析 + 进度事件体验好；自动建父目录、支持移动文件、精确增量追踪。
- **缺点**
  - **不做唯一性校验**，出现多次的 `old_lines` 静默匹配第一个，可能改错位置。
  - 模糊匹配（trim/unicode）可能误命中「内容相同但位置错」的行，且首匹配优先。
  - 行级粒度，不支持列级/字节级；默认给文件末尾补换行符会改变无尾换行文件。

### 2. grok-build · `search_replace`
- **优点**
  - 强制 `old_string` 精确唯一，歧义显式报错，几乎杜绝「改错位置」。
  - Unicode 混淆字符兜底带 **roundtrip 校验**，既能纠正智能引号/破折号，又不会把 `--` 内部误匹配。
  - CRLF 透明（匹配转 LF、写回还原），跨平台安全；错误提示丰富引导模型消歧。
- **缺点**
  - **仅精确子串，对空白/缩进/换行差异零容忍**（归一化只覆盖混淆字符不覆盖空白），是模型常见失败模式。
  - 无运行时「读后才可编辑 / 外部修改检测」，存在竞态风险。
  - `replace_all=true` 盲目全替换无逐处确认；无行范围限定。

### 3. hermes-agent · `patch`
- **优点**
  - 鲁棒性极强：9 级从精确到相似度递进，扛住空白/缩进/转义/Unicode 偏差；相似度阈值已收紧（0.50/0.70/0.80）避免误改。
  - **防损坏护栏最全**：转义漂移阻断、JSON/YAML/TOML 失败即拒门禁、写后读回校验、空白-only/全等拒绝、BOM/CRLF 保留。
  - **已应用检测**把重复补丁转成成功空操作；连续失败升级提示；歧义返回行号片段与「Did you mean?」可视化，极大降低试错成本。
  - V4A 两阶段校验（先整体校验再应用）不留半吊子状态；多文件按序加锁防死锁。
- **缺点**
  - 相似度策略仍有误改风险（两段很像的代码可能被误命中），且对单行/无锚点场景保护较弱。
  - 归一化位置映射是 best-effort，复杂 Unicode 可能偏移不准。
  - `context_aware`/`block_anchor` 对超大文件是 O(N·M) 偏慢。
  - 强依赖 shell 子进程，`cat`/管道读写在 Windows/MSYS、远程后端下平台 papercut 多。
  - 非 exact 命中时会隐式改写 `new_string`（缩进重对齐 / 反转义 / Unicode 保留），理论上仍可能写出非模型本意内容。

### 4. opencode · `edit`
- **优点**
  - 模糊 9 级级联鲁棒；`BlockAnchorReplacer`（Levenshtein 中行相似度）最 resilient。
  - `isDisproportionateMatch` 防止模糊匹配器吞掉过大块；BOM/CRLF 处理细致。
  - v2 `core` 增加 `writeIfUnchanged` **原子 CAS**，防 read→write 间丢失更新。
- **缺点**
  - 现行 `edit`/`apply_patch` **无 staleness 守卫**，读后即写，并发编辑会丢失。
  - 模糊会匹配到「非预期但相似」的块（优先「有匹配」而非「正确匹配」）。
  - 现行 `edit` 的 prompt 写的是「exact string replacement」，与真实模糊行为矛盾，易误导模型。
  - `apply_patch` 仅 4 级行匹配（无 indent-flexible/block-anchor/Levenshtein），缩进漂移时不及 `edit`。
  - 两包实现不一致、有死代码；`apply_patch` 无原子多文件事务，失败可留半成品。

---

## 四、最佳算法选定：hermes-agent · `patch`（模糊 replace 模式）

### 4.1 为什么选它
在「编辑成功率（容错）」与「编辑正确性（防破坏/防误改）」之间，hermes-agent 的 `patch` 是**唯一同时做到**这两点的设计：

1. **容错等级最高**：9 级从精确到相似度的渐宽匹配，覆盖 LLM 几乎全部常见偏差（缩进、空白、转义、Unicode），匹配成功率最高。
2. **防破坏护栏最全**：
   - 转义漂移阻断（防止把字面反斜杠写进源码）；
   - JSON/YAML/TOML 写入前语法门禁（失败即拒，不落盘）；
   - **写后读回校验**（write→readback 比对，捕获静默持久化失败）；
   - 空白-only / 全等字符串直接拒绝。
3. **唯一性 + 可解释**：>1 命中非 `replace_all` 即报错并给出每处行号片段，杜绝静默误改；完全找不到时给「Did you mean?」空白可视化，显著降低后续试错回合。
4. **重复补丁降噪**：`is_already_applied` 把重复补丁转成成功空操作，避免模型死循环重试。
5. **并发安全**：多文件按排序顺序加 per-path 锁，`ExitStack` 防死锁。

> 相比之下：codex 放弃唯一性（静默误改风险大）；grok-build 精确匹配对空白零容忍（失败率高）；opencode 现行版缺少写后校验与 staleness 守卫、且 prompt 与行为矛盾。hermes 在「像 codex 一样容错」的同时，补上了它们都缺的「防破坏 + 可解释」护栏。

### 4.2 核心算法详解

入口：`patch_tool` → `ShellFileOperations.patch_replace` → `fuzzy_find_and_replace`（`tools/fuzzy_match.py`）。

**（1）9 级策略链（核心定位逻辑）**
```python
strategies = [
    ("exact", _strategy_exact),                  # 1. 精确子串 content.find
    ("line_trimmed", _strategy_line_trimmed),    # 2. 逐行 strip 首尾空白
    ("whitespace_normalized", ...),              # 3. 多空白折叠成单空格
    ("indentation_flexible", ...),               # 4. 忽略所有缩进
    ("escape_normalized", ...),                  # 5. 还原 \n \t \r 字面转义
    ("trimmed_boundary", ...),                   # 6. 仅 trim 首/尾行
    ("unicode_normalized", ...),                 # 7. 智能引号/破折号/全角空格→ASCII
    ("block_anchor", ...),                       # 8. 首尾行锚定 + 中行相似度
    ("context_aware", ...),                      # 9. 逐行 0.80 相似度 + 首尾锚点
]
```
命中即采用该策略（`return` 首胜），归一化类策略通过 `_map_positions_norm_to_orig` 把偏移映射回原文。

**（2）唯一性 / 歧义处理**
```python
if len(matches) > 1 and not replace_all:
    locations = _format_match_locations(content, matches)
    return content, 0, None, (
        f"Found {len(matches)} matches for old_string. "
        f"Provide more context to make it unique, or use replace_all=True. "
        f"Matches:\n{locations}"          # 直接给出 L<行号>: <片段>
    )
# 相似度类策略（block_anchor/context_aware）下禁止 replace_all
if replace_all and len(matches) > 1 and strategy_name in _SIMILARITY_STRATEGIES:
    return content, 0, None, "replace_all only applies to exact matches..."
```

**（3）写回（倒序替换，避免偏移漂移）**
```python
sorted_matches = sorted(matches, key=lambda x: x[0], reverse=True)
for start, end in sorted_matches:
    result = result[:start] + adjusted + result[end:]
```

**（4）防破坏护栏（关键加分项）**
```python
# 转义漂移：命中非 exact 且 new_string 含字面 \' \" 或双反斜杠而文件实际没有 → 阻断
if _detect_escape_drift(...):
    return ..., "Escape drift detected; ..."   # 防止把字面反斜杠写进源码

# 写后读回校验（file_operations.py:2329）
reread = self.read_file(path); reread = normalize(reread)
if reread != normalize(new_content):
    return WriteResult(ok=False, error="write verification failed")

# JSON/YAML/TOML 失败即拒门禁（file_operations.py:2028）
if looks_like_json(content) and json.loads(content) fails:
    return reject("invalid JSON, not written")
```

**（5）已应用检测（降噪）**
```python
def is_already_applied(content, old_string, new_string):
    # 保守判定：new_string 长度≥8 且精确出现、old_string 已消失 → 视为成功空操作
    return len(new_string) >= 8 and new_string in content and old_string not in content
```

### 4.3 仍可改进的点（若采用该算法的建议）
- 相似度策略对超大文件 O(N·M)，可对文件 > N 行时跳过 8/9 级或改用索引。
- shell 子进程依赖导致平台 papercut，可改为内存 `str.replace` + 临时文件原子写，去掉 `cat` 读写。
- 增加**读前快照 / staleness 守卫**（如 opencode v2 的 `writeIfUnchanged` CAS），防 read→write 间外部改动丢失。

---

## 五、结论与建议

| 项目 | 编辑成功率 | 正确性/防破坏 | 可解释性 | 综合 |
|------|-----------|--------------|---------|------|
| codex | ★★★★ | ★★（无唯一性） | ★★★ | 容错强但静默误改风险 |
| grok-build | ★★（对空白零容忍） | ★★★★（精确唯一） | ★★★★ | 最严谨但失败率高 |
| **hermes-agent** | ★★★★★ | ★★★★★ | ★★★★★ | **综合最佳** |
| opencode | ★★★★ | ★★★（缺守卫） | ★★★ | 鲁棒但护栏不全 |

**结论**：若要在新项目中选型，推荐以 **hermes-agent 的 `patch`（9 级模糊 + 防破坏护栏 + 已应用检测）** 为基线，并补上 opencode v2 的 `writeIfUnchanged` CAS 守卫，形成「高容错 + 强护栏 + 防丢失更新」的最终方案。

---
*调研方法：对四个项目分别静态走查编辑工具的工具定义、匹配/替换核心函数、模糊/补丁解析器与写回路径，提取关键代码与行号。所有结论基于源码阅读，未做运行时验证。*
