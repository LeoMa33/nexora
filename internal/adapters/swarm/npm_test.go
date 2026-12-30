package swarm

import (
	"archive/tar"
	"bytes"
	"testing"
)

const proxyHost = `
map $scheme $hsts_header { https "max-age=63072000"; }
server {
  set $forward_scheme http;
  set $server         "nuage_nextcloud";
  set $port           80;

  listen 80;
  server_name nuage.exemple.fr www.exemple.fr;

  proxy_set_header X-Jeton "valeur-privee";
  location /api {
    proxy_pass       http://boutique_api:3000/v1;
  }
  location / {
    # Proxy!
    include conf.d/include/proxy.conf;
  }
}
`

const stream = `
server {
  listen 2222 reuseport;
  #listen [::]:2222 reuseport;
  proxy_pass outils_gitea:22;
}
`

func TestReadNPM(t *testing.T) {
	var buf bytes.Buffer
	w := tar.NewWriter(&buf)
	for name, text := range map[string]string{"proxy_host/1.conf": proxyHost, "proxy_host/2.conf.err": proxyHost} {
		_ = w.WriteHeader(&tar.Header{Name: name, Typeflag: tar.TypeReg, Size: int64(len(text)), Mode: 0o600})
		_, _ = w.Write([]byte(text))
	}
	_ = w.Close()
	routes, err := parseNPM(&buf)
	if err != nil || len(routes) != 2 {
		t.Fatalf("%+v, %v", routes, err)
	}
	if r := routes[0]; r.Host != "nuage_nextcloud" || r.Port != 80 || len(r.Entries) != 2 || r.Entries[0] != "nuage.exemple.fr" {
		t.Errorf("cible principale : %+v", r)
	}
	if r := routes[1]; r.Host != "boutique_api" || r.Port != 3000 {
		t.Errorf("chemin particulier : %+v", r)
	}
	if r := parseNPMFile(stream); len(r) != 1 || r[0].Host != "outils_gitea" || r[0].Port != 22 || r[0].Entries[0] != ":2222" {
		t.Errorf("flux : %+v", r)
	}
}
