# 死码 / 死锁形状检测器（只读，不写任何文件）

自研：本机 staticcheck 是用 go1.22 构建的，模块要求 go1.25+，跑不起来，
所以自己按 AST 扫。两个工具都是只读的 —— 摘除动作另用工具做，不入库（批量删代码的脚枪别放在仓库里）。

## 用法

```bash
cd e2e/deadscan

# 1) 死码：列出「除自身声明外零引用」的顶层声明（func/method/type/const/var）
go run ./... ../../src          # 注意：scan.go 与 deadlock.go 同为 main，须分目录或用 go run <file>
go run ./scan.go ../../src      # 推荐：直接跑单文件
go run ./deadlock.go ../../src
```

输出三类：

| 类别 | 含义 | 处置 |
|---|---|---|
| `DEAD` | 生产与测试里都零引用 | 候选删除（**但必须先查 docs/ 有没有「裁定保留」**） |
| `STRONLY` | 生产零引用，但出现在某个 Go 字符串字面量里 | **永不删** —— 围栏测试常按源码文本锚定声明（Win32 常量对照表、`"func (b *SessionOutputBus) HasBuffer("`） |
| `TESTONLY` | 只被测试引用 | 一般不删：多数是围栏/契约的观测口 |

## 2) 死锁形状

`deadlock.go` 只查本项目最致命的一种：`DataStore` 连接池 `MaxOpenConns(1)` 且 `ds.Exec(fn)`
在整个 fn 期间持有不可重入的 `ds.mu` —— 于是「rows 未 Close 就在循环体内再调 ds.Exec/QueryRow」
是**必然自锁**。工具用 AST 精确判定（只在同一 for 体内找 SQL 调用），不跨函数误报。

## 红线（2026-10-08 实战踩出来的）

1. **删之前必须 grep `docs/`**：`FirstTokenMs`、`LoopStatusExhausted`、`web/handler/util.go` 的 `nz`
   三枚都被文档明确裁定「零引用但不删」，自动扫描看不见这个约定。已删过一次、靠围栏测试捞回来。
2. **摘除清单不能跑第二遍**：清单是 `file:line`，第一次删完行号就失效了，再跑会删到别的声明。
   实测多删了 13 处，靠备份还原。（要跑就每次重新生成清单。）
3. **备份别放在仓库里**：`tmp/` 下的备份副本会让 `TestFunctionMapCitationsAreNotDead`
   把「裸文件名」判成多个候选而报错。备份放仓库外。
