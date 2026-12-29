package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"

	"github.com/TakashiSasaki/hostmesh-mcp/internal/status"
)

func serviceFlags(flags *flag.FlagSet) *[]string {
	var services []string
	flags.Func("service", "allow read-only monitoring for this local service name (repeatable, see help services)", func(name string) error {
		services = append(services, name)
		return status.ValidateServices(services)
	})
	return &services
}

func historyFlag(flags *flag.FlagSet) *bool {
	return flags.Bool("history", false, "sample and share this node's CPU and memory every 10 seconds for up to 5 minutes in RAM (see help history)")
}

func configExample(args []string, out io.Writer) error {
	flags := flag.NewFlagSet("hostmesh-mcp config example", flag.ContinueOnError)
	join := flags.Bool("join", false, "use peer.seeds to dial an existing peer")
	mtls := flags.Bool("mtls", false, "include ca_file (trusted CA), cert_file (this node's certificate) and key_file (its private key)")
	services := serviceFlags(flags)
	history := historyFlag(flags)
	flags.Usage = func() {
		fmt.Fprintln(flags.Output(), "Usage: hostmesh-mcp config example [-join] [-mtls] [-service name] [-history]")
		fmt.Fprintln(flags.Output(), "Print an editable JSON configuration. By default peer.listen binds a local address and peer.advertise publishes it. Replace loopback addresses when connecting different hosts.")
		flags.PrintDefaults()
	}
	if err := flags.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return nil
		}
		return err
	}
	if flags.NArg() != 0 {
		return fmt.Errorf("unexpected argument %q (see hostmesh-mcp config example -help)", flags.Arg(0))
	}

	encoder := json.NewEncoder(out)
	encoder.SetIndent("", "  ")
	return encoder.Encode(peerExample(*join, *mtls, *services, *history))
}

func peerExample(join, mtls bool, services []string, history bool) map[string]any {
	const endpoint = "127.0.0.1:7443"
	var peer peerConfig
	if join {
		peer.Seeds = []string{endpoint}
	} else {
		peer.Listen = endpoint
		peer.Advertise = []string{endpoint}
	}
	if mtls {
		peer.CAFile = "/etc/hostmesh-mcp/ca.pem"
		peer.CertFile = "/etc/hostmesh-mcp/node.pem"
		peer.KeyFile = "/etc/hostmesh-mcp/node.key"
	}
	cfg := map[string]any{"mcp_listen": "127.0.0.1:8787", "peer": peer}
	// Older peers reject unknown fields even when empty or false.
	if len(services) > 0 {
		cfg["services"] = services
	}
	if history {
		cfg["history"] = true
	}
	return cfg
}
