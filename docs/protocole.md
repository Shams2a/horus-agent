# Contrat agent ↔ Network (v1)

Ce document est la référence commune à l'agent (`horus-agent`, Go) et au backend Network (FastAPI). Toute évolution passe par ici avant d'être codée d'un côté ou de l'autre.

Le cadrage produit vit dans la carte « Monitoring » du board « Fonctionnalités ». Rappel des principes qui contraignent ce contrat :

- l'agent surveille seulement sa machine en v1, sous Linux ;
- toutes les connexions partent de l'agent, Network ne contacte jamais la machine ;
- l'agent n'exécute aucune commande reçue. Il accepte trois demandes, toutes bornées : passer à une version officielle signée et plus récente (§ 7), se désinstaller (§ 7 bis), lire un Uptime Kuma (§ 6 ter). `allow_remote_update` à `false` refuse la première et la dernière ;
- chaque mesure dit quel agent observe et quelle cible, pour accueillir plus tard un mode sonde sans migration.

## 1. Généralités

| Élément | Valeur |
|---|---|
| Adresse de base | `https://networkapi.<domaine>/agent/v1`. La commande d'installation la fournit (`--api-url https://networkapi.<domaine>`), puis l'agent la garde dans sa configuration (`api_url`) |
| Format | JSON en UTF-8, `Content-Type: application/json` |
| Dates | RFC 3339 en UTC, par exemple `2026-11-03T18:42:00Z` |
| Tailles | octets (`*_bytes`), débits en octets par seconde (`*_bps`) |
| Pourcentages | nombre décimal entre 0 et 100 |
| Corps de requête | 1 Mio au plus |
| Identification | en-tête `User-Agent: horus-agent/<version> (linux; <arch>)` sur chaque requête |
| Proxy | l'agent respecte `HTTPS_PROXY` et `NO_PROXY` |

Un champ absent veut dire « non mesuré » (collecteur désactivé ou information indisponible), jamais zéro.

Les erreurs renvoient toujours :

```json
{ "error": { "code": "token_expired", "message": "Le jeton a expiré." } }
```

Le champ `code` est stable et sert au programme. Le champ `message` s'adresse à un humain et peut changer.

## 2. Identité de l'agent

À l'installation, l'agent génère une paire de clés **Ed25519** sur la machine.

- La clé privée reste dans `/var/lib/horus-agent/agent.key` (droits `0600`, propriétaire `horus-agent`). Elle ne quitte jamais la machine.
- La clé publique (32 octets, en base64 standard) est envoyée à l'inscription. Network ne stocke que celle-ci.

### Identifiant de machine

L'agent n'envoie jamais `/etc/machine-id` en clair (systemd le considère comme confidentiel). Il envoie :

```
machine_hash = hex(sha256("horus-agent:" + contenu de /etc/machine-id sans espace ni retour à la ligne))
```

Network s'en sert pour reconnaître une réinstallation sur la même machine. Deux VM clonées ont le même `machine_hash` : c'est attendu, et l'assistant d'installation le signale.

### Signature des requêtes

Toutes les requêtes après l'inscription sont signées. En-têtes :

| En-tête | Contenu |
|---|---|
| `X-Horus-Agent` | identifiant de l'agent (UUID) |
| `X-Horus-Timestamp` | heure d'envoi en millisecondes depuis l'époque Unix |
| `X-Horus-Signature` | base64 standard de la signature Ed25519 du texte canonique |

Texte canonique, lignes séparées par `\n`, sans `\n` final :

```
<MÉTHODE en majuscules>
<chemin complet sans domaine ni paramètres, ex. /agent/v1/report>
<valeur de X-Horus-Timestamp>
<hex minuscule de sha256(corps brut de la requête)>
```

Pour une requête sans corps, on prend le sha256 de la chaîne vide.

Network refuse la requête (`401 signature_invalid`) si :

- la signature ne correspond pas à la clé publique de l'agent ;
- l'horodatage n'est pas strictement supérieur au dernier accepté pour cet agent (protection contre le rejeu). L'agent garantit cette croissance en mémoire : `ts = max(maintenant, dernier_ts + 1)`.

Si la signature est valide mais que l'horodatage s'écarte de plus de 5 minutes de l'heure du serveur, Network répond `401 clock_skew` avec son heure : `{"error": {"code": "clock_skew", "message": "…", "server_time_ms": 1761631920000}}`. Depuis 0.3.1, l'agent en déduit l'écart, corrige ses horodatages (signature et mesures) et renvoie aussitôt la requête. Il refuse un écart de plus de 30 jours, journalise l'écart et l'indique dans sa fiche (`clock_offset_s`, § 5). Une signature invalide ne donne jamais l'heure du serveur.

