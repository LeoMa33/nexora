#!/bin/sh
# Écrit par Nexora. Met Docker à jour depuis un service systemd : Nexora s'arrête
# avec Docker et ne peut pas suivre lui-même l'opération.
cd "$(dirname "$0")" || exit 1
export DEBIAN_FRONTEND=noninteractive APT_LISTCHANGES_FRONTEND=none NEEDRESTART_SUSPEND=1
say() { echo "$1" >etat.tmp && mv etat.tmp etat; }
paquets() { apt-get -y -o DPkg::Lock::Timeout=300 -o Dpkg::Options::=--force-confdef -o Dpkg::Options::=--force-confold install "$@"; }
# Tout s'arrête avant l'échange : un containerd resté sur l'ancienne version ne
# saurait plus lancer aucun conteneur.
arret() { systemctl stop docker.socket docker containerd; }
# Docker répond, ce serveur a retrouvé sa place dans Swarm, et un conteneur au
# moins tourne : Nexora, à défaut d'autre.
debout() {
	systemctl start docker.socket 2>/dev/null
	systemctl start docker
	n=0
	while [ $n -lt 90 ]; do
		s=$(timeout 10 docker info --format '{{if not .ServerErrors}}{{.Swarm.LocalNodeState}}{{end}}' 2>/dev/null)
		[ -n "$s" ] && { [ ! -e swarm ] || [ "$s" = active ]; } && [ -n "$(timeout 10 docker ps -q)" ] && return 0
		systemctl is-failed -q docker && return 1
		n=$((n + 1))
		sleep 2
	done
	return 1
}
relancer() { [ ! -s conteneurs ] || xargs docker start <conteneurs; }

sleep 5
arret
if paquets --only-upgrade $(cat paquets) && debout; then
	relancer
	say done
	exit 0
fi
echo "La nouvelle version ne démarre pas. Retour à l'ancienne."
if ls avant/*.deb >/dev/null 2>&1; then
	arret
	systemctl reset-failed docker.socket docker containerd
	dpkg --force-confdef --force-confold -i avant/*.deb || paquets --allow-downgrades ./avant/*.deb
fi
if debout; then
	relancer
	say reverted
else
	say failed
fi
