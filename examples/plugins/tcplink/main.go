// A sample Covey link plugin: it carries connections between devices over its own TCP port, written with nothing but docs/PLUGINS.md and Go's standard library.
package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"path/filepath"
	"time"
)

// settings: where this device listens for others, and the address others reach it at.
type settings struct {
	Listen  string `json:"listen"`
	Address string `json:"address"`
}

type request struct {
	Version  int    `json:"covey_link"`
	Op       string `json:"op"`
	Endpoint string `json:"endpoint"`
}

type reply struct {
	Version   int      `json:"covey_link"`
	Error     string   `json:"error,omitempty"`
	State     string   `json:"state,omitempty"`
	Detail    string   `json:"detail,omitempty"`
	Endpoints []string `json:"endpoints,omitempty"`
	Path      string   `json:"path,omitempty"`
	RTT       float64  `json:"rtt_ms,omitempty"`
}

func file() string { return filepath.Join(os.Getenv("COVEY_PLUGIN_DATA"), "settings.json") }

func read() (s settings) {
	if raw, err := os.ReadFile(file()); err == nil {
		_ = json.Unmarshal(raw, &s)
	}
	return s
}

func main() {
	log.SetFlags(0)
	if err := run(os.Args[1:]); err != nil {
		log.Fatal(err)
	}
}

func run(args []string) error {
	switch {
	case len(args) == 1 && args[0] == "--version": // Covey tries this before it uses a downloaded plugin
		fmt.Println("tcplink 1.0.0")
		return nil
	case len(args) == 1 && args[0] == "serve":
		return serve(read())
	case len(args) == 2 && args[0] == "config" && args[1] == "get":
		return json.NewEncoder(os.Stdout).Encode(read())
	case len(args) == 2 && args[0] == "config" && args[1] == "set":
		var s settings
		if err := json.NewDecoder(os.Stdin).Decode(&s); err != nil {
			return errors.New(`expected {"listen": "ADDRESS:PORT", "address": "ADDRESS:PORT"}`)
		}
		if _, _, err := net.SplitHostPort(s.Listen); s.Listen != "" && err != nil {
			return errors.New("listen must be ADDRESS:PORT")
		}
		raw, _ := json.Marshal(s)
		return os.WriteFile(file(), raw, 0o600)
	}
	return errors.New("Covey starts this")
}

func serve(s settings) error {
	covey, err := net.FileListener(os.NewFile(3, "covey"))
	if err != nil {
		return errors.New("Covey starts this")
	}
	go func() {
		_, _ = io.Copy(io.Discard, os.Stdin)
		os.Exit(0)
	}()
	if s.Listen != "" {
		others, err := net.Listen("tcp", s.Listen)
		if err != nil {
			return err
		}
		if s.Address == "" {
			s.Address = others.Addr().String()
		}
		go accept(others, incoming)
	}
	accept(covey, func(c net.Conn) { answer(c, s) })
	return nil
}

func accept(ln net.Listener, handle func(net.Conn)) {
	for {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		go handle(c)
	}
}

// incoming hands a connection from another device to Covey.
func incoming(c net.Conn) {
	covey, err := net.Dial("unix", os.Getenv("COVEY_LINK_INCOMING"))
	if err != nil {
		c.Close()
		return
	}
	_ = json.NewEncoder(covey).Encode(map[string]any{
		"covey_link": 1, "link": os.Getenv("COVEY_PLUGIN_ID"), "from": c.RemoteAddr().String()})
	join(covey, covey, c)
}

// answer does what Covey asks for on one connection.
func answer(c net.Conn, s settings) {
	in := bufio.NewReader(c)
	line, err := in.ReadBytes('\n')
	var req request
	if err != nil || json.Unmarshal(line, &req) != nil {
		c.Close()
		return
	}
	out := reply{Version: 1}
	var peer net.Conn
	switch req.Op {
	case "status":
		out.State = "running"
		if s.Address != "" {
			out.Endpoints = []string{s.Address}
		} else {
			out.Detail = "Other devices cannot connect until an address is set"
		}
	case "probe", "dial":
		start := time.Now()
		if peer, err = net.DialTimeout("tcp", req.Endpoint, 5*time.Second); err != nil {
			out.Error = err.Error()
			break
		}
		out.Path, out.RTT = "direct", float64(time.Since(start))/float64(time.Millisecond)
	case "online":
	default:
		out.Error = "unsupported request"
	}
	_ = json.NewEncoder(c).Encode(out)
	if peer != nil && req.Op == "dial" {
		join(c, in, peer)
		return
	}
	if peer != nil {
		peer.Close()
	}
	c.Close()
}

// join copies both ways and passes the end of each direction on.
func join(covey net.Conn, fromCovey io.Reader, peer net.Conn) {
	done := make(chan struct{})
	one := func(dst net.Conn, src io.Reader) {
		_, _ = io.Copy(dst, src)
		if w, ok := dst.(interface{ CloseWrite() error }); ok {
			_ = w.CloseWrite()
		}
		done <- struct{}{}
	}
	go one(peer, fromCovey)
	go one(covey, peer)
	<-done
	<-done
	covey.Close()
	peer.Close()
}
