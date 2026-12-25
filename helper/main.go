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
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

const version = "0.10.0"

func main() {
	addr := flag.String("addr", "127.0.0.1:8697", "local address")
	gain := flag.String("gain", "49.6", "tuner gain in dB")
	dir := flag.String("recordings", "~/Music/FM Radio", "folder for recordings")
	flag.Usage = func() {
		fmt.Fprintln(os.Stderr, "Usage: cliamp-fm [-addr IP:PORT] [-gain DB] [-recordings FOLDER] start|serve")
		flag.PrintDefaults()
	}
	flag.Parse()
	var err error
	switch flag.Arg(0) {
	case "start":
		err = start(*addr, *gain, *dir)
	case "serve":
		err = serve(*addr, *gain, *dir)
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
func start(addr, gain, dir string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	cmd := exec.Command(exe, "-addr", addr, "-gain", gain, "-recordings", dir, "serve")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	return cmd.Start()
}

func serve(addr, gain, dir string) error {
	host, _, err := net.SplitHostPort(addr)
	if ip := net.ParseIP(host); err != nil || ip == nil || !ip.IsLoopback() {
		return fmt.Errorf("%s is not a local address", addr)
	}
	l, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	if rest, ok := strings.CutPrefix(dir, "~/"); ok {
		home, err := os.UserHomeDir()
		if err != nil {
			return err
		}
		dir = filepath.Join(home, rest)
	}
	if !filepath.IsAbs(dir) {
		return fmt.Errorf("the folder for recordings must start with / or ~/: %s", dir)
	}
	r := &radio{gain: gain, dir: dir, used: time.Now()}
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
