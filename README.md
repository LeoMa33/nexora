# Nexora

Nexora affiche votre infrastructure Docker Swarm et Docker Compose sous forme de carte : services, stacks, réseaux, volumes, secrets, états et logs, en direct.

Cette version lit Swarm et Compose, crée et modifie des services Swarm, modifie vos services Compose dans leur fichier, les relie entre eux, les relance, les arrête, gère leurs secrets, déploie vos fichiers Compose dans Swarm et publie vos services sur un domaine avec Nginx Proxy Manager. Elle ouvre aussi un service pour vous seul, et ferme les ports exposés du serveur.

## Installer

Sur un manager Swarm :

```sh
docker run --rm --pull always -v /var/run/docker.sock:/var/run/docker.sock ghcr.io/leoma33/nexora install
```

La commande crée la stack `nexora`, puis affiche un code d'installation.

Nexora n'est jamais ouvert sur Internet : il n'écoute que sur `127.0.0.1` du serveur. Depuis votre ordinateur, ouvrez une passerelle, puis allez sur <http://localhost:7600> :

```sh
ssh -N -L 7600:127.0.0.1:7600 utilisateur@serveur
```

Saisissez le code d'installation, choisissez un mot de passe et ajoutez le second facteur. Vous pourrez ensuite ajouter une passkey sur la page « Connexion ».

### Construire l'image sur le serveur

Pour ne pas dépendre d'un registre :

```sh
docker build -t nexora:local "https://github.com/LeoMa33/nexora.git#main"
docker run --rm -v /var/run/docker.sock:/var/run/docker.sock nexora:local install
```

## Mettre à jour

Relancez la commande d'installation. Le compte et les réglages sont conservés. Pour une image construite sur place, donnez-lui un nouveau nom à chaque version (`nexora:local-2`), sinon Swarm ne voit pas de changement.

## Options

| Option | Rôle |
| --- | --- |
| `--port 7700` | Change le port local du serveur. |
| `--hosts nexora.exemple.fr` | Accepte un nom de domaine en plus de `localhost`. |
| `--image registre/nexora:1.2` | Installe une autre image que celle de la commande. |

## Compte perdu

Sur le serveur :

```sh
docker exec $(docker ps -q -f label=com.docker.swarm.service.name=nexora_serveur) /nexora reset-account
docker service update --force nexora_serveur
docker service logs nexora_serveur
```

Les logs affichent un nouveau code d'installation.

## Désinstaller

```sh
docker run --rm -v /var/run/docker.sock:/var/run/docker.sock ghcr.io/leoma33/nexora uninstall
```

Vos services ne sont pas touchés. Le compte reste dans le volume `nexora_donnees`.

## Fonctionnement

| Service | Rôle | Accès |
| --- | --- | --- |
| `nexora_agent` | Lit Docker sur chaque serveur. | Seul à voir le socket Docker. N'accepte qu'une liste fermée d'opérations : la lecture, les réseaux, les services, les secrets, les domaines de NPM et les sauvegardes. |
| `nexora_serveur` | Interface, compte, état en direct. | Parle à l'agent en TLS mutuel. Aucun port publié. |
| `nexora_acces` | Ouvre `127.0.0.1:7600` sur le serveur, et les accès locaux. | Transmet au serveur et aux relais par un fichier socket. |
| `nexora_local_<port>` | Relais d'un service ouvert sur votre PC. | Joint ce seul service. N'existe que le temps de l'accès. |
| `nexora_mesure` | Mesure du trafic, si vous l'activez. | Conteneur hors de Swarm, avec le droit de lire les échanges réseau. Ne garde que l'adresse demandée, la réponse et sa durée. |
| `nexora_hote` | Pare-feu, si vous l'activez. | Conteneur hors de Swarm, avec le droit de changer les règles réseau. Reçoit ses ordres de l'agent seul. |

