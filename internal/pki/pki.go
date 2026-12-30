// Package pki crée et charge les certificats qui protègent les échanges entre
// le serveur et les agents. Chaque côté vérifie l'identité de l'autre.
package pki

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"os"
	"time"
)

const (
	AgentName  = "nexora-agent"
	ServerName = "nexora-server"
	validity   = 10 * 365 * 24 * time.Hour
)

// Bundles contient, pour chaque rôle, l'autorité, le certificat et la clé.
type Bundles struct{ Agent, Server []byte }

// Generate crée une autorité, signe un certificat par rôle, puis oublie la clé
// de l'autorité : personne ne pourra en signer un troisième.
func Generate(now time.Time) (Bundles, error) {
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return Bundles{}, err
	}
	ca := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "Nexora"},
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(validity),
		IsCA: true, BasicConstraintsValid: true, MaxPathLenZero: true, KeyUsage: x509.KeyUsageCertSign,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, ca, ca, &caKey.PublicKey, caKey)
	if err != nil {
		return Bundles{}, err
	}
	issue := func(serial int64, name string, usage x509.ExtKeyUsage) ([]byte, error) {
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			return nil, err
		}
		cert := &x509.Certificate{
			SerialNumber: big.NewInt(serial), Subject: pkix.Name{CommonName: name}, DNSNames: []string{name},
			NotBefore: ca.NotBefore, NotAfter: ca.NotAfter,
			KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{usage},
		}
		der, err := x509.CreateCertificate(rand.Reader, cert, ca, &key.PublicKey, caKey)
		if err != nil {
			return nil, err
		}
		keyDER, err := x509.MarshalPKCS8PrivateKey(key)
		if err != nil {
			return nil, err
		}
		var out bytes.Buffer
		for _, b := range []*pem.Block{{Type: "CERTIFICATE", Bytes: der}, {Type: "CERTIFICATE", Bytes: caDER}, {Type: "PRIVATE KEY", Bytes: keyDER}} {
			if err := pem.Encode(&out, b); err != nil {
				return nil, err
			}
		}
		return out.Bytes(), nil
	}
	agent, err := issue(2, AgentName, x509.ExtKeyUsageServerAuth)
	if err != nil {
		return Bundles{}, err
	}
	server, err := issue(3, ServerName, x509.ExtKeyUsageClientAuth)
	return Bundles{Agent: agent, Server: server}, err
}

func load(path string) (tls.Certificate, *x509.CertPool, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return tls.Certificate{}, nil, fmt.Errorf("lire le certificat : %w", err)
	}
	cert, err := tls.X509KeyPair(data, data)
	if err != nil {
		return tls.Certificate{}, nil, fmt.Errorf("certificat illisible : %w", err)
	}
	if len(cert.Certificate) != 2 {
		return tls.Certificate{}, nil, errors.New("le certificat doit être suivi de son autorité")
	}
	ca, err := x509.ParseCertificate(cert.Certificate[1])
	if err != nil {
		return tls.Certificate{}, nil, err
	}
	pool := x509.NewCertPool()
	pool.AddCert(ca)
	return cert, pool, nil
}

func AgentConfig(path string) (*tls.Config, error) {
	cert, pool, err := load(path)
	if err != nil {
		return nil, err
	}
	return &tls.Config{
		MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{cert},
		ClientAuth: tls.RequireAndVerifyClientCert, ClientCAs: pool,
	}, nil
}

func ServerConfig(path string) (*tls.Config, error) {
	cert, pool, err := load(path)
	if err != nil {
		return nil, err
	}
	return &tls.Config{
		MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{cert},
		RootCAs: pool, ServerName: AgentName,
	}, nil
}
