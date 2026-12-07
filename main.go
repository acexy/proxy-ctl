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
	"unicode"
)

const usage = `Usage:
  pctl status [--service NAME]
  pctl noproxy [--service NAME | --all]
  pctl set [-f] [--service NAME] [--bypass LIST | --no-saved-bypass] HOST:PORT
  pctl bypass status [--service NAME]
  pctl bypass set [--service NAME] LIST
  pctl bypass add [--service NAME] LIST
  pctl bypass remove [--service NAME] LIST
  pctl bypass save [--service NAME]
  pctl bypass clear [--service NAME]

  LIST is a comma-separated list of bypass entries. Quote lists containing wildcards.
`

func main() {
	if err := run(context.Background(), os.Args[1:], os.Stdout, os.Stderr, macOS{command: execCommand, bypassDirectory: userBypassDirectory}); err != nil {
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
	case "status", "noproxy", "set", "bypass":
	default:
		return fmt.Errorf("unknown command %q", command)
	}

	commandArgs := args[1:]
	var bypassAction string
	if command == "bypass" {
		if len(commandArgs) == 0 {
			return errors.New("bypass requires an action: status, set, add, remove, save, or clear")
		}
		bypassAction = commandArgs[0]
		switch bypassAction {
		case "-h", "--help", "help":
			fmt.Fprint(output, usage)
			return nil
		case "status", "set", "add", "remove", "save", "clear":
			commandArgs = commandArgs[1:]
		default:
			return fmt.Errorf("unknown bypass action %q; expected status, set, add, remove, save, or clear", bypassAction)
		}
	}

	flags := flag.NewFlagSet(command, flag.ContinueOnError)
	flags.SetOutput(errOutput)
	flags.Usage = func() { fmt.Fprint(errOutput, usage) }
	service := flags.String("service", "", "use the named network service")
	var all, force, noSavedBypass bool
	var bypass []string
	switch command {
	case "noproxy":
		flags.BoolVar(&all, "all", false, "disable proxy modes on all network services")
	case "set":
		flags.BoolVar(&force, "f", false, "replace conflicting enabled proxy settings")
		flags.BoolVar(&noSavedBypass, "no-saved-bypass", false, "skip loading saved bypass rules for this invocation")
		flags.Func("bypass", "replace the bypass list with comma-separated entries", func(value string) error {
			entries, err := parseBypassList(value)
			if err != nil {
				return err
			}
			bypass = append(bypass, entries...)
			return nil
		})
	}
	if err := flags.Parse(commandArgs); err != nil {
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
	switch command {
	case "set":
		if noSavedBypass && bypass != nil {
			return errors.New("--bypass and --no-saved-bypass are mutually exclusive")
		}
		if flags.NArg() != 1 {
			return errors.New("set requires one HOST:PORT argument")
		}
		var err error
		target, err = parseEndpoint(flags.Arg(0))
		if err != nil {
			return err
		}
	case "bypass":
		if bypassAction == "set" || bypassAction == "add" || bypassAction == "remove" {
			if flags.NArg() != 1 {
				return fmt.Errorf("bypass %s requires one comma-separated list", bypassAction)
			}
			var err error
			bypass, err = parseBypassList(flags.Arg(0))
			if err != nil {
				return err
			}
		} else {
			if flags.NArg() != 0 {
				return fmt.Errorf("bypass %s accepts no positional arguments", bypassAction)
			}
			if bypassAction == "clear" {
				bypass = []string{}
			}
		}
	default:
		if flags.NArg() != 0 {
			return fmt.Errorf("%s accepts no positional arguments", command)
		}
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

	if command == "bypass" {
		return runBypass(ctx, output, system, names[0], bypassAction, bypass)
	}

	var config bypassConfig
	explicitBypass := bypass != nil
	if command == "set" && !noSavedBypass {
		config, err = system.openBypassConfig()
		if err != nil {
			return err
		}
		defer config.close()
		if !explicitBypass {
			bypass, err = config.load()
			if err != nil {
				return err
			}
		}
	}

	// Read every target before making changes, including for an explicit --all.
	plans := make([][]change, len(names))
	for i, name := range names {
		settings, err := system.settings(ctx, name)
		if err != nil {
			return err
		}
		steps, err := system.changes(ctx, name, settings, target, bypass)
		if err != nil {
			return err
		}
		if command == "set" && !force && len(steps) != 0 {
			if enabled := settings.enabledModes(); len(enabled) != 0 {
				return fmt.Errorf("enabled proxy settings on %q conflict with the requested configuration for %s (%s); rerun with -f to replace them",
					name, target, strings.Join(enabled, ", "))
			}
		}
		plans[i] = steps
	}
	for i, name := range names {
		steps := plans[i]
		if len(steps) == 0 {
			if command == "set" {
				fmt.Fprintf(output, "%s: already configured\n", name)
			} else {
				fmt.Fprintf(output, "%s: system proxies already disabled\n", name)
			}
			continue
		}
		verify := func() ([]change, error) {
			actual, err := system.settings(ctx, name)
			if err != nil {
				return nil, err
			}
			return system.changes(ctx, name, actual, target, bypass)
		}
		if err := system.apply(ctx, name, steps, verify); err != nil {
			return err
		}
		if command == "set" {
			fmt.Fprintf(output, "%s: HTTP, HTTPS and SOCKS set to %s\n", name, target)
		} else {
			fmt.Fprintf(output, "%s: system proxies disabled\n", name)
		}
	}
	if explicitBypass && config.exists {
		if err := config.save(bypass); err != nil {
			return fmt.Errorf("system bypass rules on %q are configured, but updating the rule file failed: %w", names[0], err)
		}
	}
	return nil
}

func parseBypassList(value string) ([]string, error) {
	entries := strings.Split(value, ",")
	for i, entry := range entries {
		entry = strings.TrimSpace(entry)
		if entry == "" || strings.HasPrefix(entry, "-") || strings.EqualFold(entry, "Empty") ||
			strings.IndexFunc(entry, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) >= 0 {
			return nil, fmt.Errorf("invalid bypass entry %q", entry)
		}
		entries[i] = entry
	}
	return entries, nil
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
