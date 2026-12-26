# 变更日志

## 0.1.10 — 2026-12-26

一处对外可见的变化，改的是三个 header：节点自己写的 JSON 响应现在显式声明 `charset=utf-8`。除此之外编进产物的 Go 代码与 0.1.9 相同，没有新增行为，现网那两台不必急着为这一版重启。

### 三处 JSON 响应头补上 charset

`Auth.Middleware` 的 401/403 拒绝正文、`/files/*` 用的 `writeJSON`、`/healthz` 原来只写 `Content-Type: application/json`。这三处的正文里有中文：拒绝理由是 `Host 192.0.2.22:8765 is not in --allowed-hosts（被 DNS 重绑定，或你换了地址访问这台节点）`，`/healthz` 的 `reason` 也来自同一批文案。RFC 8259 规定 JSON 就是 UTF-8，但"就是"要写进 header 才能被按 Content-Type 选解码器的客户端利用——不写等于让对端猜，而猜错的时候丢掉的恰好是整条响应里唯一能照着动手的那句话。`http.Error` 写的那几条单行文本本来就带 `text/plain; charset=utf-8`，没动。

**这条不是修一个复现到的解码 bug，说清楚**：在两台中文 Windows（ANSI 码页 CP936）上实测，PowerShell 5.1 拿不到 charset 时把错误正文按 UTF-8 解了，没出现乱码；真复现到的是另一处——stdout 被重定向时 PowerShell 用 OEM 码页往外写字节，管道另一端的 UTF-8 读者（含 Agent 读工具输出）看到的是 GBK 字节。那属于客户端的输出面选择，节点管不着；节点能做且该做的是把自己这半边说明白，所以这一版只做 header 声明，没有改任何文案的编码。

验证：`internal/node/security_test.go` 新增"拒绝响应的 `Content-Type` 必须含 `charset=utf-8`"这条断言，注入测试把 header 改回不带 charset → 该条红（跑完还原，`gofmt -l` 无输出）。产物侧从编好的 0.1.10 exe 本机起一个只监听回环的节点，用 `curl -D` 核对 `/healthz` 的 200、伪造 Host 的 403、错令牌的 401 三条响应都是 `application/json; charset=utf-8`，`version` 自报 `0.1.10` 与构建戳。

### Release 多一个控制机附件

这一版起，Release 除了 exe 还挂 `remote-win-qoder-connector.zip`：控制机侧的连接器条目写入器（双击写占位值，令牌不进聊天窗口）、只读探针 `check-node.ps1`，和一份讲"连上之后怎么用"的技能 `use-remote-win-mcp`。用法与各自的边界写在 `docs/deploy.md`（中文在 `docs/zh-CN/deploy.md`）。

这个包只在 Release 里，源码不在仓库——它是交付件而不是构建输入，仓库照旧只发源码。探针这次也修了自己的一个假绿：它原先只打 `/healthz` 就报 GOOD 并退 0，而 `/healthz` 是设计上不校 Host 头的，于是对一台"启动脚本抄自别处、`--allowed-hosts` 还写着别人地址"的机器回了通行证，而连接器的每个调用都会红。现在它会再对 `/mcp` 做一次 `initialize` 握手（拿到 session 就 `DELETE` 关掉，不调用任何工具），被拒时退 7 并直接打印该补的旗。自测从 53 项加到 56 项（新增"探针确实 POST 了 `/mcp`"、"头注释里列的退码集合与实际 `exit` 的一致"、"文档分得开 `/healthz` 通与连接器能用"），每条新规则都配一次注入缺陷证明它会红。

### 发布动作

附注标签 `v0.1.10` 推到 GitHub，Release 挂两个附件：`remote-win-node-0.1.10.exe`（11265024 字节，`119ca483fed80d68f1d6638656259ddf53c8b5c20a94712458d71d7541a26737`）与 `remote-win-qoder-connector.zip`（37103 字节，`54bf1bb07017d39688aea5726ce328679241efe507aa753917064afda7454fa4`）。

校验不靠本地单边算哈希：GitHub 回读两个附件的 `digest` 与本机的 `sha256` 逐字相同；再从公开下载地址把两个文件拉回来重算——都一样，exe 跑 `version` 自报 `0.1.10 / 2026-12-26T16:49:14+08:00/go1.27.4`，与构建机那份一致；zip 逐个成员 `testzip` 无损坏，14 个条目与打包目录逐字节对应（`check-node.ps1` 两份都是 8666 字节，包根与 `skill/.../scripts/` 那份相同正是自测守着的不变量）。凭据只在动手时从 git 的凭据助手取进环境变量、用完即弃，没进命令行、日志或仓库。

## 0.1.9 — 2026-12-05

三条都只动验证面：`scripts/` 两个脚本 + 一个测试文件，**编进产物的 Go 代码与 0.1.8 逐字相同**——0.1.9 的产物只是换了版本号的同一份代码，现网那两台不必为这一版重启。

### `verify_args.py` 的靶子目录不再写死成本机路径

0.1.8 跨机复验时踩过的那条（README 与本轮 CHANGELOG 都记了"跨机必须带 `--dir`"）本质是脚本的缺陷而不是用法缺陷：**验收脚本里所有路径默认值都指向控制机**，而节点看不见控制机的盘。不带 `--dir` 打远程节点时，那个目录在对面不存在 → `list_dir` 返回空 → `matched` 两边都是 `None`，"别名与干净调用结果一致"这一项**空跑通过**。文档只是让人绕开它，绿色仍然是假的。

现在靶子目录从节点自己推：`health.config.audit_log` 所在目录优先（那个审计文件正在被写，目录必然存在且非空），退回 `save_dir`，两者都没配就退 1 并点名要用 `--dir` 指**节点上**的目录。过滤条件同时从 `*.exe` 换成 `*`——`*.exe` 是照着"控制机的 build 目录里有一堆 exe"挑的，换到任何别的目录都可能一个都不匹配，等价性断言又会空跑。新增 `[1]` 的一条硬检查"靶子目录列得出文件"：目录错了或空了当场红（实测 `--dir C:/definitely-not-here` 立刻 FAIL 并说明空跑的后果）。

验证：两台现网 0.1.8 节点都不带 `--dir` 跑通全部 24 项——本机解析为仓库自己的 `build` 目录，node-a 解析为它的桌面。`[5]` 在 node-a 上拿到的靶窗是"任务管理器"，只读遍历控件树，没点没输。

### `build.ps1` 的 vet 误报豁免改成逐文件登记处数

vet 那一步原来是一行消息文字过滤器（`-notmatch "possible misuse of unsafe.Pointer"`），注释写着"已知 8 处"——实际 9 处，而且**过滤器给这一类开了无限额度**：以后任何一处新的、没人核对过的 `uintptr→Pointer` 转换都会带着同一句话被顺手放过去，构建照样绿。改成登记名单 + 处数（`session_windows.go` 1、`winshot_windows.go` 1、`clipboard_windows.go` 2、`com_windows.go` 5）：名单外的文件报这类告警 → 退非 0 并说明"先逐条确认内存归谁管，再登记，别放宽过滤器"；名单内处数变化（多一处，或少一处说明那段代码被删了）→ 同样退非 0。

验证：原名单跑通（退 0）；把 `com_windows.go` 登记成 6 处 → `是 5 处，登记的是 6 处`、退 1；把该文件的名单键换成不存在的文件名 → `这个文件不在已知误报名单里`、退 1。两次负向测试都用的临时副本，跑完删掉，没有留下临时产物。

### 进程树那条用例不再在机器慢的时候静默跳过

`TestRunTimeoutDestroysTree` 原来给外壳 4s 超时、孙进程 `Start-Sleep 60`，然后**在 `Run` 返回之后**只等 200ms 取孙进程 pid；取不到就 `t.Skip("没抓到孙进程 pid（powershell 启动太慢）")`。也就是说 powershell 冷启动慢过 4s 时，孙进程压根没被创建，这条用例退化成"只验了外壳被杀"，而 `go test` 的 skip 行没人看——job object 存在的唯一理由（别留孙进程占着文件和端口）在那台机器上就是没验过。

