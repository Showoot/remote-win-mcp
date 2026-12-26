# remote-win-mcp

Faça um agente de IA controlar outra máquina Windows na sua rede local como se fosse a dele.

Na máquina alvo roda um único exe que serve MCP sobre **Streamable HTTP**; o agente na máquina de controle se conecta direto a ele como cliente MCP remoto. O transporte `stdio` do MCP só vale dentro da mesma máquina — atravessar a rede exige HTTP, e é exatamente essa a razão do projeto.

```
Máquina A (controle)                    Máquina B (alvo)
┌──────────────────────┐  HTTP + Bearer ┌──────────────────────┐
│ AI Agent             │───────────────▶│ remote-win-node      │──▶ tela / entrada / janelas
│ (cliente MCP remoto) │    /mcp        │ .exe (arquivo único) │──▶ árvore de controles / comandos / arquivos
└──────────────────────┘                └──────────────────────┘
                                        barra «IA no comando» + tecla de parada que o agente não pode pressionar
```

[English](README.md) · [简体中文](README.zh-CN.md) · [日本語](README.ja-JP.md) · [한국어](README.ko-KR.md) · [Русский](README.ru-RU.md) · [Español](README.es-ES.md) · [Português](README.pt-BR.md) · [Deutsch](README.de-DE.md) · [Français](README.fr-FR.md)

> Este arquivo é a tradução de [README.md](README.md) (a versão em inglês). Em caso de divergência, vale a versão em inglês. As páginas de `docs/` estão em inglês.
> O CHANGELOG está, por ora, só em chinês.

