package main

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// fakeUpstream is a minimal SOCKS5 server with user/pass auth that
// records what it received and then relays to a real echo target.
type fakeUpstream struct {
	ln       net.Listener
	user     string
	pass     string
	gotAtyp  byte
	gotAddr  []byte
	gotPort  uint16
	authOK   bool
	failAuth bool
}

func startEcho(t *testing.T) net.Listener {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go io.Copy(c, c)
		}
	}()
	t.Cleanup(func() { ln.Close() })
	return ln
}

func startFakeUpstream(t *testing.T, echoAddr string) *fakeUpstream {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeUpstream{ln: ln}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go f.handle(c, echoAddr)
		}
	}()
	t.Cleanup(func() { ln.Close() })
	return f
}

func (f *fakeUpstream) handle(c net.Conn, echoAddr string) {
	defer c.Close()
	c.SetDeadline(time.Now().Add(10 * time.Second))
	head, err := recvExact(c, 3) // greeting: 05 01 02
	if err != nil || !bytes.Equal(head, []byte{5, 1, 2}) {
		return
	}
	c.Write([]byte{5, 2})
	ver, err := recvExact(c, 2)
	if err != nil || ver[0] != 1 {
		return
	}
	user, err := recvExact(c, int(ver[1]))
	if err != nil {
		return
	}
	plen, err := recvExact(c, 1)
	if err != nil {
		return
	}
	pass, err := recvExact(c, int(plen[0]))
	if err != nil {
		return
	}
	f.user, f.pass = string(user), string(pass)
	if f.failAuth {
		c.Write([]byte{1, 1})
		return
	}
	f.authOK = true
	c.Write([]byte{1, 0})
	req, err := recvExact(c, 4)
	if err != nil {
		return
	}
	f.gotAtyp = req[3]
	switch req[3] {
	case 1:
		f.gotAddr, _ = recvExact(c, 4)
	case 3:
		ln, _ := recvExact(c, 1)
		name, _ := recvExact(c, int(ln[0]))
		f.gotAddr = append([]byte{ln[0]}, name...)
	case 4:
		f.gotAddr, _ = recvExact(c, 16)
	}
	pb, err := recvExact(c, 2)
	if err != nil {
		return
	}
	f.gotPort = binary.BigEndian.Uint16(pb)
	// Bound address reply: IPv4 form.
	c.Write([]byte{5, 0, 0, 1, 127, 0, 0, 1, 0, 0})
	target, err := net.Dial("tcp", echoAddr)
	if err != nil {
		return
	}
	defer target.Close()
	c.SetDeadline(time.Time{})
	relayBoth(c, target)
}

func startForwarder(t *testing.T, up *fakeUpstream) (string, config) {
	t.Helper()
	host, portStr, _ := net.SplitHostPort(up.ln.Addr().String())
	port, _ := strconv.Atoi(portStr)
	cfg := config{upHost: host, upPort: port, upUser: "alice", upPass: "s3cret", listenHost: "127.0.0.1"}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go serve(cfg, ln)
	t.Cleanup(func() { ln.Close() })
	return ln.Addr().String(), cfg
}

