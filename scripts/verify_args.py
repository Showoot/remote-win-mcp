#!/usr/bin/env python3
# -*- coding: utf-8 -*-
"""0.1.5 参数守卫的联机验收：警告要不要出现、别名要不要生效、审计记的是原话还是改后的话。

    python scripts/verify_args.py                 # 默认打 win-local，靶子目录取节点的 save_dir
    python scripts/verify_args.py --url http://192.0.2.21:8765 --token-file build/token-node-a.txt

只读工具，不注入键鼠，不写文件。靶子目录默认从节点自己的 `health.config` 推（审计文件所在目录，退回
`save_dir`）：写死成本机仓库目录的话，打远程节点时那个目录在节点上根本不存在，列不到东西，别名等价性
那一项就成了空跑。
"""
import argparse
import json
import ntpath
import os
import sys

sys.path.insert(0, os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", "scripts"))
import smoke  # noqa: E402

HERE = os.path.dirname(os.path.abspath(__file__))
BUILD = os.path.join(HERE, "..", "build")
fails = []


def check(name, ok, detail=""):
    print(("  OK   " if ok else "  FAIL ") + name + ("" if ok else " -> " + detail))
    if not ok:
        fails.append(name)


def body_of(text):
    try:
        return json.loads(text)
    except ValueError:
        return {}


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--url", default="http://127.0.0.1:8765")
    ap.add_argument("--token-file", default=os.path.join(BUILD, "token-local.txt"))
    ap.add_argument("--dir", default=None,
                    help="用来列目录的靶子目录，默认取节点审计文件所在目录（再退回 save_dir）")
    args = ap.parse_args()

    token = open(args.token_file, encoding="utf-8").read().strip()
    mcp = smoke.MCP(args.url, token, insecure=True)
    info = mcp.initialize()
    print("节点: %s  version=%s" % (info["serverInfo"].get("name"), info["serverInfo"].get("version")))

    def call(tool, **kw):
        res, text = mcp.raw_call(tool, kw)
        return res, body_of(text), text

    if args.dir is None:
        _, health_body, _ = call("health")
        cfg = health_body.get("config") or {}
        # 审计文件所在目录一定列得出东西（那个文件本身就在写），save_dir 可能是全新的空目录。
        audit = (cfg.get("audit_log") or "").strip()
        args.dir = (ntpath.dirname(audit) if audit else "") or (cfg.get("save_dir") or "").strip()
        if not args.dir:
            print("节点既没配 --audit-log 也没配 --save-dir，猜不出靶子目录；"
                  "用 --dir 指一个**节点上**真实存在、里面有文件的目录")
            return 1
    # 靶子目录里有什么文件是节点决定的，`*.exe` 在别的目录可能一个都不剩；
    # "*" 保证下面每一次列目录都真能列出东西，空目录则由 [1] 明确报失败。
    pat = "*"
    print("靶子目录: %s   过滤: %s" % (args.dir, pat))

    print("\n[1] 干净的调用不该有多余的话")
    clean, clean_body, _ = call("list_dir", path=args.dir, pattern=pat, limit=50)
    warns = clean_body.get("warnings") or []
    check("pattern 正常生效", clean_body.get("pattern") == pat, json.dumps(clean_body)[:160])
    check("没有参数警告", not any("不认识" in w or "不是本工具的名字" in w for w in warns), json.dumps(warns, ensure_ascii=False))
    baseline = clean_body.get("matched")
    check("靶子目录列得出文件", isinstance(baseline, int) and baseline > 0,
          "matched=%s；目录不存在或空的话，[2] 的\"与干净调用一致\"是空跑" % baseline)

    print("\n[2] 别名 name_contains -> pattern：既要警告，也要真生效")
    aliased, alias_body, _ = call("list_dir", path=args.dir, name_contains=pat, limit=50)
    aw = alias_body.get("warnings") or []
    check("回包带警告", any("pattern" in w for w in aw), json.dumps(aw, ensure_ascii=False))
    check("警告点名了正确写法", any("下次直接写" in w for w in aw), json.dumps(aw, ensure_ascii=False))
    check("过滤确实按 pattern 跑了", alias_body.get("pattern") == pat, str(alias_body.get("pattern")))
    check("与干净调用结果一致", alias_body.get("matched") == baseline, "%s != %s" % (alias_body.get("matched"), baseline))

    print("\n[3] 未知参数：只点名，不改数据")
    _, unk_body, _ = call("list_dir", path=args.dir, recursive=True, limit=20)
    uw = unk_body.get("warnings") or []
    check("警告点名 recursive", any("recursive" in w and "不认识" in w for w in uw), json.dumps(uw, ensure_ascii=False))
    check("给出可用参数或最接近的名字", any("是不是想写" in w or "可用的参数是" in w for w in uw), json.dumps(uw, ensure_ascii=False))

    print("\n[4] 拼错的已知参数：直接指向正名")
    _, typo_body, _ = call("list_dir", path=args.dir, patter=pat, limit=20)
    tw = typo_body.get("warnings") or []
    check("指向 pattern", any("是不是想写" in w and "pattern" in w for w in tw), json.dumps(tw, ensure_ascii=False))
    check("没被当成过滤条件", typo_body.get("pattern") in (None, ""), str(typo_body.get("pattern")))
    check("没被静默改写", "matched" in typo_body and typo_body.get("pattern") is None, json.dumps(typo_body)[:120])

    print("\n[5] 语义不匹配：glob 不许搬进 name_contains")
    wins = smoke.window_list(mcp)
    target = next((w for w in wins if w.get("title")), None)
    if not target:
        check("找到一个有标题的窗口", False, json.dumps(wins)[:200])
    else:
        hwnd = str(target["hwnd"])
        print("    靶窗: %s (hwnd=%s)" % (target["title"][:28], hwnd))
        _, ui_body, ui_text = call("get_ui_tree", hwnd=hwnd, pattern="*确定*")
        ugw = ui_body.get("warnings") or []
        check("调用本身成功", not ui_body.get("isError") and ui_body.get("ok") is not False, ui_text[:160])
        check("拒绝代用并讲清语义", any("不认 glob" in w for w in ugw), json.dumps(ugw, ensure_ascii=False))
        check("没把 glob 塞进 name_contains", ui_body.get("filters", {}).get("name_contains", "") == ""
              or "name_contains" not in json.dumps(ui_body.get("filters", {})), json.dumps(ui_body.get("filters", {})))
        _, sub_body, _ = call("get_ui_tree", hwnd=hwnd, pattern="确定")
        sb = sub_body.get("warnings") or []
        check("纯子串可以桥接到 name_contains", any("name_contains" in w for w in sb), json.dumps(sb, ensure_ascii=False))

    print("\n[6] 失败的调用不掺参数警告")
    bad, bad_body, bad_text = call("list_dir", path="C:\\definitely-not-here-xyz", name_contains=pat)
    check("仍然是 not_found", bad_body.get("reason") == "not_found" or "not_found" in bad_text, bad_text[:160])
    check("回包不夹 name_contains 提示", "name_contains" not in bad_text, bad_text[:200])

    print("\n[7] 审计记的是原始参数（改写之前）")
    # 审计文件写在被控机上，跨机验收时本地根本没有这个文件，只能让节点自己读回来
    health = json.loads(mcp.call("health", {})[0])
    audit = ((health.get("config") or {}).get("audit_log") or "").strip()
    if not audit:
        check("health.config.audit_log 给了路径", False, json.dumps(health.get("config"), ensure_ascii=False)[:200])
    else:
        try:
            raw = json.loads(mcp.call(
                "read_file", {"path": audit, "mode": "tail", "tail_lines": 40})[0]).get("content") or ""
        except RuntimeError as e:
            raw = ""
            check("读回审计文件", False, f"{audit}: {e}")
        lines = [json.loads(l) for l in raw.splitlines() if l.strip()][-12:]
        check("审计里有记录", bool(lines), audit)
        mine = [r for r in lines if r.get("tool") == "list_dir" and isinstance(r.get("details"), dict)
                and "name_contains" in r["details"]]
        check("别名调用按原样落审计", bool(mine), json.dumps(lines[-1], ensure_ascii=False)[:200])
        if mine:
            det = mine[-1]["details"]
            check("原始 key 在审计里", det.get("name_contains") == pat and "pattern" not in det, json.dumps(det, ensure_ascii=False))

    print("\n[8] schema 里两边互相指路")
    tools = {t["name"]: t for t in mcp.tools()}
    ld = tools["list_dir"]["inputSchema"]["properties"]["pattern"]["description"]
    ut = tools["get_ui_tree"]["inputSchema"]["properties"]["name_contains"]["description"]
    check("list_dir.pattern 提到 name_contains", "name_contains" in ld, ld)
    check("get_ui_tree.name_contains 提到 glob", "glob" in ut or "list_dir" in ut, ut)
    instr = info.get("instructions", "")
    check("instructions 里有参数名提示", "name_contains" in instr and "pattern" in instr, instr[-160:])

    print("\n" + ("全部通过" if not fails else "%d 项没通过: %s" % (len(fails), fails)))
    return 1 if fails else 0


if __name__ == "__main__":
    sys.exit(main())