改法：超时窗口拉到 10s、两处 sleep 都拉到 120s，pid 的读取窗口因此稳稳落在超时之内；取不到 pid 从 Skip 改成 `t.Fatalf`，话里写死"别把这条改成 Skip"。慢机器上这条用例该红，因为红的是"这台机器验不了这个保证"，而不是"验过了"。

验证：`-count=3` 连跑三次全过（每次 10.0s，无 skip 行）；全量 `go test -count=1 ./...` 绿（`winproc` 10.985s 是这条新用例的代价）；`go vet ./...` 除了登记的 9 处误报没有别的输出。

### `smoke.py` 也接受 `--token-file`

`verify_args.py` / `verify_rejections.py` / `push-node.py` 一直是从文件读令牌，唯独 `smoke.py` 只有 `--token <字面值>`——照 README 抄一遍就把令牌写进了命令行（进进程列表与 shell 历史）。现在两个都给直接报错退出，不静默挑一个；`RWM_TOKEN` 环境变量仍然认。实测：`--token-file` 打本机与 node-a 全绿；`--token x --token-file …` 打印"只能给一个"。

### 0.1.9 出产物并跑完全矩阵

`build/remote-win-node-0.1.9.exe`（11264512 字节，sha256 前缀 `5f89c0f34cd2`，构建戳 `2026-12-05T16:08:34+08:00/go1.27.4`，`build.ps1` 里 gofmt/vet/测试/产物自述四步全过）。本机 `win-local` 升到它并跑完：`--p1`、`--p2`、`--p3 --inject --consent --scratch-on-node`、`--p4 --killswitch --consent`（真按 `ctrl+alt+f9`：`pause_presses=1`、`blocked_calls=3`、恢复后写操作走到 handler）、`verify_rejections.py`、`verify_args.py` 全绿。跨机侧 0.1.9 的 exe 与逐字只改版本号的 `serve-019.cmd`（1475 字节，纯 ASCII，无 `0.1.8`/`serve-018` 残留）已推到 node-a 桌面，在被控机 `run_command` 跑 `version` 自报 `0.1.9 / 16:08:34`，sha 与本机逐字节同源；**现网进程仍是 0.1.8**（代码同源，不用急着重启），本轮用改过的脚本对 node-a 复跑了 `--p1`/`--p2`/`--p4` 只读/`verify_rejections.py`/`verify_args.py`，全绿。

### 开源发布前的脱敏

第一次把仓库变成 git 仓库，所以先把"哪些文件根本不该进版本库"和"文档里写着什么"一起清了一遍：

- `.gitignore` 直接挡掉整个 `build/`——里面有 `token-*.txt`（两台令牌字面值）、`audit.jsonl`（真实命令行历史）、几十张真机桌面截图、四个 10MB exe，以及 `uia-ref/UIAutomationClient.h`（从 Windows SDK 拷来的头文件，不适合再分发）。`.qoder/` 同样整目录挡掉：`settings.local.json` 里的 MCP 条目**同时存着两台的 token 字面值**，这是这次扫描里唯一一处真秘密，`git add -A` 会直接把它推上去。
- 文档与代码示例里的个人标识换成占位名：局域网地址一律改用 RFC 5737 的文档保留段（`192.0.2.0/24`），被控机主机名/节点名/控制机名换成 `node-a` / `gpu-node` / `control-pc`，本机用户目录换成 `C:\Users\you`。共 13 个文件 66 处；`gofmt -w` 修回被替换打乱的表格对齐，全量测试重跑绿。
- **真实值没有丢**：`build/serve-019.cmd`、`build/nodes.json`、`build/token-*.txt` 还在本机磁盘上（只是不进版本库），项目记忆里也记着现网那台的地址与口径。
- 第一遍扫完复扫仍漏了三处，全都藏在"没被当成对外文档"的地方：本节的原文把替换映射逐条列了出来（等于把要藏的东西又写回去一遍）、`internal/winfs` 的路径用例与 `internal/node` 的节点名用例直接抄了真实目录与设备名、README 与 `push-node.py` 的示例用了被控机上真实的用户目录。一并换成占位名，`git grep` 复扫这些标识为零；改到的两个测试文件 `gofmt` 干净、`go test ./internal/winfs/ ./internal/node/` 绿。
- `.gitattributes` 把换行钉死：对象库一律存 LF，`*.ps1` / `*.cmd` 检出成 CRLF（PS 5.1 与 cmd.exe 在这上面最容易出意外），`*.go` / `*.py` / `*.md` / `*.json` 一律 LF。不写这个文件的话，同一份仓库在两台机器上会给出不同的 diff，`build.ps1` 里"逐字节同源"的比对也会跟着失真。`LICENSE` 用 MIT（三个直接依赖 `mark3labs/mcp-go`、`golang.org/x/image`、`golang.org/x/sys` 都是 MIT / BSD，兼容）。
- 发布动作：首提交 + 附注标签 `v0.1.9` 推到 GitHub（public），Release 附件就是本机那份 `remote-win-node-0.1.9.exe`。校验不靠本地单边算哈希——GitHub 回读附件的 `digest` 与本机的 `sha256` 逐字相同（`5f89c0f34cd2dbe29ba7cc06b415b9a00962e4354047b4292c4b8c0c728d2972`），再从公开下载地址拉回来跑 `version`，自报 `0.1.9 / 2026-12-05T16:08:34+08:00/go1.27.4`。凭据只在动手时从 git 的凭据助手取进环境变量、用完即弃，没进命令行、日志或仓库。

### README 重排：一页速览 + `docs/` 分册（纯文档，不动产物）

发布出去之后第一次有人从 README 进门，而它当时是 455 行、65KB 的连续长段：进度那一行把 0.1.1~0.1.9 每版修了什么塞进同一个句子，"构建"一节里 `-Version` 必填的理由、vet 登记名单、`-ldflags` 不能带空格、`-trimpath` 的位置混在一段里。新读者要找的"这是什么、要装什么、怎么跑起来"被埋在第三屏。

现在 README 只留速览：描述、能力表（按 7 个能力组）、技术栈表、60 秒跑通、默认开关表、构建一行命令、边界三条、目录结构、文档索引。细节按主题搬进 `docs/build.md`、`docs/deploy.md`、`docs/tools.md`、`docs/flags.md`、`docs/verify.md`、`docs/limits.md`。**搬家不是删**：按原行号切块后逐行核对，原第 11~441 行的每一句都出现在 `docs/` 里（校验脚本输出"搬漏的行数: 0"）。顺带把工具数按注册名点清是 **34 个**（`grep` 出 `internal/node/tools_*.go` 里全部注册名去重），不再写"30 多个"这种估数；`CHANGELOG.md` 里"README 的 `--allowed-hosts` 行写明"这条活指针改指 `docs/flags.md`。

### README 默认换成英文，另附 8 个语言的译本（纯文档，不动产物）

对外仓库的进门页只有中文，等于把非中文读者挡在第一步。现在 `README.md` 是**英文规范版**，中文、日文、韩文、俄文、西班牙文、葡萄牙文（巴西）、德文、法文各一份同名带语言后缀的文件（`README.zh-CN.md` 等），首屏语言栏互跳，每个译本都写明"以英文版为准"；`docs/` 与 `CHANGELOG.md` 目前仍是中文，这一点在 9 份首页里都注明了，没有假装已翻好。

翻译不是逐句机器换词。两处按语言重做：架构图不是复制粘贴——框宽要按东亚字宽重算（CJK 一格算两列，照抄会把竖线错开），所以图是**由一份参数表生成**再逐份插入的，框左边缘与右框左边缘在每份语言里各自落在同一列；中文那句"没做也短不了路的三件事"翻成英文得说明白是什么（out of scope 的三项），不是找一句对等的俏皮话。