Depuis 0.3.2, l'agent suit aussi l'en-tête `Date` de chaque réponse à une requête signée : la correction s'ajuste dès que l'écart dépasse 30 secondes et disparaît dès que l'horloge redevient juste, sans attendre un refus. Son dernier horodatage n'est jamais remis en arrière.

Un vecteur de test se trouve en annexe A. Les deux implémentations doivent le valider.

## 3. Inscription

### 3.1 Jeton d'inscription

Il est créé dans l'admin Network par une personne qui a `hnetwork.monitoring.manage`.

- Format : `hn_enr_` suivi de 32 caractères base62.
- Usage unique, valable 1 heure.
- Network stocke uniquement son sha256.
- Il peut porter un projet présélectionné.

La liste des projets proposés à l'installation correspond aux projets de l'organisation sur lesquels **la personne qui a créé le jeton** a le droit d'édition (placer une machine modifie le canvas).

### 3.2 `POST /agent/v1/enroll/preview`

Il vérifie le jeton **sans le consommer**, pour que l'assistant puisse poser ses questions. Ce point d'accès n'est pas signé.

Requête :

```json
{ "token": "hn_enr_…", "machine_hash": "9f2c…" }
```

Réponse `200` :

```json
{
  "org": { "id": "…", "name": "IFCV" },
  "expires_at": "2026-11-03T19:42:00Z",
  "preselected_project": { "id": "…", "name": "Infra IFCV" },
  "projects": [ { "id": "…", "name": "Infra IFCV" }, { "id": "…", "name": "Labo" } ],
  "existing_agent": { "id": "…", "name": "srv-web-01", "last_seen_at": "2026-11-01T08:00:00Z" }
}
```

`preselected_project` et `existing_agent` valent `null` s'il n'y en a pas. `existing_agent` est renseigné quand un agent de la même organisation, non révoqué, a le même `machine_hash`.

### 3.3 `POST /agent/v1/enroll`

Il consomme le jeton. Ce point d'accès n'est pas signé : c'est lui qui enregistre la clé.

Requête :

```json
{
  "token": "hn_enr_…",
  "public_key": "<base64, 32 octets>",
  "machine_hash": "9f2c…",
  "agent_version": "1.0.0",
  "facts": { "…": "voir § 5" },
  "collectors": ["system", "systemd", "docker"],
  "options": {
    "multi_project": false,
    "allow_remote_update": true
  },
  "project_id": "…",
  "replace_agent_id": "…"
}
```

- `collectors` reprend les cases cochées dans l'assistant. Valeurs : `system` (processeur, mémoire, disques, réseau), `systemd`, `docker`, `software` (0.5.0, § 6 quater ; refusé par un Network antérieur à l'inventaire).
- `project_id` est facultatif. Il doit figurer dans la liste du préchargement. Network relie alors l'agent à ce projet, la machine apparaissant dans l'onglet Monitoring du menu Ajouter de ce projet, en attente de placement sur le canvas.
- `replace_agent_id` est facultatif. Il reprend l'agent existant signalé par le préchargement : Network remplace sa clé publique, ses options et sa fiche, et conserve son identifiant et ses liens vers les nœuds.

Réponse `201` :

```json
{
  "agent_id": "…",
  "org": { "id": "…", "name": "IFCV" },
  "report_interval_s": 30,
  "agent_url": "https://network.<domaine>/org/…/agents/…"
}
```

`agent_url` est le lien que l'assistant affiche à la fin.

Erreurs des deux points d'accès :

| Statut | `code` | Cas |
|---|---|---|
| 400 | `invalid_request` | corps mal formé, clé publique invalide, collecteur inconnu |
| 401 | `token_invalid` | jeton inconnu |
| 401 | `token_expired` | jeton expiré |
| 401 | `token_used` | jeton déjà consommé (uniquement sur `enroll`) |
| 403 | `monitoring_not_installed` | l'organisation n'a pas installé l'intégration Monitoring de la Marketplace (le jeton n'est pas consommé) |
| 403 | `agent_quota_reached` | limite d'agents du plan atteinte |
| 403 | `project_not_allowed` | `project_id` absent de la liste autorisée |
| 503 | `service_unavailable` | Network ne peut pas vérifier l'intégration pour le moment, réessayer plus tard |
| 409 | `replace_mismatch` | `replace_agent_id` ne correspond pas au même `machine_hash` ou à la même organisation |

