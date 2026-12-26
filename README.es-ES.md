# remote-win-mcp

Consigue que un agente de IA maneje otro equipo Windows de tu red local igual que maneja este.

En el equipo remoto se ejecuta un solo exe que ofrece MCP sobre **Streamable HTTP**; el agente del equipo de control se conecta directo como cliente MCP remoto. El transporte `stdio` de MCP solo funciona dentro de una máquina — cruzar la red exige HTTP, y esa es exactamente la razón de este proyecto.

```
Máquina A (control)                     Máquina B (objetivo)
┌──────────────────────┐  HTTP + Bearer ┌───────────────────┐
│ AI Agent             │───────────────▶│ remote-win-node   │──▶ pantalla / entrada / ventanas
│ (cliente MCP remoto) │    /mcp        │ .exe (un archivo) │──▶ árbol de controles / comandos / archivos
└──────────────────────┘                └───────────────────┘
                                        barra «IA al mando» + tecla de parada que el agente no puede pulsar
```

[English](README.md) · [简体中文](README.zh-CN.md) · [日本語](README.ja-JP.md) · [한국어](README.ko-KR.md) · [Русский](README.ru-RU.md) · [Español](README.es-ES.md) · [Português](README.pt-BR.md) · [Deutsch](README.de-DE.md) · [Français](README.fr-FR.md)

> Este archivo es una traducción de [README.md](README.md) (la versión en inglés). Si difieren, manda la versión en inglés. Las páginas de `docs/` están en inglés.
> CHANGELOG está por ahora solo en chino.

