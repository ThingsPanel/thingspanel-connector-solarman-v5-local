// Isolated synthetic V5 data logger, permits only P048's three exact FC03 reads.
// No external calls, control endpoint or real device data.
package main

import (
	"encoding/binary"
	"io"
	"log"
	"net"
	"time"
)

func crc(data []byte) uint16 {
	var table [256]uint16
	for i := range table {
		r := uint16(i)
		for j := 0; j < 8; j++ {
			if r&1 != 0 {
				r = (r >> 1) ^ 0xa001
			} else {
				r >>= 1
			}
		}
		table[i] = r
	}
	r := uint16(0xffff)
	for _, b := range data {
		r = r>>8 ^ table[byte(r)^b]
	}
	return r
}
func checksum(data []byte) byte {
	var s int
	for _, b := range data {
		s += int(b)
	}
	return byte(s % 256)
}
func response(serial uint32, seq byte, raw uint32) []byte {
	rtu := []byte{1, 3, 4, byte(raw >> 8), byte(raw), byte(raw >> 24), byte(raw >> 16)}
	rtu = binary.LittleEndian.AppendUint16(rtu, crc(rtu))
	payload := make([]byte, 14)
	payload[0] = 2
	payload = append(payload, rtu...)
	b := []byte{0xa5, byte(len(payload)), byte(len(payload) >> 8), 0x10, 0x15, seq, 0}
	b = binary.LittleEndian.AppendUint32(b, serial)
	b = append(b, payload...)
	return append(b, checksum(b[1:]), 0x15)
}
func handle(c net.Conn, serial uint32, values map[uint16]uint32) {
	defer c.Close()
	c.SetDeadline(time.Now().Add(30 * time.Second))
	for i := 0; i < 3; i++ {
		req := make([]byte, 36)
		if _, e := io.ReadFull(c, req); e != nil {
			return
		}
		if req[0] != 0xa5 || binary.LittleEndian.Uint16(req[1:3]) != 23 || req[3] != 0x10 || req[4] != 0x45 || binary.LittleEndian.Uint32(req[7:11]) != serial || req[11] != 2 || req[26] != 1 || req[27] != 3 || binary.BigEndian.Uint16(req[30:32]) != 2 || binary.LittleEndian.Uint16(req[32:34]) != crc(req[26:32]) || req[34] != checksum(req[1:34]) || req[35] != 0x15 {
			return
		}
		addr := binary.BigEndian.Uint16(req[28:30])
		raw, ok := values[addr]
		if !ok {
			return
		}
		if _, e := c.Write(response(serial, req[5], raw)); e != nil {
			return
		}
	}
}
func serve(port string, serial uint32, vals map[uint16]uint32) {
	l, e := net.Listen("tcp", ":"+port)
	if e != nil {
		log.Fatal(e)
	}
	defer l.Close()
	for {
		c, e := l.Accept()
		if e != nil {
			log.Fatal(e)
		}
		go handle(c, serial, vals)
	}
}
func main() {
	go serve("8899", 1234567890, map[uint16]uint32{86: 12345, 63: 700001, 16: 20000})
	serve("8900", 2345678901, map[uint16]uint32{86: 0, 63: 425, 16: 8000})
}