## 4. Envoi des mesures et signal de vie

### `POST /agent/v1/report` (signé)

L'agent l'appelle toutes les `report_interval_s` secondes (30 par défaut). Chaque appel compte comme un signal de vie, même sans mesure.

Requête :

```json
{
  "agent_version": "1.0.0",
  "sent_at": "2026-11-03T18:42:30Z",
  "facts": { "…": "voir § 5, seulement si elle a changé" },
  "samples": [
    {
      "target": { "kind": "self" },
      "ts": "2026-11-03T18:42:00Z",
      "metrics": { "…": "voir § 6" }
    }
  ]
}
```

- `facts` n'est envoyé qu'au premier envoi après le démarrage, quand la fiche change, et au moins une fois par heure.
- L'agent relève les mesures toutes les 60 secondes. Un envoi contient donc en général zéro ou une mesure.
- **Mise en tampon** : tant qu'un envoi échoue, l'agent garde ses mesures en mémoire, sur 24 heures au plus (au-delà, il supprime les plus anciennes). Au retour du réseau, il les renvoie par paquets de 500 mesures au plus, dans l'ordre chronologique.
- `target.kind` vaut `self` pour la machine de l'agent, ou `uptime_kuma` pour les sondes d'un Uptime Kuma (§ 6 bis). Network ignore une cible qu'il ne connaît pas. Le mode sonde ajoutera par exemple `{ "kind": "host", "address": "10.0.0.5" }`.
- Network ignore une mesure dont `ts` est postérieur de plus de 5 minutes à l'heure du serveur, ou antérieur de plus de 7 jours. Le reste de l'envoi est accepté.

Réponse `200` :

```json
{
  "server_time": "2026-11-03T18:42:30Z",
  "report_interval_s": 30,
  "update": { "version": "1.1.0" },
  "uninstall": false,
  "uptime_kuma": null,
  "software_hash": null
}
```

- `report_interval_s` permet à Network de ralentir un agent. L'agent applique la nouvelle valeur, bornée entre 15 et 300 secondes.
- `update` vaut `null`, sauf si quelqu'un a demandé une mise à jour dans l'admin **et** si l'agent l'autorise (`allow_remote_update`). Il ne contient qu'un numéro de version (voir § 7).
- `uninstall` vaut `true` quand un admin a demandé la désinstallation depuis Network (voir § 7 bis). Absent : `false`. Network ne le demande qu'aux agents qui annoncent la capacité `remote_uninstall`.
- `software_hash` : empreinte du relevé des logiciels que Network possède, `null` s'il n'en a pas (§ 6 quater). Absent : Network ne connaît pas l'inventaire.

Erreurs :

| Statut | `code` | Réaction de l'agent |
|---|---|---|
| 400 | `invalid_request` | il journalise, abandonne cet envoi et ses mesures, et continue |
| 401 | `signature_invalid` | il journalise et réessaie avec un délai croissant. Il ne relance pas l'inscription tout seul |
| 401 | `clock_skew` | il corrige son horloge d'après `server_time_ms` et renvoie une fois (§ 2) |
| 410 | `agent_revoked` | il arrête d'envoyer, journalise « agent révoqué depuis Network » et quitte avec le code 78, qui empêche systemd de le relancer (§ 8) |
| 413 | `payload_too_large` | il divise le paquet et réessaie |
| 429 | `rate_limited` | plus de 30 envois en une minute pour cet agent (`Retry-After: 30`). Il réessaie comme pour un 5xx |
| 429 ou 5xx | — | il réessaie avec un délai croissant (5 s, 10 s, 20 s, 40 s, puis toutes les minutes), en continuant de mettre en tampon |

`uptime_kuma` (0.4.0) vaut `null`, sauf si un admin a demandé de relier ou de détacher un Uptime Kuma (§ 6 ter).

### `POST /agent/v1/uninstall` (signé)

`horus-agent uninstall` l'envoie avant de tout supprimer. Corps : `{}`. Réponse : `204`. Network marque l'agent comme désinstallé. Un échec réseau ne bloque pas la désinstallation.

L'agent l'envoie aussi pour confirmer une désinstallation demandée depuis Network (§ 7 bis). Network supprime alors l'agent et ses données.

## 5. Fiche de la machine (`facts`)

