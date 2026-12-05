#!/usr/bin/env python3
"""多台被控机的巡检与批量调用：一次看全部健康、批量跑工具、批量截图、跨机传文件。

节点清单放在一个 JSON 文件里（--nodes，或环境变量 RWM_FLEET）：

    {
      "defaults": {"insecure": true},
      "nodes": [
        {"name": "build-01", "url": "http://192.0.2.22:8765", "token_env": "RWM_TOKEN_BUILD"},
        {"name": "gpu-node",  "url": "http://192.0.2.23:8765", "token_env": "RWM_TOKEN_GPU"}
      ]
    }

`name` 要和被控机启动时的 `--node-name` 一致：清单里的名字是给人看的，
`node_name` 是服务端自己报的，两者不符 status 会指出来。
token 用 `token_env` 指环境变量名，别把明文令牌写进文件（要提交就别带这个字段）。

用法:
    python scripts/fleet.py status                       # 所有机器一张表
    python scripts/fleet.py status --json > build/fleet.json
    python scripts/fleet.py call run_command --args "{\\"command\\":\\"hostname\\"}" --confirm
    python scripts/fleet.py shot --out-dir build/shots --max-width 1200
    python scripts/fleet.py copy --from build-01 --to gpu-node \
        --src D:\\build\\out.exe --dst D:\\deploy\\out.exe --overwrite
    只挑其中几台：任何子命令都能带 --only build-01,gpu-node

只用标准库。任何一台失败不影响其它台；退出码 = 有失败的机器数（封顶 30）。
"""
import argparse
import concurrent.futures
import hashlib
import http.client
import json
import os
import sys
import time
import unicodedata
import urllib.parse

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
from smoke import MCP  # noqa: E402  复用同一套 MCP 客户端，别写两份

CHUNK = 256 * 1024


class Node:
    """清单里的一台被控机。"""

    def __init__(self, d, defaults):
        self.name = d.get("name") or ""
        self.url = (d.get("url") or "").rstrip("/")
        if not self.name:
            self.name = urllib.parse.urlsplit(self.url).netloc.replace(":", "-")
        if not self.url:
            raise ValueError("节点 %s 没有 url" % self.name)
        self.token = d.get("token") or os.environ.get(d.get("token_env") or "", "")
        self.insecure = d.get("insecure", defaults.get("insecure", True))
        self.tags = d.get("tags") or []

    def client(self):
        return MCP(self.url, self.token, self.insecure)

    def __str__(self):
        return "%s %s" % (self.name, self.url)


def load_nodes(path, only):
    raw = path or os.environ.get("RWM_FLEET", "")
    if not raw:
        sys.exit("找不到节点清单。用 --nodes 指定，或设 RWM_FLEET。\n"
                 "示例见 scripts/nodes.example.json。")
    with open(raw, "r", encoding="utf-8") as f:
        doc = json.load(f)
    defaults = doc.get("defaults") or {}
    items = doc.get("nodes") if isinstance(doc, dict) else doc
    if not items:
        sys.exit("%s 里没有 nodes" % raw)
    nodes = [Node(d, defaults) for d in items]
    seen, out = set(), []
    for n in nodes:
        if n.name in seen:
            sys.exit("节点名重复: %s（Agent 按名字路由，重名等于没名字）" % n.name)
        seen.add(n.name)
        out.append(n)
    if only:
        want = [w.strip() for w in only.split(",") if w.strip()]
        missing = [w for w in want if w not in seen]
        if missing:
            sys.exit("清单里没有这些节点: %s（现有: %s）"
                     % (", ".join(missing), ", ".join(sorted(seen))))
        picked = set(want)
        out = [n for n in out if n.name in picked]
    return out


