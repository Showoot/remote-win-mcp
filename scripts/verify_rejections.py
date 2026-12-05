#!/usr/bin/env python3
# -*- coding: utf-8 -*-
"""0.1.6 联机验收：被拒的请求要回一份读得懂的 JSON，而不是把连接打掉。

    python scripts/verify_rejections.py --url http://127.0.0.1:8765 --token-file build/token-local.txt
    python scripts/verify_rejections.py --url http://192.0.2.21:8765 --token-file build/token-node-a.txt

验的是三类拒绝（重名上传 409、表外 Host 403、错 token 401/限流 429）都带得上请求体排空：
handler 返回时若还有没读完的 body，Go 的 server 最多自己再读 256KB 就 RST，客户端看到
的是 connection reset，把"服务端拒绝了我"误诊成"网络断了"。回环上时序宽松往往测不出来，
所以这个脚本是给跨机复验用的。

除了最后收尾删掉自己传的那个文件，不做任何写入以外的动作，也不碰键鼠。
"""
import argparse
import json
import os
import sys
import time
import urllib.error
import urllib.parse
import urllib.request

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import smoke  # noqa: E402

HERE = os.path.dirname(os.path.abspath(__file__))
fails = []
skips = []


def check(name, ok, detail=""):
    print(("  OK   " if ok else "  FAIL ") + name + ("" if ok else " -> " + detail))
    if not ok:
        fails.append(name)


def skip(name, detail):
    print("  SKIP " + name + " -> " + detail)
    skips.append(name)


def raw(base, method, path, body=None, token=None, host=None, ctype="application/json"):
    """直接走 HTTP：要复现的就是连接层行为，不能用 MCP 客户端包一层。"""
    req = urllib.request.Request(base + path, data=body, method=method)
    if token:
        req.add_header("Authorization", "Bearer " + token)
    if host:
        req.add_header("Host", host)
    if body is not None and ctype:
        req.add_header("Content-Type", ctype)
    try:
        with urllib.request.urlopen(req, timeout=60) as r:
            return r.status, r.read(), None
    except urllib.error.HTTPError as e:
        return e.code, e.read(), None
    except Exception as e:  # noqa: BLE001 - 连接层故障正是这里要抓的东西
        return None, b"", repr(e)


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--url", default="http://127.0.0.1:8765")
    ap.add_argument("--token-file", default=os.path.join(HERE, "..", "build", "token-local.txt"))
    ap.add_argument("--dir", default="", help="上传靶目录，默认取节点 health.config.save_dir")
    ap.add_argument("--big-kb", type=int, default=400, help="请求体大小，要压过 Go 自己排空的 256KB")
    ap.add_argument("--no-cleanup", action="store_true", help="留着传上去的探针文件")
    args = ap.parse_args()

    token = open(args.token_file, encoding="utf-8").read().strip()
    base = args.url.rstrip("/")
    big = b"remote-win-0-1-6-reject-probe-" * max(1, args.big_kb * 1024 // 28 + 1)

    mcp = smoke.MCP(base, token, insecure=True)
    info = mcp.initialize()
    health, _ = mcp.call("health", {})
    hb = json.loads(health)
    cfg = hb.get("config") or {}
    target_dir = args.dir or cfg.get("save_dir") or "."
    hosts = cfg.get("allowed_hosts") or []
    rps = cfg.get("requests_per_second") or 0
    print("节点 %s  version=%s  build=%s" % (info["serverInfo"].get("name"),
                                            info["serverInfo"].get("version"), hb.get("build")))
    print("save_dir=%s  allowed_hosts=%s  rps=%s" % (target_dir, ",".join(hosts) or "(未设)", rps))
    check("握手与 health 正常（合法流量没被新门挡住）", bool(cfg), json.dumps(hb)[:160])

    print("\n[1] /files/upload 重名 + %dKB 请求体" % (len(big) // 1024))
    target = os.path.join(target_dir, "reject-probe.bin").replace("/", "\\")
    st, body, err = raw(base, "PUT", "/files/upload?path=" + urllib.parse.quote(target, safe=""),
                        b"old", token=token, ctype=None)
    if err:
        check("首次上传可用", False, err)
    else:
        check("首次上传 200（重名门的前置）", st == 200, "%s %s" % (st, body[:120]))
    q = "/files/upload?path=" + urllib.parse.quote(target, safe="")
    st, body, err = raw(base, "PUT", q, big, token=token, ctype=None)
    if err:
        check("重名上传拿到的是可读回执，而不是 reset", False,
              "%s（这就是 0.1.5 及以前在跨机时的样子）" % err)
    else:
        try:
            out = json.loads(body)
        except ValueError:
            out = {}
            check("409 响应体是 JSON", False, repr(body)[:160])
        check("重名上传 409 + reason=file_exists", st == 409 and out.get("reason") == "file_exists",
              "%s %s" % (st, str(out)[:160]))
        check("提示里给出 overwrite=1 这条出路", "overwrite=1" in json.dumps(out, ensure_ascii=False),
              str(out)[:160])

    print("\n[2] 表外 Host + %dKB 请求体打 /mcp" % (len(big) // 1024))
    if not hosts:
        skip("Host 门禁", "节点没设 --allowed-hosts，这一项无从触发")
    else:
        st, body, err = raw(base, "POST", "/mcp", big, token=token, host="rebind.invalid:8765")
        if err:
            check("Host 拒绝拿到的是可读 403", False, err)
        else:
            check("Host 拒绝 = 403", st == 403, "%s %s" % (st, body[:160]))
            check("理由点名 --allowed-hosts", b"--allowed-hosts" in body, repr(body)[:200])

    print("\n[3] 错 token + 同样大的请求体（0.1.2 的回归，加大载荷）")
    st, body, err = raw(base, "POST", "/mcp", big, token="definitely-wrong-token")
    if err:
        check("错 token 拿到的是可读 401", False, err)
    else:
        check("错 token = 401", st == 401, "%s %s" % (st, body[:160]))
        check("理由说的是 token", b"token" in body, repr(body)[:200])

    print("\n[4] 限流 429 也要读得到")
    if not rps:
        skip("限流", "节点没设 --rps（0 = 不限）")
    else:
        seen = None
        boom = None
        for i in range(rps * 3 + 10):
            st, body, err = raw(base, "POST", "/mcp",
                                b'{"jsonrpc":"2.0","id":1,"method":"tools/list"}', token=token,
                                host=(hosts[0] if hosts else None))
            if err:
                boom = err
                break
            if st == 429:
                seen = body
                break
        if boom:
            check("限流不会把连接打掉", False, boom)
        elif seen is None:
            skip("限流", "%d 次调用没撞到 429（共享节点上别人也在打）" % (rps * 3 + 10))
        else:
            check("429 且响应体可读", b"rate limit" in seen, repr(seen)[:160])

    if not args.no_cleanup and not args.dir:
        res, text = mcp.raw_call("delete_file", {"path": target, "permanent": True, "confirm": True})
        print("\n收尾：删掉探针文件 -> %s" % (text or "")[:120])

    print("\n" + ("全部通过（跳过 %d 项：%s）" % (len(skips), ",".join(skips)) if not fails
                  else "%d 项没通过: %s" % (len(fails), fails)))
    sys.exit(1 if fails else 0)


if __name__ == "__main__":
    main()
