package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"strconv"
	"strings"
	"time"
)

type endpointConfig struct {
	host, addr        string
	serial            uint32
	slave             byte
	timeout, interval time.Duration
}
type sample struct {
	remoteID, name string
	values         map[string]any
	observed       time.Time
}

const maxPayload = 1024
const maxPreamble = 256

var fixedRegisters = [3]uint16{86, 63, 16}

func parseConfig(v map[string]any) (endpointConfig, error) {
	c := endpointConfig{host: strings.ToLower(strings.Trim(value(v, "host"), "[]"))}
	if c.host == "" || strings.ContainsAny(c.host, "/\\@?#% \r\n\t") || (strings.Contains(c.host, ":") && net.ParseIP(c.host) == nil) {
		return c, errors.New("host must be authorized logger hostname/IP without URL/port")
	}
	for _, key := range []string{"username", "password", "auth", "token", "api_key", "register", "registers", "function_code", "write", "serial"} {
		if raw, ok := v[key]; ok && raw != nil {
			return c, errors.New("unsupported credential, arbitrary register or control configuration")
		}
	}
	var raw string
	switch x := v["logger_serial"].(type) {
	case string:
		raw = x
	case float64:
		if x != math.Trunc(x) || x < 1 || x > math.MaxUint32 {
			return c, errors.New("invalid logger serial")
		}
		raw = strconv.FormatUint(uint64(x), 10)
	case int:
		if x < 1 {
			return c, errors.New("invalid logger serial")
		}
		raw = strconv.Itoa(x)
	default:
		return c, errors.New("logger_serial required")
	}
	n, e := strconv.ParseUint(raw, 10, 32)
	if e != nil || n == 0 {
		return c, errors.New("logger_serial must be nonzero decimal uint32")
	}
	c.serial = uint32(n)
	port, e := numeric(v, "port", 8899, 1, 65535)
	if e != nil {
		return c, e
	}
	c.addr = net.JoinHostPort(c.host, strconv.Itoa(port))
	slave, e := numeric(v, "modbus_id", 1, 1, 247)
	if e != nil {
		return c, e
	}
	c.slave = byte(slave)
	t, e := numeric(v, "timeout_seconds", 10, 2, 30)
	if e != nil {
		return c, e
	}
	c.timeout = time.Duration(t) * time.Second
	i, e := numeric(v, "interval_seconds", 30, 10, 3600)
	if e != nil {
		return c, e
	}
	c.interval = time.Duration(i) * time.Second
	return c, nil
}
func remoteID(c endpointConfig) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("solarman-v5:%d:%d", c.serial, c.slave)))
	return "solar-" + hex.EncodeToString(sum[:16])
}
func sum8(b []byte) byte {
	var x byte
	for _, v := range b {
		x += v
	}
	return x
}
func crc16(b []byte) uint16 {
	crc := uint16(0xffff)
	for _, v := range b {
		crc ^= uint16(v)
		for i := 0; i < 8; i++ {
			carry := crc & 1
			crc >>= 1
			if carry != 0 {
				crc ^= 0xa001
			}
		}
	}
	return crc
}
func appendCRC(p []byte) []byte { return binary.LittleEndian.AppendUint16(p, crc16(p)) }
func crcOK(b []byte) bool {
	return len(b) >= 3 && binary.LittleEndian.Uint16(b[len(b)-2:]) == crc16(b[:len(b)-2])
}

