// Command forwarder-go is the Go implementation of ../socks5_forward.py:
// a local no-auth SOCKS5 forwarder that speaks SOCKS5 with
// username/password auth to the upstream residential proxy.
//
// Why Go for this component: it is a long-lived network daemon. A single
// static binary drops the Python interpreter/venv from the systemd unit,
// goroutines make concurrent connections cheap, and the handshake is
// typed end to end. Wire behaviour is kept byte-for-byte equivalent to
// the Python version (see main_test.go); the Python version stays in the
// repo and stays the deployed one until this one has soaked in parallel.
//
// Upstream credentials come from an env file (default: .proxy-env next
// to the binary, mode 0600 — see ../../config/.env.example). The file is
// never committed; .gitignore blocks it. Listens only on loopback by
// default. Never logs credentials.
//
// Env overrides (same names as the Python version):
//
//	PROXY_ENV_FILE   path to the env file (default: <binary dir>/.proxy-env)
//	LISTEN_HOST      default 127.0.0.1 — do not bind anything else
//	LISTEN_PORT      default 1080
package main

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

type config struct {
	upHost     string
	upPort     int
	upUser     string
	upPass     string
	listenHost string
	listenPort int
}

// loadEnv parses KEY=VALUE lines exactly like the Python version:
// blank lines and #-comments skipped, split on the first '='.
func loadEnv(path string) (map[string]string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	env := map[string]string{}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		env[strings.TrimSpace(k)] = strings.TrimSpace(v)
	}
	return env, nil
}

func loadConfig() (config, error) {
	envFile := os.Getenv("PROXY_ENV_FILE")
	if envFile == "" {
		exe, err := os.Executable()
		if err != nil {
			return config{}, err
		}
		envFile = filepath.Join(filepath.Dir(exe), ".proxy-env")
	}
	env, err := loadEnv(envFile)
	if err != nil {
		return config{}, err
	}
	cfg := config{listenHost: "127.0.0.1", listenPort: 1080}
	for _, key := range []string{"PROXY_HOST", "PROXY_PORT", "PROXY_USER", "PROXY_PASS"} {
		if _, ok := env[key]; !ok {
			return config{}, fmt.Errorf("missing %s in env file", key)
		}
	}
	cfg.upHost = env["PROXY_HOST"]
	cfg.upUser = env["PROXY_USER"]
	cfg.upPass = env["PROXY_PASS"]
	if cfg.upPort, err = strconv.Atoi(env["PROXY_PORT"]); err != nil {
		return config{}, fmt.Errorf("PROXY_PORT: %w", err)
	}
	if v := os.Getenv("LISTEN_HOST"); v != "" {
		cfg.listenHost = v
	}
	if v := os.Getenv("LISTEN_PORT"); v != "" {
		if cfg.listenPort, err = strconv.Atoi(v); err != nil {
			return config{}, fmt.Errorf("LISTEN_PORT: %w", err)
		}
	}
	if err := cfg.validate(); err != nil {
		return config{}, err
	}
	return cfg, nil
}

// validate fails fast on config that would otherwise break obscurely
// at dial/listen time or corrupt the wire handshake: ports must be
// 1..65535 (LISTEN_PORT=0 would silently bind an ephemeral port no
// client can find), the upstream host must be set, and SOCKS5
// user/pass are length-prefixed with one byte, so empty or >255-byte
// credentials would truncate in byte(len(...)) and auth would fail
// (or worse, authenticate as a different string) with no local clue.
// Error messages name the field only, never the value.
func (cfg config) validate() error {
	switch {
	case cfg.upHost == "":
		return fmt.Errorf("PROXY_HOST is empty")
	case cfg.upPort < 1 || cfg.upPort > 65535:
		return fmt.Errorf("PROXY_PORT %d out of range 1..65535", cfg.upPort)
	case cfg.listenPort < 1 || cfg.listenPort > 65535:
		return fmt.Errorf("LISTEN_PORT %d out of range 1..65535", cfg.listenPort)
	case len(cfg.upUser) == 0 || len(cfg.upUser) > 255:
		return fmt.Errorf("PROXY_USER must be 1..255 bytes, got %d", len(cfg.upUser))
	case len(cfg.upPass) == 0 || len(cfg.upPass) > 255:
		return fmt.Errorf("PROXY_PASS must be 1..255 bytes, got %d", len(cfg.upPass))
	}
	return nil
}

func recvExact(c net.Conn, n int) ([]byte, error) {
	buf := make([]byte, n)
	_, err := io.ReadFull(c, buf)
	return buf, err
}

// upstreamConnect opens a SOCKS5 connection to the upstream proxy with
// user/pass auth, then issues CONNECT to the target. addrBytes is the
// raw address field as received from the client (domain names keep
// their length prefix), forwarded untouched like the Python version.
// upstreamTimeout bounds upstream dial + handshake, matching the
// Python create_connection(timeout=30). A var so tests can shrink it.
var upstreamTimeout = 30 * time.Second