**第一版把自己写错了**：9 份首页当时都写着"`docs/` 只有英文"，而 `docs/` 的 6 个分册通篇是中文（上一轮从中文 README 整段搬过去的）。这是"理由断言了自己不知道的事"的文档版——一句关于语言的说明，写的人没去数对面文件的字节。现在 9 份都改成"目前是中文"，并且 `scripts/check_docs.py` 会**自己数** `docs/*.md` 的 CJK 占比来决定该说哪一种，说反了就红。

译本最怕各自漂移，所以核对做成了仓库里的脚本 `scripts/check_docs.py`（Python 3 标准库，退非 0），而不是一次性的临时 grep：

- 结构：代码围栏成对；表格每行竖线数一致（忽略 `\|` 转义）；README 内部链接指向的文件真存在；每份都含同一行语言栏与回指 `README.md` 的链接；架构图两个框的边框列在每份语言里对齐。
- **别种语言里不该出现中日韩字符**：语言栏与技术标识行豁免，其余出现即报。这条当场揪出四处串台——韩文版的 `全盘` 和 `영어 のみ`、德文版的 `als 常驻 Node`、法文版的 `au lieu de 抢`。
- 事实核对：版本号、`192.0.2.x` 示例地址、端口、`--enable` 与 `--confirm-tools` 的默认名单、`REMOTE_WIN_MCP_TOKEN`、`token-file`、`version --json`、依赖版本 `v1.7.0` 这些关键串必须在 9 份里逐字出现，缺一个就报——译本可以改语气，不能改数字和开关名。

自检的自检：把德文版的 `ctrl+alt+f9` 删掉、把法文版一句改成含中日韩字符、把西班牙文版的"`docs/` 目前是中文"改回"只有英文"，三次都退 1 并点名是哪一行；恢复后重跑退 0。脱敏复扫同样覆盖 9 份文件（真实主机名 / 网段 / 用户目录 / 设备名），结果为零。

### 对外语言面补齐：仓库简介、Release 正文与 `docs/` 六册都改英文（纯文档，不动产物）

首页换了英文，门外的三样东西还是中文：GitHub 的 About 简介、`v0.1.9` Release 正文、以及首页链过去的 `docs/` 六册。非中文读者点进链接就撞上一堵看不懂的字——而项目能不能被更多人用起来，恰恰取决于这些链接后面的细节。

- **About 与 topics**：简介改成英文一句话（是什么 + 单 exe + Streamable HTTP + 34 个工具）；topics 补 `golang` / `mcp-server` / `remote-desktop` / `screen-capture` / `windows-automation`。踩到的坑：`PATCH /repos/{repo}` 里塞 `topics` 会回 200 但**静默不改**，得走 `PUT /repos/{repo}/topics` 且带 mercy-preview 的 `Accept`。
- **Release 正文**整份重写为英文，事实与数字不变（sha256、字节数、构建戳、"Go 代码与 0.1.8 逐字相同、不必重启"）。顺手修掉一个旧缺陷：正文里 `scripts\build.ps1` 曾被写成 `scripts` + 退格符 + `uild.ps1`——`\b` 在写 JSON 的那一层被当成转义吃掉了，这次用 `chr(92)` 显式拼回去并逐字节核对。
- **`docs/` 六册**：英文规范版占回原路径 `docs/build.md` 等，中文整份移到 `docs/zh-CN/`（一字未删，只在标题下加一行指向英文版）。首页 9 份的语种说明随之从"`docs/` 是中文"改成"`docs/` 是英文，另有中文分册"——`docs_language()` 自己数 `docs/*.md` 的 CJK 占比来决定该说哪一种，说反即红。

翻译过程中被脚本逼出来的三件事实，都记进了文档而不是只改字：

1. **分册里有些中文不是文句，是节点自己打印的输出**。`bad_path` 报错点名的 `制表符 (U+0009)`、UIA 的 `支持的动作: value`、未知参数告警、指示条上的 `● AI 控制中` / `已被暂停 · 智能体已无法操作这台机器`、`--deny-tools` 加在工具描述开头的整句，以及 `p3target.ps1` 靶窗上的 `计数: N` / `初始文本` / `UIA 写入 ✓ 中文100%`——第一版把它们顺着译成了英文，等于告诉读者去 grep 一句程序永远不会打印的话。现在英文分册**逐字引用**这些串，后面跟一句英文释义。`check_docs.py` 用两条规则兜住：从 Go / PowerShell / Python 的字符串字面量里生成"程序真会吐的句式"，中文分册里命中它的引号串必须在英文分册里原样出现；另有一张 `RUNTIME_OUTPUT` 名单盯住格式串截断、抓不到的那几句。
2. **英文分册的正文里不该有中日韩字符，引号里可以有**。`strip_code()` 先抹掉代码围栏与行内引号再查 CJK，这样"引用运行时字面量"和"漏译"分得开。
3. **节点的自由文本输出仍是中文**这件事本身是对外边界，之前只在中文文档里"天然可见"，英文读者无从得知。现在写进 `docs/limits.md`（工具名、参数名、`reason=` 都是稳定英文，但 `hint` 的话术、告警、指示条文字是中文；把这一层翻成英文还没做）。

顺带修掉两处文档自身的错：`docs/tools.md` 写"P1 加了 11 个"，而它下面那张表数出来是 14 个（input 7 + window 6 + power 1），且 3 + 14 + 10 + 7 才对得上首页的 34 个；`docs/build.md` 的示例命令还带着 `-Version 0.1.8` 与 `node.Version=0.1.7` 的旧戳。中英两版一起改。

新加的六条核对逐条做过负向自检（注入→跑核对→还原，一个不进仓库的一次性脚本）：抽掉一份中文分册 → 报缺配对；英文正文塞一个中文词 → 报正文含 CJK；把 `制表符 (U+0009)` 改成英文 → 报丢了运行时字面量；把 `UIA 写入 ✓ 中文100%` 从英文分册里清干净 → 同样报丢了字面量；德文版说 `docs/` 是 Chinesisch → 报说反了；英文版删掉那句语种说明 → 报"没有一行说清 `docs/` 是哪种语言"。六条都退 1，还原后 `OK: 9 front pages + docs, structure and facts in step`。

这个注入工具第一版跑出来是**五红一绿**：第四条原本只把 `UIA 写入 ✓ 中文100%` 从 `docs/verify.md` 里改掉，可这轮补文档时同一句在别处又出现了一次，核对因为错误的理由返回 0。所以现在每个用例都自带一段"期望在 FAIL 里看到的原文"，规则没触发就打印 `RULE DID NOT FIRE` 而不算通过，第四条改成清掉全部出现。核对脚本的负向自检也要能被负向自检——否则新增的那一条恰恰是永远绿的那一条。

## 0.1.8 — 2026-12-05

0.1.7 跨机复验之后剩下的三条，都是"回包说的话对不上它真正证明的事"。

### "句柄已经没了"全项目只有一个词

0.1.7 给 `activate_window` 定了 `window_not_found`，但 UIA 侧从 P3 起就一直把同一件事叫 `window_gone`（`uiRoot` 里那次 `IsWindow` 判定）。按用户 2026-12-05 的点头统一成 `window_not_found`：`activate_window` / `close_window` / `wait_for_window` / UIA 根四条路径同一个词，提示一律指回 `list_windows`。

留着两个词的代价不是难看，是分支写错：`gone` 读起来像"窗口关掉了，也许等等会回来"，`not_found` 读起来像"我参数写错了"——而这两种情况的正确动作都不一样（前者重新取句柄，后者检查调用方自己拼的参数）。

**同一个词覆盖的三种来路**（`error` 文本区分，动作相同）：句柄不是窗口（`IsWindow` 假）、句柄不在当前可见窗口列表里（`close_window` 的 `ByHWND`）、`wait_for_window` 到点没等到（`error` 写明"等待 … 超时（10s），当前前台是 …"）。

