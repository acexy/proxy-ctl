package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"strconv"
	"strings"
)

const usage = `Usage:
  pctl status [--service NAME]
  pctl noproxy [--service NAME | --all]
  pctl set [-f] [--service NAME] HOST:PORT
`

func main() {
	if err := run(context.Background(), os.Args[1:], os.Stdout, os.Stderr, macOS{command: execCommand}); err != nil {
		fmt.Fprintln(os.Stderr, "pctl:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, output, errOutput io.Writer, system macOS) error {
	if len(args) == 0 {
		fmt.Fprint(errOutput, usage)
		return errors.New("a command is required")
	}
	command := args[0]
	switch command {
	case "-h", "--help", "help":
		fmt.Fprint(output, usage)
		return nil
	case "status", "noproxy", "set":
	default:
		return fmt.Errorf("unknown command %q", command)
	}

	flags := flag.NewFlagSet(command, flag.ContinueOnError)
	flags.SetOutput(errOutput)
	flags.Usage = func() { fmt.Fprint(errOutput, usage) }
	service := flags.String("service", "", "use the named network service")
	var all, force bool
	switch command {
	case "noproxy":
		flags.BoolVar(&all, "all", false, "disable proxy modes on all network services")
	case "set":
		flags.BoolVar(&force, "f", false, "replace conflicting enabled proxy settings")
	}
	if err := flags.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	serviceProvided := false
	flags.Visit(func(option *flag.Flag) {
		if option.Name == "service" {
			serviceProvided = true
		}
	})
	if serviceProvided && strings.TrimSpace(*service) == "" {
		return errors.New("--service requires a network service name")
	}
	if serviceProvided && all {
		return errors.New("--service and --all are mutually exclusive")
	}

	var target endpoint
	if command == "set" {
		if flags.NArg() != 1 {
			return errors.New("set requires one HOST:PORT argument")
		}
		var err error
		target, err = parseEndpoint(flags.Arg(0))
		if err != nil {
			return err
		}
	} else if flags.NArg() != 0 {
		return fmt.Errorf("%s accepts no positional arguments", command)
	}

	names, err := system.selectServices(ctx, *service, all)
	if err != nil {
		return err
	}
	if command == "status" {
		return system.printStatus(ctx, output, names)
	}
	if len(names) != 1 && !all {
		return errors.New("no unique primary network service; specify --service")
	}
	if len(names) == 0 {
		return errors.New("no network services found")
	}

	// Read every target before making changes, including for an explicit --all.
	current := make([]proxySettings, len(names))
	for i, name := range names {
		settings, err := system.settings(ctx, name)
		if err != nil {
			return err
		}
		current[i] = settings
	}
	if command == "set" && !force && len(current[0].changes(target)) != 0 && len(current[0].enabledModes()) != 0 {
		return fmt.Errorf("enabled proxy settings on %q conflict with %s (%s); rerun with -f to replace them",
			names[0], target, strings.Join(current[0].enabledModes(), ", "))
	}
	for i, name := range names {
		steps := current[i].changes(target)
		if len(steps) == 0 {
			if command == "set" {
				fmt.Fprintf(output, "%s: already configured\n", name)
			} else {
				fmt.Fprintf(output, "%s: system proxies already disabled\n", name)
			}
			continue
		}
		if err := system.apply(ctx, name, target, steps); err != nil {
			return err
		}
		if command == "set" {
			fmt.Fprintf(output, "%s: HTTP, HTTPS and SOCKS set to %s\n", name, target)
		} else {
			fmt.Fprintf(output, "%s: system proxies disabled\n", name)
		}
	}
	return nil
}

type endpoint struct {
	host string
	port uint16
}

func (e endpoint) String() string {
	return net.JoinHostPort(e.host, strconv.Itoa(int(e.port)))
}

func parseEndpoint(input string) (endpoint, error) {
	host, port, err := net.SplitHostPort(input)
	number, portErr := strconv.ParseUint(port, 10, 16)
	if err != nil || host == "" || portErr != nil || number == 0 ||
		strings.ContainsAny(host, " \t\r\n/@?#[]") || strings.HasPrefix(host, "-") {
		return endpoint{}, errors.New("expected HOST:PORT with an explicit host and a port from 1 to 65535")
	}
	return endpoint{host: normalizeHost(host), port: uint16(number)}, nil
}

func normalizeHost(host string) string {
	host = strings.TrimSuffix(strings.TrimPrefix(host, "["), "]")
	if address, err := netip.ParseAddr(host); err == nil {
		return address.String()
	}
	return strings.ToLower(host)
}