- **Versão**: 0.1.10 · [Releases traz o exe compilado](https://github.com/Showoot/remote-win-mcp/releases/tag/v0.1.10) (11 MB, sem dependências de DLL, sem assinatura de código)
- **Máquina alvo**: Windows x64, zero dependências em tempo de execução
- **Lado do controle**: qualquer cliente com MCP remoto (os exemplos usam `qoderclicn`)
- **Licença**: [MIT](LICENSE)

## O que faz

34 ferramentas MCP e 2 endpoints HTTP de streaming, ligados por grupo de capacidade.

| Grupo | Padrão | Cobre |
|---|---|---|
| `screen` | ligado | Capturas de tela (monitor específico / região / escala / PNG-JPEG), estado de displays e da sessão de desktop |
| `input` | ligado | Mover, clicar, arrastar, rolar, digitação de CJK e emojis, combinações de teclas, posição do cursor |
| `window` | ligado | Listar janelas, trazer para frente, mover e redimensionar, minimizar/restaurar, fechar, esperar uma janela |
| `power` | ligado | Impede desligamento de tela e suspensão |
| `uia` | ligado | Ler a árvore de controles e clicar / ler / escrever / esperar por semântica — sem roubar foco e sem mover o mouse |
| `exec` | **desligado** | Linha de comando livre (cmd / powershell / direct) mais tarefas em segundo plano; no timeout mata a árvore de processos inteira com job object |
| `fs` | **desligado** | Leitura e escrita em qualquer caminho absoluto, listagem, exclusão (na lixeira por padrão); arquivos grandes passam pelos endpoints de streaming `/files/get` e `/files/upload` |

Há ainda uma camada do lado do operador que o agente não desfaz: a barra indicadora na área de trabalho, uma tecla global de parada de emergência, o desligamento duro de ferramentas individuais e o log de auditoria.

Argumentos e retorno de cada ferramenta: [docs/tools.md](docs/tools.md). Todas as opções com seus padrões: [docs/flags.md](docs/flags.md).

## Stack

| Camada | Escolha | Por quê |
|---|---|---|
| Linguagem | Go 1.27, sem cgo | Gera um exe único sem DLL: copia na máquina alvo e roda |
| Transporte | Streamable HTTP | `stdio` só funciona na mesma máquina; atravessar a rede pede HTTP |
| MCP | `github.com/mark3labs/mcp-go` v1.7.0 | A única dependência de protocolo |
| Tela / entrada / janelas / energia | `golang.org/x/sys` + syscalls diretos | Tudo vai direto ao Win32, sem wrappers de terceiros |
| Árvore de controles | Bindings manuais das vtables COM do UI Automation | go-ole ou um shim cgo quebraria o "exe único, zero dependências" |
| Imagem | `golang.org/x/image` | Qualidade JPEG e escalonamento |
| Scripts de verificação e build | Python 3 (só padrão), PowerShell 5.1 | Não participam da execução |

## Rodando em 60 segundos

Máquina alvo (B):

```bat
remote-win-node.exe token > token.txt
set /p REMOTE_WIN_MCP_TOKEN=<token.txt
remote-win-node.exe serve --listen 0.0.0.0:8765 --allow-ips 192.0.2.11
```

O token vai em variável de ambiente, não em `--token`: argumentos de linha de comando ficam visíveis na lista de processos para qualquer usuário local. Em `--allow-ips` coloque o endereço da máquina de controle — não abra para qualquer origem.

Máquina de controle (A):

```bash
qoderclicn mcp add-json remote-win-b \
  '{"type":"http","url":"http://192.0.2.22:8765/mcp","headers":{"Authorization":"Bearer <TOKEN>"}}' \
  --scope local
```

Rode `/mcp reload` na sessão para aplicar e `/mcp` para ver o estado.

**A única premissa rígida**: o node precisa rodar numa **sessão de login interativa desbloqueada**, como o usuário daquela sessão. Com conta de serviço ou na sessão 0 a porta atende e o handshake passa, mas as capturas saem pretas e o `SendInput` não faz nada silenciosamente — `health` expõe isso nos campos `input_desktop` e `same_session`.

Regras de firewall, instalação como node residente que sobe no login, outros formatos de configuração do cliente e como nomear e orquestrar várias máquinas: [docs/deploy.md](docs/deploy.md).

## Build

```powershell
powershell -ExecutionPolicy Bypass -File scripts\build.ps1 -Version 0.1.10
```

Só precisa de Go. O script roda gofmt → vet → a suíte completa de testes → build → **pede ao artefato que declare a própria versão** e sai com código diferente de zero se alguma etapa falhar. `-Version` não tem padrão de propósito, e os falsos positivos conhecidos do vet ficam registrados como "arquivo + quantidade". A justificativa, o build manual e a entrega de um exe novo a um node em execução: [docs/build.md](docs/build.md).

Para conferir um exe já instalado numa máquina:

```bat
remote-win-node.exe version --json
```

## Já vem fechado

| Opção | Padrão | O que bloqueia |
|---|---|---|
| `--enable` | `screen,input,window,power,uia` | `exec` e `fs` vêm desligadas; a lista substitui, não acrescenta |
| `--confirm-tools` | `close_window,run_command,delete_file` | Essas três exigem `confirm=true` em toda chamada |
| `--token` | obrigatório | Endereço não loopback + token vazio → recusa subir |
| `--allow-ips` / `--allowed-hosts` | sem limite / sem checagem | Lista branca de IP de origem e proteção contra DNS rebinding; vale apertar as duas para a máquina de controle |
| `--rps` | 20 | Requisições por segundo por IP de origem |
| `--indicator` + `--indicator-hotkey` | ligado / `ctrl+alt+f9` | Uma barra "IA no comando" na área de trabalho; a tecla é uma parada que o agente não consegue pressionar |
| `--yield-seconds` | 3 | Com alguém usando a máquina, a injeção cede a vez em vez de disputar |
| `--deny-tools` | vazio | Desativa ferramentas individuais de forma dura — mais firme que `--enable` |

O que não coube na tabela (limites `--uia-*`, auditoria, TLS, retenção de logs de job) está em [docs/flags.md](docs/flags.md).

## Verificação

```bash
python scripts/smoke.py --url http://192.0.2.22:8765 --token-file build/token-node.txt   # conectividade em sete passos
python scripts/smoke.py --p2 --p2-dir D:\temp\p2tmp                                     # comandos e arquivos
python scripts/smoke.py --p1 --inject --consent --scratch --scratch-on-node             # injeção (só na própria janela de teste)
python scripts/verify_rejections.py --url http://192.0.2.22:8765 --token-file build/token-node.txt
python scripts/fleet.py status                                                          # varredura de várias máquinas
python scripts/check_docs.py                                                            # consistência das nove páginas iniciais
```

Token sempre por `--token-file`: passar o literal em `--token` deixa o valor na lista de processos e no histórico do shell. O que cada etapa realmente afirma, e por que entre máquinas é preciso somar `--scratch-on-node`, está em [docs/verify.md](docs/verify.md).

## Limites conhecidos

Os três que mais importam:

- Ao ligar `exec` + `fs`, esta máquina **vira** um shell remoto com leitura e escrita de todo o disco para quem tem o token. Não há sandbox. As fronteiras são o token, o `--allow-ips`, a auditoria e o `--confirm-tools` — `run_command` é linha de comando livre e executa as destrutivas também.
- Com a tela bloqueada ou no desktop seguro do UAC não há captura nem entrada. Não existe contorno em modo usuário: alguém precisa desbloquear.
- As ações semânticas do UIA não passam pela janela em primeiro plano e por isso **contornam** a guarda de foco de "a entrada só cai no primeiro plano". O `id` pertence à captura que o gerou — não misture ids de duas leituras.

Conteúdo que não é capturável (DRM), as três origens de `window_not_found`, por que excluir para a lixeira falha em unidades de rede, a barra indicadora pode ficar coberta… os mais de 30 itens estão em [docs/limits.md](docs/limits.md).

## Estrutura do repositório

```
main.go                 ponto de entrada do node, subcomandos e opções
internal/node           HTTP e MCP, autenticação, portões de capacidade, auditoria, guardas de argumento
internal/winshot        capturas de tela (dois caminhos GDI)
internal/wininput       teclado/mouse com SendInput, área de transferência, cursor
internal/winwin         enumeração e manipulação de janelas
internal/winproc        execução de comandos + job object para matar a árvore de processos
internal/winfs          ferramentas de arquivo e normalização de caminhos
internal/winui          bindings COM vtable do UIA, árvore de controles e camada de ações
internal/winsafe        barra indicadora, tecla global, estado de pausa
internal/imgout         codificação e escalonamento de imagem
scripts/                build / install-node / uninstall-node / smoke / fleet / verify_* / push-node
docs/                   referência (build, deploy, tools, flags, verify, limits) — inglês
docs/zh-CN/             os seis volumes em chinês
```

## Documentação

Seis volumes:

- [docs/build.md](docs/build.md) — ambiente de desenvolvimento, build, auto-relato de versão, entrega a um node ativo
- [docs/deploy.md](docs/deploy.md) — subir o node, instalar como residente, configurar o lado do controle, orquestrar várias máquinas
- [docs/tools.md](docs/tools.md) — tabela completa de ferramentas, quando usar UIA, correção de nomes de argumento, cessão e guardas de foco, indicador e kill switch
- [docs/flags.md](docs/flags.md) — tabela completa de opções
- [docs/verify.md](docs/verify.md) — a matriz ponta a ponta e o que cada asserção prova
- [docs/limits.md](docs/limits.md) — limites conhecidos
- Os seis volumes em chinês: [docs/zh-CN/](docs/zh-CN/build.md)
- [CHANGELOG.md](CHANGELOG.md) — o que mudou e por quê em 0.1.0–0.1.10 (chinês)

Os marcos P0–P6 (link, entrada, comandos e arquivos, UIA, superfície de segurança, várias máquinas, produto entregável) estão concluídos. Três itens seguem fora de escopo: assinatura de código, canal de atualização e separação de permissões por usuário.

## Licença

MIT — veja [LICENSE](LICENSE). As três dependências diretas (`mark3labs/mcp-go`, `golang.org/x/image`, `golang.org/x/sys`) são MIT / BSD, compatíveis com distribuição sob MIT. O repositório publica somente o código-fonte; os exe compilados vão anexados nos [Releases](https://github.com/Showoot/remote-win-mcp/releases).
