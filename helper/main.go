// Command cliamp-fm reads an RTL-SDR USB adapter and serves FM radio to cliamp
// on a local address. The cliamp plugin starts it. It stops after 10 minutes
// without work.
package main

import (
	"context"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"syscall"
	"time"
)

const version = "0.4.0"

func main() {
	addr := flag.String("addr", "127.0.0.1:8697", "local address")
	gain := flag.String("gain", "49.6", "tuner gain in dB")
	flag.Usage = func() {
		fmt.Fprintln(os.Stderr, "Usage: cliamp-fm [-addr IP:PORT] [-gain DB] start|serve")
		flag.PrintDefaults()
	}
	flag.Parse()
	var err error
	switch flag.Arg(0) {
	case "start":
		err = start(*addr, *gain)
	case "serve":
		err = serve(*addr, *gain)
	default:
		flag.Usage()
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "cliamp-fm:", err)
		os.Exit(1)
	}
}

// start runs the server in the background. cliamp stops the programs of a
// plugin after 30 minutes, so the server needs its own process session.
func start(addr, gain string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	cmd := exec.Command(exe, "-addr", addr, "-gain", gain, "serve")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	return cmd.Start()
}

func serve(addr, gain string) error {
	host, _, err := net.SplitHostPort(addr)
	if ip := net.ParseIP(host); err != nil || ip == nil || !ip.IsLoopback() {
		return fmt.Errorf("%s is not a local address", addr)
	}
	l, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	r := &radio{gain: gain, used: time.Now()}
	srv := &http.Server{Handler: r.handler(addr), ReadHeaderTimeout: 5 * time.Second,
		// A small buffer shows sooner that a paused player does not read.
		ConnContext: func(ctx context.Context, c net.Conn) context.Context {
			if t, ok := c.(*net.TCPConn); ok {
				t.SetWriteBuffer(64 << 10)
			}
			return ctx
		}}
	go srv.Serve(l)
	r.watch(10 * time.Minute)
	return l.Close()
}
