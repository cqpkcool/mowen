#!/usr/bin/env bash
# 一键验证：开机自启登记（纯命令行，不起服务、不开浏览器、不占端口）。
#
# 为什么要有这套件：桌面版 = PWA 图标 + 常驻 server。图标点开的是 http://127.0.0.1:8080，
# 开机后没人监听就是「无法访问」，所以「登录时把 server 带起来」是桌面形态成立的前提。
# 而这条能力一旦做错，坏在下次开机才看得见 —— 没有任何 e2e 会在当场报警，
# 因此登记命令本身必须在当场被验：写哪、写什么、能不能撤销、撤销得干不干净。
#
# 守护的硬指标：
#   1) 拼错动作必须当场非零退出并把可用动作念出来（静默 = 用户以为启用成功了）
#   2) status 只读：不写登记、不起监听、也不往数据根里放任何东西
#   3) enable 落的登记项里必须带**绝对数据根**和端口（缺前者 = 开机在别处新建一座空库）
#   4) 平台侧独立核对（reg query / 文件在不在），而不是只信我们自己那句「已登记」
#   5) disable 之后登记项必须真的消失，且重复 disable 不报错
#
# ⚠️ 写入段是**有条件执行**的：机器上已经存在 Mowen 登记项时整段跳过。
#    理由很直白 —— 那条登记可能是用户自己启用的，测试无权覆盖或删除它。
#    跳过时如实打 SKIP，不把它算成通过。
#
# 用法：bash e2e/run_autostart.sh
# 环境变量：
#   MOWEN_E2E_BIN   待验证可执行文件（默认 ../server.exe）
#
# 退出码：0=全通过 · 1=断言失败 · 2=环境/脚本异常
# shellcheck source=lib/harness.sh
source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -W 2>/dev/null || pwd)/lib/harness.sh"

ROOT="$E2E_RUNDIR/.mowen-autostart"
IDLE_PORT="${MOWEN_E2E_PORT:-8446}"   # 传给 --port 的口：跑完必须仍然空闲，用来证「没起服务」

e2e_init "autostart" || exit 2
if [ ! -f "$E2E_BIN" ]; then
  echo "[e2e] 找不到可执行文件: $E2E_BIN"
  echo "[e2e] 先构建： cd src && go build -o ../server.exe ./cmd/server"
  exit 2
fi

RC=0
note() { printf '[autostart] %s %s\n' "$1" "$2"; [ "$1" = "FAIL" ] && RC=1; return 0; }

# 本机平台与「登记项在哪」—— 刻意不解析我们自己的输出，独立取一遍才算核对。
# 判据本身在 lib/harness.sh（与桌面 HTTP 套件共用一份，见那里的注释）。
OS="$(e2e_autostart_os)"
ENTRY_DESC="$(e2e_autostart_desc "$OS")"
entry_exists() { e2e_autostart_exists "$OS"; }
entry_raw()    { e2e_autostart_raw "$OS"; }

T0=$(e2e_now)
rm -rf "$ROOT"
mkdir -p "$ROOT"
# ⚠️ R8：--rootDir 要传 Windows 风格绝对路径（Git Bash 的 /d/... 传进 Go 会变成
# 一个「相对当前目录」的怪路径），断言时再按分隔符归一化比对。
case "$OS" in
  windows) ROOT_WIN="$(cd "$ROOT" && pwd -W)" ;;
  *)       ROOT_WIN="$ROOT" ;;
esac
norm() { printf '%s' "$1" | tr '\\' '/' | tr 'A-Z' 'a-z'; }
ROOT_NORM="$(norm "$ROOT_WIN")"
e2e_require_free_port "$IDLE_PORT" || exit 2

# ── 1. 拼错的动作：非零退出 + 念出可用动作
OUT="$E2E_RUNDIR/bad-mode.out"; ERR="$E2E_RUNDIR/bad-mode.err"
if ( cd "$ROOT" && NO_PROXY="127.0.0.1,localhost" "$E2E_BIN" --autostart=enble \
     --rootDir="$ROOT_WIN" ) >"$OUT" 2>"$ERR"; then
  note FAIL "拼错的动作居然返回 0"
else
  note PASS "拼错的动作非零退出（不会被脚本当成启用成功）"
fi
if grep -qE 'enable.*/.*disable.*/.*status' "$ERR" "$OUT"; then
  note PASS "报错里列出了三个可用动作"
else
  note FAIL "报错没念可用动作"; sed -n '1,8p' "$ERR"
fi

# ── 2. status：只读
OUT="$E2E_RUNDIR/status.out"
( cd "$ROOT" && NO_PROXY="127.0.0.1,localhost" "$E2E_BIN" --autostart=status \
    --rootDir="$ROOT_WIN" --port="$IDLE_PORT" ) >"$OUT" 2>&1
RC_STATUS=$?
if [ "$RC_STATUS" = "0" ]; then
  note PASS "status 退出码 0（平台：$OS）"
else
  note FAIL "status 退出码=$RC_STATUS"; sed -n '1,12p' "$OUT"
fi
if grep -q '未登记\|已登记' "$OUT"; then
  note PASS "status 报出了登记状态"