### 非法路径字符归成 `bad_path`，不再伪装成"文件被占用"

现象：文件名里带制表符/换行这类字符时，`winfs.Normalize` 放过，一直到 `os.Rename` 才失败，`/files/upload` 回 423 `reason=rename_failed` + "去关占用者"。Agent 照着这句话真去找占用进程，而该改的是它自己拼的那个名字。

修法：`Normalize` 里加 `IllegalChar`，拦下 `<0x20` 与控制字符以及 `" * < > | ?`，报错点名是哪一位、哪个字符（`制表符 (U+0009)`、`U+001B`），`/files/upload` 与 `write_file`/`list_dir`/`stat_path` 一律 400 `bad_path`。**冒号故意不拦**：`C:` 是每个绝对路径的开头，NTFS 备用数据流（`file.txt:stream`）也合法，一律禁止会把能用的路径否掉——这条有专门的回归用例（中文名、空格、`100%`、`:stream`、UNC 共享目录）。

### `build.ps1` 的 `-Version` 不再带默认值

脚本原来写 `-Version = "0.1.0"`，而最后一步自检比的是"脚本以为的版本"与"产物自报的版本"——**两者同源于那个默认值，永远一致**。0.1.7 的代码库漏传 `-Version` 就安静产出声称 0.1.0 的 exe 还打印"校验通过"，等到部署时两台都报 `0.1.0` 才发现。现在空值退出非 0 并报出 `CHANGELOG.md` 顶部一节供直接抄，格式不合（`0.7` / `v0.1.8` / 含空格）也拒——含空格的值会在 `-ldflags` 里被拆成两个 token，构建成功但版本戳只剩一半。**不猜也不自动纠正成顶部版本**，发哪一版由人写死。

### 验证

`go vet` 与全量 `go test` 绿。新增/改动用例：`TestDeadHandleSaysTheSameThingOnBothSides`（四个工具拿同一个死句柄，reason 必须同为 `window_not_found`，且 `window_gone` 不许复活）、`TestNormalizeNamesTheIllegalChar`、`TestNormalizeKeepsLegalOddPaths`、`TestIllegalPathCharsRefuseBeforeTheDisk`（工具层 + `/files/upload` 两条路，含"被拒的路径不许在盘上留东西"）。`smoke.py --p2` 加了非法字符那一步（23 步），`--p3` 的销毁句柄断言跟着换成新词。

产物 `build/remote-win-node-0.1.8.exe`（11264512 字节，sha256 前缀 `11f6359afd64`，构建戳 `2026-12-05T15:41:56+08:00/go1.27.4`）。本机 `win-local` 已升到它，全矩阵绿：`--p1`（死句柄 `window_not_found`）、`--p2` 23 步（非法字符两步 OK、合法怪名字不误伤）、`--p1 --inject --scratch --scratch-on-node`（只碰自建靶窗）、`--p3 --inject --scratch-on-node`（`element_stale` + `window_not_found`）、`--p4 --killswitch`（真按 `ctrl+alt+f9`：`pause_presses=1`、`blocked_calls=3`，恢复后写操作走到 handler 报的是 `window_not_found` 而不是被暂停拦下）、`verify_rejections.py`、`verify_args.py`。指示条裁图目视核对（近黑底金字、右下角、不挡任务栏）。

新增 `scripts/push-node.py`：把产物推到在跑的被控机（`/files/upload` + 回执 sha256 与本机比对，令牌只从文件读、只进请求头）。以前每一次推送都是临时写一遍这段代码。

node-a 侧推送：`Desktop\remote-win-node-0.1.8.exe` 与 `Desktop\serve-018.cmd`（1475 字节，由 serve-017.cmd 只替换版本号生成，读回确认无 `0.1.7`/`serve-017` 残留、纯 ASCII），在被控机上 `run_command` 跑 `version` 自报 `0.1.8 / 2026-12-05T15:41:56+08:00/go1.27.4`，与本机产物逐字节同源。人到机器前重启后，两台 `/healthz` 自报同一版本与同一构建戳。

跨机复验（全部打 node-a 现网进程）：`--p1` 绿，死句柄回 `window_not_found`；`--p2` 23 步绿，制表符与 `?` 都归成 `bad_path` 且盘上没留东西，"中文 + 空格 + 百分号"读回一致；`--p3 --inject --scratch-on-node --consent` 绿，销毁句柄这一次也回 `window_not_found`（归并在真机链路上生效，不只是单测里）；`--p4` 只读绿；`verify_rejections.py` 绿；`verify_args.py` 绿。指示条截图目视核对（近黑底金字、右下角、不挡任务栏）。

复验中定下两条脚本口径，都写进了 README：`expect_refusal` 现在接受一组词而不是一个词——焦点护栏跨机时可能回 `focus_mismatch`（前台被别的窗口占着）或 `no_foreground`（刚 Ctrl+C 掉控制台，压根没有前台），两者是同一道护栏在注入前拦下的，写死一个词会把"拦住了"报成"没拦住"；`verify_args.py --dir` 的默认值是**跑脚本这台机器**上的仓库目录，跨机必须换成节点侧路径，否则它找不到文件、警告类断言一路空跑（这一条**0.1.9 已经从根上修掉**——默认值改成从节点自己推，见顶部；本轮只是先记成口径）。

## 0.1.7 — 2026-12-05

0.1.6 全矩阵跑完后剩下的两条观察，都是"Agent 会照着回包做下一步"那一类，口径由用户逐条选定。

### `activate_window` 不再把"句柄没了"说成"抢不到焦点"

现象：`activate_window` 传 `hwnd=1` 或一个早已关闭的窗口，回的是 `ok=true, activated=false`。Agent 分不清这两种情况——前台锁是**值得重试**的（等当前台应用退下、或让操作员点一下），死句柄重试一万次也不会有结果，于是它在一个不存在的窗口上反复 `activate` / `type_text`。

根因：`winwin.Activate()` 开头就有 `if !h.Valid() { return "", false }`，把"这不是窗口"和"抢焦点被拒"压成了同一个返回值；调用方只看这个 bool。

修法：`toolActivateWindow` 在调 `Activate` 之前先过 `winwin.Alive(h)`（即 `IsWindow`），不存在的句柄返回 `reason=window_not_found`，提示指路 `list_windows` 重新取句柄，与 `close_window` 的既有行为对齐。句柄的四种写法（`"1"` / `1` / `float64(1)` / `int64(1)`）走同一条判断——0.1.3 那条教训的延续，Agent 传回来的就是 `list_windows` 回包里的数字。

**已知边界（未统一）**：同一个"句柄已销毁"在 UIA 侧叫 `window_gone`（`uiRoot`，P3 起就是这个名字），窗口工具侧现在叫 `window_not_found`（`close_window` 0.1.0 起、`activate_window` 本次）。两个词各有历史，Agent 若要按 reason 分支得都认；要不要收成一套待定。（**0.1.8 已收成一句**，见顶部。）

### `--deny-tools` 的工具在 `tools/list` 里说自己被关了

现状问题：被硬关的工具仍然列出（这是 P4 刻意定的——看不见工具的 Agent 不会去请操作员开，而是自己找个邻近动作绕，最典型的是拿 `run_command` 顶掉被关的 UIA 动作），但描述和被关的工具一模一样，Agent 只能靠"试一次才知道"。

修法：注册时统一走 `Node.addTool`，`--deny-tools` 命中的工具在 description **开头**加一句"【本机已用 --deny-tools 关闭：调用只会返回 tool_denied，改参数或换工具都绕不过，需要时被控机上删掉这一项并重启节点】"。原文一个字没改（单测断言 `HasSuffix`），没被关的工具不受影响，调用面完全不变（仍是 `tool_denied`，`event=refuse` 照常进审计）。放在开头是因为不少客户端会截断描述。

### 端到端脚本

