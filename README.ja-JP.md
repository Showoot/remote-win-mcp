# remote-win-mcp

AI Agent に、LAN 内の別の Windows マシンを自分のマシンと同じように操作させる。

被制御側には単一ファイルの exe を置き、**Streamable HTTP** の MCP エンドポイントを公開する。制御側の Agent はリモート MCP クライアントとして直接つながる。MCP の `stdio` トランスポートは同一マシン内でしか使えず、マシンを跨ぐには HTTP が要る——それがこのプロジェクトの存在理由だ。

```
制御側 A                                         被制御側 B
┌───────────────────────────────┐  HTTP + Bearer ┌──────────────────────┐
│ AI Agent                      │───────────────▶│ remote-win-node      │──▶ 画面 / 入力 / ウィンドウ
│ （リモート MCP クライアント） │    /mcp        │ .exe（単一ファイル） │──▶ コントロールツリー / コマンド / ファイル
└───────────────────────────────┘                └──────────────────────┘
                                                 「AI 操作中」バー + Agent は押せない緊急停止ホットキー
```

[English](README.md) · [简体中文](README.zh-CN.md) · [日本語](README.ja-JP.md) · [한국어](README.ko-KR.md) · [Русский](README.ru-RU.md) · [Español](README.es-ES.md) · [Português](README.pt-BR.md) · [Deutsch](README.de-DE.md) · [Français](README.fr-FR.md)

> このファイルは [README.md](README.md)（英語版）の翻訳です。食い違いがあれば英語版を正とする。`docs/` の各分冊は英語です。
> CHANGELOG は現在中国語のみ。