```json
{
  "hostname": "srv-web-01",
  "os": { "id": "debian", "name": "Debian GNU/Linux", "version": "12" },
  "kernel": "6.1.0-26-amd64",
  "arch": "amd64",
  "cpu": { "model": "Intel(R) Xeon(R) E-2236", "cores": 4 },
  "memory_total_bytes": 8589934592,
  "virtualization": "lxc",
  "boot_time": "2026-10-28T06:12:00Z",
  "interfaces": [
    { "name": "eth0", "mac": "bc:24:11:aa:bb:cc", "addresses": ["10.0.0.5/24", "fe80::1/64"] }
  ],
  "disks": [ { "mount": "/", "fs": "ext4", "total_bytes": 34359738368 } ],
  "collectors": ["system", "systemd"],
  "allow_remote_update": true,
  "capabilities": ["remote_uninstall"],
  "integrations": ["uptime_kuma"],
  "config_key": "BHlzh0e5…",
  "repair": []
}
```

- `virtualization` vaut `physical`, `vm`, `lxc`, `container` ou `unknown`. WSL 2 compte comme `vm`.
- `capabilities` (0.2.0 et suivantes) liste ce que l'installation permet. `remote_uninstall` : le service d'aide root est installé (§ 7 et § 8), la désinstallation peut être demandée depuis Network. Absent : aucune capacité (installations 0.1.x).
- `integrations` (0.4.0 et suivantes) : sources du réseau local que l'agent lit (§ 6 bis). Absent : aucune. Quand `uptime_kuma` disparaît de la fiche, Network supprime les sondes de cet agent et leurs rattachements.
- `config_key` (0.4.0 et suivantes) : clé publique pour chiffrer un réglage à l'intention de cet agent (§ 6 ter). Absente si `allow_remote_update` vaut `false`.
- `clock_offset_s` (0.3.1 et suivantes) : écart corrigé entre l'horloge de la machine et celle de Network, en secondes (positif : la machine retarde). Absent si aucun écart n'a été corrigé.
- `repair` (0.3.0 et suivantes) liste ce que `install.sh --repair` corrigerait sur la machine ; liste vide si rien. Codes : `binary_writable` (binaire modifiable par le compte de l'agent), `helper_missing` (service d'aide absent), `lxc_unit_missing` (complément LXC absent, l'agent mesure l'hôte), `docker_group` (compte de l'agent dans le groupe `docker`, équivalent à root), `docker_reader_missing` (collecteur `docker` coché sans le service de lecture Docker). Network affiche « À réparer » quand la liste n'est pas vide. Absent à l'inscription et chez les agents plus anciens : Network considère alors à réparer une 0.2.x sans `remote_uninstall`.
- Les interfaces de boucle locale (`lo`) et les interfaces virtuelles de conteneurs (`veth*`, `docker0`, `br-*`) sont exclues.
- Les disques retenus sont les systèmes de fichiers réels. Les pseudo-systèmes (`tmpfs`, `overlay`, `proc`, `squashfs`…) sont exclus.

## 6. Mesures (`metrics`)

Chaque bloc n'est présent que si son collecteur est actif.

```json
{
  "cpu": { "usage_pct": 12.5, "load1": 0.42, "load5": 0.35, "load15": 0.30 },
  "memory": { "used_bytes": 3221225472, "total_bytes": 8589934592, "swap_used_bytes": 0, "swap_total_bytes": 1073741824 },
  "disks": [ { "mount": "/", "used_bytes": 12884901888, "total_bytes": 34359738368, "avail_bytes": 19756849152 } ],
  "network": [ { "iface": "eth0", "rx_bps": 120400, "tx_bps": 80200 } ],
  "systemd": { "failed_units": ["nginx.service"] },
  "docker": {
    "containers": [
      { "id": "4f1c2a9e0b7d", "name": "api", "image": "ghcr.io/acme/api:1.2", "state": "running", "restart_count": 0 }
    ]
  }
}
```

- Collecteur `system` : `cpu`, `memory`, `disks`, `network`. `usage_pct` est la moyenne sur l'intervalle depuis la mesure précédente. Les débits sont aussi des moyennes sur cet intervalle.
- Collecteur `systemd` : la liste des unités en échec. Une liste vide signifie qu'aucune unité n'est en échec.
- Collecteur `docker` : `state` reprend l'état Docker (`running`, `exited`, `restarting`, `paused`, `created`, `dead`). Si Docker est inaccessible, le bloc vaut `{ "error": "socket_unavailable" }`.
- Depuis 0.3.0, l'agent n'accède plus au socket Docker, qui équivaut à root. Il se connecte à `/run/horus-agent/docker.sock` (`horus-agent-docker.socket`, réservé au groupe `horus-agent`). Chaque connexion lance `horus-agent docker-read` en root, qui ne lit rien de ce que l'agent envoie : deux requêtes fixes en lecture seule à Docker (liste et inspection des conteneurs), puis la réponse filtrée ci-dessus. Les installations plus anciennes avaient mis le compte de l'agent dans le groupe `docker` : `--repair` l'en retire et installe ce service.
- `memory.used_bytes` exclut le cache et les tampons (`MemTotal - MemAvailable`).
- `disks[].avail_bytes` (0.2.3) : espace libre pour un compte autre que root, sans la réserve d'ext4 (5 % par défaut). Le pourcentage affiché et le seuil se calculent comme `df` : `used_bytes / (used_bytes + avail_bytes)`. Sans `avail_bytes` (agents plus anciens), Network se replie sur `used_bytes / total_bytes`.

## 6 bis. Sondes Uptime Kuma

Depuis 0.4.0, un agent peut lire un Uptime Kuma du même réseau (relié sur la machine par `sudo horus-agent uptime-kuma`, ou depuis Network, § 6 ter). Il interroge `GET <url>/metrics` chaque minute, avec la clé API en mot de passe HTTP Basic et sans suivre de redirection. C'est la seule source stable : Uptime Kuma n'a pas d'API REST officielle.

La lecture part comme une mesure de plus, avec sa propre cible :

```json
{
  "target": { "kind": "uptime_kuma" },
  "ts": "2026-12-21T18:42:00Z",
  "metrics": {
    "uptime_kuma": {
      "monitors": [
        { "key": "id:12", "name": "Site public", "type": "http", "target": "https://www.example.com", "status": "up", "response_ms": 84, "cert_days": 41, "cert_valid": true }
      ]
    }
  }
}
```

- `key` identifie la sonde pour cet agent : `id:<identifiant>` avec Uptime Kuma 2, `h:<empreinte>` du nom, du type et de l'adresse avec Uptime Kuma 1, qui ne donne pas d'identifiant.
- `status` vaut `up`, `down`, `pending` ou `maintenance`. Uptime Kuma retire de `/metrics` une sonde en pause ou supprimée : elle disparaît de la liste.
- `response_ms`, `cert_days` et `cert_valid` sont absents si la sonde ne les mesure pas.
- `target` se limite au protocole, à l'hôte et au port. Le chemin, les paramètres et les identifiants d'une adresse ne quittent pas le réseau du client.
- 500 sondes au plus.
- En cas d'échec, `monitors` vaut `null` et `error` vaut `unreachable`, `unauthorized` ou `invalid_response`.
- Pas de mise en tampon : seule la dernière lecture est envoyée au retour du réseau. Si Network refuse l'envoi (400 ou 413), l'agent le refait sans les sondes, pour ne pas perdre les mesures de la machine.

La clé API reste sur la machine, dans `/etc/horus-agent/config.json` ou `/var/lib/horus-agent/uptime_kuma.json`. L'agent ne l'envoie jamais à Network et ne la journalise pas.

Network n'enregistre les sondes que si l'organisation a installé l'intégration `horus_uptime_kuma`. Sinon il les ignore, sans erreur.

## 6 ter. Relier Uptime Kuma depuis Network

Un admin (`hnetwork.monitoring.manage`) saisit l'adresse et la clé API dans la fiche de l'agent. **Le navigateur les chiffre pour cet agent** : Network transmet un message qu'il ne peut pas lire, puis l'efface.

1. Le navigateur chiffre `{"url": "…", "api_key": "…"}` avec `config_key` (§ 5).
2. Au signal de vie suivant, l'agent reçoit `"uptime_kuma": { "id": "<uuid>", "sealed": "<base64>" }`, ou `{ "id": "<uuid>", "remove": true }` pour détacher.
3. Il déchiffre, vérifie l'adresse et lit `/metrics`. Il n'enregistre rien si la lecture échoue.
4. Il rend compte aussitôt, dans un nouvel envoi : `"uptime_kuma_result": { "id": "<uuid>", "error": "" }`, avec sa fiche à jour et les sondes. Network répète la demande tant qu'il n'a pas reçu ce résultat ; l'agent ne l'applique qu'une fois.

`error` est vide en cas de succès, sinon `unreachable`, `unauthorized`, `invalid_response` (§ 6 bis), `unreadable` (message illisible), `invalid_url` ou `save_failed`.

L'agent garde ce réglage dans `/var/lib/horus-agent/uptime_kuma.json` (0600), car il ne peut pas écrire dans `/etc`. Ce fichier l'emporte sur `config.json`. La commande `sudo horus-agent uptime-kuma` l'efface et reprend la main.

Chiffrement :

- `config_key` : clé publique P-256 non compressée (65 octets), en base64. L'agent tire la clé privée de sa graine Ed25519 : `HKDF-SHA256(graine, sel vide, "horus-agent config key v1/0")`, 32 octets (le suffixe augmente si la valeur dépasse l'ordre de la courbe).
- `sealed` : base64(clé publique éphémère, 65 octets ‖ nonce, 12 octets ‖ AES-256-GCM). Clé : `HKDF-SHA256(ECDH, sel = clé éphémère ‖ config_key, "horus-agent config v1")`. Données authentifiées : `agent_id`.

