#!/usr/bin/env python
# -*- coding: utf-8 -*-
"""e2e 查库辅助：把查询结果以 JSON 数组输出，供 run_review_e2e.js 调用。

用法：python e2e/dbq.py <db路径> "<SQL>"
输出：JSON 数组（每行一个 object；无结果输出 []）
出错：stderr 输出原因，退出码非 0。
"""
import json
import sqlite3
import sys


def main():
    if len(sys.argv) < 3:
        sys.stderr.write("usage: dbq.py <db> <sql>\n")
        return 2
    db, query = sys.argv[1], sys.argv[2]
    try:
        con = sqlite3.connect(db)
        con.row_factory = sqlite3.Row
        cur = con.execute(query)
        rows = [dict(r) for r in cur.fetchall()]
        con.close()
    except Exception as exc:  # 查询失败要让调用方看见，不能静默返回空
        sys.stderr.write("SQL ERROR: %s\nQUERY: %s\n" % (exc, query))
        return 1
    print(json.dumps(rows, ensure_ascii=False))
    return 0


if __name__ == "__main__":
    sys.exit(main())
