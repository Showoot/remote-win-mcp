#!/usr/bin/env python3
"""被控机 MCP 端点的端到端检查：握手、列工具、健康、真截图、鉴权拒绝。

用法:
    python scripts/smoke.py                      # 默认打本机 127.0.0.1:8765
    python scripts/smoke.py --url http://192.168.1.20:8765 --token-file build/token-node.txt
    截图同时存到被控机磁盘:
    python scripts/smoke.py --token-file build/token-node.txt --remote-save smoke-01.png
    （--token 接字面值也能跑，但它会进进程列表与 shell 历史，别照抄；两个同时给直接报错）
    P1 只读检查（不抢焦点、不动任何文档）:
    python scripts/smoke.py --p1
    P1 全量（会拉起程序、打字、关标签；脚本必须跑在被控机上）:
    python scripts/smoke.py --p1 --inject --consent
    P2 检查（会真执行命令、在被控机上建删文件）:
    python scripts/smoke.py --p2 --p2-dir D:\\temp\\p2tmp
    P3 控件树检查（只读，不改动界面）:
    python scripts/smoke.py --p3
    P3 全量（额外用 UIA 模式点/改自建靶窗的控件，不移动鼠标也不抢焦点）:
    python scripts/smoke.py --p3 --inject --consent
    P4 检查（指示条在不在、health.safety、--deny-tools；全程不按键）:
    python scripts/smoke.py --p4
    P4 全量（用 SendInput 真按一次暂停热键再按回来，只在这台机器没人用时跑）:
    python scripts/smoke.py --p4 --killswitch --consent

只用标准库。退出码非 0 表示某一步失败。
"""
import argparse
import base64
import hashlib
import json
import os
import socket
import ssl
import subprocess
import sys
import time
import urllib.error
import urllib.parse
import urllib.request

PROTOCOL_VERSION = "2025-06-18"


class MCP:
    def __init__(self, url, token, insecure=False):
        self.base = url.rstrip("/")
        self.token = token
        self.session = None
        self.seq = 0
        self.ctx = ssl._create_unverified_context() if insecure else None

    def _post(self, payload, extra=None):
        self.seq += 1
        body = dict(payload)
        body.setdefault("jsonrpc", "2.0")
        if "id" in payload:
            body["id"] = self.seq
        headers = {
            "Content-Type": "application/json",
            "Accept": "application/json, text/event-stream",
        }
        if self.token:
            headers["Authorization"] = "Bearer " + self.token
        if self.session:
            headers["Mcp-Session-Id"] = self.session
        headers.update(extra or {})
        req = urllib.request.Request(
            self.base + "/mcp", data=json.dumps(body).encode(), headers=headers, method="POST"
        )
        # --rps 是按来源 IP 的滑动窗口，脚本连点很快会撞上 429。这是服务端刻意的
        # 护栏，所以客户端退避重试，而不是让检查因为一次限流就崩掉。
        for attempt in range(6):
            try:
                with urllib.request.urlopen(req, timeout=60, context=self.ctx) as resp:
                    raw = resp.read().decode("utf-8", "replace")
                    sid = resp.headers.get("Mcp-Session-Id")
                    if sid:
                        self.session = sid
                break
            except urllib.error.HTTPError as e:
                if e.code != 429 or attempt == 5:
                    raise
                print(f"    限流 429，等 0.3s 重试（第 {attempt + 1} 次）；连点太密可以让服务端 --rps 调大")
                time.sleep(0.3 + 0.2 * attempt)
        return parse_message(raw)

    def initialize(self):
        res = self._post({
            "id": 0,
            "method": "initialize",
            "params": {
                "protocolVersion": PROTOCOL_VERSION,
                "capabilities": {},
                "clientInfo": {"name": "smoke", "version": "1"},
            },
        })
        self._post({"method": "notifications/initialized"})
        return res["result"]

    def tools(self):
        return self._post({"id": 0, "method": "tools/list"})["result"]["tools"]

    def raw_call(self, name, arguments):
        """返回 (result, text)，被拒时也能拿到结构化 JSON。"""
        res = self._post({
            "id": 0,
            "method": "tools/call",
            "params": {"name": name, "arguments": arguments},
        })
        if "error" in res:
            raise RuntimeError(f"{name} 协议错误: {res['error']}")
        r = res["result"]
        blocks = r.get("content", [])
        text = "\n".join(b.get("text", "") for b in blocks if b.get("type") == "text")
        return r, text

    def call(self, name, arguments):
        r, text = self.raw_call(name, arguments)
        if r.get("isError"):
            raise RuntimeError(f"{name} 工具报错: {text}")
        image = next((b for b in r.get("content", []) if b.get("type") == "image"), None)
        return text, image


def parse_message(raw):
    """Streamable HTTP 可能回 SSE，也可能回裸 JSON。"""
    raw = raw.strip()
    if not raw:
        return {}
    if raw.startswith("{"):
        return json.loads(raw)
    for line in raw.splitlines():
        if line.startswith("data:"):
            return json.loads(line[5:].strip())
    raise RuntimeError("无法解析服务端响应:\n" + raw[:500])


def step(n, msg):
    print(f"[{n}] {msg}")


def save_image(image, path):
    with open(path, "wb") as f:
        f.write(base64.b64decode(image["data"]))
    return path


def window_list(mcp):
    return json.loads(mcp.call("list_windows", {})[0])["windows"]


def find_window(mcp, want):
    for w in window_list(mcp):
        if str(w["hwnd"]) == str(want):
            return w
    return None


# 只允许往这些标题的文档里打字：新建、从没存过东西，删了也不心疼。
FRESH_TITLE = ("无标题", "untitled")


def pick_target(mcp, args, before):
    """返回 (窗口, 是否独占新窗口)；不合格时抛 TargetRefused。

    踩过的坑：按进程名匹配会命中别人早就打开的那个窗口——记事本是单进程多标
    签，新标签和旧标签共用句柄，结果字打进了人家没保存的文档。
    """
    want = {"timeout_ms": args.wait_ms}
    if args.title:
        want["title_contains"] = args.title
    else:
        want["process"] = args.process
    try:
        got = json.loads(mcp.call("wait_for_window", want)[0])["window"]
    except RuntimeError as e:
        raise TargetRefused(f"等窗口失败: {e}")

    title = got["title"].lower().lstrip("*")
    if not title.startswith(FRESH_TITLE):
        raise TargetRefused(f"标题 {got['title']!r} 不是新建的无标题文档，"
                            "可能是别人正在编辑的内容，不碰")
    if got["hwnd"] in before:
        return got, False  # 共享窗口里的新标签
    return got, True


class TargetRefused(Exception):
    pass


SCRATCH_TITLE = "RWM-P1-TARGET"


def wait_scratch(mcp, timeout_ms):
    """等自建靶窗出现；标题里的 len=/sel= 让键鼠结果可精确核对，不用靠看图猜。"""
    deadline = time.time() + timeout_ms / 1000.0
    while time.time() < deadline:
        for w in window_list(mcp):
            if w["title"].startswith(SCRATCH_TITLE):
                return w, True
        time.sleep(0.2)
    return None, False


class RemoteScratch:
    """把靶窗开在被控机上，接口对得上 subprocess.Popen 的那三个调用。

    跨机跑 --inject / --p3 时，脚本这边拉起的 PowerShell 窗口在另一台机器的桌
    面上，节点列窗口永远列不到，用例就被静默跳过了 —— 看起来全绿，其实没测。
    """

    def __init__(self, mcp, script="p1target.ps1", title=SCRATCH_TITLE):
        self.mcp = mcp
        self.script = script
        self.title = title
        self.job = None
        self.remote = ""

    def start(self):
        m = self.mcp
        health = json.loads(m.call("health", {})[0])
        save_dir = (health.get("config") or {}).get("save_dir") or ""
        if not save_dir:
            raise RuntimeError("health.config.save_dir 是空的，没地方放靶窗脚本（--save-dir 起个）")
        local = os.path.join(os.path.dirname(os.path.abspath(__file__)), self.script)
        self.remote = save_dir.rstrip("\\/") + "\\" + self.script
        if " " in self.remote:
            raise RuntimeError("靶窗路径带空格：run_command 的引号会被再包一层，-File 带引号在这条路上起不来，"
                               "换个不带空格的 --save-dir")
        st, _, body = http_call(m, "PUT",
                                q(m.base + "/files/upload", {"path": self.remote, "overwrite": 1}),
                                data=open(local, "rb").read())
        if st != 200:
            raise RuntimeError(f"靶窗脚本上传失败 {st}: {body[:200]!r}")
        r, text = m.raw_call("run_command", {
            "command": "powershell -NoProfile -ExecutionPolicy Bypass -File " + self.remote,
            "background": True, "confirm": True})
        if r.get("isError"):
            raise RuntimeError(f"被控机起不了靶窗: {text[:200]}")
        self.job = json.loads(text).get("job_id")

    def poll(self):
        if not self.job:
            return 0
        try:
            return 0 if json.loads(self.mcp.call(
                "job_status", {"job_id": self.job})[0]).get("running") else 1
        except Exception:
            return 1

    def wait(self, timeout=None):
        deadline = time.time() + (timeout or 0)
        while time.time() < deadline and self.poll() == 0:
            time.sleep(0.3)
        return self.poll()

    def terminate(self):
        """窗口关掉就够；powershell 宿主随窗口退出。"""
        for w in window_list(self.mcp):
            if w["title"].startswith(self.title):
                self.mcp.raw_call("close_window", {"hwnd": w["hwnd"], "confirm": True})


def counters(mcp):
    for w in window_list(mcp):
        if w["title"].startswith(SCRATCH_TITLE):
            fields = dict(p.split("=", 1) for p in w["title"][len(SCRATCH_TITLE):].split()
                          if "=" in p)
            return int(fields.get("len", -1)), int(fields.get("sel", -1))
    return None, None


