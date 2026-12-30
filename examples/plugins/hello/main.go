// A sample Covey plugin with a command, a page and settings, written with nothing but docs/PLUGINS.md and Go's standard library.
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
)

type settings struct {
	Greeting string `json:"greeting"`
}

func file() string { return filepath.Join(os.Getenv("COVEY_PLUGIN_DATA"), "settings.json") }

func read() settings {
	s := settings{Greeting: "Hello"}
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
		fmt.Println("hello 1.0.0")
		return nil
	case len(args) == 1 && args[0] == "serve":
		return serve()
	case len(args) == 2 && args[0] == "config" && args[1] == "get":
		return json.NewEncoder(os.Stdout).Encode(read())
	case len(args) == 2 && args[0] == "config" && args[1] == "set":
		s := settings{}
		if err := json.NewDecoder(os.Stdin).Decode(&s); err != nil || s.Greeting == "" {
			return errors.New(`expected {"greeting": "TEXT"}`)
		}
		raw, _ := json.Marshal(s)
		return os.WriteFile(file(), raw, 0o600)
	}
	name := "Covey"
	if len(args) > 0 {
		name = args[0]
	}
	fmt.Printf("%s, %s!\n", read().Greeting, name)
	return nil
}

// serve answers the page on the socket Covey passes as file 3, until Covey closes the input.
func serve() error {
	ln, err := net.FileListener(os.NewFile(3, "covey"))
	if err != nil {
		return errors.New("Covey starts this")
	}
	go func() {
		_, _ = io.Copy(io.Discard, os.Stdin)
		os.Exit(0)
	}()
	greeting := read().Greeting
	return http.Serve(ln, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprintf(w, "<!doctype html><title>Hello</title><h1>%s from a plugin</h1>", html.EscapeString(greeting))
	}))
}