func (cfg config) upstreamConnect(atyp byte, addrBytes []byte, port uint16) (net.Conn, error) {
	d := net.Dialer{Timeout: upstreamTimeout}
	s, err := d.Dial("tcp", net.JoinHostPort(cfg.upHost, strconv.Itoa(cfg.upPort)))
	if err != nil {
		return nil, err
	}
	fail := func(err error) (net.Conn, error) {
		s.Close()
		return nil, err
	}
	// Python: create_connection(timeout=30) covers connect + handshake.
	s.SetDeadline(time.Now().Add(upstreamTimeout))

	if _, err := s.Write([]byte{0x05, 0x01, 0x02}); err != nil { // v5, 1 method: user/pass
		return fail(err)
	}
	resp, err := recvExact(s, 2)
	if err != nil {
		return fail(err)
	}
	if resp[0] != 5 || resp[1] != 2 {
		return fail(fmt.Errorf("upstream auth method rejected: %d %d", resp[0], resp[1]))
	}
	auth := []byte{0x01, byte(len(cfg.upUser))}
	auth = append(auth, cfg.upUser...)
	auth = append(auth, byte(len(cfg.upPass)))
	auth = append(auth, cfg.upPass...)
	if _, err := s.Write(auth); err != nil {
		return fail(err)
	}
	resp, err = recvExact(s, 2)
	if err != nil {
		return fail(err)
	}
	if resp[0] != 1 || resp[1] != 0 {
		return fail(fmt.Errorf("upstream auth failed: status %d", resp[1]))
	}
	req := []byte{0x05, 0x01, 0x00, atyp}
	req = append(req, addrBytes...)
	var portBytes [2]byte
	binary.BigEndian.PutUint16(portBytes[:], port)
	req = append(req, portBytes[:]...)
	if _, err := s.Write(req); err != nil {
		return fail(err)
	}
	head, err := recvExact(s, 4)
	if err != nil {
		return fail(err)
	}
	if head[0] != 5 || head[1] != 0 {
		return fail(fmt.Errorf("upstream CONNECT failed: rep %d", head[1]))
	}
	switch head[3] {
	case 1:
		_, err = recvExact(s, 4)
	case 3:
		var ln []byte
		if ln, err = recvExact(s, 1); err == nil {
			_, err = recvExact(s, int(ln[0]))
		}
	case 4:
		_, err = recvExact(s, 16)
	}
	if err != nil {
		return fail(err)
	}
	if _, err := recvExact(s, 2); err != nil { // bound port
		return fail(err)
	}
	s.SetDeadline(time.Time{})
	return s, nil
}

var (
	replyCmdNotSupported  = []byte{0x05, 0x07, 0x00, 0x01, 0, 0, 0, 0, 0, 0}
	replyAddrNotSupported = []byte{0x05, 0x08, 0x00, 0x01, 0, 0, 0, 0, 0, 0}
	replyOK               = []byte{0x05, 0x00, 0x00, 0x01, 0, 0, 0, 0, 0, 0}
)

func (cfg config) handle(client net.Conn) {
	defer client.Close()
	// Python: client.settimeout(60) for the handshake phase.
	client.SetDeadline(time.Now().Add(60 * time.Second))

	greeting, err := recvExact(client, 2)
	if err != nil {
		return
	}
	if _, err := recvExact(client, int(greeting[1])); err != nil { // methods
		return
	}
	if _, err := client.Write([]byte{0x05, 0x00}); err != nil { // no auth
		return
	}
	head, err := recvExact(client, 4)
	if err != nil {
		return
	}
	ver, cmd, atyp := head[0], head[1], head[3]
	if ver != 5 || cmd != 1 {
		client.Write(replyCmdNotSupported)
		return
	}
	var addrBytes []byte
	switch atyp {
	case 1:
		addrBytes, err = recvExact(client, 4)
	case 3:
		var ln []byte
		if ln, err = recvExact(client, 1); err == nil {
			var name []byte
			if name, err = recvExact(client, int(ln[0])); err == nil {
				addrBytes = append([]byte{ln[0]}, name...)
			}
		}
	case 4:
		addrBytes, err = recvExact(client, 16)
	default:
		client.Write(replyAddrNotSupported)
		return
	}
	if err != nil {
		return
	}
	portBytes, err := recvExact(client, 2)
	if err != nil {
		return
	}
	port := binary.BigEndian.Uint16(portBytes)

	upstream, err := cfg.upstreamConnect(atyp, addrBytes, port)
	if err != nil {
		return // Python version closes silently on any failure
	}
	defer upstream.Close()
	if _, err := client.Write(replyOK); err != nil {
		return
	}
	client.SetDeadline(time.Time{})
	relayBoth(client, upstream)
}

// relayBoth copies in both directions with half-close, like the Python
// relay(): EOF on one side shuts down the write side of the other.
func relayBoth(a, b net.Conn) {
	done := make(chan struct{}, 2)
	go func() { relay(a, b); done <- struct{}{} }()
	go func() { relay(b, a); done <- struct{}{} }()
	<-done
	<-done
}

func relay(src, dst net.Conn) {
	io.Copy(dst, src)
	if cw, ok := dst.(interface{ CloseWrite() error }); ok {
		cw.CloseWrite()
	}
}

// acceptSleep is a var so tests can observe the backoff without waiting.
var acceptSleep = time.Sleep

func serve(cfg config, ln net.Listener) error {
	var tempDelay time.Duration // how long to sleep on accept failure
	for {
		client, err := ln.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return nil
			}
			// A persistent accept error (EMFILE/ENFILE when the fd
			// table is full, say) must not spin the loop at full CPU:
			// back off exponentially, 5ms doubling to a 1s cap, the
			// same shape net/http uses. A successful accept resets it.
			if tempDelay == 0 {
				tempDelay = 5 * time.Millisecond
			} else {
				tempDelay *= 2
			}
			if tempDelay > time.Second {
				tempDelay = time.Second
			}
			acceptSleep(tempDelay)
			continue
		}
		tempDelay = 0
		go cfg.handle(client)
	}
}

func main() {
	cfg, err := loadConfig()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	addr := net.JoinHostPort(cfg.listenHost, strconv.Itoa(cfg.listenPort))
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	// Log the upstream host only as a label; never log credentials.
	fmt.Printf("listening on %s:%d -> %s:%d\n", cfg.listenHost, cfg.listenPort, cfg.upHost, cfg.upPort)
	if err := serve(cfg, ln); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
