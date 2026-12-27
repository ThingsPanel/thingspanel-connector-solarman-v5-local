package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	sdk "github.com/thingspanel/device-connector-sdk-go"
)

const testSerial uint32 = 1234567890

func allowLoop(t *testing.T) []*net.IPNet {
	t.Helper()
	a, e := parseCIDRs("127.0.0.1/32", true)
	if e != nil {
		t.Fatal(e)
	}
	return a
}
func fixtureCRC(data []byte) uint16 {
	// Independently build the Modbus lookup table for fixture producer.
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
		r = (r >> 8) ^ table[byte(r)^b]
	}
	return r
}
func fixtureFrame(serial uint32, seq, ctrl byte, payload []byte) []byte {
	b := []byte{0xa5, byte(len(payload)), byte(len(payload) >> 8), 0x10, ctrl, seq, 0}
	b = binary.LittleEndian.AppendUint32(b, serial)
	b = append(b, payload...)
	var s int
	for _, x := range b[1:] {
		s += int(x)
	}
	return append(b, byte(s%256), 0x15)
}
func response(serial uint32, slave, seq byte, raw uint32, pad bool) []byte {
	rtu := []byte{slave, 3, 4, byte(raw >> 8), byte(raw), byte(raw >> 24), byte(raw >> 16)}
	rtu = binary.LittleEndian.AppendUint16(rtu, fixtureCRC(rtu))
	if pad {
		rtu = append(rtu, 0, 0)
	}
	prefix := make([]byte, 14)
	prefix[0] = 2
	return fixtureFrame(serial, seq, 0x15, append(prefix, rtu...))
}

type fixtureState struct {
	fail     atomic.Bool
	requests atomic.Int32
}