- **拒绝类检查承认 `human_active`**：真人在动键鼠时，让位护栏排在焦点/坐标/SAS 这些检查之前响，`smoke --p1` 于是把"其实什么都没注入"的一轮报成失败。现在 `expect_refusal` 把 `human_active` 算作拒得对，并明说这一轮没验到哪条护栏——不算失败，也不假装通过。
- **`ctrl+alt+delete` 从只打印改成断言**：安全注意序列这条以前只看它报了什么，没人核对过 reason。
- **`--p4` 核对禁用标注**：`--deny-tools` 的每个工具既要仍在 `tools/list`，也要描述里点名开关。

### 验证

`internal/node/handle_guard_test.go` 两条：死句柄五种写法全拒且提示指路 `list_windows`；禁用标注只落在被关的两个工具上、原文不变、调用侧仍 `tool_denied`。`go vet` 与全量 `go test` 绿。

联机侧先用临时节点（`--deny-tools delete_file,run_command`，34 个工具）核对：两个被关的工具描述带标注、其余 32 个干净、调用回 `tool_denied`、死句柄三种写法回 `window_not_found`、从 `list_windows` 抽的真句柄不被误伤（`activated=true`）。指示条裁图目视核对（近黑底、金字、不挡任务栏）。本机 `win-local` 升到 0.1.7 后 `--p1` / `--p2` / `--p3` / `--p4` / `verify_rejections.py` / `verify_args.py` 全绿。

产物按既有约定推到 node-a 桌面（exe 与逐字只改版本号的 `serve-017.cmd`，走 `/files/upload`，不在命令行出现 token），用户到机器前重启后两台 `/healthz` 自报同一构建戳 `2026-12-05T15:23:27+08:00/go1.27.4`。跨机复验：`--p1` 全绿且死句柄回 `window_not_found`、`--p2` 22 步全绿、`--p4` 只读全绿（node-a 没配 `--deny-tools`，标注一项诚实跳过）、`verify_rejections.py` 全绿、`--p1 --inject --scratch-on-node --consent` 与 `--p3 --inject --scratch-on-node --consent` 全绿（后者拿到 `element_stale` / `window_gone`），指示条截图目视核对同上。

### 交付脚本：`build.ps1` 的 `-Version` 不再带默认值

现象：脚本原来写着 `-Version = "0.1.0"`。自检那一步比较的是"脚本以为的版本"和"产物自报的版本"，两者同源于那个默认值，所以永远一致——0.1.7 的代码库漏传 `-Version` 就会安静产出声称 0.1.0 的 exe，还打印"校验通过"。部署时两台都报 `0.1.0` 才发现，比构建失败难查得多。

修法：`-Version` 为空即退出非 0，并把 `CHANGELOG.md` 顶部一节（正则 `^##\s+(\d+\.\d+\.\d+)`）报出来供直接抄。顺带校验格式：`0.7` / `v0.1.8` / 含空格的值都拒绝——`-X` 的值一旦含空格会在 `-ldflags` 里被拆成两个 token，构建成功但版本戳只剩一半。**不猜、也不自动纠正成顶部版本**，构建哪一版由人写死。三条拒绝路径与一条完整构建（含全量测试）实测过。

## 0.1.6 — 2026-12-05

把 0.1.2 那条教训补齐：**被拒的请求不能带着没读完的请求体返回**。跨机跑全量测试矩阵时又撞出两处，症状和当年那个 401 一样——客户端只看到 `connection reset`，分不清"服务端拒绝了我"和"网线被拔了"。

### `/files/upload` 的 409 现在真能读到

现象：`smoke --p2` 在被控机上重传一个已存在的 1.1MB 文件，拿到的不是 `file_exists`（那条提示正好告诉调用方该带 `?overwrite=1` 重传），而是 `ConnectionResetError`，脚本当场中断。回环上试却恰好能读到状态码——**跨机才露馅**。

根因：重名检查在建临时文件之前，`return` 时请求体一个字节都没读。Go 的 server 在 handler 返回后自己最多再排空 256KB，超过就 RST 收尾，而 409 的响应已经写在 socket 上了，客户端读到一半连接被重置。

修法：所有"还没开始干活就回包"的分支统一走 `rejectRequest`（先 `discardBody` 再写状态码），覆盖 `capability_disabled`、`use_put`、`bad_path`、`is_a_dir`、`file_exists`、`missing_dir`、建目录/建临时文件失败、`too_large`。排空上限收成常量 `rejectDrainBytes = 1MiB`：盖得住 Agent 真会发的体量（base64 写文件的 JSON-RPC 包），又不至于让一个失控的几百 MB 上传把节点按在那里陪读。

### Host 白名单的拒绝挪进 `Auth.Middleware`

现象：`--allowed-hosts` 生效时，用表外的 Host 打 `/mcp`，拿不到 403，只有 reset。

根因：这条判断原本交给 mcp-go 的 `server.WithAllowedHosts`，它回 403 前同样不读请求体——同一个坑，换了个犯的人。

修法：`Auth.Middleware` 在来源 IP 之后、限流与 token 之前，用同一个 `hostAllowed` 自己判 Host。于是 `/mcp` 与 `/files/*` 的 Host 规则只有**一处**实现（`fsGuard` 里那份重复校验随之删掉，语义没变，只是不再有两个可能不同步的地方），拒绝理由里点名 `--allowed-hosts`，操作员知道改哪个开关。带端口条目只匹配那个 exact authority 的既有规则不变（见 0.1.2 之后那次 `/files` 端口修复，`docs/flags.md` 的 `--allowed-hosts` 行写明）。

### 测试

`internal/node/drain_test.go` 四条回归。要点是**把请求体包成计数器，断言拒绝时整份流被读走**——只断言状态码的话，256KB 以内即使服务端一行排空代码都没有也能过；实测把 `rejectDrainBytes` 调回 1KiB 重跑，三条用例立刻报"服务端只读走 262144/340000 字节"。用例里的载荷刻意取 ~320KB，就是为了压过 Go 自己那 256KB 的收尾排空。

联机侧新增 `scripts/verify_rejections.py`（复用 `smoke.py` 的 MCP 客户端，纯标准库）：打任意一个节点，验重名上传 409、表外 Host 403、错 token 401、限流 429 四类拒绝都带得上可读的 JSON 正文，收尾用 `delete_file` 清掉自己传的探针文件。同一份脚本在 0.1.5 与 0.1.6 上跑出过分野：0.1.5 的 Host 拒绝回的是 mcp-go 的明文 `Forbidden: invalid Host header "rebind.invalid:8765"`，0.1.6 回的是点名 `--allowed-hosts` 的 JSON。也顺带证实了"回环测不出来"这件事——同一个 428KB 的 409 在回环上读得到，跨机才变成 reset，所以这个脚本要给**被控机**跑一遍才算数。

### 端到端脚本的跨机修正