Limites à connaître :

- la clé n'est jamais lisible dans la base, les journaux ou les sauvegardes de Network. Mais Network sert la page qui chiffre : quelqu'un qui contrôlerait le site pourrait la modifier pour capter une clé au moment de la saisie. La commande locale évite ce risque ;
- quelqu'un qui contrôlerait Network pourrait faire lire à l'agent `/metrics` sur une adresse du réseau local. L'agent ne suit pas les redirections et ne renvoie que des sondes au format d'Uptime Kuma, ou un code d'erreur. Refuser les mises à jour à distance l'empêche.

Un vecteur de test se trouve en annexe B.

## 6 quater. Logiciels installés

Collecteur `software` (0.5.0). L'agent fait un relevé par jour, et au démarrage. Il l'envoie dans un `POST /agent/v1/report` à part, sans mesure, seulement si son empreinte diffère du `software_hash` de la dernière réponse :

```json
{
  "agent_version": "0.5.0",
  "samples": [],
  "software": {
    "hash": "<SHA-256 en hexadécimal>",
    "collected_at": "2026-12-28T06:00:00Z",
    "package_manager": "dpkg",
    "packages": [
      { "name": "libc6", "version": "2.36-9+deb12u8", "arch": "amd64", "source": "glibc" }
    ],
    "services": [
      { "name": "nginx.service", "description": "A high performance web server", "path": "/usr/sbin/nginx", "package": "nginx" }
    ],
    "programs": [
      { "name": "outil", "path": "/opt/outil", "version": "2.4.1" }
    ],
    "truncated": false
  }
}
```