def http_request(node, method, path, headers=None, body=None, timeout=60, stream=False):
    """直连被控机的普通 HTTP 端点，绕开 MCP 消息（大文件不进上下文）。"""
    u = urllib.parse.urlsplit(node.url)
    ctx = None
    if u.scheme == "https":
        import ssl
        ctx = ssl._create_unverified_context() if node.insecure else ssl.create_default_context()
    conn = http.client.HTTPSConnection(u.netloc, context=ctx, timeout=timeout) \
        if u.scheme == "https" else http.client.HTTPConnection(u.netloc, timeout=timeout)
    hdr = {"Authorization": "Bearer " + node.token} if node.token else {}
    hdr.update(headers or {})
    try:
        conn.request(method, path + (("?%s" % u.query) if u.query else ""), body, hdr)
        resp = conn.getresponse()
        data = resp if stream else resp.read()
        return resp.status, dict(resp.getheaders()), data
    finally:
        if not stream:
            conn.close()


def _width(s):
    # 表头里有中文，按字符数补齐会歪成两列。
    return sum(2 if unicodedata.east_asian_width(c) in "WF" else 1 for c in str(s))


def _fmt_row(cells, widths):
    out = []
    for c, w in zip(cells, widths):
        s = str(c)
        out.append(s + " " * max(0, w - _width(s)))
    return "  ".join(out).rstrip()


def cmd_status(nodes, args):
    def probe(node):
        rec = {"name": node.name, "url": node.url, "reachable": False, "problems": []}
        try:
            status, _, body = http_request(node, "GET", "/healthz", timeout=args.timeout)
            if status == 200:
                rec["reachable"] = True
                rec["healthz"] = json.loads(body)
            else:
                rec["problems"].append("healthz HTTP %d: %s"
                                       % (status, body.decode("utf-8", "replace")[:80]))
        except Exception as e:  # 网络不通与协议出错是两件事，分开报
            rec["problems"].append("healthz 失败: %s" % e)
            return rec
        try:
            c = node.client()
            info = c.initialize()
            rec["server_info"] = info.get("serverInfo") or {}
            health = json.loads(c.call("health", {})[0])
            rec["health"] = {k: health.get(k) for k in
                             ("node_name", "hostname", "version", "uptime_seconds",
                              "monitor_count", "injectable", "block_reason", "dpi_awareness")}
            rec["safety"] = health.get("safety") or {}
            rec["capabilities"] = {
                "enabled_groups": health.get("enabled_groups"),
                "confirm_tools": health.get("confirm_tools"),
                "deny_tools": (health.get("config") or {}).get("deny_tools"),
            }
            rec["tool_count"] = len(c.tools())
            if rec["health"]["node_name"] != node.name:
                rec["problems"].append("服务端叫 %r，清单里叫 %r：--node-name 与清单要一致"
                                       % (rec["health"]["node_name"], node.name))
        except Exception as e:
            rec["problems"].append("MCP 失败: %s" % e)
        return rec

    with concurrent.futures.ThreadPoolExecutor(max_workers=args.jobs) as ex:
        recs = list(ex.map(probe, nodes))
    if args.json:
        print(json.dumps(recs, ensure_ascii=False, indent=2))
        return sum(1 for r in recs if r["problems"])

    widths = [12, 24, 6, 5, 8, 14, 8, 20]
    print(_fmt_row(["NAME", "URL", "在线", "屏幕", "可注入", "桌面", "暂停", "最近工具"], widths))
    for r in recs:
        h = r.get("health") or {}
        z = r.get("healthz") or {}
        s = r.get("safety") or {}
        last = s.get("last_action") or "-"
        when = s.get("last_action_at") or ""
        if len(when) >= 16:  # RFC3339 里第 11~16 位才是时分，尾部是时区
            last += " " + when[11:16]
        print(_fmt_row([
            r["name"], r["url"].split("//")[-1],
            "是" if r["reachable"] else "否",
            h.get("monitor_count", "-"),
            ("是" if h.get("injectable") else "否") if "injectable" in h else "-",
            z.get("input_desktop", "-"),
            "已暂停" if s.get("paused") else "-",
            last,
        ], widths))
        for p in r["problems"]:
            print("    ! " + p)
        if s.get("enabled"):
            print("    调用 %s 次（写 %s），被拦 %s 次，按键暂停 %s 次"
                  % (s.get("tool_calls", 0), s.get("write_calls", 0),
                     s.get("blocked_calls", 0), s.get("pause_presses", 0)))
        elif r["reachable"]:
            # 关了指示条就没有计数，也没有热键。把 0 打印出来会让人以为没人按过键。
            print("    指示条关闭：无桌面计数，也没有热键可暂停")
    return sum(1 for r in recs if r["problems"])