// Exactly three read-only FC03 two-word register addresses defined by P048 pinned source.
func buildRequest(serial uint32, slave, seq byte, addr uint16) ([]byte, error) {
	allowed := false
	for _, a := range fixedRegisters {
		if a == addr {
			allowed = true
		}
	}
	if !allowed || serial == 0 || slave == 0 || slave > 247 {
		return nil, errors.New("unsupported register or identity")
	}
	p := []byte{slave, 3, byte(addr >> 8), byte(addr), 0, 2}
	p = appendCRC(p)
	payload := make([]byte, 15)
	payload[0] = 2
	payload = append(payload, p...)
	frame := make([]byte, 11)
	frame[0] = 0xa5
	binary.LittleEndian.PutUint16(frame[1:], uint16(len(payload)))
	frame[3] = 0x10
	frame[4] = 0x45
	frame[5] = seq
	binary.LittleEndian.PutUint32(frame[7:], serial)
	frame = append(frame, payload...)
	frame = append(frame, sum8(frame[1:]), 0x15)
	return frame, nil
}
func readFrame(r io.Reader) ([]byte, error) {
	var b [1]byte
	for skipped := 0; skipped <= maxPreamble; skipped++ {
		if _, e := io.ReadFull(r, b[:]); e != nil {
			return nil, errors.New("V5 response unavailable")
		}
		if b[0] != 0xa5 {
			if skipped == maxPreamble {
				return nil, errors.New("V5 preamble limit")
			}
			continue
		}
		var lenBytes [2]byte
		if _, e := io.ReadFull(r, lenBytes[:]); e != nil {
			return nil, errors.New("truncated V5 frame header")
		}
		n := int(binary.LittleEndian.Uint16(lenBytes[:]))
		if n < 1 || n > maxPayload {
			return nil, errors.New("V5 frame payload length invalid")
		}
		frame := make([]byte, n+13)
		frame[0] = 0xa5
		copy(frame[1:3], lenBytes[:])
		if _, e := io.ReadFull(r, frame[3:]); e != nil {
			return nil, errors.New("truncated V5 frame")
		}
		if frame[len(frame)-1] != 0x15 || sum8(frame[1:len(frame)-2]) != frame[len(frame)-2] {
			return nil, errors.New("V5 frame checksum/end invalid")
		}
		return frame, nil
	}
	return nil, errors.New("V5 start byte missing")
}
func readValue(r io.Reader, serial uint32, slave, seq byte) (uint32, error) {
	// Tolerate at most four validated stale responses or keepalive frames. Never emit acknowledgement or control frames.
	for count := 0; count < 5; count++ {
		frame, e := readFrame(r)
		if e != nil {
			return 0, e
		}
		if binary.LittleEndian.Uint32(frame[7:11]) != serial {
			return 0, errors.New("V5 logger serial mismatch")
		}
		if frame[3] != 0x10 {
			return 0, errors.New("V5 control mismatch")
		}
		// Known spurious logger keepalives. Ignore without responding, bounded by frame count/deadline.
		if frame[4] == 0x47 || frame[4] == 0x17 {
			continue
		}
		if frame[4] != 0x15 {
			return 0, errors.New("V5 response control mismatch")
		}
		if frame[5] != seq {
			continue
		}
		if len(frame) < 25+5+2 || frame[11] != 2 {
			return 0, errors.New("V5 response payload invalid")
		}
		rtu := frame[25 : len(frame)-2]
		// Compatibility with exactly two trailing zero bytes on some loggers.
		if (len(rtu) == 11 || len(rtu) == 7) && rtu[len(rtu)-1] == 0 && rtu[len(rtu)-2] == 0 && crcOK(rtu[:len(rtu)-2]) {
			rtu = rtu[:len(rtu)-2]
		}
		if len(rtu) < 5 || !crcOK(rtu) || rtu[0] != slave {
			return 0, errors.New("Modbus CRC or slave invalid")
		}
		if rtu[1] == 0x83 && len(rtu) == 5 {
			return 0, errors.New("Modbus exception")
		}
		if rtu[1] != 3 || len(rtu) != 9 || rtu[2] != 4 {
			return 0, errors.New("Modbus FC03/byte count invalid")
		}
		// Source uint32s: big-endian words, least significant word first.
		lo := uint32(binary.BigEndian.Uint16(rtu[3:5]))
		hi := uint32(binary.BigEndian.Uint16(rtu[5:7]))
		return hi<<16 | lo, nil
	}
	return 0, errors.New("V5 matching sequence not received")
}
func collect(ctx context.Context, c endpointConfig, allow []*net.IPNet) (sample, error) {
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	conn, e := dialAllowed(ctx, "tcp", c.addr, allow)
	if e != nil {
		return sample{}, e
	}
	defer conn.Close()
	deadline, _ := ctx.Deadline()
	if e = conn.SetDeadline(deadline); e != nil {
		return sample{}, errors.New("V5 deadline unavailable")
	}
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	var seq [1]byte
	if _, e = rand.Read(seq[:]); e != nil {
		return sample{}, errors.New("sequence unavailable")
	}
	keys := [3]string{"pv_ac_power_w", "pv_total_energy_kwh", "rated_power_w"}
	vals := map[string]any{}
	for i, addr := range fixedRegisters {
		frame, e := buildRequest(c.serial, c.slave, seq[0], addr)
		if e != nil {
			return sample{}, e
		}
		n, e := conn.Write(frame)
		if e != nil || n != len(frame) {
			return sample{}, errors.New("V5 request send failed")
		}
		raw, e := readValue(conn, c.serial, c.slave, seq[0])
		if e != nil {
			return sample{}, e
		}
		vals[keys[i]] = float64(raw) / 10
		seq[0]++
	}
	return sample{remoteID: remoteID(c), name: "Deye Micro Inverter (Solarman V5)", values: vals, observed: time.Now().UTC()}, nil
}