func socksConnect(t *testing.T, addr string, req []byte) net.Conn {
	t.Helper()
	c, err := net.DialTimeout("tcp", addr, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	c.SetDeadline(time.Now().Add(10 * time.Second))
	c.Write([]byte{5, 1, 0}) // greeting: no-auth
	resp, err := recvExact(c, 2)
	if err != nil || !bytes.Equal(resp, []byte{5, 0}) {
		t.Fatalf("greeting resp %v err %v", resp, err)
	}
	c.Write(req)
	return c
}

func TestDomainConnectEndToEnd(t *testing.T) {
	echo := startEcho(t)
	up := startFakeUpstream(t, echo.Addr().String())
	addr, _ := startForwarder(t, up)

	// CONNECT example.com:443 (domain atyp, like Chromium via socks5h)
	req := []byte{5, 1, 0, 3, 11}
	req = append(req, "example.com"...)
	req = append(req, 0x01, 0xbb)
	c := socksConnect(t, addr, req)
	defer c.Close()
	resp, err := recvExact(c, 10)
	if err != nil || !bytes.Equal(resp, replyOK) {
		t.Fatalf("connect resp %v err %v", resp, err)
	}
	c.Write([]byte("ping"))
	buf, err := recvExact(c, 4)
	if err != nil || string(buf) != "ping" {
		t.Fatalf("echo %q err %v", buf, err)
	}
	if !up.authOK || up.user != "alice" || up.pass != "s3cret" {
		t.Fatalf("upstream auth user=%q ok=%v", up.user, up.authOK)
	}
	if up.gotAtyp != 3 || string(up.gotAddr) != "\x0bexample.com" || up.gotPort != 443 {
		t.Fatalf("upstream target atyp=%d addr=%q port=%d", up.gotAtyp, up.gotAddr, up.gotPort)
	}
}

func TestIPv4Connect(t *testing.T) {
	echo := startEcho(t)
	up := startFakeUpstream(t, echo.Addr().String())
	addr, _ := startForwarder(t, up)
	c := socksConnect(t, addr, []byte{5, 1, 0, 1, 93, 184, 216, 34, 0, 80})
	defer c.Close()
	resp, err := recvExact(c, 10)
	if err != nil || !bytes.Equal(resp, replyOK) {
		t.Fatalf("resp %v err %v", resp, err)
	}
	if up.gotAtyp != 1 || !bytes.Equal(up.gotAddr, []byte{93, 184, 216, 34}) || up.gotPort != 80 {
		t.Fatalf("upstream atyp=%d addr=%v port=%d", up.gotAtyp, up.gotAddr, up.gotPort)
	}
}

func TestUnsupportedCmdAndAtyp(t *testing.T) {
	echo := startEcho(t)
	up := startFakeUpstream(t, echo.Addr().String())
	addr, _ := startForwarder(t, up)

	c := socksConnect(t, addr, []byte{5, 3, 0, 1}) // UDP ASSOCIATE
	resp, err := recvExact(c, 10)
	if err != nil || !bytes.Equal(resp, replyCmdNotSupported) {
		t.Fatalf("cmd resp %v err %v", resp, err)
	}
	c.Close()

	c = socksConnect(t, addr, []byte{5, 1, 0, 9}) // unknown atyp
	resp, err = recvExact(c, 10)
	if err != nil || !bytes.Equal(resp, replyAddrNotSupported) {
		t.Fatalf("atyp resp %v err %v", resp, err)
	}
	c.Close()
}

func TestUpstreamAuthFailureCloses(t *testing.T) {
	echo := startEcho(t)
	up := startFakeUpstream(t, echo.Addr().String())
	up.failAuth = true
	addr, _ := startForwarder(t, up)
	c := socksConnect(t, addr, []byte{5, 1, 0, 1, 127, 0, 0, 1, 0, 80})
	defer c.Close()
	if _, err := recvExact(c, 10); err == nil {
		t.Fatal("expected connection close on upstream auth failure")
	}
}

func TestLoadEnv(t *testing.T) {
	path := filepath.Join(t.TempDir(), ".proxy-env")
	os.WriteFile(path, []byte("# comment\nPROXY_HOST = proxy.example\nPROXY_PORT=8080\nEMPTY=\nno-equals-line\nPROXY_PASS=a=b=c\n"), 0o600)
	env, err := loadEnv(path)
	if err != nil {
		t.Fatal(err)
	}
	if env["PROXY_HOST"] != "proxy.example" || env["PROXY_PORT"] != "8080" || env["PROXY_PASS"] != "a=b=c" {
		t.Fatalf("env %v", env)
	}
}

// Upstream that accepts TCP but never speaks SOCKS5: the handshake
// deadline must fire and the client connection must close silently,
// same as the Python version's 30s create_connection timeout.
func TestUpstreamHandshakeTimeoutCloses(t *testing.T) {
	stall, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer stall.Close()
	go func() {
		for {
			c, err := stall.Accept()
			if err != nil {
				return
			}
			defer c.Close() // hold open, never reply
		}
	}()

	old := upstreamTimeout
	upstreamTimeout = 300 * time.Millisecond
	defer func() { upstreamTimeout = old }()

	up := &fakeUpstream{ln: stall}
	addr, _ := startForwarder(t, up)
	start := time.Now()
	c := socksConnect(t, addr, []byte{5, 1, 0, 1, 127, 0, 0, 1, 0, 80})
	defer c.Close()
	if _, err := recvExact(c, 10); err == nil {
		t.Fatal("expected silent close on upstream handshake timeout")
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("close took %v, deadline not enforced", elapsed)
	}
}

// flakyListener fails Accept with a persistent-style error a fixed
// number of times, then reports closed.
type flakyListener struct{ fails int }

func (l *flakyListener) Accept() (net.Conn, error) {
	if l.fails > 0 {
		l.fails--
		return nil, errors.New("accept: too many open files")
	}
	return nil, net.ErrClosed
}
func (l *flakyListener) Close() error   { return nil }
func (l *flakyListener) Addr() net.Addr { return nil }

// Persistent accept errors (EMFILE) must back off exponentially
// instead of spinning: 5ms, 10ms, 20ms, ... capped at 1s.
func TestServeBacksOffOnAcceptError(t *testing.T) {
	var delays []time.Duration
	old := acceptSleep
	acceptSleep = func(d time.Duration) { delays = append(delays, d) }
	defer func() { acceptSleep = old }()

	if err := serve(config{}, &flakyListener{fails: 10}); err != nil {
		t.Fatal(err)
	}
	want := []time.Duration{
		5 * time.Millisecond, 10 * time.Millisecond, 20 * time.Millisecond,
		40 * time.Millisecond, 80 * time.Millisecond, 160 * time.Millisecond,
		320 * time.Millisecond, 640 * time.Millisecond,
		time.Second, time.Second,
	}
	if len(delays) != len(want) {
		t.Fatalf("delays %v, want %v", delays, want)
	}
	for i := range want {
		if delays[i] != want[i] {
			t.Fatalf("delays %v, want %v", delays, want)
		}
	}
}

func TestLoadConfigRejectsOutOfRange(t *testing.T) {
	base := map[string]string{
		"PROXY_HOST": "proxy.example",
		"PROXY_PORT": "8080",
		"PROXY_USER": "alice",
		"PROXY_PASS": "s3cret-value",
	}
	write := func(t *testing.T, over map[string]string) {
		t.Helper()
		env := map[string]string{}
		for k, v := range base {
			env[k] = v
		}
		for k, v := range over {
			env[k] = v
		}
		var b strings.Builder
		for _, k := range []string{"PROXY_HOST", "PROXY_PORT", "PROXY_USER", "PROXY_PASS"} {
			b.WriteString(k + "=" + env[k] + "\n")
		}
		path := filepath.Join(t.TempDir(), ".proxy-env")
		if err := os.WriteFile(path, []byte(b.String()), 0o600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PROXY_ENV_FILE", path)
		t.Setenv("LISTEN_HOST", "")
		t.Setenv("LISTEN_PORT", "")
	}
	bad := []struct {
		name string
		over map[string]string
	}{
		{"proxy port zero", map[string]string{"PROXY_PORT": "0"}},
		{"proxy port too big", map[string]string{"PROXY_PORT": "65536"}},
		{"proxy port negative", map[string]string{"PROXY_PORT": "-1"}},
		{"empty host", map[string]string{"PROXY_HOST": ""}},
		{"empty user", map[string]string{"PROXY_USER": ""}},
		{"empty pass", map[string]string{"PROXY_PASS": ""}},
		{"user over 255 bytes", map[string]string{"PROXY_USER": strings.Repeat("u", 256)}},
		{"pass over 255 bytes", map[string]string{"PROXY_PASS": strings.Repeat("p", 256)}},
	}
	for _, tc := range bad {
		t.Run(tc.name, func(t *testing.T) {
			write(t, tc.over)
			_, err := loadConfig()
			if err == nil {
				t.Fatalf("loadConfig accepted %s", tc.name)
			}
			if strings.Contains(err.Error(), "s3cret-value") {
				t.Fatalf("error leaks credential value: %v", err)
			}
		})
	}
	for _, lp := range []string{"0", "-1", "65536"} {
		t.Run("listen port "+lp, func(t *testing.T) {
			write(t, nil)
			t.Setenv("LISTEN_PORT", lp)
			if _, err := loadConfig(); err == nil {
				t.Fatalf("loadConfig accepted LISTEN_PORT=%s", lp)
			}
		})
	}
	t.Run("boundary values ok", func(t *testing.T) {
		write(t, map[string]string{
			"PROXY_PORT": "65535",
			"PROXY_USER": strings.Repeat("u", 255),
			"PROXY_PASS": strings.Repeat("p", 255),
		})
		t.Setenv("LISTEN_PORT", "65535")
		if _, err := loadConfig(); err != nil {
			t.Fatalf("boundary config rejected: %v", err)
		}
	})
}
