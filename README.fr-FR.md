# remote-win-mcp

Faites piloter une autre machine Windows du réseau local par un agent IA, exactement comme la sienne.

Sur la machine cible tourne un unique exe qui sert MCP en **Streamable HTTP** ; l'agent de la machine de contrôle s'y connecte directement comme client MCP distant. Le transport `stdio` de MCP ne vaut qu'à l'intérieur d'une machine — traverser le réseau exige HTTP, et c'est tout le propos de ce projet.

```
Machine A (contrôle)                    Machine B (cible)
┌──────────────────────┐  HTTP + Bearer ┌───────────────────────┐
│ AI Agent             │───────────────▶│ remote-win-node       │──▶ écran / saisie / fenêtres
│ (client MCP distant) │    /mcp        │ .exe (fichier unique) │──▶ arbre de contrôles / commandes / fichiers
└──────────────────────┘                └───────────────────────┘
                                        barre « IA aux commandes » + touche d'arrêt qu'aucun agent ne peut presser
```

[English](README.md) · [简体中文](README.zh-CN.md) · [日本語](README.ja-JP.md) · [한국어](README.ko-KR.md) · [Русский](README.ru-RU.md) · [Español](README.es-ES.md) · [Português](README.pt-BR.md) · [Deutsch](README.de-DE.md) · [Français](README.fr-FR.md)

> Ce fichier est une traduction de [README.md](README.md) (la version anglaise). En cas de divergence, la version anglaise fait foi. Les pages de `docs/` sont en anglais.
> Le CHANGELOG n'existe pour l'instant qu'en chinois.

