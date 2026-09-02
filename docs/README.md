# mowen-go 文档索引

本目录存放 mowen-go 的设计文档、需求文档与审计记录。按主题分组，便于检索。

## 架构与机制
- [数据刷新机制（事件驱动 SSE 推送）](data-refresh-architecture.md) — 用服务端事件总线 + `/status-stream` SSE 替代前端定时轮询；含事件表、发布点、前端消费、验证脚本与扩展指南。
- [评审委员会面板精简与手动刷新 + 跑次明细/忙态修复](overview.md) — 委员会面板从 2.5s 轮询改为手动刷新、跑次明细「评审对象」卡、忙态 chatStatus 修复等变更的完整记录。

## 评审 / 委员会
- [评审流程：代码 vs 需求对照](review-flow-code-vs-requirements.md) — 评审流程实现与需求文档的逐条对照。
- [实时评审与员工切换审计](review-realtime-and-worker-switch-audit.md) — 实时评审、员工切换时的状态/数据一致性审计。
- [Agent 循环：员工-评审员](agent-loop-worker-reviewer.md) — 员工 agent 循环与评审员协作机制。

## 需求
- [需求总文档](requirements.md) — 产品/功能需求主文档。
- [反思模块需求 v3（配置切换式）](reflect-requirements.md) — 反思模块需求：一次图运行 = 一个 worker 的 agent loop，每个节点只是**切换一次 worker 配置**（换模型 / 角色 / 系统提示词）来发现问题并自己改。含术语表、编号化规则（R-xx）、对齐的验收清单（A-xx）、唯一可调参数表（P-xx）。取代所有旧版本。
- [反思需求审批记录 2026-09-02](reflect-requirements-review-2026-09-02.md) — 对旧版反思需求的审批结论：待定项裁决、评审发现的问题清单、用户拍板项、文档修订清单。

## 后台任务
- [后台任务面板](background-tasks-panel.md) — 后台任务面板的实现与设计。

## 代码评审
- [代码评审优化](code-review-optimization.md) — 代码评审流程的优化记录。
- [代码评审死锁/效率/风格](code-review-deadlock-efficiency-style.md) — 评审中死锁、效率与风格问题的专项分析。

## 能力对比
- [文本编辑 vs Function Calling 对比](text-edit-function-calling-comparison.md) — 文本编辑与 function calling 两种能力的对比分析。

## 验收与审计
- [验收审计 2026-08-28](acceptance-audit-2026-08-28.md) — 一轮验收审计记录。