- `hash` porte sur le contenu du relevé, sans `collected_at`. Network le garde tel quel.
- `package_manager` vaut `dpkg`, ou est vide sur un système sans dpkg : `packages` et `programs` sont alors vides, car rien ne dit ce qui vient d'un paquet.
- `source` et `source_version` : paquet source, seulement s'il diffère du paquet. Les avis de sécurité Debian et Ubuntu le citent.
- `services` : services systemd en marche. `path` est le programme lancé, **sans ses arguments**, qui peuvent contenir des secrets. `package` est absent si aucun paquet ne le fournit.
- `programs` : ce qui n'appartient à aucun paquet dans `/opt`, `/srv` et `/usr/local`, ou est lancé par un service. Un dossier compte pour un programme s'il contient un exécutable (trois niveaux au plus). `version` est lue dans un fichier `VERSION` ou `package.json`, le nom du dossier ou les informations d'un binaire Go ; absente sinon. L'agent ne lance jamais un programme pour la lui demander.
- 5 000 paquets, 500 services et 500 programmes au plus. `truncated` vaut `true` si une liste a été coupée.
- Un relevé refusé (400 ou 413) n'est pas renvoyé avant le suivant. Network ignore un relevé illisible sans refuser l'envoi.
- Quand `software` disparaît de `collectors`, Network supprime le relevé.

## 7. Mises à jour

Deux déclencheurs :

- `horus-agent update`, lancé en root sur la machine ;
- la réponse au signal de vie (`update.version`), si l'option `allow_remote_update` est active.

Dans les deux cas, l'agent suit la même procédure :

1. Il refuse toute version inférieure ou égale à la sienne (comparaison semver).
2. Il télécharge, depuis `download_base_url` de sa configuration (par défaut `https://github.com/Shams2a/horus-agent/releases/download`) :
   - `v<version>/horus-agent_<version>_linux_<arch>.tar.gz`
   - `v<version>/SHA256SUMS`
   - `v<version>/SHA256SUMS.sig` (signature Ed25519 de `SHA256SUMS` : 64 octets en base64 standard)
