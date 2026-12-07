package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	networksetup = "/usr/sbin/networksetup"
	scutil       = "/usr/sbin/scutil"
)

type macOS struct {
	command         func(context.Context, string, string, ...string) (string, error)
	bypassDirectory func() (string, error)
}

func execCommand(ctx context.Context, input, tool string, args ...string) (string, error) {
	if runtime.GOOS != "darwin" {
		return "", errors.New("system proxy configuration is supported on macOS only")
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, tool, args...)
	cmd.Env = append(cmd.Environ(), "LC_ALL=C")
	if input != "" {
		cmd.Stdin = strings.NewReader(input)
	}
	data, err := cmd.CombinedOutput()
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if err != nil {
		return "", fmt.Errorf("%w: %s", err, strings.TrimSpace(string(data)))
	}
	return strings.TrimSpace(string(data)), nil
}

func (m macOS) services(ctx context.Context) ([]string, error) {
	output, err := m.command(ctx, "", networksetup, "-listallnetworkservices")
	if err != nil {
		return nil, fmt.Errorf("list network services: %w", err)
	}
	lines := strings.Split(output, "\n")
	if !strings.HasPrefix(lines[0], "An asterisk (*) denotes that a network service is disabled") {
		return nil, errors.New("unexpected networksetup network service list")
	}
	var names []string
	for _, line := range lines[1:] {
		name := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "*"))
		if name != "" {
			names = append(names, name)
		}
	}
	return names, nil
}

func (m macOS) selectServices(ctx context.Context, service string, all bool) ([]string, error) {
	names, err := m.services(ctx)
	if err != nil {
		return nil, err
	}
	if service != "" {
		if !slices.Contains(names, service) {
			return nil, fmt.Errorf("unknown network service %q (available: %s)", service, strings.Join(names, ", "))
		}
		return []string{service}, nil
	}
	if all {
		return names, nil
	}

	var primary []string
	var seenIDs []string
	for _, family := range []string{"IPv4", "IPv6"} {
		state, err := m.store(ctx, "State:/Network/Global/"+family)
		if err != nil {
			return nil, err
		}
		id := state["PrimaryService"]
		if id == "" || slices.Contains(seenIDs, id) {
			continue
		}
		seenIDs = append(seenIDs, id)
		if !serviceIDPattern.MatchString(id) {
			return nil, fmt.Errorf("unexpected primary %s network service ID; specify --service", family)
		}
		service, err := m.store(ctx, "Setup:/Network/Service/"+id)
		if err != nil {
			return nil, err
		}
		name := service["UserDefinedName"]
		if name == "" && state["PrimaryInterface"] != "" {
			// Default service names may be derived from the underlying interface.
			name, err = m.serviceForDevice(ctx, state["PrimaryInterface"])
			if err != nil {
				return nil, err
			}
		}
		if name == "" || !slices.Contains(names, name) {
			return nil, nil
		}
		primary = append(primary, name)
	}
	return primary, nil
}

var (
	serviceIDPattern    = regexp.MustCompile(`^[a-fA-F0-9-]{36}$`)
	serviceOrderPattern = regexp.MustCompile(`^\(([0-9]+)\) (.+)$`)
)

func (m macOS) serviceForDevice(ctx context.Context, device string) (string, error) {
	output, err := m.command(ctx, "", networksetup, "-listnetworkserviceorder")
	if err != nil {
		return "", fmt.Errorf("read network service order: %w", err)
	}
	var matches []string
	var name string
	for line := range strings.SplitSeq(output, "\n") {
		line = strings.TrimSpace(line)
		if entry := serviceOrderPattern.FindStringSubmatch(line); entry != nil {
			name = entry[2]
			continue
		}
		if name != "" && strings.HasPrefix(line, "(Hardware Port: ") {
			if strings.HasSuffix(line, ", Device: "+device+")") {
				matches = append(matches, name)
			}
			name = ""
		}
	}
	if len(matches) == 1 {
		return matches[0], nil
	}
	return "", nil
}

