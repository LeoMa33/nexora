package firewall

import (
	"encoding/binary"
	"fmt"

	"github.com/google/nftables"
	"github.com/google/nftables/expr"
	"golang.org/x/sys/unix"

	"github.com/LeoMa33/nexora/internal/core"
)

// tableName est la seule table que Nexora touche. Les règles de Docker, d'ufw
// ou les vôtres restent telles quelles.
const tableName = "nexora"

// load remplace d'un seul coup les règles de Nexora. Elles s'appliquent avant
// que Docker ne redirige le paquet : un port publié se ferme donc par son
// numéro public, comme celui d'un programme du serveur.
func load(uplinks []string, closed []core.PortRef) error {
	c, err := nftables.New()
	if err != nil {
		return err
	}
	table := c.AddTable(&nftables.Table{Family: nftables.TableFamilyINet, Name: tableName})
	c.DelTable(table)
	if len(closed) > 0 {
		c.AddTable(table)
		accept := nftables.ChainPolicyAccept
		chain := c.AddChain(&nftables.Chain{
			Name: "entree", Table: table, Type: nftables.ChainTypeFilter,
			Hooknum: nftables.ChainHookPrerouting, Priority: nftables.ChainPriorityMangle, Policy: &accept,
		})
		for _, name := range uplinks {
			for _, p := range closed {
				c.AddRule(&nftables.Rule{Table: table, Chain: chain, Exprs: drop(name, p)})
			}
		}
	}
	if err := c.Flush(); err != nil {
		return fmt.Errorf("appliquer les règles : %w", err)
	}
	return nil
}

// drop jette ce qui entre par une interface vers un port. Les réponses à une
// connexion ouverte par le serveur vont dans l'autre sens et passent.
func drop(uplink string, p core.PortRef) []expr.Any {
	name := make([]byte, unix.IFNAMSIZ)
	copy(name, uplink)
	proto := byte(unix.IPPROTO_TCP)
	if p.Protocol == "udp" {
		proto = unix.IPPROTO_UDP
	}
	equal := func(data []byte) *expr.Cmp { return &expr.Cmp{Op: expr.CmpOpEq, Register: 1, Data: data} }
	return []expr.Any{
		&expr.Meta{Key: expr.MetaKeyIIFNAME, Register: 1}, equal(name),
		&expr.Meta{Key: expr.MetaKeyL4PROTO, Register: 1}, equal([]byte{proto}),
		&expr.Payload{DestRegister: 1, Base: expr.PayloadBaseTransportHeader, Offset: 2, Len: 2},
		equal(binary.BigEndian.AppendUint16(nil, uint16(p.Port))),
		&expr.Ct{Key: expr.CtKeyDIRECTION, Register: 1}, equal([]byte{0}),
		&expr.Counter{},
		&expr.Verdict{Kind: expr.VerdictDrop},
	}
}

// loaded compte les règles de Nexora encore en place dans le noyau.
func loaded() (int, error) {
	c, err := nftables.New()
	if err != nil {
		return 0, err
	}
	tables, err := c.ListTablesOfFamily(nftables.TableFamilyINet)
	if err != nil {
		return 0, err
	}
	for _, t := range tables {
		if t.Name == tableName {
			rules, err := c.GetRules(t, &nftables.Chain{Name: "entree", Table: t})
			return len(rules), err
		}
	}
	return 0, nil
}