def cmd_call(nodes, args):
    tool_args = json.loads(args.args) if args.args else {}
    if args.confirm:
        tool_args.setdefault("confirm", True)

    def run(node):
        c = node.client()
        c.initialize()
        try:
            text, image = c.call(args.tool, tool_args)
        except Exception as e:
            return node.name, False, str(e), None
        img = None
        if image:
            # MCP image content only carries data + mimeType; the sizes come from the
            # text block the tool returns alongside it.
            img = "%s %d 字节(base64)" % (image.get("mimeType"), len(image.get("data") or ""))
        return node.name, True, text, img

    return report(nodes, run, args)


def report(nodes, fn, args):
    with concurrent.futures.ThreadPoolExecutor(max_workers=args.jobs) as ex:
        results = list(ex.map(fn, nodes))
    bad = 0
    for name, ok, payload, extra in results:
        head = "[%s] %s" % ("ok " if ok else "ERR", name)
        if args.json:
            print(json.dumps({"node": name, "ok": ok, "result": payload,
                              "image": extra}, ensure_ascii=False))
            bad += 0 if ok else 1
            continue
        if args.quiet:
            # 一行一台。工具结果是缩进 JSON，取首行只会拿到 "{"，所以压成单行。
            line = str(payload).strip()
            try:
                line = json.dumps(json.loads(line), ensure_ascii=False, separators=(",", ":"))
            except ValueError:
                pass
            print("%s %s" % (head, " ".join(line.split())[:200]))
            bad += 0 if ok else 1
            continue
        print(head)
        for line in str(payload).splitlines():
            print("    " + line)
        if extra:
            print("    image: " + extra)
        bad += 0 if ok else 1
    return bad


def cmd_shot(nodes, args):
    out_dir = args.out_dir or "shots"
    os.makedirs(out_dir, exist_ok=True)
    stamp = time.strftime("%Y%m%d-%H%M%S")

    def run(node):
        c = node.client()
        c.initialize()
        want = {"max_width": args.max_width} if args.max_width else {}
        try:
            text, image = c.call("screenshot", want)
        except Exception as e:
            return node.name, False, str(e), None
        if not image:
            return node.name, False, "没有图片内容: " + text[:200], None
        import base64
        path = os.path.join(out_dir, "%s-%s.png" % (node.name, stamp))
        with open(path, "wb") as f:
            f.write(base64.b64decode(image["data"]))
        meta = json.loads(text) if text.strip().startswith("{") else {}
        return (node.name, True,
                "%s  %s 原图 %s 屏 %s %s %.0fms" % (
                    path, meta.get("returned_size", "?"), meta.get("captured_size", "?"),
                    meta.get("monitors", "?"), meta.get("source_label", "?"),
                    meta.get("capture_ms", 0)),
                None)

    return report(nodes, run, args)