- **`smoke.py --scratch-on-node`**：以前 `--inject` / `--p3` 打被控机时，靶窗是在**控制机**上起的，节点看不见那个窗口，用例被静默跳过——"全绿"是假的。现在可以把 `p1target.ps1` / `p3target.ps1` 传到节点的 `save_dir`，用 `run_command background=true` 在被控机上起窗口，收尾用 `close_window confirm=true` 关掉。路径带空格直接拒绝（`powershell -File "带引号路径"` 在被节点拉起的 cmd 里起不来，实测 exit `0xFFFD0000`）。
- **`wait_paused` 不再被自己的 health 崩掉**：kill switch 按下后连 `health` 都在拦截范围内，`mcp.call` 遇到 401 语义的拒绝直接抛异常，把节点留在暂停态。改用 `raw_call` 并认 `reason == "paused_by_operator"`。
- **`verify_args.py` 的审计核对改成通过节点 `read_file` 读回**：审计文件在被控机上，控制机看不见，原来那段本地 `open()` 在跨机时必然报"审计文件不存在"。
- **`--p4 --killswitch` 在跨机时诚实跳过，不再假装通过**：`press_hotkey` 刻意走脚本所在机器的 SendInput——热键必须在 Agent 的调用面之外，否则 kill switch 就成了 Agent 能自己解开的东西。代价是打远程节点时那一次按键落在**控制机**的键盘上。实测就是这个：node-a 的 `pause_presses` 全程 0，本机演示节点反倒被按停。现在先比 `health.hostname` 与 `COMPUTERNAME`，不同机就跳过按键，并打印该去哪台机器前按、按完该看到什么。node-a 上这条改由人工按键验收：按一次 → `pause_presses 0→1`、`blocked_calls 0→6`（默认 `BlocksReads=true`，暂停期间连 `health` 都吃 `paused_by_operator`，所以脚本轮询暂停态得靠 `raw_call` 认错误而不是读状态）；再按一次 → 计数不再增长、`get_screen_info` / `list_windows` / `activate_window` 全部放行，且 `uptime` 连续、进程没重启，证明恢复走的是热键而不是重启。

### 已知边界（本轮观察，未改）

- `/healthz` 不套 `Auth.Middleware`：只查来源 IP 与 token，**不吃 `--rps`、也不查 `--allowed-hosts`**。它是刻意留的旁路，用来把"网络不通"和"协议不对"分开；但它确实是个不受限流的信息出口（会回 `node_name`/`version`/`build`/桌面状态）。
- `--deny-tools` 只拦调用，`tools/list` 仍会列出被硬关的工具（Agent 看得见、点不动）。
- 路径含控制字符时，写系统目录的失败会被 `winfs.Normalize` 放过，最终归类成"文件被占用"（423）而不是"路径非法"（400）。**下一条版本已修**：`Normalize` 现在拦下 Windows 文件名不允许的字符（`<0x20` 与 `" * < > | ?`）并点名是哪一位，冒号仍然放过（盘符与 NTFS 备用流都要靠它）。

## 0.1.5 — 2026-12-05


两件让 Agent 少犯迷糊的事：未知参数不再静默消失，`/healthz` 带构建戳。

### 传了本工具不认识的参数，回包里会明说

LLM 的幻觉重灾区是造参数名。以前未知参数按惯例被丢掉，调用照常成功——Agent 于是带着"我过滤了"的错误信念往下走。触发点是实测里我自己把 `list_dir` 的 `pattern` 写成 `name_contains`：目录照样列出来，过滤压根没生效，回包里一个字都没提。

现在每次工具调用先过一遍 `argGuard`（`internal/node/args.go`），拿注册好的 MCP schema 当白名单：

- **认识的照旧**，一次干净的调用不会多出半句话。
- **能对上别名的先改写再告知**：`name_contains` → `pattern`（`list_dir`）、`pattern` → `name_contains`（三个 UIA 工具），回包警告里点名正确写法，下一轮它就自己改过来。
- **值搬过去会变味的不搬**：`list_dir` 的 `pattern` 同时吃 glob 和子串，而 UIA 的 `name_contains` 只认子串。把 `*.log` 塞进 `name_contains` 等于在控件名里找一个星号，必然 0 命中——而"0 命中"在 Agent 眼里就是"这个东西不存在"，比报错有害。这种情况下参数原样留着，警告里讲清语义差别。
- **完全不认识的**：不改数据，只说"这次调用没有用到它"，并给最接近的名字（编辑距离，短参数名放宽到 2）或可用的参数清单。

按用户的要求**不返回 HTTP 400、不让调用失败**：核心逻辑照跑，能用的参数照用，警告并进结果 JSON 已有的 `warnings` 数组（不新造 `_warnings`，同一个概念不该有两个名字）。没有 `warnings` 字段就加上；回包是纯文本的就在末尾追加 `警告: …`；截图那种 `content` 块改文本块、图片块和 `bytes` 都不动。审计日志记的是**客户端原始参数**（改写之前先 clone），这样日志里看得见犯的错而不是被抹平后的样子。失败路径不掺警告——Agent 得先看清失败原因。

没采纳 `additionalProperties: false`：我们刻意不硬拒，声明成 false 就是个不可依赖的谎话。

`pattern` / `name_contains` 两个名字**保留不合并**，因为语义确实不同（见上），合并只会把差别藏起来；改为在两边的 schema 描述里互相指路，并由别名兜底。`args_test.go` 覆盖：别名改写、值不适合时不改写、拼错点名、显式参数优先、全认识的调用零警告、空参数/非 map/未注册工具不炸、警告确实出现在回包里且过滤真生效（`pattern=*.log`、`matched=1`）、失败回包不掺警告、`warnings` 合并不丢原有内容。

边界情形另外补了一轮（`args_test.go` 共 16 个用例，`args.go` 除 `mergeWarnings` 里那条不可达的序列化错误分支外 100%）：值是嵌套对象/数组/布尔/数字/`null`（一律不改，别名也不搬）、超长参数名、中文与 emoji 参数名、大小写混用（`Pattern`/`PATTERN` 只点名不纠正）、同一份参数连过两遍守卫、别名表结构上不许出现两跳（`a->b->c` 会让结果取决于 map 遍历顺序）。三处由测试逼出来的实现决定：

- **参数名按 rune 截断**（`briefArg`，48 字 + `…（共 N 字，已截断）`）。不截的话一个 5KB 的幻觉参数名会进每一次警告和每一行审计；按字节截又会把汉字切成半个。带上真实长度是有意的——看到"共 812 字"，Agent 知道自己是整段编了出来，而不是打错一个字母。
- **`editDistance` 按 rune 算**：按字节会把 `名称` 与 `名字` 算成 3 步（实际 1 步），中文参数名就永远得不到"是不是想写 X"的提示。
- **不可 JSON 序列化的值退化成 `%T`**，不是 `fmt.Sprint`——实测 `fmt.Sprint(chan)` 只给一个裸地址 `0x1c707651dc00`，对 Agent 毫无信息量；`chan int` / `func()` 才有。

联机验收脚本 `scripts/verify_args.py`（纯标准库，只读，不注入键鼠）：干净调用零警告、`name_contains` 桥进 `pattern` 后 `matched` 与干净调用完全一致、`recursive` 只点名不改数据、`patter` 被指向 `pattern` 且不当成过滤条件、`get_ui_tree` 带 `*确定*` 被拦而带 `确定` 桥接成功、失败调用不掺警告、审计里落的仍是原始的 `name_contains`、两边 schema 与 `instructions` 都互相指路。本机 win-local 上 24 项全过。

### `/healthz` 现在也报 `build`

`version` 子命令和 `health` 早有构建戳，但 `/healthz` 只有 `version`——两台都回 `0.1.4` 不代表跑的是同一批字节，核对构建就得先握一次 MCP 手。灰度/换机巡检要的是"一个 HTTP 请求确认这台刷过了"，所以 `build` 直接进 `/healthz` 的 JSON。

## 0.1.4 — 2026-12-05

只加一条防呆：`screenshot` 收到 `hwnd` 时明确拒绝，不再静默回整屏。

### 截窗口要用 `region`，`screenshot` 不认 `hwnd`

裁剪参数是 `region=[x,y,w,h]` 和 `monitor`，本来就没有 `hwnd`。但 Agent 刚读完 `list_windows`，最自然的下一步就是把句柄原样传进 `screenshot`——未知参数按惯例被忽略，于是它拿到一张 2560x1440 的整桌面图，却以为那是那个窗口的样子。node-a 实测：`{"hwnd": 2032534}` 回的是 `source_label=virtual-desktop captured_size=2560x1440`，目标窗口在图里只占角落一块。

现在 `resolveRect` 在没给 `region` 而给了 `hwnd` 时返回 `reason=bad_hwnd`，提示把该窗口在 `list_windows` / `wait_for_window` 里的 rect 填进 `region`。已经给了 `region` 就不拦（`region` 优先，`hwnd` 当冗余忽略）。`node_test.go` 补了字符串与数字两种 `hwnd` 的用例，以及和 `region` 共存时不报错的用例。

