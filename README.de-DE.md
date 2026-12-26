# remote-win-mcp

Ein KI-Agent steuert einen weiteren Windows-Rechner im LAN genauso wie diesen hier.

Auf dem Zielrechner läuft eine einzelne exe, die MCP über **Streamable HTTP** anbietet; der Agent auf dem Steuerrechner verbindet sich direkt als entfernter MCP-Client. Der `stdio`-Transport von MCP gilt nur innerhalb einer Maschine — über Netz muss HTTP her, und genau dafür existiert dieses Projekt.

```
Rechner A (Steuerung)                      Rechner B (Ziel)
┌─────────────────────────┐  HTTP + Bearer ┌───────────────────┐
│ AI Agent                │───────────────▶│ remote-win-node   │──▶ Bildschirm / Eingabe / Fenster
│ (entfernter MCP-Client) │    /mcp        │ .exe (eine Datei) │──▶ Control-Tree / Befehle / Dateien
└─────────────────────────┘                └───────────────────┘
                                           Balken „AI steuert“ + Nothalt-Hotkey, den kein Agent drücken kann
```

[English](README.md) · [简体中文](README.zh-CN.md) · [日本語](README.ja-JP.md) · [한국어](README.ko-KR.md) · [Русский](README.ru-RU.md) · [Español](README.es-ES.md) · [Português](README.pt-BR.md) · [Deutsch](README.de-DE.md) · [Français](README.fr-FR.md)

> Diese Datei ist eine Übersetzung von [README.md](README.md) (der englischen Fassung). Bei Abweichungen gilt die englische Fassung. Die Seiten unter `docs/` sind auf Englisch.
> Das CHANGELOG gibt es bisher nur auf Chinesisch.

