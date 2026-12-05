#!/usr/bin/env python3
"""把本机的一个文件推到已经在跑的被控机上（走 /files/upload，不碰进程）。

    python scripts/push-node.py --url http://192.0.2.21:8765 \
        --token-file build/token-node-a.txt \
        --local build/remote-win-node-0.1.8.exe \
        --remote C:/Users/you/Desktop/remote-win-node-0.1.9.exe

令牌只从文件读、只进 Authorization 头：不上命令行（会进 shell 历史和进程列表），
不回显。上传完拿服务端回执的 sha256 和本机算的比——不一致就是链路或落盘出了问题，
别把那个文件当交付物。

重名默认拒绝（409 file_exists），要覆盖带 --overwrite。推 exe 时应该用带版本号的新
文件名，让旧的一代留在机器上作回滚，所以这个开关一般用不上。
"""

import argparse
import hashlib
import json
import os
import sys
import urllib.error
import urllib.parse
import urllib.request


def main() -> int:
    ap = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    ap.add_argument("--url", required=True, help="节点基址，如 http://192.0.2.21:8765")
    ap.add_argument("--token-file", required=True, help="令牌所在文件（只读，不打印）")
    ap.add_argument("--local", required=True, help="本机文件路径")
    ap.add_argument("--remote", required=True, help="被控机上的绝对路径")
    ap.add_argument("--overwrite", action="store_true", help="允许覆盖同名文件")
    ap.add_argument("--timeout", type=int, default=600, help="单次请求超时秒数")
    args = ap.parse_args()

    with open(args.token_file, encoding="utf-8") as f:
        token = f.read().strip()
    if not token:
        print(f"{args.token_file} 是空的", file=sys.stderr)
        return 1

    with open(args.local, "rb") as f:
        data = f.read()
    local_sha = hashlib.sha256(data).hexdigest()

    api = args.url.rstrip("/") + "/files/upload?path=" + urllib.parse.quote(args.remote, safe="")
    if args.overwrite:
        api += "&overwrite=1"

    req = urllib.request.Request(
        api,
        data=data,
        method="PUT",
        headers={"Authorization": "Bearer " + token, "Content-Length": str(len(data))},
    )
    try:
        with urllib.request.urlopen(req, timeout=args.timeout) as resp:
            body = json.loads(resp.read())
    except urllib.error.HTTPError as e:
        # 拒绝响应在 0.1.6 之后保证读得到正文，这里就照直印出来
        print("HTTP %d: %s" % (e.code, e.read().decode("utf-8", "replace").strip()), file=sys.stderr)
        return 1

    print("远端  %s" % body.get("path"))
    print("      bytes=%s sha256=%s" % (body.get("bytes"), body.get("sha256")))
    print("本机  %s" % args.local)
    print("      bytes=%d sha256=%s" % (len(data), local_sha))
    if body.get("sha256") != local_sha or body.get("bytes") != len(data):
        print("不一致——这个文件不能当交付物", file=sys.stderr)
        return 1
    print("一致")
    return 0


if __name__ == "__main__":
    sys.exit(main())