def cmd_copy(nodes, args):
    src = [n for n in nodes if n.name == args.src_name]
    dst = [n for n in nodes if n.name == args.dst_name]
    if not src or not dst:
        names = ", ".join(n.name for n in nodes)
        sys.exit("--from/--to 要在清单里（现有: %s）" % names)
    node_src, node_dst = src[0], dst[0]

    # 先把两端问一遍：源文件大小给进度和 --max-bytes 用，目标存在与否要在
    # 开传之前确认——服务端回 409 时请求体才发了一半，连接会被掐断，看不清原因。
    try:
        cs = node_src.client()
        cs.initialize()
        st = (json.loads(cs.call("stat_path", {"path": args.src})[0]) or {}).get("entry") or {}
    except Exception as e:
        sys.exit("在 %s 上 stat_path 失败: %s" % (node_src.name, e))
    if not st or st.get("is_dir"):
        sys.exit("%s 上 %s 不是可读的普通文件: %s" % (node_src.name, args.src, st or "不存在"))
    size = st.get("size") or 0
    if args.max_bytes and size > args.max_bytes:
        sys.exit("%s 有 %d 字节，超过 --max-bytes=%d，没传" % (node_src.name, size, args.max_bytes))

    try:
        cd = node_dst.client()
        cd.initialize()
        dt = json.loads(cd.call("stat_path", {"path": args.dst})[0])
        if dt.get("exists"):
            if not args.overwrite:
                sys.exit("%s 上已经有 %s（%s 字节）。确认要覆盖就加 --overwrite"
                         % (node_dst.name, args.dst, (dt.get("entry") or {}).get("size")))
            free = (dt.get("drive") or {}).get("free_bytes") or 0
            if free and free < size * 1.1:
                sys.exit("%s 的目标盘只剩 %d 字节，装不下 %d 字节" % (node_dst.name, free, size))
    except SystemExit:
        raise
    except Exception as e:
        sys.exit("在 %s 上 stat_path 失败: %s" % (node_dst.name, e))

    u = urllib.parse.urlsplit(node_src.url)
    q = urllib.parse.urlencode({"path": args.src})
    path = "/files/get?" + q
    hdr = {"Authorization": "Bearer " + node_src.token} if node_src.token else {}
    if u.scheme == "https":
        import ssl
        getter = http.client.HTTPSConnection(u.netloc, timeout=300,
                                             context=ssl._create_unverified_context())
    else:
        getter = http.client.HTTPConnection(u.netloc, timeout=300)
    getter.request("GET", path, headers=hdr)
    gres = getter.getresponse()
    if gres.status != 200:
        body = gres.read().decode("utf-8", "replace")[:300]
        sys.exit("%s 下载 %s 失败 HTTP %d: %s" % (node_src.name, args.src, gres.status, body))

    v = urllib.parse.urlsplit(node_dst.url)
    put_q = {"path": args.dst}
    if args.overwrite:
        put_q["overwrite"] = "1"
    put_path = "/files/upload?" + urllib.parse.urlencode(put_q)
    put_hdr = {"Transfer-Encoding": "chunked"}
    if node_dst.token:
        put_hdr["Authorization"] = "Bearer " + node_dst.token
    if v.scheme == "https":
        import ssl
        putter = http.client.HTTPSConnection(v.netloc, timeout=300,
                                             context=ssl._create_unverified_context())
    else:
        putter = http.client.HTTPConnection(v.netloc, timeout=300)
    putter.putrequest("PUT", put_path, skip_host=True, skip_accept_encoding=True)
    putter.putheader("Host", v.netloc)
    for k, val in put_hdr.items():
        putter.putheader(k, val)
    putter.endheaders()

    hasher = hashlib.sha256()
    sent, next_mark = 0, 1
    t0 = time.time()
    try:
        while True:
            chunk = gres.read(CHUNK)
            if not chunk:
                break
            hasher.update(chunk)
            putter.send(b"%X\r\n%s\r\n" % (len(chunk), chunk))
            sent += len(chunk)
            if size and sent * 2 >= next_mark * size:
                print("    %d%% (%s -> %s)" % (next_mark * 50, node_src.name, node_dst.name))
                next_mark += 1
        putter.send(b"0\r\n\r\n")
        pres = putter.getresponse()
        body = pres.read().decode("utf-8", "replace")
    except OSError as e:
        # 服务端在收下整个请求体之前就回错并关闭连接时，写操作会在这里炸。
        # 已经传了这么多字节，得说清断在哪。
        sys.exit("传输中断（已发 %d/%d 字节）: %s\n"
                 "目标机上可能已有半成品：先 stat_path 确认，再决定重传还是删除" % (sent, size, e))
    finally:
        getter.close()
        putter.close()

    ok = pres.status == 200
    try:
        parsed = json.loads(body)
    except ValueError:
        parsed = {"raw": body[:300]}
    if not args.json:
        print("[%s] %s -> %s:%s  %d 字节  %.1f MB/s" %
              ("ok " if ok else "ERR", node_src.name, node_dst.name, args.dst,
               sent, (sent / 1e6) / max(time.time() - t0, 1e-6)))
        for k, val in parsed.items():
            print("    %s: %s" % (k, val))
    else:
        print(json.dumps({"from": node_src.name, "to": node_dst.name, "ok": ok,
                          "bytes": sent, "sha256_local": hasher.hexdigest(),
                          "response": parsed}, ensure_ascii=False))
    if ok and parsed.get("sha256") and parsed["sha256"] != hasher.hexdigest():
        print("    ! 两端 sha256 不一致：本地 %s 远端 %s" % (hasher.hexdigest()[:16],
                                                       str(parsed["sha256"])[:16]))
        return 1
    return 0 if ok else 1


