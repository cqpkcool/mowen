import sys, json, io, traceback, contextlib

# agentloop repl 内核（Python 侧）：JSON-line 协议，一行请求一行响应。
# 请求: {"id":1,"code":"..."}   响应: {"id":1,"ok":true,"logs":"...","value":"...","error":null}
#
# G 是跨请求保留的全局命名空间 —— CodeAct 的核心要求就是「变量跨轮存活」
# （见 docs/8种ai agent架构.md §8：「维持持久化 REPL 会话，否则优势丢一半」）。

G = {"__name__": "__agentloop_repl__"}


def emit(obj):
    sys.stdout.write(json.dumps(obj, ensure_ascii=False, default=str) + "\n")
    sys.stdout.flush()


def run(code):
    buf = io.StringIO()
    value, error = None, None
    try:
        with contextlib.redirect_stdout(buf):
            try:
                expr = compile(code, "<repl>", "eval")
            except SyntaxError:
                exec(compile(code, "<repl>", "exec"), G)
            else:
                value = eval(expr, G)
    except BaseException:
        error = traceback.format_exc().strip()
    return buf.getvalue(), (None if value is None else repr(value)), error


def main():
    for line in sys.stdin:
        line = line.strip()
        if not line:
            continue
        try:
            req = json.loads(line)
        except Exception as exc:
            emit({"id": None, "ok": False, "logs": "", "value": None, "error": "bad request: %s" % exc})
            continue
        logs, value, error = run(req.get("code") or "")
        emit({"id": req.get("id"), "ok": error is None, "logs": logs, "value": value, "error": error})


main()