3. Il vérifie la signature Ed25519 de `SHA256SUMS` avec la **clé publique intégrée au binaire**, puis l'empreinte de l'archive. Au moindre écart, il abandonne et le journalise.
4. L'installation dépend de la façon dont l'agent a été installé :
   - **avec le service d'aide (0.2.0 et suivantes)** : le binaire appartient à root et l'agent ne peut pas le modifier. Il dépose l'archive, `SHA256SUMS`, `SHA256SUMS.sig` et le numéro de version dans `/var/lib/horus-agent/requests/update/`, puis crée `ready`. Le service d'aide, lancé en root par systemd, **revérifie** la signature, l'empreinte et la version avec son propre binaire, installe le nouveau de façon atomique puis relance l'agent. Il ne fait confiance à rien de ce que l'agent a vérifié ;
   - **sans service d'aide (installations 0.1.x)** : l'agent remplace lui-même son binaire (`/opt/horus-agent/bin/horus-agent`, qui lui appartient) et quitte avec le code 0. systemd le relance avec la nouvelle version.

`horus-agent update`, lancé en root, installe directement : le binaire qui s'exécute appartient à root.

Depuis 0.3.1, après l'installation (service d'aide ou `horus-agent update`), le **nouveau** binaire est lancé avec `setup --repair` : il réécrit les unités systemd de sa version (complément LXC, lecture Docker…), retire le compte du groupe `docker` s'il y est encore, puis redémarre l'agent. Une correction d'unité arrive ainsi avec la mise à jour. Si cette étape échoue, l'agent redémarre avec les anciennes unités et le signale dans `repair` (§ 5). Le service d'aide lit les fichiers déposés sans suivre de lien et avec une taille bornée.