顺带记两条实测事实（不是改动）。**真应用页面上的两条点击路径都验过**，靶子是系统自带的字符映射表（`charmap.exe`），全程不碰剪贴板：

- `click_element` 点"高级查看(V)"复选框 → `toggle off -> on`，可操作元素从 18 个变 25 个（高级面板真的展开了），这一路不移动鼠标也不抢焦点。
- 真实鼠标 `click` 点同一个复选框的 rect 中心 → `toggle on -> off`，证明像素坐标确实落在那块控件上，不是"点到了但没反应"。
- 鼠标点网格里一个字格 → `click_element` 点"选择(S)" → `复制字符(A)` 编辑框读回 `"`（U+0022 引号），截图里该字格高亮、状态栏写着 `U+0022: 引号`。收尾用 `set_element_value` 清空编辑框、`close_window` 关窗。
- 靶子选错会白等：node-a 上计算器包没安装，`calc.exe` 那个桩启动后压根没有窗口，`wait_for_window` 到 `window_not_found` 才看出来。挑第三方应用当靶子前先确认它真装在那台机器上。

## 0.1.3 — 2026-12-05

修一个参数往返的坑：`list_windows` 报出来的句柄，原样传回去会被当成"没传"。

### `hwnd` / `expect_hwnd` 现在同时接受数字与字符串

`list_windows`、`activate_window`、`screenshot` 的回包把 `hwnd` 报成 **JSON 数字**，而工具侧用 `req.GetString("hwnd", "")` 读它——数字读出来是空串，于是 `get_ui_tree` 报 `hwnd 不能省略：本机未开启整桌面遍历`（把参数类型问题伪装成缺参，还顺手把 `--uia-desktop-root` 指成嫌疑方向），`activate_window` 报的是"不是 list_windows 返回的句柄"。Agent 最自然的用法就是把 `list_windows` 的字段原样传回去，所以这条路在 2026-12-05 接 node-a 时当场踩到。

现在统一走 `hwndArg`：字符串照旧，`float64` / `int` / `int64` 按十进制收下，其它类型（`true`、`null`、缺失）仍按"没传"处理。覆盖 `uiRoot`（`get_ui_tree` / `find_elements` / `wait_for_element`）、`activate_window` / `close_window` / `move_window` / `show_window`，以及 `expect_hwnd` 焦点护栏。`id`（UIA 元素）和 `job_id` 本来就是字符串往返，不受影响。

`p3_test.go` 加了数字句柄的往返用例与 `hwndArg` 的类型表。

顺带记一条实测事实（不是改动）：UIA `SetValue` 写进 WinForms 文本框是真生效的（`element_info` 读回、截图里可见），但**不保证触发应用的 `TextChanged`**——PowerShell 那个靶窗的标题回显就不动，按一个键之后才更新。所以"应用侧回显没变"不能当作写入失败，`via=uia_set_value` 之后要么逼一次输入事件，要么以 `element_info` 为准。

## 0.1.2 — 2026-12-05

只修一处：被拒的请求要让客户端读得到状态码。协议与工具面没动。

### 带请求体的鉴权拒绝不再被 RST 截断

`Auth.reject`（401/403/429 都走它）以前不读 `r.Body` 就写状态码返回。Go 的 server 发现连接上还有未读的请求体，会用 **RST** 而不是 FIN 收尾；先写完请求再读响应的客户端（Python urllib 这类）于是只看到 `ConnectionResetError [WinError 10054]`，把"token 不对"误诊成"网络不通"。局域网机器上实测：`smoke.py` 第 7 步（错 token 应得 401）在 node-a 上炸成 connection reset，同一条请求在回环上却恰好能读到 401，`curl` 两边都读到 401 —— 时序敏感，最容易漏。

现在 `reject` 先 `io.Copy(io.Discard, io.LimitReader(r.Body, 64KiB))` 再写状态码，排空的是有界前缀而不是整份 body，所以拿大 body 灌一个未鉴权连接最多也只让服务端读 64KiB。`/healthz` 那条 GET 本来就没有请求体，不受影响。

新增 `internal/node/security_test.go`：真实 socket（`httptest.NewServer`）上带 body POST，错 token 与缺 token 都必须拿到 401 且理由里写明是 token 问题，对的 token 正常放行。回环上旧代码也能过，这条测试的价值是把"读得到状态码"钉成契约。

本机实测：0.1.2 重跑 `smoke.py` 七步全过（截图 3640x1920→900x474 / 55ms，第 7 步 `HTTP 401 符合预期`）。

## 0.1.1 — 2026-12-05

修一个只在特定机器上出现的抓图失败。协议、工具面、token 语义都没动，A 端配置不用改；被控机换 exe 即可。

### 抓图改走两条 GDI 路径

0.1.0 的截图是 `CreateCompatibleBitmap` + `BitBlt` + `GetDIBits`：先建一张设备位图（DDB），把屏幕拷进去，再从驱动回读像素。有机器上 `BitBlt` 成功、`GetDIBits` 返回 0 且 `GetLastError` 是 0——`selftest` 只能报出一句 `GetDIBits: gdi call failed`，而 `health` 的桌面六项全绿，也就是"会话对、桌面没锁、就是读不回来"。镜像显示驱动和部分 GPU 栈会这样，另外 GDI 本来就拒绝回读**还选在 DC 里**的位图，0.1.0 恰好是这么调的。

现在：

- **首选 `CreateDIBSection`**——建一张 32bpp、负高度（行序自上而下）的 DIB section，像素缓冲区是 GDI 交给我们的一块内存，`BitBlt` 直接写进来，读完 `GdiFlush` 就完事，全程不需要驱动回读。
- **失败再退回兼容位图 + `GetDIBits`**，并且在回读前把位图从 DC 里选出去（拿到旧对象句柄再换回去）。
- 两条都失败才报错，消息里带上各自失败在哪一步、`GetLastError` 的数值：`capture 2560x1440 failed. dib-section: ... compatible-bitmap: GetDIBits: ... (GetLastError=87)`。
- `selftest` 最后一行多打 `capture_path=dib_section|compat_bitmap`，一眼看出这台机器走的是哪条路。

新增 `internal/winshot/capture_windows_test.go`：在已解锁的交互会话里两条路径各抓一次同一片 480x320，比像素（平均通道差 > 6 判失败），保证回退路径不是没跑过的死代码。锁屏/服务会话自动 skip。

本机实测：`selftest` 出图 3640x1920、`capture_path=dib_section`，采样亮度均值 161、非黑像素 81%，与 0.1.0 的产物一致；两条路径互相吻合。

## 0.1.0 — 2026-12-05

第一个可交付版本。被控机（B）跑一个 10.7MB 的单文件 exe，对外提供 Streamable HTTP 的 MCP 端点；控制机（A）的 Agent 直连它，跨机控制局域网里的另一台 Windows。无运行时依赖、无 DLL、无中转服务、无中心。

### 能力面：34 个工具，6 个能力组

`--enable` 的取值就是这些组名，**整份替换而不是追加**。

| 组 | 默认 | 工具 |
| --- | --- | --- |
| screen | 开 | `get_screen_info` `screenshot` |
| input | 开 | `get_cursor_pos` `move_mouse` `click` `drag` `scroll` `press_keys` `type_text` |
| window | 开 | `list_windows` `activate_window` `close_window` `move_window` `show_window` `wait_for_window` |
| power | 开 | `keep_awake` |
| uia | 开 | `get_ui_tree` `find_elements` `element_info` `click_element` `set_element_value` `element_action` `wait_for_element` |
| exec | **关** | `run_command` `job_status` `job_logs` `kill_job` |
| fs | **关** | `list_dir` `stat_path` `read_file` `write_file` `delete_file` `file_url` |
| （无组） | 总在 | `health` |

