package main

import (
	"encoding/binary"
	"net/netip"
	"syscall"
	"time"
	"unsafe"
)

var (
	iphlp        = syscall.NewLazyDLL("iphlpapi.dll")
	pIcmpOpen    = iphlp.NewProc("IcmpCreateFile")
	pIcmpClose   = iphlp.NewProc("IcmpCloseHandle")
	pIcmpSend    = iphlp.NewProc("IcmpSendEcho")
	pBestRoute   = iphlp.NewProc("GetBestRoute")
	icmpExpired  = uint32(11013)
	pingContents = []byte("Command Center")
)

type ipOptions struct {
	ttl, tos, flags, size uint8
	data                  uintptr
}

type echoReply struct {
	addr, status, ms uint32
	size, _          uint16
	data             uintptr
	options          ipOptions
}

func addr4(n uint32) netip.Addr {
	var b [4]byte
	binary.LittleEndian.PutUint32(b[:], n)
	return netip.AddrFrom4(b)
}

// pingOnce uses Windows' own ping, which needs no administrator.
func pingOnce(to netip.Addr, steps int, wait time.Duration) echo {
	h, _, _ := pIcmpOpen.Call()
	if h == 0 || h == ^uintptr(0) {
		return echo{}
	}
	defer pIcmpClose.Call(h)
	b := to.As4()
	opt := ipOptions{ttl: 128}
	if steps > 0 {
		opt.ttl = uint8(steps)
	}
	buf := make([]uint64, 64) // aligned, with room for an error's copy of the packet
	began := time.Now()
	n, _, _ := pIcmpSend.Call(h, uintptr(binary.LittleEndian.Uint32(b[:])), uintptr(unsafe.Pointer(&pingContents[0])), uintptr(len(pingContents)),
		uintptr(unsafe.Pointer(&opt)), uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)*8), uintptr(wait/time.Millisecond))
	took := float64(time.Since(began)) / float64(time.Millisecond)
	if n == 0 {
		return echo{}
	}
	r := (*echoReply)(unsafe.Pointer(&buf[0]))
	return echo{from: addr4(r.addr), ms: min(took, float64(r.ms)+1), ok: r.status == 0, expired: r.status == icmpExpired}
}

// defaultRoute gives the router's address. It's empty if the way out has none, as with some VPNs.
func defaultRoute() (netip.Addr, bool) {
	b := netOutside[0].As4()
	var row [14]uint32 // MIB_IPFORWARDROW: the next hop is the fourth, the kind the sixth
	if e, _, _ := pBestRoute.Call(uintptr(binary.LittleEndian.Uint32(b[:])), 0, uintptr(unsafe.Pointer(&row[0]))); e != 0 {
		return netip.Addr{}, false
	}
	if a := addr4(row[3]); row[5] == 4 && !a.IsUnspecified() {
		return a, true
	}
	return netip.Addr{}, true
}
