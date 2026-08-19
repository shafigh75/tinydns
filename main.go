package main

import (
	"encoding/binary"
	"encoding/json"
	"flag"
	"fmt"
	"net"
	"os"
	"strings"
)

type zone map[string]string

func loadZones(path string) (zone, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var raw zone
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, err
	}
	z := make(zone, len(raw))
	for k, v := range raw {
		z[strings.ToLower(strings.TrimSuffix(k, "."))] = v
	}
	return z, nil
}

func parseAddr(a string) *net.UDPAddr {
	ua, err := net.ResolveUDPAddr("udp", a)
	if err != nil {
		fmt.Println("invalid address:", err)
		os.Exit(1)
	}
	return ua
}

func main() {
	addr := flag.String("addr", ":5353", "UDP address to listen on")
	flag.Parse()

	zones, err := loadZones("zones.json")
	if err != nil {
		fmt.Println("failed to load zones:", err)
		os.Exit(1)
	}

	conn, err := net.ListenUDP("udp", parseAddr(*addr))
	if err != nil {
		fmt.Println("failed to listen:", err)
		os.Exit(1)
	}
	defer conn.Close()
	fmt.Println("DNS server listening on udp", *addr)

	buf := make([]byte, 512)
	for {
		n, addr, err := conn.ReadFromUDP(buf)
		if err != nil {
			fmt.Println("read error:", err)
			continue
		}
		resp, ok := handleRequest(buf[:n], zones)
		if !ok {
			continue
		}
		if _, err := conn.WriteToUDP(resp, addr); err != nil {
			fmt.Println("write error:", err)
		}
	}
}

func handleRequest(req []byte, zones zone) ([]byte, bool) {
	if len(req) < 12 {
		return nil, false
	}
	id := req[0:2]
	qdcount := binary.BigEndian.Uint16(req[4:6])
	if qdcount == 0 {
		return nil, false
	}

	qname, off, ok := readQName(req, 12)
	if !ok {
		return nil, false
	}
	if off+4 > len(req) {
		return nil, false
	}
	qtype := binary.BigEndian.Uint16(req[off : off+2])

	question := req[12 : off+4]

	header := make([]byte, 12)
	copy(header[0:2], id)
	copy(header[4:6], req[4:6])
	binary.BigEndian.PutUint16(header[8:10], 0)
	binary.BigEndian.PutUint16(header[10:12], 0)

	resp := append([]byte{}, header...)
	resp = append(resp, question...)

	if qtype == 1 { // A record
		if ipStr, found := zones[qname]; found {
			ip := net.ParseIP(ipStr)
			if ip4 := ip.To4(); ip4 != nil {
				binary.BigEndian.PutUint16(resp[2:4], 0x8580) // QR, AA, RD, RA
				binary.BigEndian.PutUint16(resp[6:8], 1)      // ANCOUNT
				resp = append(resp, 0xC0, 0x0C)              // name pointer
				resp = append(resp, 0x00, 0x01)             // type A
				resp = append(resp, 0x00, 0x01)             // class IN
				resp = append(resp, 0x00, 0x00, 0x00, 0x3c) // TTL 60
				resp = append(resp, 0x00, 0x04)             // RDLENGTH
				resp = append(resp, ip4...)
				return resp, true
			}
		}
	}

	// Not found -> NXDOMAIN
	binary.BigEndian.PutUint16(resp[2:4], 0x8183) // QR, RD, RA, RCODE=3
	binary.BigEndian.PutUint16(resp[6:8], 0)
	return resp, true
}

func readQName(msg []byte, off int) (string, int, bool) {
	var labels []string
	for {
		if off >= len(msg) {
			return "", 0, false
		}
		length := int(msg[off])
		if length == 0 {
			off++
			break
		}
		if length&0xC0 != 0 {
			return "", 0, false
		}
		off++
		if off+length > len(msg) {
			return "", 0, false
		}
		labels = append(labels, string(msg[off:off+length]))
		off += length
	}
	return strings.Join(labels, "."), off, true
}