func (m macOS) store(ctx context.Context, key string) (map[string]string, error) {
	output, err := m.command(ctx, "show "+key+"\n", scutil)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", key, err)
	}
	if strings.EqualFold(strings.TrimSpace(output), "No such key") {
		return nil, nil
	}
	if !strings.HasPrefix(strings.TrimSpace(output), "<dictionary> {") {
		return nil, fmt.Errorf("unexpected scutil response for %s", key)
	}
	return fields(output), nil
}

func fields(output string) map[string]string {
	result := make(map[string]string)
	for line := range strings.SplitSeq(output, "\n") {
		key, value, ok := strings.Cut(line, ":")
		if ok {
			result[strings.TrimSpace(key)] = strings.TrimSpace(value)
		}
	}
	return result
}

func switchValue(raw string) (bool, error) {
	switch strings.ToLower(raw) {
	case "yes", "on", "1", "enabled":
		return true, nil
	case "no", "off", "0", "disabled":
		return false, nil
	default:
		return false, errors.New("missing or invalid proxy state")
	}
}

func (m macOS) proxyFields(ctx context.Context, name, option string) (map[string]string, error) {
	output, err := m.command(ctx, "", networksetup, option, name)
	if err != nil {
		return nil, fmt.Errorf("%s on %q: %w", option, name, err)
	}
	return fields(output), nil
}

func (m macOS) settings(ctx context.Context, name string) (proxySettings, error) {
	var settings proxySettings
	for i, mode := range manualModes {
		data, err := m.proxyFields(ctx, name, "-get"+mode.key)
		if err != nil {
			return proxySettings{}, err
		}
		proxy, err := parseManualProxy(data)
		if err != nil {
			return proxySettings{}, fmt.Errorf("read %s proxy on %q: %w", mode.label, name, err)
		}
		settings.manual[i] = proxy
	}

	pac, err := m.proxyFields(ctx, name, "-getautoproxyurl")
	if err != nil {
		return proxySettings{}, err
	}
	settings.pac, err = switchValue(pac["Enabled"])
	if err != nil {
		return proxySettings{}, fmt.Errorf("read PAC on %q: %w", name, err)
	}
	settings.pacURL = pac["URL"]
	if settings.pacURL == "" || settings.pacURL == "(null)" {
		settings.pacURL = "(unset)"
	}
	discovery, err := m.proxyFields(ctx, name, "-getproxyautodiscovery")
	if err != nil {
		return proxySettings{}, err
	}
	settings.discovery, err = switchValue(discovery["Auto Proxy Discovery"])
	if err != nil {
		return proxySettings{}, fmt.Errorf("read auto-discovery on %q: %w", name, err)
	}
	return settings, nil
}

func parseManualProxy(data map[string]string) (manualProxy, error) {
	enabled, err := switchValue(data["Enabled"])
	if err != nil {
		return manualProxy{}, err
	}
	port, portErr := strconv.ParseUint(data["Port"], 10, 16)
	if portErr != nil {
		port = 0
	}
	host := normalizeHost(data["Server"])
	authenticated := false
	if value, ok := data["Authenticated Proxy Enabled"]; ok {
		authenticated, err = switchValue(value)
		if err != nil {
			return manualProxy{}, err
		}
	}
	return manualProxy{enabled: enabled, authenticated: authenticated, endpoint: endpoint{host: host, port: uint16(port)}}, nil
}

func (m macOS) bypassDomains(ctx context.Context, name string) ([]string, error) {
	output, err := m.command(ctx, "", networksetup, "-getproxybypassdomains", name)
	if err != nil {
		return nil, fmt.Errorf("read proxy bypass domains on %q: %w", name, err)
	}
	if output == "" || strings.HasPrefix(output, "There aren't any bypass domains set on ") {
		return nil, nil
	}
	return strings.Split(output, "\n"), nil
}

