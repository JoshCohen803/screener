package main

import (
	"fmt"
	"net"
)

// portsInUse reports why the phone engine can't start yet (another program holds a port), or "".
func portsInUse(s Settings) string {
	addrs := []string{"0.0.0.0"}
	if ifs, err := net.InterfaceAddrs(); err == nil {
		for _, a := range ifs {
			if ipn, ok := a.(*net.IPNet); ok && ipn.IP.To4() != nil {
				addrs = append(addrs, ipn.IP.String())
			}
		}
	}
	udp := []int{s.Audio.LocalSIPPort}
	if s.Handset.Enabled {
		udp = append(udp, s.Handset.LocalPort)
	}
	for _, p := range udp {
		for _, a := range addrs {
			c, err := net.ListenPacket("udp4", fmt.Sprintf("%s:%d", a, p))
			if err != nil {
				return fmt.Sprintf("SIP port %d is in use by another program (other phone software?)", p)
			}
			c.Close()
		}
	}
	l, err := net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", eslPort))
	if err != nil {
		return fmt.Sprintf("internal port %d is in use by another program (another FreeSWITCH?)", eslPort)
	}
	l.Close()
	return ""
}