else
  note FAIL "status 没报出登记状态"; sed -n '1,12p' "$OUT"
fi
# 登记命令不该碰运行期资产。实测边界（如实记在这里，别当已完成）：
# 读配置本身会把 config.properties 与 skills/ mcp/ workspace/ 建出来 —— 那是配置层
# 固有行为，任何子命令都躲不开，所以这里只钉三条真有后果的：不开库、不抢锁、不建日志。
for banned in worker.db worker.db-wal instance.lock log; do
  if [ -e "$ROOT/$banned" ]; then
    note FAIL "status 造出了 $ROOT/$banned（登记命令不该开库/抢锁/建日志）"
  fi
done
if [ ! -e "$ROOT/worker.db" ] && [ ! -e "$ROOT/instance.lock" ] && [ ! -e "$ROOT/log" ]; then
  note PASS "status 没开库、没抢锁、没建日志目录"
fi
if e2e_assert_port_free "$IDLE_PORT" 2; then
  note PASS "status 之后 :$IDLE_PORT 仍空闲（没顺手把服务起起来）"
else
  note FAIL "status 把服务起起来了 —— 登记命令不该监听端口"
fi

# ── 3. 写入段：机器上已有登记项时跳过（那是用户的，测试不动）
if entry_exists; then
  note SKIP "本机已有 $ENTRY_DESC，跳过 enable/disable 段（不覆盖用户自己的登记）"
else
  note PASS "本机没有 $ENTRY_DESC，可以验写入与撤销"

  OUT="$E2E_RUNDIR/enable.out"
  ( cd "$ROOT" && NO_PROXY="127.0.0.1,localhost" "$E2E_BIN" --autostart=enable \
      --rootDir="$ROOT_WIN" --port="$IDLE_PORT" ) >"$OUT" 2>&1
  if [ "$?" = "0" ] && entry_exists; then
    note PASS "enable 退出 0，且平台侧独立核对登记项已出现"
  else
    note FAIL "enable 后登记项没出现"; sed -n '1,12p' "$OUT"
  fi
  RAW="$(entry_raw)"
  RAW_N="$(norm "$RAW")"
  # 绝对数据根：少了它，开机那次会在系统随手给的 cwd 里新建一座空库。
  # 两侧都过 norm（分隔符 + 大小写）：注册表里存的是 Go 归一化后的反斜杠形式。
  if printf '%s' "$RAW_N" | grep -q -- "--rootdir=$ROOT_NORM"; then
    note PASS "登记项带了绝对数据根"
  else
    note FAIL "登记项没带 --rootDir=$ROOT_WIN"; printf '%s\n' "$RAW" | sed -n '1,8p'
  fi
  if printf '%s' "$RAW" | grep -q -- "--port=$IDLE_PORT"; then
    note PASS "登记项钉住了端口（PWA 图标的地址是按 origin 装的，端口飘了就点不开）"
  else
    note FAIL "登记项没带 --port=$IDLE_PORT"; printf '%s\n' "$RAW" | sed -n '1,8p'
  fi

  # 幂等：再 enable 一次不该报错，也不该留下第二份
  ( cd "$ROOT" && NO_PROXY="127.0.0.1,localhost" "$E2E_BIN" --autostart=enable \
      --rootDir="$ROOT_WIN" --port="$IDLE_PORT" ) >"$E2E_RUNDIR/enable2.out" 2>&1 \
    && note PASS "重复 enable 幂等（退出 0）" \
    || { note FAIL "重复 enable 报错"; sed -n '1,12p' "$E2E_RUNDIR/enable2.out"; }

  OUT="$E2E_RUNDIR/disable.out"
  ( cd "$ROOT" && NO_PROXY="127.0.0.1,localhost" "$E2E_BIN" --autostart=disable \
      --rootDir="$ROOT_WIN" --port="$IDLE_PORT" ) >"$OUT" 2>&1
  if entry_exists; then
    note FAIL "disable 之后登记项还在"; sed -n '1,12p' "$OUT"
  else
    note PASS "disable 之后平台侧核对：登记项已消失"
  fi
  ( cd "$ROOT" && NO_PROXY="127.0.0.1,localhost" "$E2E_BIN" --autostart=disable \
      --rootDir="$ROOT_WIN" --port="$IDLE_PORT" ) >/dev/null 2>&1 \
    && note PASS "重复 disable 不报错（撤销失败与「本来就没有」要分得开）" \
    || note FAIL "重复 disable 报了错"

  OUT="$E2E_RUNDIR/status2.out"
  ( cd "$ROOT" && NO_PROXY="127.0.0.1,localhost" "$E2E_BIN" --autostart=status \
      --rootDir="$ROOT_WIN" --port="$IDLE_PORT" ) >"$OUT" 2>&1
  if grep -q '未登记' "$OUT"; then
    note PASS "disable 后 status 报未登记"
  else
    note FAIL "disable 后 status 仍报已登记"; sed -n '1,12p' "$OUT"
  fi
fi

# ── 收尾：数据根不该被任何一步写过
if [ -f "$ROOT/worker.db" ]; then
  note FAIL "登记命令打开了数据库（worker.db 出现在数据根里）"
fi

e2e_report autostart "$RC" "$T0"
exit "$RC"