- **Versión**: 0.1.10 · [Releases incluye el exe compilado](https://github.com/Showoot/remote-win-mcp/releases/tag/v0.1.10) (11 MB, sin dependencias de DLL, sin firma de código)
- **Equipo remoto**: Windows x64, cero dependencias en tiempo de ejecución
- **Lado de control**: cualquier cliente que soporte MCP remoto (los ejemplos usan `qoderclicn`)
- **Licencia**: [MIT](LICENSE)

## Qué hace

34 herramientas MCP y 2 endpoints HTTP de streaming, activables por grupos de capacidades.

| Grupo | Por defecto | Cubre |
|---|---|---|
| `screen` | sí | Capturas (monitor concreto / región / escala / PNG-JPEG), estado de pantallas y de la sesión de escritorio |
| `input` | sí | Mover, clicar, arrastrar, desplazar, escritura de CJK y emojis, combinaciones de teclas, posición del cursor |
| `window` | sí | Listar ventanas, traer a primer plano, mover y redimensionar, minimizar/restaurar, cerrar, esperar una ventana |
| `power` | sí | Impide que la pantalla se apague y que el equipo entre en suspensión |
| `uia` | sí | Leer el árbol de controles y clic / lectura / escritura / espera por semántica — sin robar el foco ni mover el ratón |
| `exec` | **no** | Línea de comandos libre (cmd / powershell / direct) más tareas en segundo plano; al vencer el tiempo mata todo el árbol de procesos con un job object |
| `fs` | **no** | Lectura y escritura en cualquier ruta absoluta, listado, borrado (a la papelera por defecto); los archivos grandes van por los endpoints de streaming `/files/get` y `/files/upload` |

Además hay una capa del lado del operador que el agente no puede deshacer: la barra indicadora en el escritorio, una tecla global de parada de emergencia, el bloqueo duro de herramientas individuales y el registro de auditoría.

Parámetros y respuestas herramienta a herramienta: [docs/tools.md](docs/tools.md). Todas las opciones con su valor por defecto: [docs/flags.md](docs/flags.md).

## Stack técnico

| Capa | Elección | Por qué |
|---|---|---|
| Lenguaje | Go 1.27, sin cgo | Genera un solo exe sin DLL: se copia en el equipo remoto y corre |
| Transporte | Streamable HTTP | `stdio` solo sirve en la misma máquina; cruzar la red pide HTTP |
| MCP | `github.com/mark3labs/mcp-go` v1.7.0 | La única dependencia del protocolo |
| Pantalla / entrada / ventanas / energía | `golang.org/x/sys` + syscalls directos | Todo va directo a Win32, sin envoltorios de terceros |
| Árbol de controles | Enlaces manuales a las vtable COM de UI Automation | go-ole o un shim cgo romperían «un solo exe, cero dependencias» |
| Imagen | `golang.org/x/image` | Calidad JPEG y escalado |
| Scripts de verificación y build | Python 3 (solo estándar), PowerShell 5.1 | No participan en tiempo de ejecución |

## Arranque en 60 segundos

Equipo remoto (B):

```bat
remote-win-node.exe token > token.txt
set /p REMOTE_WIN_MCP_TOKEN=<token.txt
remote-win-node.exe serve --listen 0.0.0.0:8765 --allow-ips 192.0.2.11
```

El token pasa por variable de entorno y no por `--token`: los argumentos de la línea de comandos quedan visibles en la lista de procesos para cualquier usuario local. En `--allow-ips` pon la dirección del equipo de control; no lo abras a cualquier origen.

Equipo de control (A):

```bash
qoderclicn mcp add-json remote-win-b \
  '{"type":"http","url":"http://192.0.2.22:8765/mcp","headers":{"Authorization":"Bearer <TOKEN>"}}' \
  --scope local
```

Aplica con `/mcp reload` dentro de la sesión y revisa el estado con `/mcp`.

**El único requisito duro**: el nodo debe correr en una **sesión de inicio de sesión interactiva desbloqueada**, como ese usuario con sesión abierta. Con una cuenta de servicio o en la sesión 0 el puerto responde y el handshake funciona, pero las capturas salen negras y `SendInput` no hace nada en silencio — `health` destapa justo esto con los campos `input_desktop` y `same_session`.

Reglas del firewall, instalarlo como nodo residente que arranca al iniciar sesión, otras formas de configurar el cliente, y cómo nombrar y orquestar varios equipos: [docs/deploy.md](docs/deploy.md).

## Compilar

```powershell
powershell -ExecutionPolicy Bypass -File scripts\build.ps1 -Version 0.1.10
```

Solo hace falta Go. El script recorre gofmt → vet → la suite completa de tests → build → **pedirle al artefacto que declare su propia versión**, y sale con código distinto de cero si algo falla. `-Version` no tiene valor por defecto a propósito, y los falsos positivos conocidos de vet están registrados como «archivo + cantidad». La justificación, la compilación manual y cómo subir un exe nuevo a un nodo en marcha: [docs/build.md](docs/build.md).

Para comprobar un exe ya instalado en un equipo:

```bat
remote-win-node.exe version --json
```

## Ya viene restringido

| Opción | Por defecto | Qué frena |
|---|---|---|
| `--enable` | `screen,input,window,power,uia` | `exec` y `fs` están apagadas por defecto; la lista reemplaza, no añade |
| `--confirm-tools` | `close_window,run_command,delete_file` | Esas tres exigen `confirm=true` en cada llamada |
| `--token` | obligatorio | Dirección no loopback + token vacío → se niega a arrancar |
| `--allow-ips` / `--allowed-hosts` | sin límite / sin comprobación | Lista blanca de IP de origen y defensa contra DNS rebinding; conviene estrechar ambas al equipo de control |
| `--rps` | 20 | Peticiones por segundo por IP de origen |
| `--indicator` + `--indicator-hotkey` | sí / `ctrl+alt+f9` | Una barra «IA al mando» en el escritorio; la tecla es una parada de emergencia que el agente no puede pulsar |
| `--yield-seconds` | 3 | Si una persona está usando el equipo, la inyección cede el paso en vez de disputarlo |
| `--deny-tools` | vacío | Desactiva herramientas individuales de forma dura — más fuerte que `--enable` |

Lo que no cabe en esa tabla (límites `--uia-*`, auditoría, TLS, retención de logs de job) está en [docs/flags.md](docs/flags.md).

## Verificación

```bash
python scripts/smoke.py --url http://192.0.2.22:8765 --token-file build/token-node.txt   # conectividad en siete pasos
python scripts/smoke.py --p2 --p2-dir D:\temp\p2tmp                                     # comandos y archivos
python scripts/smoke.py --p1 --inject --consent --scratch --scratch-on-node             # inyección (solo su propia ventana de prueba)
python scripts/verify_rejections.py --url http://192.0.2.22:8765 --token-file build/token-node.txt
python scripts/fleet.py status                                                          # barrido de varios equipos
python scripts/check_docs.py                                                            # coherencia de las nueve portadas
```

El token siempre por `--token-file`: pasar el literal con `--token` lo deja en la lista de procesos y en el historial del shell. Qué afirma exactamente cada etapa y por qué entre máquinas hace falta además `--scratch-on-node`: [docs/verify.md](docs/verify.md).

## Límites conocidos

Los tres que más importan:

- Al encender `exec` + `fs`, este equipo **es** una shell remota con lectura y escritura de todo el disco para quien tenga el token. No hay sandbox. Las fronteras son el token, `--allow-ips`, la auditoría y `--confirm-tools`: `run_command` es una línea de comandos libre y ejecuta también las destructivas.
- Con la pantalla bloqueada o en el escritorio seguro de UAC no hay capturas ni entrada posible. No existe rodeo en modo usuario: hace falta alguien que desbloquee.
- Las acciones semánticas de UIA no pasan por la ventana en primer plano, así que **esquivan** la guarda de foco de «la entrada solo cae en el primer plano». El `id` viene de la captura que lo generó; no mezcles ids de dos lecturas.

Contenido que no se puede capturar (DRM), los tres orígenes de `window_not_found`, por qué borrar a la papelera falla en unidades de red, que la barra indicadora quede tapada… los más de 30 puntos están en [docs/limits.md](docs/limits.md).

## Estructura del repositorio

```
main.go                 punto de entrada del nodo, subcomandos y opciones
internal/node           HTTP y MCP, autenticación, puertas de capacidad, auditoría, guardas de argumentos
internal/winshot        capturas de pantalla (dos rutas GDI)
internal/wininput       teclado/ratón con SendInput, portapapeles, cursor
internal/winwin         enumeración y manejo de ventanas
internal/winproc        ejecución de comandos + job object para matar el árbol de procesos
internal/winfs          herramientas de archivos y normalización de rutas
internal/winui          enlaces COM vtable de UIA, árbol de controles y capa de acciones
internal/winsafe        barra indicadora, tecla global, estado de pausa
internal/imgout         codificación y escalado de imágenes
scripts/                build / install-node / uninstall-node / smoke / fleet / verify_* / push-node
docs/                   referencia (build, deploy, tools, flags, verify, limits) — inglés
docs/zh-CN/             los seis volúmenes en chino
```

## Documentación

Seis volúmenes:

- [docs/build.md](docs/build.md) — entorno de desarrollo, compilación, autoinforme de versión, entrega a un nodo activo
- [docs/deploy.md](docs/deploy.md) — arrancar el nodo, dejarlo residente, configurar el lado de control, orquestar varios equipos
- [docs/tools.md](docs/tools.md) — tabla completa de herramientas, cuándo conviene UIA, corrección de nombres de argumentos, cesión y guardas de foco, indicador y kill switch
- [docs/flags.md](docs/flags.md) — tabla completa de opciones
- [docs/verify.md](docs/verify.md) — la matriz de extremo a extremo y qué demuestra cada aserto
- [docs/limits.md](docs/limits.md) — límites conocidos
- Los seis volúmenes en chino: [docs/zh-CN/](docs/zh-CN/build.md)
- [CHANGELOG.md](CHANGELOG.md) — qué cambió y por qué en 0.1.0–0.1.10 (chino)

Los hitos P0–P6 (enlace, entrada, comandos y archivos, UIA, superficie de seguridad, varios equipos, producto entregable) están cerrados. Tres cosas siguen fuera de alcance: firma de código, canal de actualizaciones y separación de permisos por usuario.

## Licencia

MIT — ver [LICENSE](LICENSE). Las tres dependencias directas (`mark3labs/mcp-go`, `golang.org/x/image`, `golang.org/x/sys`) son MIT / BSD, compatibles con distribuir bajo MIT. El repositorio publica solo código fuente; los exe compilados van adjuntos en [Releases](https://github.com/Showoot/remote-win-mcp/releases).