- Swarm reste la seule source de vérité. Si Nexora s'arrête, vos services continuent.
- La valeur d'une variable qui ressemble à un secret est masquée par l'agent et ne le quitte pas.
- Les projets Docker Compose des serveurs du Swarm apparaissent dans leur propre cadre, avec leurs états et leurs logs. Nexora lui-même s'installe toujours dans Swarm.
- La page « Accès » ouvre un service sur votre PC sans l'exposer à Internet, et donne la commande SSH à lancer. Le service n'est pas relancé.
- La page « Accès » liste aussi les ports joignables depuis Internet. Avec le pare-feu, vous fermez un port en un clic, y compris celui d'un projet Compose. Nexora n'écrit que dans sa propre table nftables. Le port de SSH ne se ferme jamais, et un changement qui vous couperait de Nexora s'annule seul après 30 secondes. Après un redémarrage du serveur, les règles reviennent avec Docker, en quelques secondes. Un `docker compose down` peut refuser de retirer un réseau tant qu'un accès local y est branché : fermez d'abord l'accès.
- Chaque service peut appeler tout Internet, seulement certaines adresses, ou rien. Le réglage est sur sa fiche, « Appels permis », et la page « Accès » montre qui appelle quoi. Rien n'est relancé, les visiteurs passent toujours, et la règle suit le service quand il redémarre ou se met à jour, avec un délai d'une seconde environ. Pour un service Docker, la règle est dans le pare-feu du serveur ; pour Kubernetes, c'est une NetworkPolicy. Les noms permis sont suivis toutes les 30 secondes : un très gros site qui change sans cesse d'adresse peut refuser un appel de temps en temps.
- Un service Kubernetes peut n'accepter que les appelants que vous choisissez, port par port. Un appel refusé apparaît en rouge sur la carte, avec de quoi l'autoriser. Dans Docker, ce sont les réseaux qui jouent ce rôle.
- La page « Orchestrateurs » donne la commande pour ajouter un serveur, renouvelle les jetons et copie l'état de Swarm dans `/var/lib/nexora/save/swarm`, chaque nuit avec les sauvegardes. Elle affiche les commandes pour remettre une copie si Swarm ne démarre plus.
- La page « Orchestrateurs » installe aussi Kubernetes sur le serveur, avec K3s, ou relie un cluster existant par son kubeconfig. Avant d'installer, elle vérifie la mémoire, le disque, les ports et choisit des adresses libres. Après, elle vérifie que les ports de vos services répondent toujours ; sinon, elle retire tout. L'accès au cluster est gardé chiffré. Les mises à jour de K3s copient d'abord son état dans `/var/lib/nexora/save/kubernetes` et reviennent en arrière en cas d'échec.
- Kubernetes ne prend aucun port public au départ : 80 et 443 restent à votre reverse proxy. « Ports publics » les lui rend quand vous le voulez, Traefik à part. Nexora refuse tant qu'un service Docker les tient.
- Sur un même serveur, Docker et Kubernetes se joignent sans port ouvert à Internet. NPM, sur Swarm ou Compose, publie un service Kubernetes par son adresse fixe. Dans l'autre sens, « Relier » donne à un service Docker un nom dans Kubernetes, porté par un relais qui n'écoute que sur l'adresse privée du pont de Docker. Ces liens continuent sans Nexora et reviennent après un redémarrage.
- À chaque création, vous choisissez entre Kubernetes et Swarm. Un service Kubernetes se règle depuis Nexora : image, variables, secrets, volumes, ports, limites. Ses ports restent dans le cluster tant que vous n'en décidez pas autrement, et il ne reçoit aucun accès à l'API de Kubernetes. Les réglages que Nexora n'affiche pas sont gardés.
- « Passer à Kubernetes », sur une stack Swarm, un projet Compose ou un seul service, montre d'abord ce qui sera repris : services, volumes, secrets, fichiers et domaines. Nexora crée une copie que vous essayez pendant que l'original sert vos visiteurs. À la bascule, il arrête l'original, recopie les dernières données, démarre Kubernetes et change la cible des domaines dans NPM. Au moindre échec, l'original reprend. Les originaux restent à l'arrêt, prêts à revenir avec ou sans les nouvelles données, jusqu'à ce que vous terminiez. Rien ne passe d'un orchestrateur à l'autre sans votre demande.
- « Passer à Swarm », sur un projet ou un service Compose, garde les mêmes volumes sur le même serveur. Nexora lit les conteneurs en marche, donc le fichier n'est pas nécessaire et un projet créé dans Portainer passe aussi. Swarm est préparé à l'arrêt, Compose s'arrête, Swarm démarre, puis chaque site est redemandé à NPM si Nexora y est connecté. Au moindre échec, Compose reprend. Les anciens conteneurs restent à l'arrêt, prêts à reprendre, jusqu'à « Terminer ». D'ici là, ne relancez pas le projet avec `docker compose up`. Un service privilégié, ou qui utilise un appareil du serveur, est refusé avant de commencer. L'aperçu signale aussi ce qui est écrit hors de tout volume, car ces fichiers ne suivent pas.
- Nginx Proxy Manager passe à Kubernetes de la même façon, avec ses certificats et ses réglages. Les services restés sur Docker changent de nom pour lui : Nexora corrige leurs adresses dans la copie, chemins particuliers, flux et réglages avancés compris, sans toucher à l'original. Il demande ensuite chaque site à l'original puis à la copie et compare. À la bascule, les ports 80 et 443 ne s'ouvrent qu'après un nouveau contrôle, et un site perdu suffit à revenir à Swarm. Donnez d'abord ces ports à Kubernetes dans « Ports publics ».
- La page « Kubernetes » réunit ce qui n'existe que là : applications Helm, domaines servis par Traefik, plafonds d'un espace de noms, accès limités pour kubectl avec une date de fin, et la définition YAML de chaque objet. Les valeurs sensibles d'une définition restent masquées. Avant d'appliquer, Kubernetes la vérifie et Nexora montre chaque ligne qui change.
- Une application Helm s'installe avec tous les droits sur le cluster : n'installez que ce qui vient d'une source de confiance. Il faut K3s, ou son composant « helm-controller ». Un échec ne désinstalle rien.
- « Montée en charge », dans la fiche d'un service Kubernetes, ajoute ou retire des répliques selon le processeur ou la mémoire.
- Si Kubernetes ne répond plus, la carte garde le dernier état lu et le dit. Swarm et Compose n'en dépendent pas.
- La page « Serveurs » met un serveur en pause, le vide ou le retire, et refuse ce qui arrêterait tout ou couperait Nexora. Elle nettoie aussi le disque : images inutilisées, conteneurs arrêtés et cache de construction, à la carte. Les volumes ne sont jamais touchés.
- Un port ouvert sur `127.0.0.1` n'est pas relié à « Extérieur », car seul le serveur peut le joindre.
- La carte range les services par stack. Une flèche montre qui appelle qui, dans la couleur du réseau emprunté. Un pointillé de la même couleur relie les services qui peuvent se joindre sans que Nexora y repère un usage. Un appel configuré mais impossible est en rouge, et les appels venus de l'extérieur restent en gris foncé. Un clic sur un lien ouvre son détail.
- Un appel trouvé dans la configuration mais impossible, faute de réseau commun, est tracé en tirets rouges avec une alerte. La fiche du service donne la raison. Son détail propose de créer le réseau manquant.
- Pour relier deux services, tirez un trait de l'un à l'autre depuis le point bleu qui apparaît au survol. Nexora montre ce qui sera relancé, puis attend votre confirmation.
- Pour relier un service à Nginx Proxy Manager, Nexora propose d'abord de le faire entrer dans un réseau où NPM est déjà : NPM n'est pas relancé.
- Un trait tiré vers « Extérieur » ou vers NPM propose de publier le service sur un domaine. La page « Domaines » crée, modifie, désactive et supprime des domaines dans Nginx Proxy Manager, avec un certificat existant, un nouveau certificat Let's Encrypt ou aucun. Si Let's Encrypt refuse, le domaine n'est pas créé.
- Pour cela, Nexora se connecte avec un compte de NPM. Le mot de passe n'est pas gardé : il est échangé contre un accès temporaire, gardé en mémoire. L'agent parle à NPM depuis l'intérieur de son conteneur, le port 81 peut donc rester fermé.
- Une relance Swarm démarre la nouvelle copie avant d'arrêter l'ancienne. Nexora garde l'ancien ordre, et annonce la coupure avant de confirmer, dans trois cas : une base de données, un port pris directement sur le serveur, un volume que deux copies partageraient. Ce dernier cas se force d'une case à cocher.
- L'image de NPM ne dit pas à Swarm quand elle est prête. À la première relance, Nexora ajoute au service le contrôle de santé fourni par cette image.
- Supprimer un service garde ses volumes. Pour un service Compose, Nexora supprime ses conteneurs.
- Changer le réseau d'un service Swarm le relance. Un conteneur Compose change de réseau sans redémarrer. Dans les deux cas votre propre fichier de stack ou Compose n'est pas modifié.
- Les autres réglages d'un service Compose (version, ports, variables, volumes, limites, commande) s'écrivent dans son fichier, après un aperçu. Seules les lignes concernées changent, et l'ancien fichier est gardé dans `/var/lib/nexora/save/compose`. Docker Compose, fourni dans l'image, relance ensuite ce seul service. S'il ne repart pas, l'ancien fichier et l'ancien service reviennent. Un projet créé depuis Portainer garde son fichier chez Portainer : il se modifie là-bas.
- Après chaque changement de réseau, Nexora vérifie que les conteneurs y sont vraiment. Si Docker refuse ou si Swarm annule la mise à jour, il donne la raison et retire ce qui avait été fait pour le lien. Un service en `network_mode: host` ne peut rejoindre aucun réseau : Nexora le dit avant de confirmer.
- Nexora retient chaque changement fait depuis son interface. Si un redéploiement depuis un ancien fichier en annule, la fiche du service et la carte le signalent, et un bouton les remet. Les autres changements apportés par votre fichier, comme une nouvelle image, sont conservés.
- Un fichier Compose s'importe depuis la page « Stacks », dans une nouvelle stack ou dans une stack existante. L'aperçu demande les valeurs manquantes, signale ce que Swarm ne sait pas reprendre et indique quels services seront relancés. Vos changements faits dans Nexora sont gardés, sauf ceux que le fichier modifie aussi. Les services absents du fichier restent en place.
- Le même fichier peut partir dans Kubernetes, dans un espace de noms. Nexora lit dans le registre les ports de chaque image, crée les volumes, les secrets et les fichiers, et relie les services qui restent sur Docker. Tout est créé, ou rien. Les ports du fichier restent fermés à Internet.
- À l'import, un port ouvert seulement sur `127.0.0.1` reste fermé : Swarm l'ouvrirait à tout Internet.
- Un service Swarm supprimé peut être recréé avec ses derniers réglages depuis la liste des services.
- À la suppression d'un service, deux cases décochées par défaut proposent d'effacer aussi sa configuration (réglages retenus et fichiers de stack, anciennes versions comprises) et ses volumes. Un volume utilisé par un autre service est toujours gardé, comme les sauvegardes déjà faites.
- Ces réglages sont écrits dans `/var/lib/nexora/save` sur le serveur, avec un fichier à jour par stack Swarm (`stacks/<stack>.yml`) que `docker stack deploy` lit sans Nexora. Les versions précédentes restent dans `stacks/anciens`. Seul root peut lire ces fichiers : ils contiennent les valeurs des variables, mais jamais celles des secrets.
- La page « Stockage » copie les volumes toutes les 6 ou 12 heures, chaque nuit ou chaque dimanche, et à la demande, avec [restic](https://restic.net). Les copies sont chiffrées et n'occupent que la place des changements. Elles vont dans `/var/lib/nexora/save/volumes`, sur le même disque : elles protègent d'une erreur, pas de la perte du serveur.
- À la fin d'une copie, les services du volume sont mis en pause quelques secondes, 20 au plus, pour que les données soient cohérentes. Nginx Proxy Manager n'est jamais mis en pause.
- Restaurer un volume arrête ses services, copie d'abord l'état actuel, puis redémarre les services. Si la restauration échoue, le volume revient à son état précédent.
- La clé des copies s'affiche depuis la même page. Gardez-la hors du serveur : sans Nexora et sans elle, les copies sont illisibles.
- La copie est faite par un conteneur jetable, sans réseau, qui ne voit que le volume et le dossier de sauvegarde. Les dossiers du serveur montés dans un service ne sont pas copiés.
- Un service Swarm arrêté depuis Nexora garde son nombre de répliques dans l'étiquette `nexora.replicas`, pour le retrouver au démarrage.
- La page « Tâches » crée des travaux qui démarrent, finissent et s'arrêtent, à la demande ou à heure fixe. Dans Kubernetes ce sont des CronJob. Swarm n'a pas d'équivalent : c'est l'agent qui lance ces travaux à l'heure, donc un arrêt de l'application n'y change rien, mais un arrêt de l'agent si. Un passage manqué de plus d'une heure n'est pas rattrapé.
- Nexora peut aussi nettoyer le disque, nettoyer un registre installé ici et chercher les failles des images à heure fixe. Les trois sont inactifs au départ. Le nettoyage du disque ne touche ni aux volumes ni aux images construites sur le serveur, et garde la version précédente de chaque service.
- Un service peut suivre la branche d'un dépôt Git (page « Registres »). Nexora ne construit rien : il lit la branche et le registre toutes les deux minutes, puis attend votre accord ou déploie la nouvelle image, selon votre choix. Une version que l'orchestrateur a refusée n'est pas essayée une deuxième fois.
- Un signal peut partir toutes les 5 minutes vers un service extérieur (page « Alertes »), qui vous prévient quand il cesse. C'est le seul moyen de savoir que tout le serveur est arrêté.
- La page « Logs » suit un service, ou tous à la fois, avec un filtre sur les alertes et les erreurs. Le niveau est deviné dans le texte de chaque ligne.
- « Mettre à jour » peut d'abord copier les volumes du service. Si la copie échoue, rien n'est mis à jour.
- La page « Historique » garde les événements 90 jours, les mesures 31 jours et vos actions un an.
- La page Alertes envoie un message sur Discord quand un service tombe en panne et quand il repart, quand Swarm annule une mise à jour, quand une sauvegarde échoue, quand un serveur ne répond plus ou quand son disque se remplit. L'adresse du webhook est chiffrée et n'est plus jamais affichée. Nexora tourne sur le serveur qu'il surveille : si ce serveur s'arrête entièrement, il ne peut plus rien envoyer.
- Les messages partent d'un conteneur jetable dédié : ni le serveur ni l'agent de Nexora n'ont accès à Internet.
- Créer ou modifier un service passe toujours par un aperçu des changements, puis une confirmation. Nexora ne touche pas aux réglages qu'il n'affiche pas, et refuse d'écraser une modification faite ailleurs entre-temps.
- Pendant la saisie, des conseils signalent les risques courants : base ouverte sur Internet, mot de passe en clair, données hors d'un volume, version non fixée. La plupart se corrigent en un clic.
- L'agent n'a pas accès à Internet. Pour lister les versions d'une image, il lance un conteneur jetable de Nexora, sans accès à Docker, qui interroge le registre puis disparaît.
- Les identifiants d'un registre privé s'ajoutent sur la page « Registres ». Ils sont chiffrés avec la clé de Nexora.
- La page « Registres » liste vos images sur GitHub, Docker Hub ou un registre privé, et les services qui les utilisent. Elle supprime les anciennes versions, jamais celle d'un service ni celle de son retour en arrière. Sur GitHub, il faut un jeton « classic » avec `read:packages` et `delete:packages`. Docker Hub ne propose que la lecture.
- Si un registre (`registry:2` ou `registry:3`) tourne sur un serveur suivi, la même page peut lancer son nettoyeur. L'aperçu se fait sans l'arrêter. Le nettoyage l'arrête, travaille dans un conteneur jetable, puis le relance. Retirer les versions sans étiquette demande `registry:3`, et celles qu'un service utilise sont gardées. Les noms d'image sans aucune version, que le registre continue d'afficher, peuvent partir en même temps.
- La recherche de failles confie une copie de l'image à [Trivy](https://github.com/aquasecurity/trivy), désigné par son empreinte exacte. Il tourne dans un conteneur jetable, sans accès à Docker, à vos réseaux ni à vos identifiants. Il télécharge la liste des failles et occupe environ 2 Go pendant la recherche, rendus ensuite.
- « Version précédente » n'existe que pour Swarm, qui retient une seule version.
- Nexora refuse de modifier ses propres services et réseaux.
- Une ligne de réseau devient pointillée vers un service dont Nexora ne repère aucun usage, ni dans les variables ni dans NPM. Ce n'est pas une erreur : un appel réglé dans l'application elle-même reste invisible.
- Les redirections de Nginx Proxy Manager sont lues dans ses fichiers, sans identifiant. Seuls les domaines, les adresses et les ports quittent l'agent. NPM peut tourner dans Swarm, Compose ou Kubernetes.
- Swarm ne sait pas modifier un secret. Nexora crée `nom.v1`, `nom.v2`, relance les services choisis, puis recrée le secret d'origine avec la nouvelle valeur. Un redéploiement garde ainsi la dernière valeur. La valeur n'est gardée qu'en mémoire, le temps des relances.
- Un fichier de configuration se modifie depuis « Secrets et fichiers », après un aperçu. Chaque enregistrement crée une version : `nom.v2` dans Swarm, une copie de l'ancien contenu dans Kubernetes. Les 10 précédentes restent, et se reprennent en un clic. Reportez la modification dans votre fichier de stack : le redéployer remettrait l'ancien contenu, et Nexora vous le signalerait.
- La page « Sécurité » examine les services en place : port ouvert, mot de passe en clair, image non fixée, conteneur qui a tous les droits, faille critique. Un conseil s'applique après l'aperçu habituel, ou s'écarte.
- La fiche d'un service règle aussi sa vérification de santé, son compte, ses droits, sa mémoire réservée et sa relance. Pour le reste, la définition complète d'un service Swarm se modifie au format Compose ; seules les lignes changées s'appliquent.
- Pour chercher les failles d'une image qui n'est que dans Kubernetes, Docker la télécharge, puis la retire.
- Les liens de la carte sont déduits des variables d'environnement, de NPM et des ports publiés.
- « Trafic en direct » montre en plus les vraies requêtes : des particules sur la carte, la page « Requêtes » avec le parcours de chacune, le débit, les durées et les erreurs de chaque service. La mesure est coupée au départ. Elle lit les échanges entre conteneurs, sans rien modifier ni ralentir vos services, et ne garde ni contenu, ni cookie, ni mot de passe. Un échange chiffré entre deux services est compté sans son adresse. À fort trafic, tout est compté, mais seuls les erreurs et un échantillon restent dans la liste. Rien n'est écrit sur le disque.
- « Mettre à jour » propose trois façons de changer de version. « Progressive » remplace les répliques une par une. « Canary » lance la nouvelle version à côté et lui envoie 5 % des visiteurs, puis la part que vous choisissez. « Blue-green » la lance sans visiteur, puis bascule tout le monde d'un coup. Si la nouvelle version s'arrête ou dépasse 2 % d'erreurs, les visiteurs reviennent seuls sur l'ancienne.
- Le partage est écrit dans les réglages avancés du domaine, dans Nginx Proxy Manager, et retiré à la fin. Un même visiteur garde la même version. Canary et Blue-green demandent donc un domaine de NPM, et ne sont pas proposés pour une base de données, un service d'une seule réplique qui écrit dans un volume, ou un service Compose. Le retour automatique sur erreurs demande la mesure du trafic, et que Nexora soit connecté à NPM.

Docker, donc Swarm, se met à jour depuis « Orchestrateurs » sur Debian et Ubuntu, avec les paquets du système. Tous les conteneurs du serveur s'arrêtent le temps de l'échange, Nexora compris : la suite est confiée à systemd. L'état de Swarm et les anciens paquets sont gardés avant, dans `/var/lib/nexora/save`. Si la nouvelle version ne démarre pas, l'ancienne revient.

Un terminal s'ouvre depuis la fiche d'un service, dans le conteneur et avec son compte. Il demande une identité vérifiée depuis moins de dix minutes, s'inscrit au journal, se ferme après 30 minutes sans frappe, et arrête en se fermant ce qui y tournait. Aucun terminal ne s'ouvre dans les services de Nexora ni sur le serveur.

## Développer

Prérequis : Go 1.27, Node 24, pnpm 10 et un Docker en mode Swarm.

```sh
go test ./...
cd web && pnpm install && pnpm test && pnpm lint
pnpm dev     # interface seule, reliée à http://localhost:7600 ou à NEXORA_API
pnpm types   # après un changement de l'API : régénère openapi.yaml et les types
```

| Dossier | Contenu |
| --- | --- |
| `cmd/nexora` | Point d'entrée. Une seule image, plusieurs rôles. |
| `internal/core` | Modèle commun et règles, sans dépendance à un orchestrateur. |
| `internal/adapters` | Un adaptateur par orchestrateur : Swarm et Compose, puis Kubernetes. |
| `internal/state` | Dernier état connu et diffusion en direct. |
| `internal/registry` | Versions d'une image et registres privés. |
| `internal/auth`, `internal/store` | Compte, sessions, passkeys, base SQLite. |
| `web` | Interface React. |