func fixture(t *testing.T, st *fixtureState, serial uint32, slave byte, raw [3]uint32) (string, int, func()) {
	t.Helper()
	l, e := net.Listen("tcp4", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	var wg sync.WaitGroup
	done := make(chan struct{})
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			conn, e := l.Accept()
			if e != nil {
				return
			}
			wg.Add(1)
			go func(c net.Conn) {
				defer wg.Done()
				defer c.Close()
				c.SetDeadline(time.Now().Add(5 * time.Second))
				for i, addr := range []uint16{86, 63, 16} {
					// Read independent fixed request 36 bytes, assert full V5 and Modbus bytes.
					b := make([]byte, 36)
					if _, e := io.ReadFull(c, b); e != nil {
						return
					}
					st.requests.Add(1)
					if b[0] != 0xa5 || binary.LittleEndian.Uint16(b[1:3]) != 23 || b[3] != 0x10 || b[4] != 0x45 || binary.LittleEndian.Uint32(b[7:11]) != serial || b[11] != 2 || b[26] != slave || b[27] != 3 || binary.BigEndian.Uint16(b[28:30]) != addr || binary.BigEndian.Uint16(b[30:32]) != 2 || binary.LittleEndian.Uint16(b[32:34]) != fixtureCRC(b[26:32]) || b[35] != 0x15 {
						t.Error("unexpected request/identity/FC/address")
						return
					}
					var sum byte
					for _, v := range b[1:34] {
						sum += v
					}
					if b[34] != sum {
						t.Error("bad request checksum")
						return
					}
					if st.fail.Load() && i == 1 {
						return
					}
					if i == 0 {
						c.Write([]byte("AT-FIXTURE\r\n"))
						c.Write(fixtureFrame(serial, b[5], 0x47, []byte{0}))
						c.Write(response(serial, slave, b[5]+1, 999, false))
					}
					r := response(serial, slave, b[5], raw[i], i == 1)
					if _, e := c.Write(r[:7]); e != nil {
						return
					}
					if _, e := c.Write(r[7:]); e != nil {
						return
					}
				}
			}(conn)
		}
	}()
	return "127.0.0.1", l.Addr().(*net.TCPAddr).Port, func() {
		l.Close()
		go func() { wg.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(6 * time.Second):
			t.Error("fixture shutdown timeout")
		}
	}
}
func configFor(host string, port int, serial uint32) map[string]any {
	return map[string]any{"host": host, "port": port, "logger_serial": strconv.FormatUint(uint64(serial), 10), "interval_seconds": 10, "timeout_seconds": 2}
}
func TestGoldenReadRequestAndWordOrder(t *testing.T) {
	x, e := buildRequest(testSerial, 1, 0x12, 86)
	if e != nil {
		t.Fatal(e)
	}
	want, _ := hex.DecodeString("a5170010451200d2029649020000000000000000000000000000010300560002241bce15")
	if !bytes.Equal(x, want) {
		t.Fatalf("golden read request mismatch got %x", x)
	}
	if _, e := buildRequest(testSerial, 1, 0x12, 40); e == nil {
		t.Fatal("nonallowlisted register accepted")
	}
	v, e := readValue(bytes.NewReader(response(testSerial, 1, 0x12, 0x12345678, false)), testSerial, 1, 0x12)
	if e != nil || v != 0x12345678 {
		t.Fatal("low-word order", v, e)
	}
}
func TestDeyeMicroInverterReplay(t *testing.T) {
	for _, raw := range [][3]uint32{{12345, 700001, 20000}, {0, 700001, 20000}} {
		t.Run(strconv.FormatUint(uint64(raw[0]), 10), func(t *testing.T) {
			st := &fixtureState{}
			host, port, close := fixture(t, st, testSerial, 1, raw)
			defer close()
			c, e := parseConfig(configFor(host, port, testSerial))
			if e != nil {
				t.Fatal(e)
			}
			v, e := collect(context.Background(), c, allowLoop(t))
			if e != nil {
				t.Fatal(e)
			}
			if v.values["pv_ac_power_w"] != float64(raw[0])/10 || v.values["pv_total_energy_kwh"] != 70000.1 || v.values["rated_power_w"] != float64(2000) || st.requests.Load() != 3 {
				t.Fatal("bad mapped sample", v.values)
			}
			st.fail.Store(true)
			if v, e := collect(context.Background(), c, allowLoop(t)); e == nil || v.values != nil {
				t.Fatal("partial snapshot accepted")
			}
		})
	}
}
func TestInvalidFrameRejections(t *testing.T) {
	good := response(testSerial, 1, 8, 12345, false)
	mutate := func(pos int, v byte, fix bool) []byte {
		b := append([]byte(nil), good...)
		b[pos] = v
		if fix {
			var s byte
			for _, x := range b[1 : len(b)-2] {
				s += x
			}
			b[len(b)-2] = s
		}
		return b
	}
	cases := map[string][]byte{
		"outer-checksum":      mutate(len(good)-2, good[len(good)-2]^1, false),
		"end":                 mutate(len(good)-1, 0, false),
		"inner-crc":           mutate(31, good[31]^1, true),
		"serial":              response(testSerial+1, 1, 8, 1, false),
		"slave":               response(testSerial, 2, 8, 1, false),
		"stale-sequence-only": response(testSerial, 1, 9, 1, false),
		"control":             mutate(4, 0x11, true),
		"frame-type":          mutate(11, 1, true),
		"truncated":           good[:len(good)-2],
		"oversize":            {0xa5, 0xff, 0xff},
		"preamble-limit":      bytes.Repeat([]byte{0x41}, maxPreamble+1),
	}
	prefix := make([]byte, 14)
	prefix[0] = 2
	for name, rtu := range map[string][]byte{"bad-fc": {1, 4, 4, 0, 1, 0, 0}, "bad-byte-count": {1, 3, 2, 0, 1, 0, 0}, "exception": {1, 0x83, 2}} {
		rtu = binary.LittleEndian.AppendUint16(rtu, fixtureCRC(rtu))
		payload := append(append([]byte(nil), prefix...), rtu...)
		cases[name] = fixtureFrame(testSerial, 8, 0x15, payload)
	}
	for label, raw := range cases {
		t.Run(label, func(t *testing.T) {
			if _, e := readValue(bytes.NewReader(raw), testSerial, 1, 8); e == nil {
				t.Fatal("invalid frame accepted")
			}
		})
	}
}
func TestConfigSecurityAndIdentity(t *testing.T) {
	c, e := parseConfig(configFor("127.0.0.1", 8899, testSerial))
	if e != nil {
		t.Fatal(e)
	}
	d, e := parseConfig(configFor("127.0.0.2", 8899, testSerial))
	if e != nil || remoteID(c) != remoteID(d) {
		t.Fatal("serial/slave identity unstable")
	}
	for _, bad := range []map[string]any{
		{"host": "http://127.0.0.1", "logger_serial": "1"}, {"host": "127.0.0.1", "logger_serial": "0"}, {"host": "127.0.0.1", "logger_serial": "4294967296"}, {"host": "127.0.0.1", "logger_serial": "1", "modbus_id": 0}, {"host": "127.0.0.1", "logger_serial": "1", "modbus_id": 255}, {"host": "127.0.0.1", "logger_serial": "1", "function_code": 16}, {"host": "127.0.0.1", "logger_serial": "1", "password": "not-supported"}} {
		if _, e := parseConfig(bad); e == nil {
			t.Fatal("bad config accepted")
		}
	}
	st := &fixtureState{}
	h, p, close := fixture(t, st, testSerial, 1, [3]uint32{1, 2, 3})
	defer close()
	c, _ = parseConfig(configFor(h, p, testSerial))
	forbid, _ := parseCIDRs("192.0.2.1/32", true)
	if _, e := collect(context.Background(), c, forbid); e == nil || st.requests.Load() != 0 {
		t.Fatal("allowlist bypass")
	}
}
func TestSDKDiscoveryAndForm(t *testing.T) {
	host, port, close := fixture(t, &fixtureState{}, testSerial, 1, [3]uint32{1, 2, 3})
	defer close()
	h := newHandler(sdk.ConnectorInfo{}, allowLoop(t))
	defer h.clearBindings()
	server := httptest.NewServer(sdk.NewServer(sdk.ConnectorInfo{ServiceIdentifier: "solarman-v5-local", InstanceID: "test"}, h))
	defer server.Close()
	get := func(path string) string {
		r, e := http.Get(server.URL + path)
		if e != nil {
			t.Fatal(e)
		}
		defer r.Body.Close()
		b, e := io.ReadAll(r.Body)
		if e != nil {
			t.Fatal(e)
		}
		return string(b)
	}
	if !strings.Contains(get("/health"), "ok") || !strings.Contains(get("/api/v1/form/config"), "logger_serial") || !strings.Contains(get("/api/v1/form/config?form_type=CFG"), "remote_id") {
		t.Fatal("SDK form")
	}
	cfg := configFor(host, port, testSerial)
	v := marshal(cfg)
	d, e := h.ListDevices(context.Background(), sdk.DeviceListRequest{Voucher: v, Page: 1})
	if e != nil || len(d.List) != 1 {
		t.Fatal(e)
	}
	x := d.List[0]
	var p map[string]string
	json.Unmarshal([]byte(x.ProtocolConfig), &p)
	if p["device_number"] != x.DeviceNumber || p["remote_id"] != x.DeviceNumber {
		t.Fatal("original identity")
	}
	out := get("/api/v1/plugin/device/list?voucher=" + url.QueryEscape(v) + "&page=1")
	if !strings.Contains(out, x.DeviceNumber) || strings.Contains(out, strconv.FormatUint(uint64(testSerial), 10)) {
		t.Fatal("discovery raw serial leak")
	}
	if strings.Contains(get("/api/v1/plugin/device/list?voucher="+url.QueryEscape(v)+"&page=2"), "device_name") {
		t.Fatal("pagination")
	}
	cfg["remote_id"] = x.DeviceNumber
	cfg["logger_serial"] = "1"
	if e := h.OnDeviceAdd(context.Background(), sdk.DeviceAddRequest{DeviceID: "fake", AccessToken: "test-token", DeviceConfig: cfg}); e == nil {
		t.Fatal("mismatched identity")
	}
	r, e := http.Post(server.URL+"/api/v1/device/command", "application/json", strings.NewReader(`{"device_id":"test","command":{"set":1}}`))
	if e != nil {
		t.Fatal(e)
	}
	defer r.Body.Close()
	if r.StatusCode < 300 {
		t.Fatal("write command accepted")
	}
}

