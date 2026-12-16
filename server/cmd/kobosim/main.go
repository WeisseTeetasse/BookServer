// kobosim is a pretend Kobo e-reader for testing BookServer's Kobo sync.
//
//	kobosim [-server http://127.0.0.1:8200] [-data ./kobosim-data] [-listen 127.0.0.1:8210]
//	    runs the pretend Kobo with its text screen (best inside tmux)
//	kobosim cmd <command...>
//	    sends one command to a running kobosim, e.g. kobosim cmd read 3 42
package main

import (
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"strings"

	"golang.org/x/term"

	"bookserver/internal/kobosim"
)

var version = "dev"

func main() {
	server := flag.String("server", "http://127.0.0.1:8200", "BookServer address")
	data := flag.String("data", "./kobosim-data", "folder for the pretend Kobo's books and state")
	listen := flag.String("listen", "127.0.0.1:8210", "address of the control API")
	name := flag.String("name", "Mock Kobo", "the device's name on BookServer")
	showVersion := flag.Bool("version", false, "print the version")
	flag.Parse()

	if *showVersion {
		fmt.Println(version)
		return
	}
	if flag.NArg() > 0 && flag.Arg(0) == "cmd" {
		out, err := kobosim.Send(*listen, strings.Join(flag.Args()[1:], " "))
		for _, l := range out {
			fmt.Println(l)
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}

	lg := &kobosim.Log{}
	dev, err := kobosim.NewDevice(*name, *data, *server, lg)
	if err != nil {
		log.Fatal(err)
	}
	sim := kobosim.New(dev)

	ln, err := net.Listen("tcp", *listen)
	if err != nil {
		log.Fatalf("control API: %v (is another kobosim running?)", err)
	}
	go func() { _ = http.Serve(ln, kobosim.Control(sim)) }()
	lg.Infof("Pretend Kobo %q (%s) for %s. Control API on %s.", *name, version, *server, *listen)
	if err := dev.Link(); err != nil {
		lg.Warnf("Not linked to BookServer yet: %v", err)
	}

	if !term.IsTerminal(int(os.Stdin.Fd())) {
		kobosim.Plain(sim)
		select {} // API only
	}
	if err := kobosim.NewConsole(sim).Run(); err != nil && !errors.Is(err, kobosim.ErrQuit) {
		log.Fatal(err)
	}
}
