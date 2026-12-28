# horus-agent

Agent de monitoring de [Horus Network](https://github.com/Shams2a/H-network-v2). Il surveille la machine Linux sur laquelle il est installé et envoie son état à Network, qui l'affiche sur le nœud correspondant du canvas.

> État : première version en préparation. L'agent fonctionne, mais aucune version n'est encore publiée.

## Principes

- **Il ne fait que surveiller.** L'agent n'exécute aucune commande reçue de Network. La seule instruction qu'il accepte est « passer à la version X », et seulement pour une version officielle, signée et plus récente que la sienne.
- **Aucune connexion entrante.** C'est toujours l'agent qui contacte Network, en HTTPS. Aucun port n'est ouvert sur la machine.
- **Pas de droits root.** Le service tourne sous un compte dédié, `horus-agent`, avec les protections de systemd.
- **Vous choisissez ce qui est surveillé**, à l'installation : système (processeur, mémoire, disques, réseau), services systemd, conteneurs Docker, logiciels installés.

## Installation

La commande d'installation se génère dans l'admin de votre organisation Network (« Ajouter un agent »). Elle ressemble à ceci :

```bash
curl -fsSL https://github.com/Shams2a/horus-agent/releases/latest/download/install.sh | sudo bash -s -- --token hn_enr_xxxx --api-url https://networkapi.example.com
```

Linux uniquement (x86_64 et ARM64), avec systemd.

Le script vérifie la machine, télécharge le binaire, contrôle son empreinte, crée le compte `horus-agent`, puis lance l'assistant. L'assistant demande :

1. ce qu'il faut surveiller (cases à cocher) ;
2. le projet où placer la machine, si vous voulez la placer tout de suite ;
3. si la machine pourra être placée dans plusieurs projets ;
4. si Network pourra lancer les mises à jour.

Pour installer sans questions (Ansible, scripts) :

```bash
… | sudo bash -s -- --token hn_enr_xxxx --api-url https://networkapi.example.com   --yes --metrics system,systemd --project "Infra" --multi-project --no-remote-update
```

## Commandes

| Commande | Rôle |
|---|---|
| `sudo horus-agent uptime-kuma` | relie un Uptime Kuma du réseau local (`--remove` pour le détacher) |
| `horus-agent status` | configuration et état du service |
| `sudo horus-agent configure` | change ce qui est surveillé, autorise ou refuse les mises à jour à distance |
| `sudo horus-agent update [version]` | installe la dernière version signée, ou celle indiquée |
| `sudo horus-agent uninstall` | prévient Network puis supprime l'agent, sa configuration et son compte |
| `horus-agent run` | boucle de l'agent, lancée par le service systemd |

## Uptime Kuma

L'agent mesure l'intérieur de sa machine. Uptime Kuma vérifie de l'extérieur qu'un service répond (HTTP, ping, port, DNS, certificat). Un agent peut lire les sondes d'un Uptime Kuma du même réseau et les transmettre à Network :

1. dans Uptime Kuma, créez une clé dans **Paramètres > Clés API** ;
2. dans Network, ouvrez la fiche de l'agent (**Administration > Agents**) et donnez l'adresse et la clé. Elles sont chiffrées dans le navigateur pour cet agent : Network ne peut pas les lire.

Ou directement sur la machine de l'agent : `sudo horus-agent uptime-kuma`. C'est la seule façon si les mises à jour à distance sont refusées.

Sans questions : `sudo horus-agent uptime-kuma --url http://192.168.1.10:3001 --key-file /root/kuma.key`.

L'agent lit seulement `/metrics`. La clé reste sur la machine. Des adresses surveillées, seuls le protocole, l'hôte et le port sont transmis.

Avec Uptime Kuma 1.x, `/metrics` ne donne pas l'identifiant des sondes : en renommer une ou changer son adresse la fait passer pour une nouvelle, à replacer. Uptime Kuma 2 n'a pas cette limite.

## Logiciels installés

Avec la case « Logiciels installés » (0.5.0), l'agent relève une fois par jour, sans droits root :

- les paquets et leur version (Debian, Ubuntu et dérivés) ;
- les services systemd en marche : nom, description et programme lancé, jamais ses arguments ;
- les programmes installés à la main : ce qui n'appartient à aucun paquet dans `/opt`, `/srv` et `/usr/local`, ou est lancé par un service.

Il ne lance aucun programme pour connaître sa version : il la lit dans ses fichiers quand elle s'y trouve. Il ne parcourt ni les dossiers personnels, ni ce que son compte ne peut pas lire. Snap, Flatpak et les paquets pip ou npm ne sont pas détaillés.

Un agent installé avant la 0.5.0 ne relève rien de plus après sa mise à jour : cochez la case avec `sudo horus-agent configure`.

## Fichiers

| Chemin | Contenu |
|---|---|
| `/opt/horus-agent/bin/horus-agent` | binaire, propriété du compte `horus-agent` (mises à jour sans root) |
| `/etc/horus-agent/config.json` | configuration |
| `/var/lib/horus-agent/agent.key` | clé privée de l'agent, lisible par lui seul |
| `/var/lib/horus-agent/uptime_kuma.json` | Uptime Kuma relié depuis Network, lisible par l'agent seul |
| `/etc/systemd/system/horus-agent.service` | service, avec les protections systemd |

Journal : `journalctl -u horus-agent`.

## Développement

```bash
go test ./...
```

L'agent ne dépend que de la bibliothèque standard de Go. Le code ne compile que pour Linux.

## Documentation

- [Contrat agent ↔ Network](docs/protocole.md) : inscription, envoi des mesures, signature des requêtes, mises à jour.
- [Publication des versions](docs/publication.md) : créer une Release signée, gérer la clé de signature.

## Vérifier une version

Chaque Release contient `SHA256SUMS` et sa signature `SHA256SUMS.sig`. Pour les vérifier à la main :

```bash
scripts/verify-signature.sh SHA256SUMS SHA256SUMS.sig
sha256sum -c SHA256SUMS --ignore-missing
```
