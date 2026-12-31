// Package probe mesure les échanges entre les conteneurs d'un serveur. Il lit
// une copie des paquets de chaque conteneur et ne modifie rien : arrêté, il ne
// manque à personne.
package probe

import (
	"encoding/binary"
	"net/netip"
	"time"

	"golang.org/x/net/bpf"
)

// snap est ce qui est lu de chaque paquet : assez pour un début de requête.
const snap = 2048

const (
	flagFIN = 1
	flagSYN = 2
	flagRST = 4
	flagACK = 16
)

// packet est un segment TCP. Data n'en est que le début, Size sa vraie taille.
type packet struct {
	at       time.Time
	out      bool // envoyé par ce conteneur
	src, dst netip.AddrPort
	flags    byte
	seq      uint32
	size     int
	data     []byte
}

// parse lit un paquet IP.
func parse(b []byte) (p packet, ok bool) {
	if len(b) < 40 {
		return p, false
	}
	var src, dst netip.Addr
	var head, total int
	switch b[0] >> 4 {
	case 4:
		head, total = int(b[0]&15)*4, int(binary.BigEndian.Uint16(b[2:]))
		if b[9] != 6 || binary.BigEndian.Uint16(b[6:])&0x1fff != 0 {
			return p, false
		}
		src, dst = netip.AddrFrom4([4]byte(b[12:16])), netip.AddrFrom4([4]byte(b[16:20]))
	case 6:
		head, total = 40, 40+int(binary.BigEndian.Uint16(b[4:]))
		if b[6] != 6 {
			return p, false
		}
		src, dst = netip.AddrFrom16([16]byte(b[8:24])).Unmap(), netip.AddrFrom16([16]byte(b[24:40])).Unmap()
	default:
		return p, false
	}
	if head < 20 || len(b) < head+20 {
		return p, false
	}
	t := b[head:]
	off := int(t[12]>>4) * 4
	if off < 20 || total < head+off {
		return p, false
	}
	p.src = netip.AddrPortFrom(src, binary.BigEndian.Uint16(t))
	p.dst = netip.AddrPortFrom(dst, binary.BigEndian.Uint16(t[2:]))
	p.seq, p.flags = binary.BigEndian.Uint32(t[4:]), t[13]
	p.size = total - head - off
	if len(t) > off {
		p.data = t[off:min(len(t), off+p.size)]
	}
	return p, true
}

// filter est appliqué par le noyau : les simples accusés de réception, qui sont
// la moitié des paquets, n'arrivent jamais jusqu'ici.
func filter() ([]bpf.RawInstruction, error) {
	const drop, keep = 21, 22
	to := func(at, target int) uint8 { return uint8(target - at - 1) }
	return bpf.Assemble([]bpf.Instruction{
		0:  bpf.LoadAbsolute{Off: 0, Size: 1},
		1:  bpf.ALUOpConstant{Op: bpf.ALUOpShiftRight, Val: 4},
		2:  bpf.JumpIf{Cond: bpf.JumpEqual, Val: 6, SkipTrue: to(2, 19)},
		3:  bpf.JumpIf{Cond: bpf.JumpNotEqual, Val: 4, SkipTrue: to(3, drop)},
		4:  bpf.LoadAbsolute{Off: 9, Size: 1},
		5:  bpf.JumpIf{Cond: bpf.JumpNotEqual, Val: 6, SkipTrue: to(5, drop)},
		6:  bpf.LoadAbsolute{Off: 6, Size: 2},
		7:  bpf.JumpIf{Cond: bpf.JumpBitsSet, Val: 0x1fff, SkipTrue: to(7, drop)},
		8:  bpf.LoadMemShift{Off: 0},
		9:  bpf.LoadIndirect{Off: 13, Size: 1},
		10: bpf.JumpIf{Cond: bpf.JumpBitsSet, Val: flagFIN | flagSYN | flagRST, SkipTrue: to(10, keep)},
		11: bpf.LoadIndirect{Off: 12, Size: 1},
		12: bpf.ALUOpConstant{Op: bpf.ALUOpShiftRight, Val: 4},
		13: bpf.ALUOpConstant{Op: bpf.ALUOpShiftLeft, Val: 2},
		14: bpf.ALUOpX{Op: bpf.ALUOpAdd},
		15: bpf.TAX{},
		16: bpf.LoadAbsolute{Off: 2, Size: 2},
		17: bpf.JumpIfX{Cond: bpf.JumpGreaterThan, SkipTrue: to(17, keep)},
		18: bpf.Jump{Skip: uint32(to(18, drop))},
		19: bpf.LoadAbsolute{Off: 6, Size: 1},
		20: bpf.JumpIf{Cond: bpf.JumpEqual, Val: 6, SkipTrue: to(20, keep)},
		21: bpf.RetConstant{Val: 0},
		22: bpf.RetConstant{Val: snap},
	})
}