def run_p1(mcp, args, n):
    """输入、窗口、防休眠检查。--inject 会抢焦点并改动目标文档。"""
    fail = 0
    target = None
    owns_window = False
    focus_ok = False
    counters_ok = False

    step(n, "拒绝类检查（不会真注入）"); n += 1
    r, text = mcp.raw_call("move_mouse", {"x": 999999, "y": 10})
    print(f"    越界坐标: isError={r.get('isError')} {text.replace(chr(10), ' ')[:70]}")
    if not r.get("isError"):
        print("    越界坐标竟然被接受")
        fail = 1
    if not expect_refusal(mcp, "type_text", {"text": "不该出现", "expect_hwnd": "1"},
                          ("focus_mismatch", "no_foreground"), "焦点对不上"):
        print("    ——这是打进别人文档的那条路")
        fail = 1
    if not expect_refusal(mcp, "press_keys", {"combo": "ctrl+alt+delete"},
                          "secure_attention_sequence", "安全注意序列"):
        fail = 1
    r, text = mcp.raw_call("activate_window", {"hwnd": "999999999"})
    body = json.loads(text)
    print(f"    死句柄激活: reason={body.get('reason')}")
    if body.get("reason") != "window_not_found":
        print("    句柄已不存在却只回 activated=false：Agent 会当成前台锁，对着一个没有的窗口反复重试")
        fail = 1

    if args.inject and not args.consent:
        ans = input("    --inject 会抢焦点、打字、关标签。此刻没人在用这台电脑？输入 yes 继续: ")
        if ans.strip().lower() not in ("y", "yes"):
            print("    跳过 --inject 用例")
            args.inject = False

    if args.inject:
        before = {w["hwnd"] for w in window_list(mcp)}
        if args.scratch:
            if args.scratch_on_node:
                launched = RemoteScratch(mcp)
                try:
                    launched.start()
                except RuntimeError as e:
                    print(f"    {e}")
                    launched = None
            else:
                ps1 = os.path.join(os.path.dirname(os.path.abspath(__file__)), "p1target.ps1")
                launched = subprocess.Popen(
                    ["powershell", "-NoProfile", "-ExecutionPolicy", "Bypass", "-File", ps1])
            step(n, "等自建靶窗（scripts/p1target.ps1，标题里带字符数）"); n += 1
            target, owns_window = wait_scratch(mcp, args.wait_ms)
            counters_ok = target is not None
            if target is None:
                print("    靶窗没起来，跳过键鼠用例")
                if launched is not None:
                    launched.terminate()
        else:
            try:
                launched = subprocess.Popen([args.launch])
            except OSError as e:
                print(f"    本机起不了 {args.launch}: {e}（--inject 要求脚本跑在被控机上）")
                return n + 1, 1

            step(n, "wait_for_window（只认新建的无标题文档）"); n += 1
            try:
                target, owns_window = pick_target(mcp, args, before)
            except TargetRefused as e:
                print(f"    {e}；跳过键鼠与关窗用例")
                try:
                    launched.wait(timeout=10)
                except subprocess.TimeoutExpired:
                    launched.terminate()
                target = None
        if target:
            print(f"    {target['title']!r} hwnd={target['hwnd']} rect={target['rect']}"
                  f"（{'独占新窗口' if owns_window else '共享窗口里的新标签'}）")
            step(n, f"activate_window {target['hwnd']}"); n += 1
            act = json.loads(mcp.call(
                "activate_window", {"hwnd": str(target["hwnd"]), "force": args.force})[0])
            focus_ok = str(act["after"].get("foreground_hwnd")) == str(target["hwnd"])
            print(f"    status={act['status']} activated={act['result']['activated']} "
                  f"前台={act['after'].get('foreground')!r}")
            for w in act.get("warnings") or []:
                print("    警告:", w)
            if not focus_ok:
                print("    没抢到焦点，跳过键鼠（否则字会打进当前的前台窗口）")

    step(n, "get_cursor_pos"); n += 1
    cur = json.loads(mcp.call("get_cursor_pos", {})[0])
    print(f"    游标 {cur['x']},{cur['y']} 在显示器 {cur.get('monitor')} "
          f"指针下窗口={cur.get('window', {}).get('title', '')!r}")

    if target and focus_ok:
        hwnd, rect = str(target["hwnd"]), target["rect"]
        # 带上 expect_hwnd：万一焦点被真人抢走，宁可报错也不打进别人的窗口
        guard = {"expect_hwnd": hwnd} if counters_ok else {}

        step(n, f"type_text {args.text!r}"); n += 1
        typed = json.loads(mcp.call("type_text", {
            "text": args.text, "mode": args.mode, "force": args.force, **guard})[0])
        print(f"    status={typed['status']} mode={typed['result'].get('mode')} "
              f"yielded_ms={typed.get('yielded_ms', 0)} 耗时={typed['took_ms']}ms")
        for w in typed.get("warnings") or []:
            print("    警告:", w)
        if counters_ok:
            time.sleep(0.35)
            got_len, _ = counters(mcp)
            want = len(args.text)
            print(f"    标题读回 len={got_len}，应为 {want}")
            if got_len != want:
                print("    字符数对不上：注入没真生效")
                fail = 1

        step(n, "screenshot(region=目标窗口)"); n += 1
        text, image = mcp.call("screenshot", {
            "region": [rect["x"], rect["y"], rect["w"], rect["h"]], "max_width": 0})
        print(f"    已存 {save_image(image, args.p1_out)}（{json.loads(text)['returned_size']}），"
              f"要看图确认 {args.text!r} 真在窗口里，不只看返回值")

        step(n, "press_keys ctrl+a / Delete"); n += 1
        for combo in ("ctrl+a", "Delete"):
            st = json.loads(mcp.call("press_keys", {
                "combo": combo, "force": args.force, **guard})[0])
            print(f"    {combo}: status={st['status']}")
            if counters_ok and combo == "ctrl+a":
                time.sleep(0.35)
                got_len, got_sel = counters(mcp)
                print(f"    标题读回 len={got_len} sel={got_sel}，全选应让 sel==len")
                if got_sel != got_len or got_len == 0:
                    print("    Ctrl+A 没选中内容（组合键或目标不支持）")
                    fail = 1
        if counters_ok:
            time.sleep(0.35)
            got_len, _ = counters(mcp)
            print(f"    删除后 len={got_len}，应为 0")
            if got_len != 0:
                print("    Delete 没删掉选中内容")
                fail = 1
        text, image = mcp.call("screenshot", {
            "region": [rect["x"], rect["y"], rect["w"], rect["h"]], "max_width": 0})
        print("    清空后再存一张:",
              save_image(image, args.p1_out.replace(".png", "-cleared.png")))

        step(n, "move_mouse 到窗口中心"); n += 1
        cx, cy = rect["x"] + rect["w"] // 2, rect["y"] + rect["h"] // 2
        real = json.loads(mcp.call(
            "move_mouse", {"x": cx, "y": cy, "force": args.force})[0])["after"]["cursor"]
        print(f"    请求 {cx},{cy} 读回 {real}")
        if real != [cx, cy]:
            print("    游标与请求不符（缩放/DPI 设错，或窗口在动）")
            fail = 1

        step(n, "show_window minimize / restore"); n += 1
        for action in ("minimize", "restore"):
            st = json.loads(mcp.call("show_window", {
                "hwnd": hwnd, "action": action, "force": args.force})[0])
            print(f"    {action}: status={st['status']} result={st['result']}")

        step(n, "close_window 不带 confirm 应被拒"); n += 1
        r, text = mcp.raw_call("close_window", {"hwnd": hwnd})
        body = json.loads(text)
        print(f"    isError={r.get('isError')} reason={body.get('reason')} "
              f"hint={body.get('hint', '')[:70]}")
        if body.get("reason") != "confirmation_required":
            print("    没走二次确认，门禁失效")
            fail = 1

        if owns_window:
            step(n, "close_window confirm=true（只关本次新起的窗口）"); n += 1
            closed = json.loads(mcp.call("close_window", {
                "hwnd": hwnd, "confirm": True, "force": args.force})[0])
            time.sleep(0.5)
            print(f"    still_alive={closed['result']['still_alive']} "
                  f"still_on_screen={closed['result']['still_on_screen']}")
            if closed["result"]["still_alive"]:
                print("    窗口没关掉:", closed["result"].get("note", ""))
                fail = 1
            launched.wait(timeout=15)
        else:
            # 共享句柄：close_window 会连别人所有标签一起关掉，只能 Ctrl+W 关自己那个
            step(n, "收尾：Ctrl+W 只关我们自己的标签"); n += 1
            mcp.call("press_keys", {"combo": "ctrl+w", "force": args.force})
            time.sleep(0.8)
            still = find_window(mcp, hwnd)
            if still is None:
                print("    窗口没了")
            else:
                print(f"    标题现在是 {still['title']!r}"
                      "（若还是无标题，可能弹了保存框，去看一眼选“不保存”）")

    step(n, "keep_awake 开/关"); n += 1
    on = json.loads(mcp.call("keep_awake", {"enable": True, "display": True})[0])
    health_on = json.loads(mcp.call("health", {})[0])["keep_awake"]
    mcp.call("keep_awake", {"enable": False})
    health_off = json.loads(mcp.call("health", {})[0])["keep_awake"]
    print(f"    开启后 enabled={health_on['enabled']} since={on['state'].get('since')} "
          f"关闭后={health_off['enabled']} 错误={on['state'].get('last_error')}")
    if not health_on["enabled"] or health_off["enabled"]:
        print("    keep_awake 状态没跟着变")
        fail = 1

    step(n, "health 的桌面可注入判定"); n += 1
    health = json.loads(mcp.call("health", {})[0])
    print(f"    injectable={health['injectable']} groups={health['enabled_groups']} "
          f"confirm={health['confirm_tools']} yield={health['yield']}")
    if not health["capabilities"]:
        print("    capabilities 为空，--enable 没生效")
        fail = 1

    return n, fail