Pour passer une installation 0.1.x au nouveau modèle (binaire root, service d'aide, désinstallation à distance), relancer `install.sh` avec `--repair` : il réinstalle le binaire et les services sans toucher à l'identité de l'agent ni à son placement.

Network ne transmet jamais d'adresse, de script ni de paramètre : seulement un numéro de version. Changer `download_base_url` (passage à un sous-domaine, par exemple) ne permet donc pas d'installer un binaire non signé.

L'installation initiale (`install.sh`) vérifie l'empreinte SHA-256 de l'archive. La confiance initiale repose sur le HTTPS de GitHub, comme pour `cloudflared` ou `tailscale`. La signature protège les mises à jour, qui se font sans humain devant l'écran.

## 7 bis. Désinstallation demandée depuis Network

1. Un admin (`hnetwork.monitoring.manage`) demande la désinstallation dans la fiche de l'agent. Network note la demande, et l'agent passe à l'état `uninstall_requested`.
2. À son signal de vie suivant, l'agent reçoit `"uninstall": true`.
3. L'agent confirme par `POST /agent/v1/uninstall`, puis crée `/var/lib/horus-agent/requests/uninstall`.
4. Le service d'aide, lancé en root, arrête l'agent, puis supprime ses services, ses fichiers et son compte. Il ne lit rien dans le fichier de demande : sa présence suffit.
5. À la confirmation, Network supprime l'agent, ses mesures et ses liens, ainsi que les nœuds du canvas si l'admin l'a demandé.

Un agent sans service d'aide qui recevrait quand même la demande la confirme, puis s'arrête avec le code 78 : il est neutralisé, mais ses fichiers restent sur la machine.

Comme pour la mise à jour, Network ne transmet aucun paramètre. Au pire, quelqu'un qui contrôlerait Network pourrait désinstaller des agents, jamais exécuter de code sur la machine.

## 8. Fichiers et codes de sortie

| Chemin | Contenu | Propriétaire |
|---|---|---|
| `/opt/horus-agent/bin/horus-agent` | binaire | `root` (0.2.0) ; `horus-agent` pour les installations 0.1.x |
| `/usr/local/bin/horus-agent` | lien vers le binaire, pour les commandes d'admin | `root` |
| `/etc/horus-agent/config.json` | `api_url`, `download_base_url`, `agent_id`, `collectors`, options | `root`, lisible par `horus-agent` |
| `/var/lib/horus-agent/agent.key` | clé privée | `horus-agent`, `0600` |
| `/var/lib/horus-agent/uptime_kuma.json` | Uptime Kuma relié depuis Network (0.4.0) : adresse et clé API | `horus-agent`, `0600` |
| `/var/lib/horus-agent/requests/` | demandes de l'agent au service d'aide (`update/`, `uninstall`) | `horus-agent` |
| `/etc/systemd/system/horus-agent.service` | service | `root` |
| `/etc/systemd/system/horus-agent-helper.path` et `.service` | service d'aide : surveille `requests/` et lance `horus-agent helper` en root | `root` |
| `/etc/systemd/system/horus-agent-docker.socket` et `horus-agent-docker@.service` | collecteur `docker` seulement (0.3.0) : lecture Docker en root, une connexion à la fois, sans rien lire de l'agent | `root` |
| `/etc/systemd/system/horus-agent.service.d/lxc.conf` | conteneur LXC seulement (0.2.2) : désactive `ProtectKernelTunables` et `ProtectControlGroups`, qui masquent LXCFS. Sans lui, l'agent mesure la mémoire, le processeur et la charge de l'hôte. Écrit par `setup` et `--repair` | `root` |

| Code de sortie | Sens |
|---|---|
| 0 | arrêt normal ou fin de mise à jour (systemd relance) |
| 1 | erreur inattendue (systemd relance) |
| 78 | agent révoqué ou configuration inutilisable. Le service déclare `RestartPreventExitStatus=78` |

## 9. État calculé par Network

Network calcule l'état ; ce n'est pas l'agent qui l'envoie. Les seuils sont fixes en v1.

| État | Condition |
|---|---|
| `pending` | inscrit, aucun signal reçu pour l'instant |
| `online` | signal reçu il y a moins de 3 × `report_interval_s` et aucune raison de dégradation |
| `degraded` | signal récent et au moins une raison ci-dessous |
| `unreachable` | aucun signal depuis 3 × `report_interval_s` (90 s par défaut) |
| `revoked` | révoqué depuis l'admin |
| `uninstall_requested` | désinstallation demandée depuis l'admin, en attente de la confirmation de l'agent |
| `uninstalled` | `POST /uninstall` reçu |

Raisons de dégradation (codes stables, affichés dans la fiche) :

| Code | Condition |
|---|---|
| `disk_high` | un disque au-dessus de 90 %, calculé comme `df` (`used_bytes / (used_bytes + avail_bytes)`, ou `used_bytes / total_bytes` sans `avail_bytes`) |
| `memory_high` | mémoire au-dessus de 95 % sur toutes les mesures des 5 dernières minutes |
| `systemd_failed` | au moins une unité dans `failed_units` |

L'état des conteneurs Docker est affiché, mais ne dégrade pas l'état en v1.

Network conserve les mesures 7 jours.

## Annexe A. Vecteur de test de signature

Généré par `internal/protocol/signature_test.go`. Les deux implémentations doivent retrouver exactement la même signature (Ed25519 est déterministe).

```
Graine de la clé privée (hex, 32 octets) :
  9d61b19deffd5a60ba844af492ec2cc44449c5697b326919703bac031cae7f60
Clé publique (base64) :
  11qYAYKxCrfVS/7TyWQHOg7hcvPapiMlrwIaaPcHURo=
Méthode : POST
Chemin : /agent/v1/report
X-Horus-Timestamp : 1762195350000
Corps (octets exacts) : {"agent_version":"1.0.0","samples":[]}
sha256 du corps (hex) :
  f505c4b1229d0c3c57795157e63ff0c469a2e7142ffdc5d961f8e9bfd47893b7
Signature (base64) :
  PIMYX18loGN0RFLtU0uV0UT2a7l9UavpJO6Sex4r4+QY1mDVxxZuoQ6lj0rgRhfKPqg6TeHUQxRkGVXGl6D7DA==
```

## Annexe B. Vecteur de test du chiffrement

Message produit par le code du navigateur, ouvert par `internal/sealed/sealed_test.go`. Même graine que l'annexe A.

```
agent_id : 384f775e-ab56-4537-a2f6-874d8b559314
config_key :
  BHlzh0e5MeLuwtGlScEGOB1cxf48zpUa9ZzBx6fOlUv26oUyUXrSRPUhA7JlwXxQfaeu/UWCA7SgPJDGyM0gqZA=
sealed :
  BLdhB6F7NNF7aUGi+9XB1U3Ku+rNOzyXWneW13BwHqngMen8sSce1earcDZsRfELcZEvSVQbANUpna3ZogbhzURn+l2GxcX+0wAiEpPzMuXqOYjzdujJznO5hbFTVWEB97v57zvvWJ57xgRFbaBhCSPKtebNJf/PWApjoXae0ZVt18+aGXIRyZj4kQ5IY1Y/VvVOaEPQpg==
Contenu : {"url":"http://192.168.1.10:3001","api_key":"uk1_exemple"}
```