`uia` 默认开是因为它只读、且比截图省上下文。`exec`/`fs` 默认关是因为打开之后，这台机器对拿到 token 的人就是远程 shell 加全盘读写——这个决定归操作员，不由服务端替你做。

### 默认门禁（发布口径，改动请写进 PR）

- `--confirm-tools=close_window,run_command,delete_file`：这三个每次调用都要 `confirm=true`。
- `--indicator=true`、`--indicator-hotkey=ctrl+alt+f9`、`--indicator-corner=br`、`--indicator-idle-sec=45`、`--pause-timeout-min=0`（只能由人再按一次热键恢复）。暂停状态在 MCP 面之外，`force=true` 与任何参数都解不开。
- `--yield-seconds=3`、`--yield-max-wait=15`：检测到真人活跃时**退让等待而不是拒绝**，等不到才回 `human_active`。写动作还叠加焦点与"桌面可注入"判定。
- `--listen=0.0.0.0:8765`、`--rps=20`、`--default-max-width=1600`。
- `--max-read-bytes=1MiB`（更大的文件走 `/files/get`）、`--max-upload-bytes=0`（不限）、`--job-ttl-min=120`。
- `--uia-max-nodes=400`、`--uia-desktop-max-nodes=800`、`--uia-max-depth=14`、`--uia-walk-budget-ms=5000`、`--uia-cache-ttl-min=10`；遍历根默认必须给 `hwnd`，整桌面靠 `--uia-desktop-root` 显式放开。
- `--node-name` 默认取计算机名；空白名、含控制字符、超 64 字节**拒绝启动**，不静默修剪。
- 坏 corner / 坏热键 / 不存在的工具名 / 非法 CIDR 一律拒绝启动。所有开关都是真开关：服务端从不改写操作员的取值。

### HTTP 端点

`/mcp`（Streamable HTTP，`Mcp-Session-Id` 会话）、`/files/get`（支持 `Range`，≤32MiB 时回 `X-File-Sha256`）、`/files/upload`（流式 + 原子落盘，回执 sha256）、`/healthz`（非 MCP 的健康探针，用来把"网络不通"和"协议不对"分开）。四个端点共用同一 token 与来源 IP 门禁；`--allowed-hosts` 在 `/files/*` 与 `/mcp` 上语义一致——条目不带端口匹配该主机任意端口，带端口只匹配那个 exact authority。

### 随包脚本

- `scripts/build.ps1`：gofmt → vet → 测试 → 带版本戳构建 → **让产物自己报版本**核对。任何一步失败不退 0。
- `scripts/install-node.ps1` / `uninstall-node.ps1`：被控机上一键装成"该用户登录时启动"的计划任务（**不是服务**：服务账号里截图全黑、`SendInput` 静默无效）+ 按端口和来源 IP 的防火墙规则 + token 落文件并收紧 ACL + 装完自检。卸载默认保留 `audit.jsonl`，删它要显式 `-Purge`。
- `scripts/smoke.py`：单节点端到端检查（默认七步，`--p1`/`--p2`/`--p3`/`--p4` 加分层检查；`--p2` 覆盖 `/files/*` 的 200/206/409/401）。
- `scripts/fleet.py` + `nodes.example.json`：多机编排，纯标准库。`status` 巡检、`call` 并发扇出、`shot` 每台一张、`copy` 走 `/files/get` → `/files/upload` 流式中转不落控制机盘并核对两端 sha256。token 一律走 `token_env`，清单里不放明文。
- `remote-win-node version [--json]`：版本号、构建戳（`2026-12-05T11:54:38+08:00/go1.27.4`）、Go 版本、exe 绝对路径。`health` 里同名字段 `version` / `build`——两台都报 `0.1.0` 不代表跑的是同一批字节。

### 明确不做

- 没有中转层/网关：跨机就是 Agent 直连每台节点，多机靠 A 端配多个条目。
- 没有命令白名单，也没有 `--fs-root` 路径沙箱：`run_command` 是自由命令行，文件工具接受全盘绝对路径。风险由 token + `--allow-ips` + 审计 + 默认关闭 + 二次确认承担。
- 没有跨节点原子性/事务、没有集中密钥、没有多用户分权（一个 token = 这台机器的全部已启用能力）。
- 审计日志不加密，脱敏只认键名 `token`/`secret`/`password`/`apikey`/`api_key`。
- 不支持在非交互会话（服务、session 0、已断开的 RDP）里工作，也不打算支持。

### 发布步骤

1. 开发机：`powershell -ExecutionPolicy Bypass -File scripts\build.ps1 -Version 0.1.0`。脚本会跑完 gofmt/vet/测试，并把版本戳盖进产物再由产物自证。
2. `build\remote-win-node.exe selftest --out shot.png` —— 出图且不是全黑，说明这台机器的截图可用（全黑 = 不在已解锁交互会话）。
3. 拷 exe 到被控机（或 `fleet.py copy --from <编译机> --to <被控机>`），在被控机上以管理员跑 `scripts\install-node.ps1 -AllowIps <网段> -NodeName <名字>`。
4. 控制机加条目：`qoderclicn mcp add-json <名字> '{"type":"http","url":"http://<B 机 IP>:8765/mcp","headers":{"Authorization":"Bearer <TOKEN>"}}' --scope local`，然后 `/mcp reload`。token 从 B 机 `token.txt` 拷，别贴进聊天窗口。
5. 验收：`set RWM_URL=http://<B>:8765` + `set RWM_TOKEN=<从文件拷>` 后跑 `python scripts\smoke.py`（默认七步只读，`--p1`/`--p2`/`--p3`/`--p4` 加分层检查），多台用 `scripts\fleet.py status`；再翻一眼 `C:\Tools\remote-win-node\audit.jsonl` 里有没有意料之外的 `event=refuse`。
6. 多台机器：每台一个 token、一份 `--allow-ips`、一份 `audit.jsonl`，`--node-name` 与 A 端条目名、fleet 清单里的 `name` 用同一个字符串。

---

### 开发过程（P0→P5，每个阶段都实测过才落下）

- **P0 链路 + 截图**：Go 单文件 + mcp-go Streamable HTTP、token/IP/rps 门禁、GDI 多显示器截图与缩放、`health` 暴露 `input_desktop` / `same_session`（专门用来识别"跑错会话"）。
- **P1 输入 / 窗口 / 防休眠**：SendInput 键鼠（中文走 `VK_PACKET` + 剪贴板兜底）、窗口枚举与激活、`wait_for_window`、`keep_awake`；让位（`--yield-seconds`）、`force`、焦点护栏、能力组与 `confirm=true` 门禁成形。
- **P2 命令 / 文件 / 流式传输**：`run_command` 三种 shell + job object 后台任务杀树；全盘文件操作，删除默认进回收站；`/files/get`、`/files/upload` 复用同一门禁；`exec`/`fs` 默认关。修过一次真 bug：`/files/*` 的 Host 校验把 `--allowed-hosts` 条目里的端口剥掉，导致带端口写法时上传 403。
- **P3 UIA 语义层**：手写 syscall 打 UIA 的 COM vtable（否决 go-ole / cgo / PowerShell 包一层，守住零新依赖单 exe）；快照 + 服务端缓存短 id，动作引用 id 而不是每次传坐标或 XPath。
- **P4 安全与可观测**：`internal/winsafe` 桌面指示条（金色=智能体在用，红色=已被人暂停）+ 全局热键 kill switch + `--deny-tools` 单工具硬关闭 + `health.safety` + 审计 `event=refuse`。
- **P5 多机与编排**：`--node-name` 贯穿 `serverInfo.name` / `/healthz` / `health` / 审计行 / `instructions`；`fleet.py` 多机巡检、扇出、截屏、跨机流式搬运；`build.ps1` / `install-node.ps1` / `uninstall-node.ps1` / `version` 子命令收尾成可交付成品。