- **Version**: 0.1.10 · [Releases enthält die gebaute exe](https://github.com/Showoot/remote-win-mcp/releases/tag/v0.1.10) (11 MB, keine DLL-Abhängigkeiten, nicht signiert)
- **Zielrechner**: Windows x64, keine Laufzeit-Abhängigkeiten
- **Steuerseite**: jeder Client, der entferntes MCP supportet (Beispiele nutzen `qoderclicn`)
- **Lizenz**: [MIT](LICENSE)

## Was es kann

34 MCP-Tools und 2 Streaming-HTTP-Endpunkte, schaltbar nach Fähigkeitsgruppen.

| Gruppe | Standard | Abdeckung |
|---|---|---|
| `screen` | an | Screenshots (bestimmter Monitor / Bereich / Skalierung / PNG-JPEG), Zustand von Displays und Desktop-Sitzung |
| `input` | an | Bewegen, Klicken, Ziehen, Scrollen, Eingabe von CJK und Emojis, Tastenkombinationen, Cursorposition |
| `window` | an | Fenster auflisten, in den Vordergrund, verschieben und skalieren, minimieren/wiederherstellen, schließen, auf ein Fenster warten |
| `power` | an | Verhindert Displayschlaf und Ruhezustand |
| `uia` | an | Control-Baum lesen, Klick / Wert lesen / Wert setzen / Warten über Semantik — ohne Fokusdiebstahl, ohne Mausbewegung |
| `exec` | **aus** | Freie Kommandozeile (cmd / powershell / direct) plus Hintergrundaufgaben; Timeout tötet per job object den gesamten Prozessbaum |
| `fs` | **aus** | Lesen und Schreiben überall auf der Platte, Verzeichnisse listen, Löschen (standardmäßig in den Papierkorb); große Dateien laufen über die Streaming-Endpunkte `/files/get` und `/files/upload` |

Daneben gibt es eine Betreiber-Ebene, die der Agent nicht ausstellen kann: der Balken auf dem Desktop, ein globaler Hotkey als Not-Aus, das harte Abschalten einzelner Tools und das Audit-Protokoll.

Argumente und Rückgaben je Tool: [docs/tools.md](docs/tools.md). Alle Schalter mit ihren Standardwerten: [docs/flags.md](docs/flags.md).

## Technik-Stack

| Ebene | Wahl | Warum |
|---|---|---|
| Sprache | Go 1.27, ohne cgo | Erzeugt eine einzelne exe ohne DLL: hin-copyen und laufen lassen |
| Transport | Streamable HTTP | `stdio` kann nur dieselbe Maschine; übers Netz braucht es HTTP |
| MCP | `github.com/mark3labs/mcp-go` v1.7.0 | Die einzige Protokoll-Abhängigkeit |
| Bildschirm / Eingabe / Fenster / Energie | `golang.org/x/sys` + direkte syscalls | Alles geht direkt an Win32, kein Fremd-Wrapper |
| Control-Baum | Handgeschriebene COM-Vtable-Bindings für UI Automation | go-ole oder ein cgo-Shim würden „eine exe, null Abhängigkeiten“ brechen |
| Bilder | `golang.org/x/image` | JPEG-Qualität und Skalierung |
| Verify- und Build-Skripte | Python 3 (nur Standardbibliothek), PowerShell 5.1 | Nicht Teil der Laufzeit |

## Start in 60 Sekunden

Zielrechner (B):

```bat
remote-win-node.exe token > token.txt
set /p REMOTE_WIN_MCP_TOKEN=<token.txt
remote-win-node.exe serve --listen 0.0.0.0:8765 --allow-ips 192.0.2.11
```

Das Token kommt als Umgebungsvariable statt als `--token`: Kommandozeilen-Argumente bleiben in der Prozessliste für jeden lokalen Nutzer lesbar. Bei `--allow-ips` die Adresse des Steuerrechners eintragen, nicht auf beliebige Herkunft aufmachen.

Steuerrechner (A):

```bash
qoderclicn mcp add-json remote-win-b \
  '{"type":"http","url":"http://192.0.2.22:8765/mcp","headers":{"Authorization":"Bearer <TOKEN>"}}' \
  --scope local
```

In der Sitzung mit `/mcp reload` aktivieren, Status mit `/mcp` prüfen.

**Die einzige harte Voraussetzung**: Der Node muss in einer **entsperrten interaktiven Angemeldetesitzung** laufen, als genau dieser angemeldete Benutzer. Unter einem Dienstkonto oder in Sitzung 0 antwortet der Port und der Handshake gelingt, aber Screenshots sind schwarz und `SendInput` wirkt lautlos nicht — `health` zeigt das gezielt über `input_desktop` und `same_session`.

Firewall-Freigaben, Installation als Dauerläufer, der beim Anmelden startet, andere Varianten der Client-Konfiguration, und wie man mehrere Rechner benennt und orchestriert: [docs/deploy.md](docs/deploy.md).

## Bauen

```powershell
powershell -ExecutionPolicy Bypass -File scripts\build.ps1 -Version 0.1.10
```

Man braucht nur Go. Das Skript läuft gofmt → vet → komplette Tests → Build → **das Artefakt meldet seine eigene Version**, und bricht bei jedem Fehlschlag mit von null verschiedenem Code ab. `-Version` hat bewusst keinen Standardwert, und bekannte vet-Falschmeldungen sind als „Datei + Anzahl“ registriert. Begründung, manueller Build und das Nachliefern einer neuen exe an einen laufenden Node: [docs/build.md](docs/build.md).

Eine bereits installierte exe prüfen:

```bat
remote-win-node.exe version --json
```

## Standardmäßig eng

| Schalter | Standard | Bremst |
|---|---|---|
| `--enable` | `screen,input,window,power,uia` | `exec` und `fs` sind standardmäßig aus; die Liste ersetzt, statt zu ergänzen |
| `--confirm-tools` | `close_window,run_command,delete_file` | Diese drei verlangen bei jedem Aufruf `confirm=true` |
| `--token` | Pflicht | Nicht-Loopback-Adresse + leeres Token → Start verweigert |
| `--allow-ips` / `--allowed-hosts` | unbeschränkt / ungeprüft | Allowlist für Quell-IPs und Schutz vor DNS-Rebinding; beides auf den Steuerrechner verengen |
| `--rps` | 20 | Anfragen pro Sekunde pro Quell-IP |
| `--indicator` + `--indicator-hotkey` | an / `ctrl+alt+f9` | Ein Balken „AI steuert“ auf dem Desktop; der Hotkey ist ein Not-Aus, den der Agent nicht drücken kann |
| `--yield-seconds` | 3 | Wenn ein Mensch die Maschine benutzt, weicht die Eingabe aus statt zu konkurrieren |
| `--deny-tools` | leer | Hartes Abschalten einzelner Tools — härter als `--enable` |

Was nicht in die Tabelle passt (`--uia-*`-Grenzen, Audit, TLS, Aufbewahrung der job-Protokolle): [docs/flags.md](docs/flags.md).

## Verifikation

```bash
python scripts/smoke.py --url http://192.0.2.22:8765 --token-file build/token-node.txt   # Verbindung in sieben Schritten
python scripts/smoke.py --p2 --p2-dir D:\temp\p2tmp                                     # Befehle und Dateien
python scripts/smoke.py --p1 --inject --consent --scratch --scratch-on-node             # Eingabe-Injektion (nur eigenes Zielfenster)
python scripts/verify_rejections.py --url http://192.0.2.22:8765 --token-file build/token-node.txt
python scripts/fleet.py status                                                          # Mehrrechner-Rundgang
python scripts/check_docs.py                                                            # Konsistenz der neun Startseiten
```

Tokens immer über `--token-file`: ein Literal bei `--token` landet in der Prozessliste und im shell-Verlauf. Was jede Stufe wirklich zusichert und warum über Netz zusätzlich `--scratch-on-node` nötig ist: [docs/verify.md](docs/verify.md).

## Bekannte Grenzen

Die drei wichtigsten:

- Nach `exec` + `fs` eingeschaltet, ist diese Maschine für den Token-Inhaber **ein fernes Shell mit vollem Plattenzugriff**. Keine Sandbox. Die Grenzen sind Token, `--allow-ips`, Audit und `--confirm-tools` — `run_command` ist eine freie Kommandozeile und führt auch die zerstörerischen aus.
- Hinter Sperrbildschirm und dem sicheren UAC-Desktop gibt es weder Bild noch Eingabe. Einen Umweg im User-Mode existiert nicht; jemand muss entsperren.
- Die semantischen UIA-Aktionen laufen nicht über das Vordergrundfenster und **umgehen** damit die Fokus-Garde „Eingaben landen nur im Vordergrund“. Die `id` stammt aus dem Snapshot, der sie erzeugt hat — keine ids aus zwei Lesungen mischen.

Nicht erfassbare Inhalte (DRM), die drei Ursachen von `window_not_found`, warum Papierkorb-Löschen auf Netzlaufwerken scheitert, dass der Balken überdeckt werden kann — alle gut 30 Punkte: [docs/limits.md](docs/limits.md).

## Aufbau des Repositories

```
main.go                 Einstieg des Nodes, Unterbefehle und Schalter
internal/node           HTTP und MCP, Authentifizierung, Fähigkeits-Gates, Audit, Argument-Absicherung
internal/winshot        Screenshots (zwei GDI-Pfade)
internal/wininput       SendInput-Tastatur/Maus, Zwischenablage, Cursor
internal/winwin         Fenster-Aufzählung und -Manipulation
internal/winproc        Befehlsausführung + job object für den Prozessbaum-Kill
internal/winfs          Datei-Tools und Pfad-Normalisierung
internal/winui          UIA-COM-Vtable-Bindings, Control-Baum und Aktionsebene
internal/winsafe        Desktop-Balken, globaler Hotkey, Pause-Zustand
internal/imgout         Bild-Kodierung und Skalierung
scripts/                build / install-node / uninstall-node / smoke / fleet / verify_* / push-node
docs/                   Referenz (build, deploy, tools, flags, verify, limits) — Englisch
docs/zh-CN/             dieselben sechs Seiten auf Chinesisch
```

## Dokumentation

Sechs Bände:

- [docs/build.md](docs/build.md) — Entwicklungsumgebung, Bauen, Versions-Selbstauskunft, Nachliefern an einen laufenden Node
- [docs/deploy.md](docs/deploy.md) — Node starten, als Dauerbetrieb installieren, Steuerseite konfigurieren, mehrere Rechner orchestrieren
- [docs/tools.md](docs/tools.md) — vollständige Tool-Tabelle, wann UIA passt, Korrektur von Argument-Namen, Ausweichen und Fokus-Garde, Balken und Kill-Switch
- [docs/flags.md](docs/flags.md) — vollständige Schalter-Tabelle
- [docs/verify.md](docs/verify.md) — die Ende-zu-Ende-Matrix und was jede Zusicherung belegt
- [docs/limits.md](docs/limits.md) — bekannte Grenzen
- dieselben sechs Seiten auf Chinesisch: [docs/zh-CN/](docs/zh-CN/build.md)
- [CHANGELOG.md](CHANGELOG.md) — was sich in 0.1.0–0.1.10 änderte und warum (Chinesisch)

Die Meilensteine P0–P6 (Verbindung, Eingabe, Befehle und Dateien, UIA, Sicherheitsfläche, mehrere Rechner, lieferbarer Zustand) sind erledigt. Drei Themen bleiben außen vor: Code-Signierung, Update-Kanal, Rechte-Trennung pro Benutzer.

## Lizenz

MIT — siehe [LICENSE](LICENSE). Die drei direkten Abhängigkeiten (`mark3labs/mcp-go`, `golang.org/x/image`, `golang.org/x/sys`) stehen unter MIT / BSD und sind mit MIT-Distribution verträglich. Das Repository enthält nur Quellcode; gebaute exe hängen bei [Releases](https://github.com/Showoot/remote-win-mcp/releases).