GLOBAL = {
    "nodes": os.environ.get("RWM_FLEET", ""),
    "only": "",
    "json": False,
    "quiet": False,
    "jobs": 8,
    "timeout": 20.0,
}


def main():
    # SUPPRESS 让全局开关在子命令前后都能写：写了才进 namespace，不写就不覆盖另一侧的值。
    gp = argparse.ArgumentParser(add_help=False)
    gp.add_argument("--nodes", default=argparse.SUPPRESS, help="节点清单 JSON，默认读环境变量 RWM_FLEET")
    gp.add_argument("--only", default=argparse.SUPPRESS, help="只操作这些节点，逗号分隔")
    gp.add_argument("--json", action="store_true", default=argparse.SUPPRESS, help="机器可读输出")
    gp.add_argument("--quiet", action="store_true", default=argparse.SUPPRESS, help="一行一台")
    gp.add_argument("--jobs", type=int, default=argparse.SUPPRESS, help="并发数，默认 8")
    gp.add_argument("--timeout", type=float, default=argparse.SUPPRESS, help="status 单台超时秒")

    ap = argparse.ArgumentParser(description=__doc__.splitlines()[0], parents=[gp])
    sub = ap.add_subparsers(dest="cmd", required=True)

    p = sub.add_parser("status", parents=[gp], help="健康、能力、指示条状态一张表")
    p.set_defaults(fn=cmd_status)

    p = sub.add_parser("call", parents=[gp], help="批量调一个工具，失败互不影响")
    p.add_argument("tool")
    p.add_argument("--args", default="{}", help="工具参数 JSON")
    p.add_argument("--confirm", action="store_true", help="给每台都补 confirm=true")
    p.set_defaults(fn=cmd_call)

    p = sub.add_parser("shot", parents=[gp], help="每台存一张截图")
    p.add_argument("--out-dir", default="")
    p.add_argument("--max-width", type=int, default=0)
    p.set_defaults(fn=cmd_shot)

    p = sub.add_parser("copy", parents=[gp], help="从一台流式传到另一台，不落本地盘")
    p.add_argument("--from", dest="src_name", required=True)
    p.add_argument("--to", dest="dst_name", required=True)
    p.add_argument("--src", required=True, help="源机器上的绝对路径")
    p.add_argument("--dst", required=True, help="目标机器上的绝对路径")
    p.add_argument("--overwrite", action="store_true")
    p.add_argument("--max-bytes", type=int, default=0, help="超过就拒绝传，0 不限")
    p.set_defaults(fn=cmd_copy)

    args = ap.parse_args()
    for k, v in GLOBAL.items():
        if not hasattr(args, k):
            setattr(args, k, v)
    nodes = load_nodes(args.nodes, args.only)
    if args.cmd == "copy":
        # copy 只需要两端，但同名冲突要在清单层面前置发现。
        rc = cmd_copy(nodes, args)
    else:
        rc = args.fn(nodes, args)
    sys.exit(min(rc, 30))


if __name__ == "__main__":
    main()
