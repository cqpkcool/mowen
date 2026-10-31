#!/usr/bin/env bash
# 一键验证：单实例锁（真进程，不开浏览器）。
#
# 守护的硬指标（为什么必须有：worker.db 是单文件 SQLite，两个进程同开一个库会互踩，
# 两边都会跑 ResumeAll 把同一批 pending 任务再跑一遍）：
#   1) 同数据根第二次启动必须**拒绝**：退出码 3（与真故障的 1 分开，自动拉起才不会当成崩溃重启）
#   2) 拒绝时要把在跑实例的服务地址报出来 —— 这是用户唯一能照做的信息
#   3) 被拒的那次不许占住任何端口（否则用户面对的是「地址在但界面是空的」）
#   4) 另一个数据根必须能与它并存：锁的键是数据根，不是「一台机器一个进程」
#   5) 持有者被强杀后必须能重新启动 —— 这条判死「pid 文件」那种实现
#
# 用法：bash e2e/run_instance_lock.sh
# 环境变量：
#   MOWEN_E2E_PORT   第一个实例端口（默认 8443；另两个口取 +1/+2，见下面 SECOND_PORT）
#   MOWEN_E2E_BIN    待验证可执行文件（默认 ../server.exe）
#
# 退出码：0=全通过 · 1=断言失败 · 2=环境/脚本异常
# shellcheck source=lib/harness.sh
source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -W 2>/dev/null || pwd)/lib/harness.sh"

E2E_PORT="${MOWEN_E2E_PORT:-8443}"
# 另两个口跟着 E2E_PORT 走（+1/+2，缺省时仍是原来的 8444/8445）。写死的话，本机一旦把
# 8439~8538 划进 Windows 的 tcp 排除段（Hyper-V/WinNAT 的动态保留，重启后会挪位），
# 改 MOWEN_E2E_PORT 也搬不走整套件 —— 三个口得一起挪才跑得起来。
SECOND_PORT=$((E2E_PORT + 1))   # 第二次启动想用这个口（被拒后必须仍然空闲）
ALT_PORT=$((E2E_PORT + 2))      # 另一个数据根的常驻口（与 E2E_PORT 并存）
DATA_DIR="$E2E_RUNDIR/.mowen-instance-lock"
ALT_DIR="$E2E_RUNDIR/.mowen-instance-lock-alt"

e2e_init "instance_lock" || exit 2
e2e_require_bin || exit 2

T0=$(e2e_now)
RC=0
note() { printf '[lock] %s %s\n' "$1" "$2"; [ "$1" = "FAIL" ] && RC=1; }

rm -rf "$DATA_DIR" "$ALT_DIR"

# ── 1. 首个实例
e2e_start_server "$DATA_DIR" "$E2E_PORT" "$E2E_RUNDIR/server_instance_lock.log" || exit 2
note PASS "A(:$E2E_PORT) 已就绪"

# ── 2. 同数据根第二次启动：必须被拒，且报出地址
#
# 这里的 --rootDir 必须与 e2e_start_server 递出去的那一份**逐字相同**：这一格钉的是
# 「同一个数据根不许双开」，不是「同一个 cwd 不许双开」。以前两者恰好重合（缺省根跟着 cwd 走，
# 于是 cd 进同一个目录就等于同一个根），而那条从 #59 起不成立了 —— 缺省根钉在 exe 同目录，
# 测试用的 exe 在仓库根，靠 cwd 对齐只会让第二个实例去锁另一份根，表现是本套件最要紧那条
# （同库双开被拒）根本没说上话，还被拒方占住了端口。
#
# --no-tray 这一格不能省：本套件走的是绕过 e2e_start_server 的直接启动，而自 #68 起托盘是
# 「不写就开着」的默认 —— 缺了它，这一条命令会在开发者桌面上挂出一枚图标（跑到锁被拒为止
# 它都以为自己活着），而本轮套件本来就没有一格在判托盘。
# B 与 A 共用**同一个数据根**（这一格钉的就是「同一个根不许双开」），而 2026-10-07 起日志只有
# <rootDir>/log/server.log 一个出口 ⇒ 两个进程写同一份文件。e2e_pull_log 那种「整份拼进去」的
# 读法在这里会把 A 的开机日志算到 B 头上：A 也有一句「SQLite 就绪」、也报过自己那个地址，
# 于是下面两条判据一条假绿、一条假红。所以这一段自己按行切 —— 记下 B 起跑时那份文件有多长，
# 之后只读追加上去的那一段（A 在这几秒里空转，追加的就是 B 的）。
PROD_LOG="$DATA_DIR/.mowen/log/server.log"
# 正对照：切之前先确认 A 的开机那几句**已经落盘**。日志是异步投给 writer 的，少这一格的话
# 「B 那一段里没有 SQLite 就绪」可能只是 A 的还躺在缓冲里 —— 那一格就成了假绿。
if ! grep -q "SQLite 就绪" "$PROD_LOG" 2>/dev/null; then
  note FAIL "A 的开机日志还没落盘，切不出 B 那一段：本套件判不了「B 有没有碰库」"
