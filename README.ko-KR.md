# remote-win-mcp

AI Agent가 LAN 안의 다른 Windows 기계를 자기 컴퓨터처럼 다루게 한다.

제어당하는 쪽(B)에는 단일 파일 exe를 두고 **Streamable HTTP** 의 MCP 엔드포인트를 연다. 제어 쪽(A)의 Agent는 원격 MCP 클라이언트로 직접 붙는다. MCP의 `stdio` 전송은 한 기계 안에서만 쓰이고 기계를 넘으면 HTTP를 써야 한다 — 이 프로젝트가 존재하는 이유가 정확히 그 때문이다.

```
제어 PC A                                대상 PC B
┌───────────────────────┐  HTTP + Bearer ┌──────────────────┐
│ AI Agent              │───────────────▶│ remote-win-node  │──▶ 화면 / 입력 / 창
│ (원격 MCP 클라이언트) │    /mcp        │ .exe (단일 파일) │──▶ 컨트롤 트리 / 명령 / 파일
└───────────────────────┘                └──────────────────┘
                                         “AI 제어 중” 표시줄 + Agent가 눌릴 수 없는 비상 정지 핫키
```

[English](README.md) · [简体中文](README.zh-CN.md) · [日本語](README.ja-JP.md) · [한국어](README.ko-KR.md) · [Русский](README.ru-RU.md) · [Español](README.es-ES.md) · [Português](README.pt-BR.md) · [Deutsch](README.de-DE.md) · [Français](README.fr-FR.md)

> 이 문서는 [README.md](README.md)(영어판)의 번역이다. 내용이 다르면 영어판을 기준으로 한다. `docs/` 문서들은 영어로 쓰였다.
> CHANGELOG 는 현재 중국어로만 제공된다.