func (m macOS) changes(ctx context.Context, name string, current proxySettings, target endpoint, bypass []string) ([]change, error) {
	var steps []change
	// A nil list preserves the stored exceptions. An empty list clears them.
	if bypass != nil {
		domains, err := m.bypassDomains(ctx, name)
		if err != nil {
			return nil, err
		}
		// Set exceptions before enabling the manual proxies.
		steps = bypassChanges(domains, bypass)
	}
	return append(steps, current.changes(target)...), nil
}

func bypassChanges(current, target []string) []change {
	if slices.Equal(current, target) {
		return nil
	}
	if len(target) == 0 {
		target = []string{"Empty"}
	}
	return []change{{"bypass domains", append([]string{"-setproxybypassdomains"}, target...)}}
}

func (m macOS) setBypass(ctx context.Context, name string, current, target []string) error {
	steps := bypassChanges(current, target)
	if len(steps) == 0 {
		return nil
	}
	return m.apply(ctx, name, steps, func() ([]change, error) {
		actual, err := m.bypassDomains(ctx, name)
		if err != nil {
			return nil, err
		}
		return bypassChanges(actual, target), nil
	})
}

func formatBypassDomains(domains []string) string {
	if len(domains) == 0 {
		return "(none)"
	}
	return strings.Join(domains, ", ")
}

func (m macOS) printStatus(ctx context.Context, output io.Writer, names []string) error {
	active, err := m.command(ctx, "", scutil, "--proxy")
	if err != nil {
		return fmt.Errorf("read effective system proxy settings: %w", err)
	}
	fmt.Fprintln(output, "Effective system proxy settings")
	fmt.Fprintln(output, active)
	if len(names) == 0 {
		fmt.Fprintln(output, "No primary network service resolved. Use --service to inspect a specific service.")
	}
	for _, name := range names {
		settings, err := m.settings(ctx, name)
		if err != nil {
			return err
		}
		domains, err := m.bypassDomains(ctx, name)
		if err != nil {
			return err
		}

		fmt.Fprintf(output, "\nNetwork service: %s\n", name)
		for i, mode := range manualModes {
			proxy := settings.manual[i]
			address := "(unset)"
			if proxy.host != "" && proxy.port != 0 {
				address = proxy.endpoint.String()
			}
			if proxy.authenticated {
				address += " (authentication configured)"
			}
			fmt.Fprintf(output, "  %-15s %s %s\n", mode.label, stateLabel(proxy.enabled), address)
		}
		fmt.Fprintf(output, "  %-15s %s %s\n", "PAC", stateLabel(settings.pac), settings.pacURL)
		fmt.Fprintf(output, "  %-15s %s\n", "Auto-discovery", stateLabel(settings.discovery))
		fmt.Fprintf(output, "  Bypass domains: %s\n", formatBypassDomains(domains))
	}
	return nil
}

func stateLabel(enabled bool) string {
	if enabled {
		return "on "
	}
	return "off"
}

func (m macOS) apply(ctx context.Context, name string, steps []change, verify func() ([]change, error)) error {
	var completed []string
	for _, step := range steps {
		args := append([]string{step.args[0], name}, step.args[1:]...)
		if _, err := m.command(ctx, "", networksetup, args...); err != nil {
			return fmt.Errorf("%s on %q failed: %w (earlier commands succeeded: %s; run pctl status to verify)",
				step.label, name, err, completedLabel(completed))
		}
		completed = append(completed, step.label)
	}
	remaining, err := verify()
	if err != nil {
		return fmt.Errorf("commands succeeded on %q, but verification failed: %w", name, err)
	}
	if len(remaining) != 0 {
		var labels []string
		for _, step := range remaining {
			labels = append(labels, step.label)
		}
		return fmt.Errorf("verification failed on %q for %s; run pctl status to inspect the current settings", name, strings.Join(labels, ", "))
	}
	return nil
}

func completedLabel(completed []string) string {
	if len(completed) == 0 {
		return "none"
	}
	return strings.Join(completed, ", ")
}