- **バージョン**：0.1.10 · [Releases にビルド済み exe](https://github.com/Showoot/remote-win-mcp/releases/tag/v0.1.10)（11 MB、DLL 依存なし、コード署名なし）
- **被制御側**：Windows x64、ランタイム依存ゼロ
- **制御側**：リモート MCP に対応したクライアントなら何でも（例は `qoderclicn`）
- **ライセンス**：[MIT](LICENSE)

## できること

34 個の MCP ツール + 2 個のストリーミング HTTP エンドポイント。機能グループごとに ON / OFF する。

| グループ | 既定 | 内容 |
|---|---|---|
| `screen` | ON | スクリーンショット（モニター指定 / 領域 / スケール / PNG-JPEG）、画面とデスクトップセッションの状態 |
| `input` | ON | 移動・クリック・ドラッグ・スクロール、日本語/英語/emoji の入力、修飾キーの組合せ、カーソル位置 |
| `window` | ON | ウィンドウ一覧、前面化、移動とリサイズ、最小化 / 復帰、閉じる、表示待ち |
| `power` | ON | 画面の自動 OFF とスリープを抑止する |
| `uia` | ON | コントロールツリーの読み取り、意味ベースのクリック / 取得 / 設定 / 待ち——フォーカスを奪わず、マウスも動かさない |
| `exec` | **OFF** | 自由なコマンドライン（cmd / powershell / direct）+ バックグラウンド実行。タイムアウトは job object でプロセスツリーごと終了 |
| `fs` | **OFF** | 全盘の読み書き、一覧、削除（既定はゴミ箱）。大きいファイルは `/files/get` と `/files/upload` のストリーミングエンドポイントへ |

運用者側には、Agent が外せない層が別に用意してある：デスクトップのインジケーターバー、グローバルホットキーの緊急停止、ツール単位のハード無効化、監査ログ。

ツールごとの引数と戻り値は [docs/tools.md](docs/tools.md)、全フラグと既定値は [docs/flags.md](docs/flags.md)。

## 技術構成

| 層 | 選択 | 理由 |
|---|---|---|
| 言語 | Go 1.27、cgo なし | DLL 依存ゼロの単一 exe。コピーすればそのまま動く |
| トランスポート | Streamable HTTP | `stdio` は同一マシン限定。跨ぐには HTTP が要る |
| MCP | `github.com/mark3labs/mcp-go` v1.7.0 | 唯一のプロトコル依存 |
| 画面 / 入力 / ウィンドウ / 電源 | `golang.org/x/sys` + 直接 syscall | すべて Win32 を直接呼び、外部ラッパーを入れない |
| コントロールツリー | 自作の UI Automation COM vtable バインディング | go-ole や cgo を挟むと「単一 exe・依存ゼロ」が崩れる |
| 画像 | `golang.org/x/image` | JPEG 品質とスケーリング |
| 検証・ビルドスクリプト | Python 3（標準ライブラリのみ）、PowerShell 5.1 | ランタイムには関与しない |

## 60 秒で動かす

被制御側（B）：

```bat
remote-win-node.exe token > token.txt
set /p REMOTE_WIN_MCP_TOKEN=<token.txt
remote-win-node.exe serve --listen 0.0.0.0:8765 --allow-ips 192.0.2.11
```

トークンは `--token` ではなく環境変数で渡す。コマンドライン引数はプロセス一覧に残り、ローカルの全ユーザーが読める。`--allow-ips` は制御側のアドレスを指定し、任意の送信元に開かないこと。

制御側（A）：

```bash
qoderclicn mcp add-json remote-win-b \
  '{"type":"http","url":"http://192.0.2.22:8765/mcp","headers":{"Authorization":"Bearer <TOKEN>"}}' \
  --scope local
```

セッション内で `/mcp reload` を実行して反映し、`/mcp` で状態を確認する。

**唯一の必須条件**：ノードは**ロックされていないインタラクティブなログインセッション**で、そのログインユーザーとして動く必要がある。サービスアカウントや session 0 ではポートも握手も通るが、スクリーンショットは全面まっくら、`SendInput` は黙って効かない——`health` の `input_desktop` と `same_session` はまさにそれを可視するためにある。

ファイアウォールの許可、ログオン時に起動する常駐ノードとしての設定、クライアント JSON の他の形、複数マシンの命名と運用：[docs/deploy.md](docs/deploy.md)。

## ビルド

```powershell
powershell -ExecutionPolicy Bypass -File scripts\build.ps1 -Version 0.1.10
```

必要なのは Go だけ。スクリプトは gofmt → vet → 全テスト → ビルド → **成果物自身にバージョンを申告させる**確認の順に進み、どこかで失敗すれば 0 以外で終了する。`-Version` に意図的に既定値を与えておらず、vet の既知の誤検出は「ファイル + 件数」で登録してある。理由、手動ビルド、稼働中のノードへ新しい exe を送る手順は [docs/build.md](docs/build.md)。

マシンにすでに入っている exe を確かめる：

```bat
remote-win-node.exe version --json
```

## 既定で締めている

| フラグ | 既定 | 抑えるもの |
|---|---|---|
| `--enable` | `screen,input,window,power,uia` | `exec` と `fs` は既定で OFF。追加ではなく置き換え |
| `--confirm-tools` | `close_window,run_command,delete_file` | この 3 つは毎回 `confirm=true` が必須 |
| `--token` | 必須 | ループバック以外 + 空トークン → 起動を拒否 |
| `--allow-ips` / `--allowed-hosts` | 制限なし / 検証なし | 送信元 IP の許可リストと DNS rebinding 対策。どちらも制御側に絞るのを推奨 |
| `--rps` | 20 | 送信元 IP あたりの毎秒リクエスト上限 |
| `--indicator` + `--indicator-hotkey` | ON / `ctrl+alt+f9` | デスクトップに「AI 操作中」バーを表示し、ホットキーは Agent が押せない緊急停止 |
| `--yield-seconds` | 3 | 人間が操作中のときは注入が譲る。奪わない |
| `--deny-tools` | 空 | ツール単位のハード無効化。`--enable` より強い |

この表に収まらない部分（`--uia-*` の上限、監査、TLS、job ログの保持）は [docs/flags.md](docs/flags.md)。

## 検証

```bash
python scripts/smoke.py --url http://192.0.2.22:8765 --token-file build/token-node.txt   # 7 ステップの疎通
python scripts/smoke.py --p2 --p2-dir D:\temp\p2tmp                                     # コマンドとファイル
python scripts/smoke.py --p1 --inject --consent --scratch --scratch-on-node             # 入力注入（自作のターゲットウィンドウのみ）
python scripts/verify_rejections.py --url http://192.0.2.22:8765 --token-file build/token-node.txt
python scripts/fleet.py status                                                          # 複数機の巡回
python scripts/check_docs.py                                                            # 9 種のトップページの構造と事実の一致
```

トークンは必ず `--token-file` で渡す。`--token` にリテラルを渡すとプロセス一覧と shell 履歴に残る。各段階が何を主張しているのか、マシンを跨ぐ実行で `--scratch-on-node` が追加で必要な理由は [docs/verify.md](docs/verify.md)。

## 既知の制限

最も大事な 3 つ：

- `exec` + `fs` を開いた瞬間、このマシンはトークンを持つ側にとって**リモート shell + 全盘の読み書き**になる。サンドボックスはない。境界はトークン、`--allow-ips`、監査、`--confirm-tools` だけ——`run_command` は自由なコマンドラインなので、破壊的なものもそのまま実行する。
- ロック画面と UAC のセキュアデスクトップでは、画面も入力も届かない。ユーザーモードでの回避策はなく、誰かが解錠するしかない。
- UIA の意味操作は前面ウィンドウを通らないため、「入力は現在の前面にしか届かない」というフォーカス防護を**回避する**。`id` はどのスナップショット由来かで決まる。2 回の読み取りの id を混ぜるな。

映らない画面（DRM）、`window_not_found` の 3 つの由来、ネットワーク上のボリュームでゴミ箱削除が失敗する理由、インジケーターバーが覆い隠される可能性……全 30 件超は [docs/limits.md](docs/limits.md)。

## リポジトリ構成

```
main.go                 ノードのエントリポイント、サブコマンドと flag
internal/node           HTTP と MCP の配信、認証、機能ゲート、監査、引数のガード
internal/winshot        スクリーンショット（2 系統の GDI 経路）
internal/wininput       SendInput によるキーボード / マウス、クリップボード、カーソル
internal/winwin         ウィンドウ列挙と操作
internal/winproc        コマンド実行 + job object によるプロセスツリー終了
internal/winfs          ファイルツールとパス正規化
internal/winui          UIA の COM vtable バインディング、ツリーと操作層
internal/winsafe        デスクトップインジケーター、グローバルホットキー、停止状態
internal/imgout         画像エンコードとスケーリング
scripts/                build / install-node / uninstall-node / smoke / fleet / verify_* / push-node
docs/                   参照ドキュメント（build, deploy, tools, flags, verify, limits）— 英語
docs/zh-CN/             上記 6 冊の中国語版
```

## ドキュメント

6 つの分冊：

- [docs/build.md](docs/build.md) — 開発環境、ビルド、バージョン自己申告、稼働中ノードへの送信
- [docs/deploy.md](docs/deploy.md) — ノードの起動、常駐化、制御側の設定、複数機の運用
- [docs/tools.md](docs/tools.md) — ツール一覧、UIA を使うべきとき、引数名の訂正、譲りとフォーカス防護、インジケーターと kill switch
- [docs/flags.md](docs/flags.md) — フラグ一覧
- [docs/verify.md](docs/verify.md) — エンドツーエンドのマトリクスと各主張の内容
- [docs/limits.md](docs/limits.md) — 既知の制限
- 同じ 6 冊の中国語版：[docs/zh-CN/](docs/zh-CN/build.md)
- [CHANGELOG.md](CHANGELOG.md) — 0.1.0〜0.1.10 の変更とその理由（中国語）

マイルストーン P0〜P6（リンク、入力、コマンドとファイル、UIA、安全面、複数機、納品形態）はすべて完了。手をつけていない 3 件：コード署名、更新チャネル、ユーザー単位の権限分離。

## ライセンス

MIT — [LICENSE](LICENSE) を参照。直接依存の 3 つ（`mark3labs/mcp-go`、`golang.org/x/image`、`golang.org/x/sys`）は MIT / BSD で、MIT 配布と両立する。リポジトリはソースのみを配布し、ビルド済み exe は [Releases](https://github.com/Showoot/remote-win-mcp/releases) に添付する。