- **버전**: 0.1.10 · [Releases에 빌드된 exe](https://github.com/Showoot/remote-win-mcp/releases/tag/v0.1.10) (11 MB, DLL 의존성 없음, 코드 서명 없음)
- **대상 기계**: Windows x64, 런타임 의존성 제로
- **제어 쪽**: 원격 MCP를 지원하는 모든 클라이언트 (예시 명령은 `qoderclicn`)
- **라이선스**: [MIT](LICENSE)

## 무엇 할 수 있나

MCP 도구 34개 + 스트리밍 HTTP 엔드포인트 2개. 능력 그룹 단위로 켜고 끈다.

| 그룹 | 기본 | 범위 |
|---|---|---|
| `screen` | 켬 | 화면 캡처(모니터 지정 / 영역 / 배율 / PNG-JPEG), 화면과 데스크톱 세션 상태 |
| `input` | 켬 | 이동, 클릭, 드래그, 스크롤, 한·영 이모지 입력, 조합 키, 커서 위치 |
| `window` | 켬 | 창 나열, 전면화, 이동과 크기 조절, 최소화/복원, 닫기, 창 나타남 대기 |
| `power` | 켬 | 화면 꺼짐과 절전 방지 |
| `uia` | 켬 | 컨트롤 트리 읽기, 의미 기반 클릭 / 값 읽기 / 값 쓰기 / 컨트롤 대기 — 포커스를 뺏지 않고 마우스도 움직이지 않는다 |
| `exec` | **끔** | 자유 명령줄(cmd / powershell / direct) + 백그라운드 작업, 시간 초과는 job object로 프로세스 트리 통째 종료 |
| `fs` | **끔** | 디스크 전체 경로 읽기/쓰기, 디렉터리 나열, 삭제(기본은 휴지통); 큰 파일은 `/files/get`, `/files/upload` 스트리밍 엔드포인트를 통과 |

운영자 쪽에는 Agent가 풀 수 없는 층이 따로 있다: 데스크톱 표시줄, 전역 핫키 비상 정지, 도구 단위 강제 비활성화, 감사 로그.

도구별 인수와 반환은 [docs/tools.md](docs/tools.md), 모든 플래그와 기본값은 [docs/flags.md](docs/flags.md).

## 기술 스택

| 계층 | 선택 | 이유 |
|---|---|---|
| 언어 | Go 1.27, cgo 없음 | DLL 의존성 없는 단일 exe. 대상 기계에 복사해 바로 실행 |
| 전송 | Streamable HTTP | `stdio`는 한 기계 안에서만 되고, 넘으려면 HTTP |
| MCP | `github.com/mark3labs/mcp-go` v1.7.0 | 유일한 프로토콜 의존성 |
| 화면 / 입력 / 창 / 전원 | `golang.org/x/sys` + 직접 syscall | 전부 Win32를 직접 부르고 제3자 래퍼를 두지 않는다 |
| 컨트롤 트리 | 직접 작성한 UI Automation COM vtable 바인딩 | go-ole이나 cgo 래퍼를 쓰면 "단일 exe, 의존성 제로"가 무너진다 |
| 이미지 | `golang.org/x/image` | JPEG 품질과 배율 조정 |
| 검증·빌드 스크립트 | Python 3(표준 라이브러리만), PowerShell 5.1 | 런타임에는 관여하지 않음 |

## 60초 시작

대상 기계(B):

```bat
remote-win-node.exe token > token.txt
set /p REMOTE_WIN_MCP_TOKEN=<token.txt
remote-win-node.exe serve --listen 0.0.0.0:8765 --allow-ips 192.0.2.11
```

토큰은 `--token` 대신 환경 변수로 준다. 명령줄 인수는 프로세스 목록에 남아 로컬의 모든 사용자가 읽을 수 있다. `--allow-ips`에는 제어 쪽 주소를 적고 임의의 출발지로 열지 말 것.

제어 쪽(A):

```bash
qoderclicn mcp add-json remote-win-b \
  '{"type":"http","url":"http://192.0.2.22:8765/mcp","headers":{"Authorization":"Bearer <TOKEN>"}}' \
  --scope local
```

세션에서 `/mcp reload`로 적용하고 `/mcp`로 상태를 본다.

**유일한 필수 조건**: 노드는 **잠기지 않은 대화형 로그인 세션** 안에서, 그 로그인 사용자로 실행돼야 한다. 서비스 계정이나 session 0에서는 포트도 열리고 악수도 되지만, 화면은 전면 검게 나오고 `SendInput`은 소리 없이 먹히지 않는다 — `health`의 `input_desktop`과 `same_session`이 바로 그 상태를 드러낸다.

방화벽 허용, 로그인 시 자동으로 띄우는 상주 노드 설치, 클라이언트 JSON의 다른 형태, 여러 기계의 이름 짓기와 운용: [docs/deploy.md](docs/deploy.md).

## 빌드

```powershell
powershell -ExecutionPolicy Bypass -File scripts\build.ps1 -Version 0.1.10
```

Go만 있으면 된다. 스크립트는 gofmt → vet → 전체 테스트 → 빌드 → **산출물에게 스스로 버전을 보고하게** 하는 순서로 진행되며 어느 단계든 실패하면 0이 아닌 코드로 끝난다. `-Version`에는 일부러 기본값이 없고, vet의 알려진 오탐은 "파일 + 건수"로 등록해 관리한다. 이유와 수동 빌드, 실행 중인 노드에 새 exe를 올리는 절차는 [docs/build.md](docs/build.md).

이미 기계에 설치된 exe를 확인하려면:

```bat
remote-win-node.exe version --json
```

## 기본부터 좁혀져 있다

| 플래그 | 기본 | 막는 것 |
|---|---|---|
| `--enable` | `screen,input,window,power,uia` | `exec`와 `fs`는 기본으로 꺼짐. 추가가 아니라 통째 대체 |
| `--confirm-tools` | `close_window,run_command,delete_file` | 이 셋은 호출마다 `confirm=true`를 담아야 한다 |
| `--token` | 필수 | 루프백 아닌 주소 + 빈 토큰 → 시작 거부 |
| `--allow-ips` / `--allowed-hosts` | 제한 없음 / 검사 없음 | 출발지 IP 허용 목록과 DNS rebinding 방어. 둘 다 제어 쪽으로 좁히는 것을 권한다 |
| `--rps` | 20 | 출발지 IP당 초당 요청 한도 |
| `--indicator` + `--indicator-hotkey` | 켬 / `ctrl+alt+f9` | 데스크톱에 "AI 제어 중" 표시줄을 띄우고, 핫키는 Agent가 누를 수 없는 비상 정지 |
| `--yield-seconds` | 3 | 사람이 기계를 쓰는 동안에는 입력이 먼저 양보한다. 뺏지 않는다 |
| `--deny-tools` | 빈 값 | 도구 단위 강제 비활성화. `--enable`보다 단호하다 |

표에 안 들어간 것(`--uia-*` 한도, 감사, TLS, job 로그 보관)은 [docs/flags.md](docs/flags.md).

## 검증

```bash
python scripts/smoke.py --url http://192.0.2.22:8765 --token-file build/token-node.txt   # 7단계 연결
python scripts/smoke.py --p2 --p2-dir D:\temp\p2tmp                                     # 명령과 파일
python scripts/smoke.py --p1 --inject --consent --scratch --scratch-on-node             # 입력 주입(자체 생성 창만 건드림)
python scripts/verify_rejections.py --url http://192.0.2.22:8765 --token-file build/token-node.txt
python scripts/fleet.py status                                                          # 여러 기계 점검
python scripts/check_docs.py                                                            # 첫 페이지 9종의 구조·사실 일치
```

토큰은 반드시 `--token-file`로 준다. `--token`에 리터럴을 넣으면 프로세스 목록과 shell 기록에 남는다. 각 단계가 실제로 무엇을 주장하는지, 기계를 넘을 때 `--scratch-on-node`를 더 써야 하는 이유는 [docs/verify.md](docs/verify.md).

## 알려진 한계

가장 중요한 셋:

- `exec` + `fs`를 켜는 순간, 이 기계는 토큰을 쥔 쪽에게 **원격 shell + 전 디스크 읽기/쓰기**다. 샌드박스는 없다. 경계는 토큰, `--allow-ips`, 감사 로그, `--confirm-tools`뿐 — `run_command`는 자유 명령줄이라 파괴적인 명령도 그대로 실행한다.
- 화면 잠금과 UAC 보안 데스크톱에서는 캡처도 주입도 안 된다. 사용자 모드 우회로는 없고, 누군가 잠금을 풀어야 한다.
- UIA의 의미 동작은 전면 창을 타지 않으므로 "입력은 현재 전면 창에만 떨어진다"는 포커스 방어를 **우회한다**. `id`는 어느 스냅샷에서 나왔는지로 결정되니 두 번 읽은 id를 섞지 말 것.

비치는 화면(DRM), `window_not_found`가 나오는 세 가지 경로, 네트워크 드라이브에서 휴지통 삭제가 실패하는 이유, 표시줄이 가려질 수 있는 문제…… 30여 항 전부는 [docs/limits.md](docs/limits.md).

## 저장소 구조

```
main.go                 노드 진입점, 하위 명령과 flag
internal/node           HTTP와 MCP 서빙, 인증, 능력 게이트, 감사, 인수 방어
internal/winshot        화면 캡처(두 갈래 GDI 경로)
internal/wininput       SendInput 키보드/마우스, 클립보드, 커서
internal/winwin         창 열거와 조작
internal/winproc        명령 실행 + job object 프로세스 트리 종료
internal/winfs          파일 도구와 경로 정규화
internal/winui          UIA의 COM vtable 바인딩, 컨트롤 트리와 동작 층
internal/winsafe        데스크톱 표시줄, 전역 핫키, 정지 상태
internal/imgout         이미지 인코딩과 배율
scripts/                build / install-node / uninstall-node / smoke / fleet / verify_* / push-node
docs/                   참조 문서(빌드·배포·도구·플래그·검증·한계) — 영어
docs/zh-CN/             위 여섯 문서의 중국어판
```

## 문서

여섯 분책：

- [docs/build.md](docs/build.md) — 개발 환경, 빌드, 버전 자체 보고, 실행 중인 노드에 올리기
- [docs/deploy.md](docs/deploy.md) — 노드 띄우기, 상주 설치, 제어 쪽 설정, 여러 기계 운용
- [docs/tools.md](docs/tools.md) — 도구 전체 표, UIA를 써야 할 때, 인수 이름 바로잡기, 양보와 포커스 방어, 표시줄과 kill switch
- [docs/flags.md](docs/flags.md) — 플래그 전체 표
- [docs/verify.md](docs/verify.md) — end-to-end 행렬과 각 단정이 입증하는 것
- [docs/limits.md](docs/limits.md) — 알려진 한계
- 같은 여섯 문서의 중국어판: [docs/zh-CN/](docs/zh-CN/build.md)
- [CHANGELOG.md](CHANGELOG.md) — 0.1.0~0.1.10 각 버전의 변화와 이유(중국어)

단계 목표 P0~P6(연결, 입력, 명령과 파일, UIA, 안전 면, 다중 기계, 전달 가능한 형태)은 모두 끝났다. 손대지 않은 세 가지: 코드 서명, 업데이트 채널, 사용자별 권한 분리.

## 라이선스

MIT — [LICENSE](LICENSE) 참조. 직접 의존성 세 개(`mark3labs/mcp-go`, `golang.org/x/image`, `golang.org/x/sys`)는 각각 MIT / BSD로 MIT 배포와 호환된다. 저장소에는 소스만 올리고, 빌드된 exe는 [Releases](https://github.com/Showoot/remote-win-mcp/releases)에 첨부한다.