fi
BEFORE=$(wc -l < "$PROD_LOG" 2>/dev/null || echo 0)
( cd "$DATA_DIR" && export MOWEN_PORT="$SECOND_PORT" NO_PROXY="127.0.0.1,localhost" \
    && exec "$E2E_BIN" --no-tray --rootDir="$DATA_DIR/.mowen" ) > "$E2E_RUNDIR/second.log.console" 2>&1 &
B=$!
# 被拒是一次「立刻退出」，所以这里必须自己带界：拿不到退出码就判红，
# 否则一旦锁失效（正是最该被抓到的那次变异），这一行会永远挂住整套件。
for _ in $(seq 1 30); do
  kill -0 "$B" 2>/dev/null || break
  e2e_sleep_ms 500
done
if kill -0 "$B" 2>/dev/null; then
  note FAIL "第二次启动 15s 后仍在跑（锁没拦住同库双开）"
  kill -9 "$B" 2>/dev/null
  RC_B=99
else
  wait "$B" 2>/dev/null
  RC_B=$?
fi
# B 已经退出（上面那段等过它），它自己那几句也冲过盘了（busy 分支与 main.go 各冲一次）。
# 拼出来的 second.log = B 自己的 stdout/stderr（只剩 panic）+ 产品日志里属于 B 的那一段。
{ cat "$E2E_RUNDIR/second.log.console" 2>/dev/null; echo
  tail -n +"$((BEFORE + 1))" "$PROD_LOG" 2>/dev/null; } > "$E2E_RUNDIR/second.log"
if [ "$RC_B" = "3" ]; then
  note PASS "B 退出码=3（专用码，不是通用 1）"
else
  note FAIL "B 退出码=$RC_B，期望 3"; e2e_tail_log "$E2E_RUNDIR/second.log" 15
fi
if grep -q "127.0.0.1:$E2E_PORT" "$E2E_RUNDIR/second.log"; then
  note PASS "B 的报错里带上在跑实例的地址 :$E2E_PORT"
else
  note FAIL "B 没报出该去开哪个地址"; e2e_tail_log "$E2E_RUNDIR/second.log" 15
fi
if e2e_port_in_use "$SECOND_PORT"; then
  note FAIL "B 被拒却仍占住了 :$SECOND_PORT"
else
  note PASS "B 没占住 :$SECOND_PORT"
fi
# 顺序判据（只有真进程能看见）：被拒的那次**一个字节都不许碰数据库**。
# 锁若挪到 Build 之后，进程照样 rc=3、照样报出地址，前面四条全绿 ——
# 可它已经把 worker.db 打开、跑完迁移、挂完 80 个工具了，正是要防的那次伤害。
# 判据取 dao 层的开机日志；那行文案若改写，这里会静默失效，配套的单测围栏在 app 包。
if grep -q "SQLite 就绪" "$E2E_RUNDIR/second.log"; then
  note FAIL "B 被拒前已打开 worker.db（锁加在开库之后）"
else
  note PASS "B 全程没打开过 worker.db"
fi

# ── 3. 另一个数据根必须能与它并存
e2e_start_server "$ALT_DIR" "$ALT_PORT" "$E2E_RUNDIR/server_instance_lock_alt.log" && RC_ALT=0 || RC_ALT=1
if [ "$RC_ALT" = "0" ]; then
  note PASS "另一数据根（:$ALT_PORT）与 A 并存启动成功"
else
  note FAIL "另一数据根被误拒（锁的键不是数据根？）"
  e2e_tail_log "$E2E_RUNDIR/server_instance_lock_alt.log" 15
fi

# ── 4. 强杀持有者之后必须能重新启动（内核收回锁，而不是等 pid 文件过期）
e2e_kill_port "$E2E_PORT"
e2e_sleep_ms 800
e2e_start_server "$DATA_DIR" "$E2E_PORT" "$E2E_RUNDIR/server_instance_lock_relaunch.log" && RC_C=0 || RC_C=1
if [ "$RC_C" = "0" ]; then
  note PASS "A 被强杀后重启拿到锁（不是 pid 文件残留）"
else
  note FAIL "持有者已死却仍加不上锁"
  e2e_tail_log "$E2E_RUNDIR/server_instance_lock_relaunch.log" 15
fi

e2e_cleanup
if ! e2e_assert_port_free "$E2E_PORT"; then RC=2; fi
if ! e2e_assert_port_free "$ALT_PORT"; then RC=2; fi

e2e_report "instance_lock" "$RC" "$T0"
exit $RC