- **Version** : 0.1.10 · [Releases contient l'exe compilée](https://github.com/Showoot/remote-win-mcp/releases/tag/v0.1.10) (11 Mo, aucune dépendance DLL, non signée)
- **Machine cible** : Windows x64, zéro dépendance à l'exécution
- **Côté contrôle** : tout client acceptant MCP à distance (les exemples utilisent `qoderclicn`)
- **Licence** : [MIT](LICENSE)

## Ce que ça fait

34 outils MCP et 2 points de terminaison HTTP en flux, activés par groupe de capacités.

| Groupe | Par défaut | Couvre |
|---|---|---|
| `screen` | activé | Captures d'écran (moniteur choisi / zone / échelle / PNG-JPEG), état des affichages et de la session de bureau |
| `input` | activé | Déplacement, clic, glisser, molette, saisie CJK et emojis, combinaisons de touches, position du curseur |
| `window` | activé | Lister les fenêtres, passer au premier plan, déplacer et redimensionner, réduire/restaurer, fermer, attendre une fenêtre |
| `power` | activé | Empêche la veille de l'écran et la mise en sommeil |
| `uia` | activé | Lecture de l'arbre de contrôles, clic / lecture / écriture / attente par sémantique — sans voler le focus ni bouger la souris |
| `exec` | **désactivé** | Ligne de commande libre (cmd / powershell / direct) plus tâches en arrière-plan ; au délai dépassé, tue tout l'arbre de processus via un job object |
| `fs` | **désactivé** | Lecture et écriture sur n'importe quel chemin absolu, listage, suppression (corbeille par défaut) ; les gros fichiers passent par les points de terminaison en flux `/files/get` et `/files/upload` |

S'y ajoute une couche opérateur que l'agent ne peut pas annuler : le bandeau sur le bureau, une touche globale d'arrêt d'urgence, la coupure dure d'un outil et le journal d'audit.

Paramètres et retours outil par outil : [docs/tools.md](docs/tools.md). Tous les commutateurs et leurs valeurs par défaut : [docs/flags.md](docs/flags.md).

## Stack technique

| Couche | Choix | Pourquoi |
|---|---|---|
| Langage | Go 1.27, sans cgo | Produit un exe unique sans DLL : on le copie sur la cible et ça tourne |
| Transport | Streamable HTTP | `stdio` ne marche qu'en local, traverser le réseau demande HTTP |
| MCP | `github.com/mark3labs/mcp-go` v1.7.0 | La seule dépendance au protocole |
| Écran / saisie / fenêtres / alimentation | `golang.org/x/sys` + appels système directs | Tout passe par Win32, sans encapsulation tierce |
| Arbre de contrôles | Liaisons COM vtable UI Automation écrites à la main | go-ole ou un shim cgo casseraient « exe unique, zéro dépendance » |
| Image | `golang.org/x/image` | Qualité JPEG et redimensionnement |
| Scripts de vérification et de build | Python 3 (stdlib seule), PowerShell 5.1 | N'interviennent pas à l'exécution |

## Démarrage en 60 secondes

Machine cible (B) :

```bat
remote-win-node.exe token > token.txt
set /p REMOTE_WIN_MCP_TOKEN=<token.txt
remote-win-node.exe serve --listen 0.0.0.0:8765 --allow-ips 192.0.2.11
```

Le jeton passe par variable d'environnement et non par `--token` : les arguments de ligne de commande restent lisibles dans la liste des processus par n'importe quel utilisateur local. Renseignez l'adresse de la machine de contrôle dans `--allow-ips` ; ne l'ouvrez pas à n'importe quelle origine.

Machine de contrôle (A) :

```bash
qoderclicn mcp add-json remote-win-b \
  '{"type":"http","url":"http://192.0.2.22:8765/mcp","headers":{"Authorization":"Bearer <TOKEN>"}}' \
  --scope local
```

Appliquez avec `/mcp reload` dans la session, et vérifiez l'état avec `/mcp`.

**La seule contrainte absolue** : le nœud doit tourner dans une **session d'ouverture de session interactive déverrouillée**, sous l'utilisateur connecté. Sous un compte de service ou en session 0, le port répond et la poignée de main réussit, mais les captures sont noires et `SendInput` n'agit pas silencieusement — `health` expose précisément cela via `input_desktop` et `same_session`.

Règles de pare-feu, installation en nœud permanent lancé à l'ouverture de session, autres formes de configuration client, nommage et orchestration de plusieurs machines : [docs/deploy.md](docs/deploy.md).

## Compilation

```powershell
powershell -ExecutionPolicy Bypass -File scripts\build.ps1 -Version 0.1.10
```

Seul Go est nécessaire. Le script enchaîne gofmt → vet → la suite de tests complète → build → **l'artefact déclare lui-même sa version**, et sort en code non nul au moindre échec. `-Version` n'a volontairement pas de valeur par défaut, et les faux positifs connus de vet sont consignés sous forme « fichier + nombre ». La justification, le build manuel et la livraison d'un nouvel exe à un nœud en cours d'exécution : [docs/build.md](docs/build.md).

Contrôler un exe déjà installé sur une machine :

```bat
remote-win-node.exe version --json
```

## Déjà verrouillé

| Commutateur | Par défaut | Ce qu'il bloque |
|---|---|---|
| `--enable` | `screen,input,window,power,uia` | `exec` et `fs` sont éteintes par défaut ; la liste remplace, elle n'ajoute pas |
| `--confirm-tools` | `close_window,run_command,delete_file` | Ces trois-là exigent `confirm=true` à chaque appel |
| `--token` | obligatoire | Adresse non loopback + jeton vide → refus de démarrer |
| `--allow-ips` / `--allowed-hosts` | aucune limite / pas de contrôle | Liste blanche d'IP sources et protection contre le DNS rebinding ; à serrer sur la machine de contrôle |
| `--rps` | 20 | Requêtes par seconde et par IP source |
| `--indicator` + `--indicator-hotkey` | activé / `ctrl+alt+f9` | Un bandeau « IA aux commandes » sur le bureau ; la touche est un arrêt d'urgence que l'agent ne peut pas presser |
| `--yield-seconds` | 3 | Pendant qu'un humain utilise la machine, l'injection s'efface au lieu de passer devant |
| `--deny-tools` | vide | Coupure dure d'outils individuels — plus ferme que `--enable` |

Ce qui ne tient pas dans ce tableau (plafonds `--uia-*`, audit, TLS, conservation des journaux de job) : [docs/flags.md](docs/flags.md).

## Vérification

```bash
python scripts/smoke.py --url http://192.0.2.22:8765 --token-file build/token-node.txt   # connectivité en sept étapes
python scripts/smoke.py --p2 --p2-dir D:\temp\p2tmp                                     # commandes et fichiers
python scripts/smoke.py --p1 --inject --consent --scratch --scratch-on-node             # injection de saisie (sa propre fenêtre témoin)
python scripts/verify_rejections.py --url http://192.0.2.22:8765 --token-file build/token-node.txt
python scripts/fleet.py status                                                          # tournée multi-machines
python scripts/check_docs.py                                                            # cohérence des neuf pages d'accueil
```

Les jetons passent toujours par `--token-file` : la valeur littérale de `--token` reste dans la liste des processus et dans l'historique du shell. Ce que chaque étape affirme réellement, et pourquoi le travers-réseau exige `--scratch-on-node` en plus : [docs/verify.md](docs/verify.md).

## Limites connues

Les trois essentielles :

- Une fois `exec` + `fs` activés, cette machine **est** un shell distant avec lecture et écriture de tout le disque pour qui détient le jeton. Pas de sandbox. Les bornes sont le jeton, `--allow-ips`, l'audit et `--confirm-tools` — `run_command` est une ligne de commande libre, et elle exécute aussi les destructrices.
- Écran verrouillé ou bureau sécurisé UAC : ni capture ni saisie possibles. Aucun contournement en mode utilisateur ; il faut quelqu'un pour déverrouiller.
- Les actions sémantiques d'UIA n'empruntent pas la fenêtre de premier plan et **contournent** donc la garde « la saisie ne tombe que sur le premier plan ». L'`id` vient de l'instantané qui l'a produit ; ne mélangez pas les ids de deux lectures.

Contours inexpugnables (DRM), les trois origines de `window_not_found`, pourquoi la suppression à la corbeille échoue sur les lecteurs réseau, le bandeau peut être recouvert… les 30 et quelques points sont dans [docs/limits.md](docs/limits.md).

## Structure du dépôt

```
main.go                 point d'entrée du nœud, sous-commandes et commutateurs
internal/node           HTTP et MCP, authentification, portails de capacités, audit, garde-fous d'arguments
internal/winshot        captures d'écran (deux chemins GDI)
internal/wininput       clavier/souris via SendInput, presse-papiers, curseur
internal/winwin         énumération et manipulation des fenêtres
internal/winproc        exécution de commandes + job object pour tuer l'arbre de processus
internal/winfs          outils fichiers et normalisation de chemins
internal/winui          liaisons COM vtable d'UIA, arbre de contrôles et couche d'actions
internal/winsafe        bandeau du bureau, touche globale, état de pause
internal/imgout         encodage et redimensionnement d'images
scripts/                build / install-node / uninstall-node / smoke / fleet / verify_* / push-node
docs/                   références (build, deploy, tools, flags, verify, limits) — anglais
docs/zh-CN/             les six mêmes pages en chinois
```

## Documentation

Six fascicules :

- [docs/build.md](docs/build.md) — environnement de développement, compilation, auto-déclaration de version, livraison à un nœud actif
- [docs/deploy.md](docs/deploy.md) — démarrage du nœud, installation permanente, configuration du côté contrôle, orchestration multi-machines
- [docs/tools.md](docs/tools.md) — tableau complet des outils, quand employer UIA, correction des noms de paramètres, effacement et gardes de focus, bandeau et kill switch
- [docs/flags.md](docs/flags.md) — tableau complet des commutateurs
- [docs/verify.md](docs/verify.md) — la matrice de bout en bout et ce que chaque assertion prouve
- [docs/limits.md](docs/limits.md) — limites connues
- les six mêmes pages en chinois : [docs/zh-CN/](docs/zh-CN/build.md)
- [CHANGELOG.md](CHANGELOG.md) — ce qui a changé et pourquoi, de 0.1.0 à 0.1.10 (chinois)

Les jalons P0–P6 (liaison, saisie, commandes et fichiers, UIA, surface de sécurité, multi-machines, livrable) sont bouclés. Trois sujets restent hors périmètre : signature de code, canal de mise à jour, séparation des droits par utilisateur.

## Licence

MIT — voir [LICENSE](LICENSE). Les trois dépendances directes (`mark3labs/mcp-go`, `golang.org/x/image`, `golang.org/x/sys`) sont MIT / BSD, compatibles avec une distribution MIT. Le dépôt ne publie que le code source ; les exes compilées sont jointes aux [Releases](https://github.com/Showoot/remote-win-mcp/releases).