type lifeEvent struct {
	id, token string
	online    bool
}

func TestMockPlatformLifecycle(t *testing.T) {
	st := &fixtureState{}
	host, port, close := fixture(t, st, testSerial, 1, [3]uint32{12345, 700001, 20000})
	defer close()
	cfg := configFor(host, port, testSerial)
	c, _ := parseConfig(cfg)
	id := remoteID(c)
	var mu sync.Mutex
	token := "token-A"
	present := true
	platform := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer runtime-only" || r.URL.Path != "/api/v1/plugin/service/access/list" {
			w.WriteHeader(403)
			return
		}
		mu.Lock()
		defer mu.Unlock()
		devices := []map[string]any{}
		if present {
			devices = append(devices, map[string]any{"id": "bound", "device_number": "namespaced", "protocol_config": map[string]any{"remote_id": id, "device_number": id, "host": "169.254.169.254"}, "voucher": map[string]any{"username": token}})
		}
		json.NewEncoder(w).Encode(map[string]any{"data": []map[string]any{{"voucher": cfg, "devices": devices}}})
	}))
	defer platform.Close()
	info := sdk.ConnectorInfo{ServiceIdentifier: "solarman-v5-local", RuntimeToken: "runtime-only", BackendURL: platform.URL}
	h := newHandler(info, allowLoop(t))
	defer h.clearBindings()
	cl := sdk.NewPlatformClient(info, nil)
	got := make(chan lifeEvent, 20)
	h.sink = func(id, token string, s *sample) error { got <- lifeEvent{id, token, s != nil}; return nil }
	expect := func(token string, online bool) {
		select {
		case v := <-got:
			if v.id != "bound" || v.token != token || v.online != online {
				t.Fatal(v)
			}
		case <-time.After(13 * time.Second):
			t.Fatal("missing lifecycle event")
		}
	}
	if e := reconcileOnce(context.Background(), cl, h); e != nil {
		t.Fatal(e)
	}
	b, _ := h.snapshot()
	if value(b["bound"], "device_number") != id || value(b["bound"], "host") != host {
		t.Fatal("identity or voucher precedence")
	}
	expect("token-A", true)
	st.fail.Store(true)
	expect("token-A", false)
	st.fail.Store(false)
	expect("token-A", true)
	mu.Lock()
	token = "token-B"
	mu.Unlock()
	if e := reconcileOnce(context.Background(), cl, h); e != nil {
		t.Fatal(e)
	}
	expect("token-B", true)
	mu.Lock()
	present = false
	mu.Unlock()
	if e := reconcileOnce(context.Background(), cl, h); e != nil {
		t.Fatal(e)
	}
	if b, _ := h.snapshot(); len(b) != 0 {
		t.Fatal("unbind left worker")
	}
	select {
	case <-got:
		t.Fatal("publish after unbind")
	case <-time.After(10200 * time.Millisecond):
	}
}