def q(url, params):
    return url + "?" + urllib.parse.urlencode(params)


def http_call(mcp, method, url, data=None, token=None, headers=None):
    """直连 /files 端点。返回 (status, header, body)；4xx/5xx 也算正常结果。"""
    h = {"Authorization": "Bearer " + (token if token is not None else mcp.token)}
    h.update(headers or {})
    req = urllib.request.Request(url, data=data, headers=h, method=method)
    try:
        with urllib.request.urlopen(req, timeout=120, context=mcp.ctx) as resp:
            return resp.status, resp.headers, resp.read()
    except urllib.error.HTTPError as e:
        body = e.read()
        return e.code, e.headers, body


def run_p2(mcp, args, n):
    """命令执行、文件读写、流式上传下载。只在 --p2-dir（默认被控机 save-dir 下的 p2tmp）里建删文件。"""
    fail = 0
    health = json.loads(mcp.call("health", {})[0])
    cfg = health.get("config") or {}
    groups = set(cfg.get("enable") or [])
    confirm = set(cfg.get("confirm_tools") or [])

    step(n, "P2 前置：能力组与开关"); n += 1
    print(f"    enable={sorted(groups)} confirm={sorted(confirm)}")
    print(f"    exec-timeout={cfg.get('exec_timeout_sec')}s max-output={cfg.get('exec_max_output')}B "
          f"max-read={cfg.get('max_read_bytes')}B max-upload={cfg.get('max_upload_bytes')} "
          f"job-dir={cfg.get('job_log_dir')}")
    missing = {"exec", "fs"} - groups
    if missing:
        print(f"    服务端没开 {'/'.join(sorted(missing))} 组。重启加上：")
        print("      remote-win-node serve --token <T> --enable screen,input,window,power,exec,fs")
        return n, 1

    def run(**kw):
        kw.setdefault("confirm", True)
        return json.loads(mcp.call("run_command", kw)[0])

    step(n, "run_command 的确认门禁"); n += 1
    if "run_command" in confirm:
        r, text = mcp.raw_call("run_command", {"command": "echo 不该执行"})
        body = json.loads(text)
        print(f"    不带 confirm: isError={r.get('isError')} reason={body.get('reason')}")
        if body.get("reason") != "confirmation_required":
            print("    run_command 没走二次确认，门禁失效")
            fail = 1
    else:
        print("    服务端没把 run_command 列入 --confirm-tools，跳过（等于任何连接都能直接执行命令）")

    step(n, "run_command：退出码 / stderr / 中文码页"); n += 1
    got = run(command="echo p2-ok & echo 到stderr>&2 & exit 3")
    print(f"    exit={got['exit_code']} ok={got['ok']} 码页={got['output_codepage']} "
          f"耗时={got['duration_ms']}ms shell={got['shell']}")
    print(f"    stdout={got['stdout'].strip()!r} stderr={got['stderr'].strip()!r}")
    if got["exit_code"] != 3 or "p2-ok" not in got["stdout"] or "到stderr" not in got["stderr"]:
        print("    退出码或双流分离不对")
        fail = 1
    if got["ok"]:
        print("    非零退出码竟然报 ok=true")
        fail = 1

    step(n, "run_command：shell=powershell + cwd + env"); n += 1
    tmp = run(command="echo %TEMP%")["stdout"].strip()
    probe = run(command='$PWD.Path; $env:RWM_SMOKE', shell="powershell",
                cwd=tmp, env={"RWM_SMOKE": "abc123"})
    print("    输出:", probe["stdout"].strip().replace("\n", " | ")[:160])
    if tmp.lower() not in probe["stdout"].lower():
        print("    cwd 没生效")
        fail = 1
    if "abc123" not in probe["stdout"]:
        print("    env 没传进去（direct/powershell 的变量继承有问题）")
        fail = 1

    step(n, "run_command：输出截断"); n += 1
    big = run(command='1..800 | ForEach-Object { "line-$_" }', shell="powershell",
              max_output_bytes=300)
    print(f"    truncated_at={big.get('truncated_at')} 回传 {len(big['stdout'])} 字符 "
          f"含首={big['stdout'].lstrip().startswith('line-1')} 含尾={'line-800' in big['stdout']}")
    if not big.get("truncated_at") or "已截断" not in big["stdout"]:
        print("    截断没生效或没留标记")
        fail = 1

    step(n, "run_command：超时杀整棵进程树"); n += 1
    t0 = time.time()
    slow = run(command="ping -n 30 127.0.0.1 >nul", timeout_seconds=2)
    spent = time.time() - t0
    print(f"    status={slow['status']} timed_out={slow.get('timed_out')} exit={slow.get('exit_code')} "
          f"实际等待 {spent:.1f}s")
    if slow["status"] != "timeout" or slow.get("exit_code") is not None:
        print("    超时分支不对")
        fail = 1
    if spent > 8:
        print("    杀进程树没生效，调用一直挂着")
        fail = 1

    step(n, "background job：起 / 看 / 杀"); n += 1
    bg = json.loads(mcp.call("run_command", {
        "command": "ping -n 60 127.0.0.1 >nul", "confirm": True, "background": True})[0])
    job_id = bg.get("job_id")
    print(f"    job_id={job_id} pid={bg.get('pid')} out_log={bg.get('out_log')}")
    if not job_id:
        print("    background=true 没返回 job_id")
        return n, 1
    time.sleep(1.0)
    st = json.loads(mcp.call("job_status", {"job_id": job_id})[0])["job"]
    print(f"    status={st['status']} run_for={st['run_for']} out_bytes={st['out_bytes']}")
    if st["status"] != "running":
        print("    刚起的长任务不该已经结束")
        fail = 1
    killed = json.loads(mcp.call("kill_job", {"job_id": job_id})[0])
    print(f"    kill_job: now={killed['now']} 进程还活着={killed['alive']}")
    if killed["alive"] or killed["now"] != "killed":
        print("    进程树没杀干净")
        fail = 1
    r, text = mcp.raw_call("kill_job", {"job_id": job_id})
    print(f"    重复 kill: reason={json.loads(text).get('reason')}")
    r, text = mcp.raw_call("job_status", {"job_id": "j-不存在"})
    print(f"    未知 job_id: reason={json.loads(text).get('reason')}")
    if json.loads(text).get("reason") != "job_not_found":
        fail = 1

    step(n, "坏参数该被拒"); n += 1
    for name, kw, want in (
        ("空命令", {"command": "  ", "confirm": True}, "bad_command"),
        ("不存在的 cwd", {"command": "echo x", "confirm": True, "cwd": "D:\\没有这个目录-xyz"}, "bad_cwd"),
        ("超限 timeout", {"command": "echo x", "confirm": True, "timeout_seconds": 999999}, "timeout_too_large"),
    ):
        r, text = mcp.raw_call("run_command", kw)
        got_reason = json.loads(text).get("reason")
        print(f"    {name}: {got_reason}")
        if got_reason != want:
            print(f"    期望 {want}")
            fail = 1

    # 文件层：路径全在被控机上，这里只保证只在 p2tmp 里活动
    base_dir = args.p2_dir or os.path.join(cfg.get("save_dir") or "", "p2tmp")
    if not base_dir:
        print("    服务端没配 --save-dir，无法推断测试目录；用 --p2-dir 指定一个绝对路径")
        return n, 1
    note = os.path.join(base_dir, "note.txt")
    # 目录会被整片删掉，所以不接受盘根/过浅的路径
    norm = base_dir.replace("/", "\\").rstrip("\\")
    if len(norm) <= 3 or norm.endswith(":\\"):
        print(f"    测试目录 {norm!r} 太靠近盘根，拒绝跑（收尾会递归删它）")
        return n, 1
    # 上一次中途失败留下的文件会让本轮的"新建"判断失真，先清掉
    mcp.raw_call("delete_file", {"path": base_dir, "confirm": True, "permanent": True, "recursive": True})

    step(n, f"write_file → read_file 往返（{note}）"); n += 1
    payload_text = "第一行 中文\n第二行 emoji\n"
    w = json.loads(mcp.call("write_file", {"path": note, "content": payload_text})[0])
    print(f"    mode={w['mode']} bytes={w['bytes_written']} 新建前存在={w['existed_before']} "
          f"sha={str(w.get('payload_sha256'))[:16]}…")
    if w["bytes_written"] != len(payload_text.encode("utf-8")):
        print("    落盘字节数和 UTF-8 长度不符")
        fail = 1
    for warn in w.get("warnings") or []:
        print("    警告:", warn)
    rr = json.loads(mcp.call("read_file", {"path": note})[0])
    want_sha = hashlib.sha256(payload_text.encode("utf-8")).hexdigest()
    print(f"    encoding={rr['encoding']} sha 一致={rr['sha256'] == want_sha} 内容一致={rr['content'] == payload_text}")
    if rr["sha256"] != want_sha or rr["content"] != payload_text:
        print("    读回来的不是写进去的那份")
        fail = 1

    step(n, "覆盖保护：不给 overwrite 就该拒"); n += 1
    r, text = mcp.raw_call("write_file", {"path": note, "content": "覆盖我"})
    body = json.loads(text)
    print(f"    reason={body.get('reason')} hint={str(body.get('hint'))[:60]}")
    if body.get("reason") != "file_exists":
        print("    静默覆盖 = 丢数据，这关必须拦住")
        fail = 1
    b = json.loads(mcp.call("write_file", {"path": note, "content": "覆盖我\n", "backup": True})[0])
    print(f"    backup=true: mode={b['mode']} 备份提示={[x for x in (b.get('warnings') or []) if '备份' in x]}")
    lst = json.loads(mcp.call("list_dir", {"path": base_dir, "pattern": "note.txt.bak-*"})[0])
    print(f"    list_dir(pattern) matched={lst['matched']} 条目={[e['name'] for e in lst['entries']]}")
    if lst["matched"] < 1:
        print("    备份文件没找到")
        fail = 1
    a = json.loads(mcp.call("write_file", {
        "path": note, "content": "追加的一行\n", "append": True})[0])
    tail = json.loads(mcp.call("read_file", {"path": note, "tail_lines": 1})[0])
    print(f"    append: mode={a['mode']} tail_lines=1 读到 {tail['content']!r}")
    if a["mode"] != "append" or "追加" not in tail["content"]:
        print("    追加或倒读有问题")
        fail = 1

    step(n, "非法路径字符归成 bad_path（不是 rename_failed）"); n += 1
    # 以前带制表符的名字会一路走到 os.Rename 才炸，回包说"文件被占用，去关占用者"，
    # Agent 就真去找占用进程了。这类字符 Windows 文件名根本不允许，该在参数层拦下。
    if not expect_reason(mcp, "write_file",
                         {"path": os.path.join(base_dir, "坏名\t字符.txt"), "content": "x"},
                         "bad_path", "制表符"):
        print("    制表符没被归成 bad_path（会伪装成文件被占用）")
        fail = 1
    if not expect_reason(mcp, "list_dir",
                         {"path": os.path.join(base_dir, "坏名?字符")}, "bad_path", "问号"):
        print("    问号目录没被归成 bad_path")
        fail = 1
    # 反方向：合法但要小心被误伤的名字
    odd = os.path.join(base_dir, "中文 与 空格 100%.txt")
    o = json.loads(mcp.call("write_file", {"path": odd, "content": "合法\n"})[0])
    back = json.loads(mcp.call("read_file", {"path": odd})[0])
    print(f"    中文名+空格+百分号: mode={o['mode']} 读回一致={back['content'] == '合法\n'}")
    if back["content"] != "合法\n":
        print("    合法路径被新的字符判定误伤")
        fail = 1

    step(n, "stat_path / 二进制 base64 往返"); n += 1
    sp = json.loads(mcp.call("stat_path", {"path": note})[0])
    print(f"    exists={sp['exists']} size={sp['entry']['size']} 盘剩余={sp.get('drive', {}).get('free_bytes')}")
    raw = bytes(range(256)) * 40
    binp = os.path.join(base_dir, "blob.bin")
    wb = json.loads(mcp.call("write_file", {
        "path": binp, "content_b64": base64.b64encode(raw).decode()})[0])
    rb = json.loads(mcp.call("read_file", {"path": binp, "mode": "base64"})[0])
    same = base64.b64decode(rb["content_b64"]) == raw
    print(f"    写入 {wb['bytes_written']}B encoding={wb['encoding']} 读回一致={same}")
    if not same:
        fail = 1
    r, text = mcp.raw_call("write_file", {"path": base_dir, "content": "x"})
    print(f"    往目录写: reason={json.loads(text).get('reason')}")

    step(n, "超过内联上限的大文件该给出路"); n += 1
    bigfile = os.path.join(base_dir, "big.log")
    filler = ("0123456789abcdef\n" * 400) * max(2, (cfg.get("max_read_bytes") or 1 << 20) // 6400 + 2)
    mcp.call("write_file", {"path": bigfile, "content": filler, "overwrite": True})
    r, text = mcp.raw_call("read_file", {"path": bigfile})
    body = json.loads(text)
    print(f"    reason={body.get('reason')}（{len(filler)}B > max_read {cfg.get('max_read_bytes')}B）")
    print(f"    hint={str(body.get('hint'))[:120]}")
    if body.get("reason") != "file_too_large" or "/files/get" not in str(body.get("hint")):
        print("    拒绝时没指流出路")
        fail = 1
    tl = json.loads(mcp.call("read_file", {"path": bigfile, "tail_lines": 2})[0])
    print(f"    tail_lines 倒读 partial={tl['partial']} size={tl['size']} 读到 {len(tl['content'])} 字符")

    step(n, "file_url + /files 流式上传下载（含 Range）"); n += 1
    fu = json.loads(mcp.call("file_url", {"path": bigfile, "op": "download"})[0])
    print(f"    {fu['method']} {fu['url'][:96]}")
    print("    给的命令:", fu["command"][:120])
    up_payload = os.urandom(300 * 1024)
    up_path = os.path.join(base_dir, "stream.bin")
    up_url = q(mcp.base + "/files/upload", {"path": up_path})
    dl_url = q(mcp.base + "/files/get", {"path": up_path})
    status, header, body = http_call(mcp, "PUT", up_url, data=up_payload)
    print(f"    PUT /files/upload = {status} 回执={body.decode(errors='replace')[:120]}")
    if status != 200:
        print("    上传失败")
        fail = 1
    else:
        ack = json.loads(body)
        want = hashlib.sha256(up_payload).hexdigest()
        print(f"    sha 一致={ack.get('sha256') == want} bytes={ack.get('bytes')}")
        if ack.get("sha256") != want:
            fail = 1
        status, header, got_bytes = http_call(mcp, "GET", dl_url)
        st2 = json.loads(mcp.call("stat_path", {"path": up_path})[0])
        print(f"    GET = {status} 落盘 {st2['entry']['size']}B 下载 {len(got_bytes)}B 内容一致={got_bytes == up_payload}")
        print(f"    头部: Accept-Ranges={header.get('Accept-Ranges')} X-File-Size={header.get('X-File-Size')} "
              f"X-File-Sha256={str(header.get('X-File-Sha256'))[:16]}…")
        if got_bytes != up_payload or header.get("Accept-Ranges") != "bytes":
            fail = 1
        status, header, chunk = http_call(mcp, "GET", dl_url, headers={"Range": "bytes=0-99"})
        print(f"    Range bytes=0-99 = {status} 拿到 {len(chunk)}B")
        if status != 206 or len(chunk) != 100:
            print("    断点续传没生效")
            fail = 1
        status, _, again = http_call(mcp, "PUT", up_url, data=b"tiny")
        print(f"    重复上传（无 overwrite）= {status} {again.decode(errors='replace')[:80]}")
        if status != 409:
            print("    默认应拒绝覆盖")
            fail = 1
        status, _, _ = http_call(mcp, "PUT", q(mcp.base + "/files/upload",
                                              {"path": up_path, "overwrite": "1"}), data=b"tiny")
        print(f"    overwrite=1 = {status}（应为 200）")
        if status != 200:
            fail = 1
    # file_url 给出去的地址必须能直接用，否则等于给了个摆设
    status, header, advertised = http_call(mcp, "GET", fu["url"])
    print(f"    直接 GET file_url 给的地址 = {status} {len(advertised)}B "
          f"(应为 {len(filler)}B)")
    if status != 200 or len(advertised) != len(filler):
        print("    交付给 Agent 的下载 URL 不可用")
        fail = 1
    status, _, _ = http_call(mcp, "GET", dl_url, token="wrong-token-on-purpose")
    print(f"    错令牌下载 = {status}（应为 401）")
    if status != 401:
        fail = 1

    step(n, "delete_file：确认门禁 + 回收站 + 彻底删除"); n += 1
    r, text = mcp.raw_call("delete_file", {"path": note})
    body = json.loads(text)
    print(f"    不带 confirm: reason={body.get('reason')}")
    if "delete_file" in confirm and body.get("reason") != "confirmation_required":
        print("    删除没走二次确认")
        fail = 1
    d = json.loads(mcp.call("delete_file", {"path": note, "confirm": True})[0])
    print(f"    默认删法: mode={d['mode']} recoverable={d.get('recoverable')} note={d.get('note', '')}")
    if d["mode"] != "recycle":
        print("    没走回收站——出问题就没法恢复了")
        fail = 1
    gone = json.loads(mcp.call("stat_path", {"path": note})[0])["exists"]
    print(f"    删除后 exists={gone}（文件此刻在被控机回收站里，要留就还原，不留随它去）")
    if gone:
        fail = 1
    r, text = mcp.raw_call("delete_file", {"path": note, "confirm": True})
    print(f"    删第二次: reason={json.loads(text).get('reason')}")
    r, text = mcp.raw_call("delete_file", {"path": base_dir, "confirm": True, "permanent": True})
    print(f"    permanent 删目录不带 recursive: reason={json.loads(text).get('reason')}")
    if json.loads(text).get("reason") != "needs_recursive":
        print("    目录保护没生效")
        fail = 1
    dp = json.loads(mcp.call("delete_file", {
        "path": base_dir, "confirm": True, "permanent": True, "recursive": True})[0])
    print(f"    permanent+recursive: mode={dp['mode']} recoverable={dp.get('recoverable')}")

    step(n, "审计日志确实落盘"); n += 1
    audit = cfg.get("audit_log") or ""
    if not audit:
        print("    health 没回 audit_log 路径，跳过")
    else:
        try:
            tail = json.loads(mcp.call("read_file", {"path": audit, "tail_lines": 60})[0])["content"]
            lines = [json.loads(x) for x in tail.splitlines() if x.strip()]
            events = sorted({x.get("event") for x in lines})
            tools = sorted({x.get("tool") for x in lines if x.get("tool")})
            print(f"    {audit} 尾部 {len(lines)} 条，event={events}")
            print(f"    出现过的工具: {tools}")
            if not {"run_command", "write_file", "file_put"} & set(tools):
                print("    刚才调过的工具一条都没进审计")
                fail = 1
            if any(len((x.get("details") or {}).get("content") or "") > 400 for x in lines):
                print("    审计里出现了超长内容，sanitizeArgs 没生效")
                fail = 1
        except RuntimeError as e:
            print(f"    读不了审计日志（save-dir 之外或权限问题）: {e}")

    return n, fail


P3_TITLE = "RWM-P3-TARGET"
P3_NAMES = ("计数按钮", "接受条款", "回显输入框", "选项下拉")
# 回显标签不设 AccessibleName，UIA Name 就是 Text，所以按前缀找
P3_LABEL_PREFIX = {"动作回显": "最近动作", "输入回显": "输入框当前"}
P3_TEXT = "UIA 写入 ✓ 中文100%"


def wait_p3_window(mcp, timeout_ms):
    deadline = time.time() + timeout_ms / 1000.0
    while time.time() < deadline:
        for w in window_list(mcp):
            if w["title"].startswith(P3_TITLE):
                return w
        time.sleep(0.2)
    return None


def tree(mcp, hwnd, **kw):
    arguments = {"hwnd": str(hwnd)}
    arguments.update(kw)
    return json.loads(mcp.call("get_ui_tree", arguments)[0])


def node_for(snap, name=None, role=None, aid=None):
    """按 UIA Name / 控制类型 / AutomationId 找一行快照结果。"""
    for nd in snap.get("nodes") or []:
        if name is not None and nd.get("name") != name:
            continue
        if aid is not None and nd.get("automation_id") != aid:
            continue
        if role is not None and nd.get("role") != role:
            continue
        return nd
    return None


def node_by_prefix(snap, prefix):
    for nd in snap.get("nodes") or []:
        if (nd.get("name") or "").startswith(prefix):
            return nd
    return None


def expect_reason(mcp, tool, arguments, want, label):
    """拒绝路径也要拿到结构化 reason，不能只看它报错了。"""
    res, text = mcp.raw_call(tool, arguments)
    try:
        body = json.loads(text)
    except (ValueError, TypeError):
        body = {}
    got = body.get("reason")
    mark = "OK" if got == want else "不符合预期"
    print(f"    {label}: isError={res.get('isError')} reason={got} {mark}")
    return got == want


def expect_refusal(mcp, tool, arguments, want, label):
    """注入类护栏的断言。want 可以给一组词：同一道护栏会有几种诚实的说法（焦点护栏
    既可能说 focus_mismatch——前台是别人的窗口，也可能说 no_foreground——刚关掉拉起
    节点的控制台、此刻压根没有前台）。human_active 也算拒得对：键鼠根本没动，只是这一轮
    没走到 want 那一步（真人在用这台机器时护栏排在更前面），所以报出来但不算失败。
    """
    want_set = tuple(want) if isinstance(want, (tuple, list)) else (want,)
    res, text = mcp.raw_call(tool, arguments)
    try:
        body = json.loads(text)
    except (ValueError, TypeError):
        body = {}
    got = body.get("reason")
    if not res.get("isError"):
        print(f"    {label}: 竟然被接受 {str(text)[:60]}")
        return False
    if got in want_set:
        print(f"    {label}: isError=True reason={got} OK")
        return True
    if got == "human_active":
        print(f"    {label}: reason=human_active（有人在动键鼠，这道护栏先响）——本轮没验到 {'/'.join(want_set)}，不算失败")
        return True
    print(f"    {label}: isError=True reason={got} 不符合预期，想要 {' 或 '.join(want_set)}")
    return False


def run_p3(mcp, args, n):
    """控件树读取与语义动作。不带 --inject 时只读，不会改动界面上的任何东西。"""
    fail = 0
    target_dir = os.path.dirname(os.path.abspath(__file__))
    ps1 = os.path.join(target_dir, "p3target.ps1")
    launched = None
    if args.scratch_on_node:
        launched = RemoteScratch(mcp, "p3target.ps1", P3_TITLE)
        try:
            launched.start()
        except RuntimeError as e:
            print(f"    {e}")
            return n + 1, 1
    elif os.path.exists(ps1):
        launched = subprocess.Popen(
            ["powershell", "-NoProfile", "-ExecutionPolicy", "Bypass", "-File", ps1])
    else:
        print(f"    找不到靶窗脚本 {ps1}（不带 --scratch-on-node 时，--p3 要求脚本跑在被控机上）")
        return n + 1, 1
    try:
        step(n, "等 P3 靶窗（scripts/p3target.ps1，状态写在控件里）"); n += 1
        win = wait_p3_window(mcp, args.wait_ms)
        if win is None:
            print("    靶窗没起来，跳过 P3 检查")
            return n, 1
        print(f"    {win['title']!r} hwnd={win['hwnd']} rect={win['rect']}")

        step(n, "get_ui_tree(hwnd) 不带过滤读一次控件树"); n += 1
        snap = tree(mcp, win["hwnd"])
        rows = snap["nodes"] or []
        print(f"    snapshot={snap['snapshot']} visited={snap['visited']} matched={snap['matched']} "
              f"returned={snap['returned']} dropped={snap['dropped']} 耗时={snap['took_ms']}ms "
              f"truncated={snap.get('truncated', '无')}")
        for nd in rows:
            if nd.get("name") in P3_NAMES or any((nd.get("name") or "").startswith(p) for p in P3_LABEL_PREFIX.values()):
                print(f"    {nd['id']:10s} {nd['role']:9s} {nd.get('name','')!r:16s} "
                      f"aid={nd.get('automation_id','-'):14s} off={bool(nd.get('offscreen'))} "
                      f"actions={','.join(nd.get('actions') or []) or '-'}")
        missing = [want for want in P3_NAMES if not node_for(snap, name=want)]
        missing += [want for want, pre in P3_LABEL_PREFIX.items() if not node_by_prefix(snap, pre)]
        if missing:
            print("    读不到这些控件，UIA 绑定或过滤有问题:", missing)
            fail = 1
        ids = {want: (node_for(snap, name=want) or {}).get("id") for want in P3_NAMES}
        ids.update({want: (node_by_prefix(snap, pre) or {}).get("id")
                    for want, pre in P3_LABEL_PREFIX.items()})

        step(n, "interactive_only=true 只留可操作元素（标签应被滤掉）"); n += 1
        act = tree(mcp, win["hwnd"], interactive_only=True)
        leaked = [w for w, pre in P3_LABEL_PREFIX.items() if node_by_prefix(act, pre)]
        lost = [w for w in P3_NAMES if not node_for(act, name=w)]
        print(f"    命中 {len(act['nodes'] or [])} 行；被滤掉的标签={'/'.join(leaked) or '无'} "
              f"丢失的可操作元素={lost or '无'}")
        if leaked or lost:
            print("    interactive_only 的取舍不对：它该去掉纯展示的标签，但不能去掉按钮/编辑框")
            fail = 1

        step(n, "health 的 uia 段（缓存与生效上限）"); n += 1
        uia = json.loads(mcp.call("health", {})[0]).get("uia") or {}
        print(f"    available={uia.get('available')} cached_elements={uia.get('cached_elements')} "
              f"max_nodes={uia.get('max_nodes')} desktop_max_nodes={uia.get('desktop_max_nodes')} "
              f"max_depth={uia.get('max_depth')} walk_budget_ms={uia.get('walk_budget_ms')} "
              f"cache_ttl_min={uia.get('cache_ttl_min')} desktop_root_allowed={uia.get('desktop_root_allowed')}")
        if not uia.get("available"):
            print("    UIA 层没起来:", uia.get("error") or "无错误信息")
            fail = 1
        elif not uia.get("cached_elements"):
            print("    刚读完树却一个元素都没缓存，id 后续没法复用")
            fail = 1

        step(n, "find_elements 按 role / automation_id 定位"); n += 1
        hits = json.loads(mcp.call("find_elements", {"hwnd": str(win["hwnd"]), "role": "button"})[0])
        print(f"    role=button matched={hits['matched']} returned={hits['returned']}")
        if hits["matched"] < 1:
            print("    靶窗里明明有按钮"); fail = 1
        hits = json.loads(mcp.call("find_elements", {
            "hwnd": str(win["hwnd"]), "automation_id": "clickButton"})[0])
        print(f"    automation_id=clickButton matched={hits['matched']}")
        if hits["matched"] < 1:
            print("    AutomationId 没读出来（这个 .NET 版本可能不把它暴露给 UIA），按 Name 定位仍可用")

        step(n, "find_elements 无命中时要附上窗口里真实存在的元素"); n += 1
        res, text = mcp.raw_call("find_elements", {
            "hwnd": str(win["hwnd"]), "name_contains": "根本不存在的东西"})
        miss = json.loads(text)
        print(f"    matched={miss.get('matched')} 带 sample_in_window={'sample_in_window' in miss} "
              f"note={str(miss.get('note'))[:50]}")
        if miss.get("matched") != 0 or not miss.get("sample_in_window"):
            print("    空命中要附上真实元素名，否则 Agent 只能继续盲试过滤条件"); fail = 1

        step(n, "element_info 读回编辑框当前值"); n += 1
        info = json.loads(mcp.call("element_info", {"id": ids["回显输入框"]})[0])["element"]
        print(f"    role={info['role']} value={info.get('value')!r} enabled={info.get('enabled')} "
              f"rect={info.get('rect')} actions={info.get('actions')}")
        if info.get("value") != "初始文本":
            print("    初值不对，读取到的不是控件真实状态"); fail = 1

        step(n, "最小化自建靶窗后核对 include_offscreen（只动自己的窗口，随后还原）"); n += 1
        mcp.call("show_window", {"hwnd": str(win["hwnd"]), "action": "minimize"})
        try:
            hidden = json.loads(mcp.call("get_ui_tree", {"hwnd": str(win["hwnd"])})[0])
            shown = json.loads(mcp.call("get_ui_tree", {
                "hwnd": str(win["hwnd"]), "include_offscreen": True})[0])
            off_rows = [nd for nd in shown["nodes"] or [] if nd.get("offscreen")]
            print(f"    默认读取 returned={hidden['returned']} dropped={hidden['dropped']}")
            print(f"    include_offscreen=true returned={shown['returned']} 其中 offscreen={len(off_rows)} "
                  f"={[nd.get('name') or nd['role'] for nd in off_rows][:4]}")
            if not off_rows:
                print("    最小化窗口里一个 offscreen 元素都没有，这次测不出开关的效果")
                fail = 1
            elif shown["returned"] - hidden["returned"] != len(off_rows):
                print("    默认读取丢掉的数量跟 offscreen 数量对不上，过滤没照着它走")
                fail = 1
        finally:
            mcp.call("show_window", {"hwnd": str(win["hwnd"]), "action": "restore"})
            after = tree(mcp, win["hwnd"], name_contains="计数按钮")
            print(f"    已还原，重新读到 {after['returned']} 行")

        step(n, "wait_for_element 等一个已经存在的控件（只读）"); n += 1
        found = json.loads(mcp.call("wait_for_element", {
            "hwnd": str(win["hwnd"]), "name_contains": "接受条款", "timeout_ms": 4000})[0])
        print(f"    status={found['status']} waited_ms={found['waited_ms']} "
              f"首个命中={found['nodes'][0]['role']}/{found['nodes'][0].get('name')}")

        step(n, "拒绝类检查（不会改动界面）"); n += 1
        if not expect_reason(mcp, "get_ui_tree", {}, "bad_hwnd", "省略 hwnd"):
            fail = 1
        if not expect_reason(mcp, "get_ui_tree", {"hwnd": "desktop"}, "bad_hwnd", "整桌面未开"):
            fail = 1
        if not expect_reason(mcp, "element_info", {"id": "efffffff"}, "element_not_found", "未知 id"):
            fail = 1
        if not expect_reason(mcp, "get_ui_tree", {"hwnd": str(win["hwnd"]), "role": "不存在的类型"},
                             "bad_role", "未知 role"):
            fail = 1

        if not args.inject:
            step(n, "动作类用例需要 --inject（只会改动自建靶窗）"); n += 1
            print("    已跳过 click_element / set_element_value / element_action")
        else:
            if not args.consent:
                ans = input("    P3 动作会点击/改写自建靶窗的控件，此刻没人在用这台电脑？输入 yes 继续: ")
                if ans.strip().lower() not in ("y", "yes"):
                    print("    跳过动作用例")
                    args.inject = False
            if args.inject:
                n, f = run_p3_actions(mcp, args, n, win, ids, snap)
                fail |= f

        step(n, "关掉靶窗后旧 id 必须失效"); n += 1
        launched.terminate()
        deadline = time.time() + args.wait_ms / 1000.0
        gone = False
        while time.time() < deadline:
            if find_window(mcp, win["hwnd"]) is None:
                gone = True
                break
            time.sleep(0.2)
        print(f"    窗口已消失={gone}")
        if not gone:
            print("    等不到靶窗关闭，后面的失效检查不可信"); fail = 1
        if not expect_reason(mcp, "element_info", {"id": ids["计数按钮"]}, "element_stale", "窗口已关的旧 id"):
            fail = 1
        if not expect_reason(mcp, "get_ui_tree", {"hwnd": str(win["hwnd"])}, "window_not_found", "已销毁句柄"):
            fail = 1
    finally:
        if launched.poll() is None:
            launched.terminate()

    return n, fail


def run_p3_actions(mcp, args, n, win, ids, snap):
    """语义动作。全部只打在自建靶窗上，且都不需要它在前台。"""
    fail = 0
    # get_screen_info 里没有前台窗口这一项，只能从 list_windows 的 is_foreground 找。
    fg_before = next((w.get("title") for w in window_list(mcp) if w.get("is_foreground")), "")
    step(n, f"click_element 计数按钮（不 activate，前台还是 {fg_before!r}）"); n += 1
    res = json.loads(mcp.call("click_element", {"id": ids["计数按钮"], "force": args.force})[0])
    el = res["result"]["element"]
    print(f"    status={res['status']} via={el['via']} action={el['action']} changed={el['changed']} "
          f"before.name={el['before']['name']!r} after.name={el['after']['name']!r}")
    for w in res.get("warnings") or []:
        print("    警告:", w)
    if el["via"] != "uia_invoke":
        print("    没走 Invoke 控制模式，退回坐标了"); fail = 1
    if "计数: 1" not in el["after"]["name"]:
        print("    动作结果里没看到计数变化"); fail = 1
    fg_after = next((w.get("title") for w in window_list(mcp) if w.get("is_foreground")), "")
    print(f"    注入后前台仍是 {fg_after!r}（UIA 模式不切窗口、不动鼠标）")
    if fg_after != fg_before:
        print("    语义点击换掉了前台窗口，不该发生"); fail = 1

    step(n, "element_info 复查按钮名字（服务端重读，不是缓存旧值）"); n += 1
    info = json.loads(mcp.call("element_info", {"id": ids["计数按钮"]})[0])["element"]
    print(f"    name={info.get('name')!r}")
    if "计数: 1" not in (info.get("name") or ""):
        print("    BuildUpdatedCache 没刷新，读回的是旧值"); fail = 1

    step(n, "动作回显标签确认点击进了应用自己"); n += 1
    echo = json.loads(mcp.call("element_info", {"id": ids["动作回显"]})[0])["element"]
    print(f"    {echo.get('name')!r}")
    if "invoke 第 1 次" not in (echo.get("name") or ""):
        print("    按钮计数变了但应用自己的标签没动，点击可能只落在 UIA 层"); fail = 1

    step(n, "wait_for_element 等点击 2.5s 后才出现的延迟标记"); n += 1
    found = json.loads(mcp.call("wait_for_element", {
        "hwnd": str(win["hwnd"]), "name_contains": "延迟标记", "timeout_ms": 9000,
        "include_offscreen": True})[0])
    print(f"    status={found['status']} waited_ms={found['waited_ms']} "
          f"命中={found['nodes'][0].get('name')!r}")
    if found["status"] != "found" or found["waited_ms"] < 500:
        print("    没等到或立刻就返回，等待轮询没生效"); fail = 1

    step(n, "set_element_value 写中文到编辑框（不占剪贴板、不需要聚焦）"); n += 1
    res = json.loads(mcp.call("set_element_value", {
        "id": ids["回显输入框"], "text": P3_TEXT, "force": args.force})[0])
    el = res["result"]["element"]
    print(f"    via={el['via']} changed={el['changed']} after.value={el['after'].get('value')!r}")
    info = json.loads(mcp.call("element_info", {"id": ids["回显输入框"]})[0])["element"]
    live = json.loads(mcp.call("element_info", {"id": ids["输入回显"]})[0])["element"]
    print(f"    重读 value={info.get('value')!r}")
    print(f"    应用侧 TextChanged 回显={live.get('name')!r}")
    if info.get("value") != P3_TEXT:
        print("    SetValue 之后读不回写入内容"); fail = 1
    if P3_TEXT not in (live.get("name") or ""):
        print("    值写进去了但应用的 TextChanged 没触发，等于只改了 UIA 的缓存"); fail = 1

    step(n, "element_action toggle 复选框（开→关）"); n += 1
    for expect in ("on", "off"):
        res = json.loads(mcp.call("element_action", {
            "id": ids["接受条款"], "action": "toggle", "force": args.force})[0])
        el = res["result"]["element"]
        info = json.loads(mcp.call("element_info", {"id": ids["接受条款"]})[0])["element"]
        print(f"    via={el['via']} toggle={info.get('toggle')} changed={el['changed']}")
        if info.get("toggle") != expect:
            print(f"    toggle 后应该是 {expect}，读到 {info.get('toggle')}"); fail = 1

    combo = node_for(snap, name="选项下拉") or {}
    step(n, "element_action expand / collapse 下拉框"); n += 1
    if "expand" not in (combo.get("actions") or []):
        # WinForms 的 DropDownList 在这个 .NET 版本里不实现 ExpandCollapsePattern。
        # 这不是绑定坏了：树里如实写了它会什么，那就照着它不会的报错。
        print(f"    该 provider 不支持 expand（actions={combo.get('actions')}），改测拒绝路径")
        res, text = mcp.raw_call("element_action", {
            "id": ids["选项下拉"], "action": "expand", "force": args.force})
        body = json.loads(text)
        print(f"    reason={body.get('reason')} hint={str(body.get('hint'))[:90]}")
        if body.get("reason") != "pattern_unsupported":
            print("    不支持的模式必须明确报 pattern_unsupported，不能静默成功"); fail = 1
    else:
        for action, expect in (("expand", "expanded"), ("collapse", "collapsed")):
            res = json.loads(mcp.call("element_action", {
                "id": ids["选项下拉"], "action": action, "force": args.force})[0])
            info = json.loads(mcp.call("element_info", {"id": ids["选项下拉"]})[0])["element"]
            print(f"    {action}: via={res['result']['element']['via']} expand={info.get('expand')}")
            if info.get("expand") != expect:
                print(f"    期望 {expect}，读到 {info.get('expand')}"); fail = 1

    step(n, "对不支持的动作报错时要给出这个控件会什么"); n += 1
    res, text = mcp.raw_call("element_action", {
        "id": ids["回显输入框"], "action": "toggle", "force": args.force})
    body = json.loads(text)
    print(f"    reason={body.get('reason')} hint={str(body.get('hint'))[:90]}")
    if body.get("reason") != "pattern_unsupported":
        print("    编辑框没有 TogglePattern，应该明确报 pattern_unsupported"); fail = 1

    return n, fail


# --- P4：指示条 / 热键 kill switch / --deny-tools -----------------------------

# SendInput 用的最小按键表：够拼出 --indicator-hotkey 的默认值和常见组合。
# 与 node 的 keymap 各自独立，因为这里是"模拟人在按键"，不是注入到某个窗口。
MOD_VK = {"ctrl": 0x11, "control": 0x11, "alt": 0x12, "shift": 0x10,
          "win": 0x5B, "windows": 0x5B}
FN_VK = {f"f{i}": 0x6F + i for i in range(1, 25)}  # F1=0x70 .. F24=0x87


def hotkey_vks(spec):
    """把 "ctrl+alt+f9" 翻成 [修饰键VK..., 触发键VK]，解析不了返回 None。"""
    parts = [p.strip().lower() for p in spec.split("+") if p.strip()]
    if not parts:
        return None
    out, trigger = [], None
    for p in parts:
        if p in MOD_VK:
            out.append(MOD_VK[p])
        elif p in FN_VK:
            trigger = FN_VK[p]
        elif len(p) == 1 and (p.isalnum()):
            trigger = ord(p.upper()) if p.isalpha() else ord(p)
        else:
            return None
    return out + [trigger] if trigger else None


def press_hotkey(spec):
    """在本机按下一个全局热键，模拟"人坐在被控机前按键"。

    走 SendInput 而不是 MCP：kill switch 的意义就是它在 Agent 的调用面之外。
    """
    import ctypes
    from ctypes import wintypes

    vks = hotkey_vks(spec)
    if not vks:
        raise ValueError(f"脚本不会按热键 {spec!r}，请改成 ctrl/alt/shift/win 加一个键")

    class KEYBDINPUT(ctypes.Structure):
        _fields_ = [("wVk", wintypes.WORD), ("wScan", wintypes.WORD),
                    ("dwFlags", wintypes.DWORD), ("time", wintypes.DWORD),
                    ("dwExtraInfo", ctypes.POINTER(ctypes.c_ulong))]

    class MOUSEINPUT(ctypes.Structure):
        _fields_ = [("dx", wintypes.LONG), ("dy", wintypes.LONG),
                    ("mouseData", wintypes.DWORD), ("dwFlags", wintypes.DWORD),
                    ("time", wintypes.DWORD), ("dwExtraInfo", ctypes.POINTER(ctypes.c_ulong))]

    class INPUT(ctypes.Structure):
        class _U(ctypes.Union):
            _fields_ = [("ki", KEYBDINPUT), ("mi", MOUSEINPUT)]

        _anonymous_ = ("u",)
        _fields_ = [("type", wintypes.DWORD), ("u", _U)]

    def key(vk, up):
        return INPUT(type=1, u=INPUT._U(ki=KEYBDINPUT(
            vk, 0, 2 if up else 0, 0, None)))  # 2 = KEYEVENTF_KEYUP

    seq = [key(v, False) for v in vks] + [key(vks[-1], True)] + \
        [key(v, True) for v in reversed(vks[:-1])]
    arr = (INPUT * len(seq))(*seq)
    sent = ctypes.windll.user32.SendInput(len(arr), ctypes.byref(arr), ctypes.sizeof(INPUT))
    if sent != len(arr):
        raise RuntimeError(f"SendInput 只送出 {sent}/{len(arr)} 个事件（ GetLastError="
                           f"{ctypes.GetLastError()} ）")


def wait_paused(mcp, want, timeout=4.0):
    """热键是异步生效的，轮询到期望的暂停状态。

    暂停时连 health 都会被拦（这是设计如此），所以 paused=true 的判据是那条
    paused_by_operator 拒绝，而不是 health 的正常返回；用 call() 会直接抛异常。
    """
    deadline = time.time() + timeout
    st = {}
    while time.time() < deadline:
        _, text = mcp.raw_call("health", {})
        try:
            body = json.loads(text)
        except ValueError:
            body = {}
        if body.get("reason") == "paused_by_operator":
            # health 自己都被拦，说明这次暂停连读都挡（blocks_reads=true）；暂停的
            # 其它细节要等恢复后才读得到，这里只能给出这条拒绝本身能证明的部分。
            st = {"paused": True, "blocks_reads": True}
        else:
            st = body.get("safety") or {}
        if st.get("paused") == want:
            return True, st
        time.sleep(0.2)
    return False, st


def run_p4(mcp, args, n):
    """指示条与 kill switch 的端到端。不带 --killswitch 时全程只读，不按任何键。"""
    fail = 0
    step(n, "health.safety")
    n += 1
    health = json.loads(mcp.call("health", {})[0])
    st = health.get("safety") or {}
    if not st:
        print("    health 里没有 safety 段，服务端版本太老")
        return n, 1
    for key in ("enabled", "running", "visible", "hotkey", "hotkey_bound",
                "corner", "blocks_reads", "tool_calls"):
        if key not in st:
            print(f"    safety 缺字段 {key}: {st}")
            fail = 1
    print(f"    enabled={st['enabled']} running={st['running']} visible={st['visible']} "
          f"hotkey={st.get('hotkey_display') or st.get('hotkey')!r} bound={st['hotkey_bound']} "
          f"corner={st['corner']} blocks_reads={st['blocks_reads']}")
    if not st["enabled"] or not st["running"]:
        print("    被控机没开 --indicator（或起不了窗口），后面的检查没法做")
        return n, 1
    if not st["hotkey_bound"]:
        print("    热键没注册上：多半被别的程序占了，换 --indicator-hotkey 再跑")
        fail = 1

    step(n, "调用一个只读工具，指示条要跟着记录")
    n += 1
    before = st["tool_calls"]
    pos = json.loads(mcp.call("get_cursor_pos", {})[0])
    print(f"    游标在 ({pos['x']},{pos['y']})，显示器 {pos.get('monitor', '?')}")
    after = json.loads(mcp.call("health", {})[0])["safety"]
    if after["tool_calls"] <= before or after["last_action"] != "get_cursor_pos":
        print(f"    计数/最近动作没跟上: {after}")
        fail = 1
    else:
        print(f"    tool_calls={after['tool_calls']} last_action={after['last_action']} "
              f"write_calls={after['write_calls']}")

    step(n, "按指示条位置裁一小块截图，落盘供目视核对")
    n += 1
    geom = json.loads(mcp.call("get_screen_info", {})[0])
    region = bar_region(args, geom, after)
    if region:
        text, image = mcp.call("screenshot", {"region": region, "max_width": 900, "format": "png"})
        if image:
            print("    ", save_image(image, args.p4_out), "→ 核对：近黑底、金字、不挡任务栏")
        else:
            print("    服务端没回图片:", json.loads(text).get("error", ""))
            fail = 1
    else:
        print("    屏幕信息不够算出指示条位置，跳过裁图")

    denied = (health.get("config") or {}).get("deny_tools") or []
    step(n, f"--deny-tools 硬关闭（本机: {', '.join(denied) or '无'}）")
    n += 1
    listed = {t["name"]: t for t in mcp.tools()}
    if not denied:
        print("    没配 --deny-tools，跳过；要测这条请带 --deny-tools delete_file 起服务")
    else:
        for tool in denied:
            if not expect_reason(mcp, tool, {"path": "Z:\\__deny_probe__"},
                                 "tool_denied", f"{tool} 应硬拒"):
                fail = 1
            if tool not in listed:
                print(f"    {tool} 从 tools/list 里消失了，Agent 会以为服务端没这个工具")
                fail = 1
            elif "--deny-tools" not in (listed[tool].get("description") or ""):
                print(f"    {tool} 仍被列出，但描述没点名 --deny-tools：Agent 看不出这是操作员关的，会去改参数或换工具绕")
                fail = 1

    step(n, "暂停状态下的行为")
    if not args.killswitch:
        print("    没带 --killswitch，不按下热键（按了会真改变这台机器的可用性）")
        return n, fail
    if not args.consent:
        print("    --killswitch 要用 SendInput 按全局热键，请先确认此刻没人在用这台电脑，带 --consent")
        return n, fail
    node_host = (health.get("hostname") or "").strip()
    local_host = (os.environ.get("COMPUTERNAME") or socket.gethostname() or "").strip()
    if node_host and local_host and node_host.lower() != local_host.lower():
        # press_hotkey 按的是"跑脚本这台机器"的键盘——它按不到被控机上那个热键，却会把
        # 本机自己的节点按停。实测跨机跑这条时，node-a 的 pause_presses 一直是 0，而
        # win-local 被按到了 paused_by_operator。热键本来就该在 Agent 的调用面之外，
        # 所以这里不尝试远程代按，只把按键这一步交给人。
        print(f"    跳过按键：脚本在 {local_host}，节点在 {node_host}。SendInput 只会按本机热键，"
              f"测不到目标节点，还会把本机节点按停。")
        print(f"    要验这条请到 {node_host} 前按 {st.get('hotkey_display') or st.get('hotkey')}，"
              f"然后看 health.safety.paused 变 True、写操作报 paused_by_operator；再按一次恢复。")
        return n, fail
    if not st["hotkey_bound"]:
        # 热键没被本节点抢到的话，这几个按键会原样落进前台窗口，等于往别人的文档里发键
        print("    热键没注册成功，跳过按键：否则这组键会打进当前前台窗口")
        return n, 1
    n += 1
    key = args.hotkey or st.get("hotkey") or ""
    print(f"    模拟人在被控机上按 {key}")
    press_hotkey(key)
    ok, ps = wait_paused(mcp, True)
    if not ok:
        print(f"    按完之后 safety.paused 仍不是 True: {ps}")
        return n, 1
    extra = ""
    if ps.get("paused_since"):
        extra = f" since={ps.get('paused_since')} resume_in={ps.get('resume_in_seconds')}"
    print(f"    paused={ps['paused']} blocks_reads={ps.get('blocks_reads')}{extra}")
    if not expect_reason(mcp, "click", {"x": 5, "y": 5},
                         "paused_by_operator", "写操作应被暂停拦下"):
        fail = 1
    if ps.get("blocks_reads"):
        if not expect_reason(mcp, "screenshot", {}, "paused_by_operator",
                             "blocks_reads=true 时只读也要拦"):
            fail = 1
    else:
        arguments = {"max_width": 900}
        if region:
            arguments["region"] = region
        text, image = mcp.call("screenshot", arguments)
        if image:
            print("    ", save_image(image, args.p4_out.replace(".png", "-paused.png")),
                  "→ 核对：条子变红、写着恢复热键")
        else:
            print("    暂停中截图失败:", json.loads(text).get("reason") or json.loads(text).get("error"))
            fail = 1
    blocked_before = ps.get("blocked_calls") or 0

    print(f"    再按一次 {key} 恢复")
    press_hotkey(key)
    ok, rs = wait_paused(mcp, False)
    if not ok:
        print("    恢复失败，被控机仍处暂停，请在机器前手动按一次:", rs)
        return n, 1
    if (rs.get("pause_presses") or 0) < 1 or (rs.get("blocked_calls") or 0) < blocked_before:
        print(f"    暂停/拦截计数不对: {rs}")
        fail = 1
    else:
        print(f"    pause_presses={rs['pause_presses']} blocked_calls={rs['blocked_calls']}")
    # 恢复后要证明"这道门真的开了"，又不真想动鼠标：拿一个必然因参数失败的写工具，
    # 只看它报的是不是窗口错误而不是 paused_by_operator。
    res, text = mcp.raw_call("activate_window", {"hwnd": "1"})
    reason = json.loads(text).get("reason") if text else None
    if reason == "paused_by_operator":
        print("    恢复之后仍按暂停拦着，kill switch 没能翻回来")
        fail = 1
    else:
        print(f"    恢复后写操作已放行（走到 handler，报的是 {reason}）")
    return n, fail


def bar_region(args, geom, safety):
    """按 corner 算一小块区域，把指示条框进主屏的截图里。

    指示条用的是主屏工作区（SPI_GETWORKAREA），所以裁图也只看主屏。
    """
    mon = next((m for m in geom.get("monitors") or [] if m.get("is_primary")), None)
    if not mon:
        return None
    x, y = int(mon["x"]), int(mon["y"])
    w, h = int(mon["width"]), int(mon["height"])
    # 条子本身约 110x60，但文字长度跟着客户端名变；下边缘还要兜住任务栏那几十像素，
    # 否则按主屏高度裁图会把条子尾巴切掉。
    bw, bh = 460, 220
    corner = str(safety.get("corner", "br"))
    cx = x + (w - bw if corner.endswith("r") else 0)
    cy = y + (h - bh if corner.startswith("b") else 0)
    return [cx, cy, bw, bh]


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--url", default=os.environ.get("RWM_URL", "http://127.0.0.1:8765"))
    ap.add_argument("--token", default=None,
                    help="令牌字面值（会留在进程列表与 shell 历史里）；和 --token-file 二选一")
    ap.add_argument("--token-file", default="",
                    help="从本机文件读令牌，默认推荐这条；与 --token 同时给会直接报错")
    ap.add_argument("--out", default="smoke-screenshot.png", help="本地保存截图的路径")
    ap.add_argument("--remote-save", default="", help="同时让被控机落盘的文件名（需 --save-dir）")
    ap.add_argument("--insecure", action="store_true", help="跳过 HTTPS 证书校验（自签时用）")
    ap.add_argument("--p1", action="store_true", help="跑 P1 检查（默认只读，不碰窗口内容）")
    ap.add_argument("--p2", action="store_true",
                    help="跑 P2 检查（会真执行命令、在被控机上建删文件），需要服务端 --enable exec,fs")
    ap.add_argument("--p2-dir", default="",
                    help="P2 的测试目录，绝对路径；默认用服务端 save-dir 下的 p2tmp")
    ap.add_argument("--p3", action="store_true",
                    help="跑 P3 控件树检查（默认只读；--inject 才用 UIA 模式改动自建靶窗，不移动鼠标）")
    ap.add_argument("--p4", action="store_true",
                    help="跑 P4 检查（指示条/health.safety/--deny-tools）；--killswitch 才真按热键")
    ap.add_argument("--killswitch", action="store_true",
                    help="配合 --p4：用 SendInput 按一次暂停热键再按回来，需要 --consent")
    ap.add_argument("--hotkey", default="", help="--killswitch 要按的热键，默认取 health.safety.hotkey")
    ap.add_argument("--p4-out", default="smoke-p4.png", help="指示条裁图落地名")
    ap.add_argument("--inject", action="store_true", help="加上会打字、会关窗的用例")
    ap.add_argument("--scratch", action="store_true", help="--inject 用自建靶窗（推荐：标题带字符数，可精确核对，也不碰任何人的文档）")
    ap.add_argument("--scratch-on-node", action="store_true",
                    help="靶窗开在被控机上（跨机跑 --inject / --p3 时必须加，否则脚本这边的窗口节点看不见，用例会被跳过）")
    ap.add_argument("--consent", action="store_true", help="已确认此刻没人在用这台电脑，不再询问")
    ap.add_argument("--launch", default="notepad", help="--inject 时在本机拉起的程序")
    ap.add_argument("--process", default="notepad", help="找窗口的进程名过滤")
    ap.add_argument("--title", default="", help="--inject 按标题子串找窗口")
    ap.add_argument("--mode", default="auto", choices=["auto", "unicode", "clipboard"],
                    help="type_text 模式")
    ap.add_argument("--force", action="store_true", help="真人活跃时不让位，直接注入")
    ap.add_argument("--wait-ms", type=int, default=8000, help="等窗口出现的上限")
    ap.add_argument("--p1-out", default="smoke-p1.png", help="窗口截图落地名")
    ap.add_argument("--text", default="你好，世界 P1", help="type_text 的内容，含中文才测得出 Unicode 注入")
    args = ap.parse_args()

    # 两个来源都给就报错：静默挑一个正是本项目一路在修的毛病。
    if args.token_file and args.token is not None:
        sys.exit("--token 与 --token-file 只能给一个。要知道令牌长什么样就自己 cat 文件，别写在命令行上")
    if args.token_file:
        args.token = open(args.token_file, encoding="utf-8").read().strip()
    elif args.token is None:
        args.token = (os.environ.get("RWM_TOKEN") or "").strip()

    if not args.token:
        print("提示: 没给 token，按无令牌实例测（只有回环地址允许这么跑）")

    mcp = MCP(args.url, args.token, args.insecure)

    step(1, "healthz（只验网络与 token，不走 MCP）")
    hz = {"Authorization": "Bearer " + args.token} if args.token else {}
    req = urllib.request.Request(args.url.rstrip("/") + "/healthz", headers=hz)
    try:
        with urllib.request.urlopen(req, timeout=15, context=mcp.ctx) as resp:
            print("   ", resp.read().decode())
    except urllib.error.HTTPError as e:
        print("   ", e.code, e.read().decode(errors="replace"))
        return 1
    except Exception as e:
        print(f"    连不上 {args.url}: {e}")
        print("    先确认：被控机服务在跑？防火墙放行该端口？IP 对不对？")
        return 1

    step(2, "initialize")
    info = mcp.initialize()
    print(f"    server={info['serverInfo']['name']} {info['serverInfo']['version']} "
          f"protocol={info.get('protocolVersion')} session={mcp.session[:12] if mcp.session else '无'}")

    step(3, "tools/list")
    for t in mcp.tools():
        props = t.get("inputSchema", {}).get("properties", {})
        print(f"    {t['name']:18s} 参数 {len(props)} 个: {', '.join(props) or '无'}")

    step(4, "tools/call health")
    health = json.loads(mcp.call("health", {})[0])
    print(f"    ok={health['ok']} host={health['hostname']} monitors={health['monitor_count']} "
          f"dpi={health['dpi_awareness']} desktop={health['desktop']['input_desktop']}")
    for w in health.get("warnings") or []:
        print("    警告:", w)

    step(5, "tools/call get_screen_info")
    print("   ", mcp.call("get_screen_info", {})[0][:400].replace("\n", " "))

    step(6, "tools/call screenshot")
    arguments = {"max_width": 900, "format": "png"}
    if args.remote_save:
        arguments["save_name"] = args.remote_save
    text, image = mcp.call("screenshot", arguments)
    meta = json.loads(text)
    print(f"    源区域={meta['source_rect']} 原始={meta['captured_size']} 返回={meta['returned_size']} "
          f"{meta['bytes']} bytes 耗时={meta['capture_ms']}ms")
    if "saved_to" in meta:
        print("    被控机落盘:", meta["saved_to"])
    if "save_error" in meta:
        print("    落盘失败:", meta["save_error"])
    if not image:
        print("    服务端没返回图片内容")
        return 1
    print("    本地已存:", save_image(image, args.out))

    step(7, "错误 token 应被拒")
    if not args.token:
        print("    该实例没设 token，跳过（无令牌只在回环地址允许）")
    else:
        bad = urllib.request.Request(
            args.url.rstrip("/") + "/mcp",
            data=b'{"jsonrpc":"2.0","id":1,"method":"tools/list"}',
            headers={"Content-Type": "application/json",
                     "Accept": "application/json, text/event-stream",
                     "Authorization": "Bearer definitely-wrong"},
            method="POST",
        )
        try:
            urllib.request.urlopen(bad, timeout=15, context=mcp.ctx)
            print("    不该成功：鉴权没生效")
            return 1
        except urllib.error.HTTPError as e:
            print(f"    HTTP {e.code} 符合预期")

    rc = 0
    n = 8
    if args.p2 and args.p2_dir and not os.path.isabs(args.p2_dir.replace("/", "\\")):
        print("--p2-dir 必须是服务端上的绝对路径（如 D:\\temp\\p2tmp），否则文件会落在服务端工作目录里")
        return 1
    if args.p1:
        n, r = run_p1(mcp, args, n)
        rc |= r
    if args.p2:
        _, r = run_p2(mcp, args, n)
        rc |= r
    if args.p3:
        _, r = run_p3(mcp, args, n)
        rc |= r
    if args.p4:
        _, r = run_p4(mcp, args, n)
        rc |= r

    print("\n全部通过" if rc == 0 else "\n有检查未通过")
    return rc


if __name__ == "__main__":
    sys.exit(main())
