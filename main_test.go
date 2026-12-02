package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
)

const (
	wifiID     = "5D48B291-509B-42B8-ADDE-6F804A2D7ABC"
	ethernetID = "25B242D0-59F2-446A-97F2-D63F5D6A3771"
)

func TestSetProtectsEnabledConfiguration(t *testing.T) {
	system := newFakeMac()
	existing := proxySettings{pac: true, pacURL: "http://config.example/proxy.pac", discovery: true}
	existing.manual[0] = manualProxy{enabled: true, endpoint: endpoint{host: "old.example", port: 8888}}
	system.settings["Wi-Fi"] = existing
	if _, err := system.run("set", "127.0.0.1:7890"); err == nil || !strings.Contains(err.Error(), "rerun with -f") {
		t.Fatalf("expected overwrite protection, got %v", err)
	}
	if len(system.writes) != 0 || system.settings["Wi-Fi"] != existing {
		t.Fatal("set changed settings before overwrite was permitted")
	}
	if _, err := system.run("set", "-f", "127.0.0.1:7890"); err != nil {
		t.Fatal(err)
	}
	actual := system.settings["Wi-Fi"]
	if len(actual.changes(endpoint{host: "127.0.0.1", port: 7890})) != 0 || actual.pacURL != existing.pacURL {
		t.Fatalf("unexpected settings: %+v", actual)
	}
	want := []string{"-setautoproxystate Wi-Fi off", "-setproxyautodiscovery Wi-Fi off",
		"-setwebproxy Wi-Fi 127.0.0.1 7890 off", "-setsecurewebproxy Wi-Fi 127.0.0.1 7890 off",
		"-setsocksfirewallproxy Wi-Fi 127.0.0.1 7890 off"}
	if !slices.Equal(system.writes, want) {
		t.Fatalf("writes %v, want %v", system.writes, want)
	}
	if _, err := system.run("set", "127.0.0.1:7890"); err != nil || len(system.writes) != len(want) {
		t.Fatalf("identical set should succeed without writing, got %v and %v", err, system.writes)
	}
}

func TestSetReplacesDisabledEndpoint(t *testing.T) {
	system := newFakeMac()
	current := proxySettings{}
	current.manual[0] = manualProxy{endpoint: endpoint{host: "old.example", port: 8888}}
	system.settings["Wi-Fi"] = current
	if _, err := system.run("set", "[::1]:7890"); err != nil {
		t.Fatal(err)
	}
	if actual := system.settings["Wi-Fi"]; len(actual.changes(endpoint{host: "::1", port: 7890})) != 0 {
		t.Fatalf("unexpected settings: %+v", actual)
	}
}

func TestNoproxyAllPreservesSavedValues(t *testing.T) {
	system := newFakeMac()
	wifi := proxySettings{pac: true, pacURL: "http://config.example/proxy.pac", discovery: true}
	wifi.manual[0] = manualProxy{enabled: true, endpoint: endpoint{host: "proxy.example", port: 7890}}
	ethernet := proxySettings{}
	ethernet.manual[2] = manualProxy{enabled: true, endpoint: endpoint{host: "socks.example", port: 7891}}
	system.settings["Wi-Fi"] = wifi
	system.settings["USB Ethernet"] = ethernet
	if _, err := system.run("noproxy", "--all"); err != nil {
		t.Fatal(err)
	}
	wifi.pac = false
	wifi.discovery = false
	wifi.manual[0].enabled = false
	ethernet.manual[2].enabled = false
	if system.settings["Wi-Fi"] != wifi || system.settings["USB Ethernet"] != ethernet {
		t.Fatalf("saved settings changed: %v", system.settings)
	}
}

func TestMultiplePrimaryServicesRequireExplicitTarget(t *testing.T) {
	system := newFakeMac()
	system.ipv6 = ethernetID
	if _, err := system.run("set", "127.0.0.1:7890"); err == nil || !strings.Contains(err.Error(), "specify --service") {
		t.Fatalf("expected an ambiguous service error, got %v", err)
	}
	if len(system.writes) != 0 {
		t.Fatalf("unexpected writes: %v", system.writes)
	}
	output, err := system.run("status")
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{"Effective system proxy settings", "Network service: Wi-Fi", "Network service: USB Ethernet", "Bypass domains: *.local, localhost"} {
		if !strings.Contains(output, text) {
			t.Fatalf("status lacks %q: %s", text, output)
		}
	}
	if _, err := system.run("set", "--service", "USB Ethernet", "127.0.0.1:7890"); err != nil {
		t.Fatal(err)
	}
	if len(system.settings["Wi-Fi"].enabledModes()) != 0 || len(system.settings["USB Ethernet"].enabledModes()) != 3 {
		t.Fatalf("unexpected settings: %v", system.settings)
	}
}

func TestSetReportsPartialFailure(t *testing.T) {
	system := newFakeMac()
	system.fail = "-setsecurewebproxy"
	if _, err := system.run("set", "127.0.0.1:7890"); err == nil ||
		!strings.Contains(err.Error(), "HTTPS on \"Wi-Fi\" failed") || !strings.Contains(err.Error(), "earlier commands succeeded: HTTP") {
		t.Fatalf("expected a partial failure error, got %v", err)
	}
	if got := system.settings["Wi-Fi"].enabledModes(); !slices.Equal(got, []string{"HTTP"}) {
		t.Fatalf("unexpected enabled modes: %v", got)
	}
}

func TestSetVerifiesReadBack(t *testing.T) {
	system := newFakeMac()
	system.ignore = "-setsocksfirewallproxy"
	if _, err := system.run("set", "127.0.0.1:7890"); err == nil ||
		!strings.Contains(err.Error(), "verification failed") || !strings.Contains(err.Error(), "SOCKS") {
		t.Fatalf("expected a verification error, got %v", err)
	}
}

type fakeMac struct {
	settings map[string]proxySettings
	ipv6     string
	writes   []string
	fail     string
	ignore   string
}

func newFakeMac() *fakeMac {
	return &fakeMac{settings: map[string]proxySettings{"Wi-Fi": {}, "USB Ethernet": {}}}
}

func (f *fakeMac) run(args ...string) (string, error) {
	var output, stderr bytes.Buffer
	err := run(context.Background(), args, &output, &stderr, macOS{command: f.command})
	return output.String(), err
}

func (f *fakeMac) command(_ context.Context, input, tool string, args ...string) (string, error) {
	if tool == scutil {
		switch input {
		case "show State:/Network/Global/IPv4\n":
			return "<dictionary> {\nPrimaryInterface : en0\nPrimaryService : " + wifiID + "\n}", nil
		case "show State:/Network/Global/IPv6\n":
			if f.ipv6 == "" {
				return "No such key", nil
			}
			return "<dictionary> {\nPrimaryService : " + f.ipv6 + "\n}", nil
		case "show Setup:/Network/Service/" + wifiID + "\n":
			return "No such key", nil
		case "show Setup:/Network/Service/" + ethernetID + "\n":
			return "<dictionary> {\nUserDefinedName : USB Ethernet\n}", nil
		case "":
			if slices.Equal(args, []string{"--proxy"}) {
				return "<dictionary> {\nHTTPEnable : 0\n}", nil
			}
		}
		return "", fmt.Errorf("unexpected scutil call: %q %v", input, args)
	}
	if args[0] == "-listallnetworkservices" {
		return "An asterisk (*) denotes that a network service is disabled.\nWi-Fi\n*USB Ethernet", nil
	}
	if args[0] == "-listnetworkserviceorder" {
		return "(1) Wi-Fi\n(Hardware Port: Wi-Fi, Device: en0)\n(*) USB Ethernet\n(Hardware Port: USB Ethernet, Device: en4)", nil
	}
	option, name := args[0], args[1]
	config, ok := f.settings[name]
	if !ok {
		return "", fmt.Errorf("unexpected network service %q", name)
	}
	switch option {
	case "-getproxybypassdomains":
		return "*.local\nlocalhost", nil
	case "-getautoproxyurl":
		return fmt.Sprintf("URL: %s\nEnabled: %s", config.pacURL, stateLabel(config.pac)), nil
	case "-getproxyautodiscovery":
		return "Auto Proxy Discovery: " + stateLabel(config.discovery), nil
	}
	if strings.HasPrefix(option, "-set") {
		f.writes = append(f.writes, strings.Join(args, " "))
		if option == f.fail {
			return "", errors.New("test write failure")
		}
		if option == f.ignore {
			return "", nil
		}
		defer func() { f.settings[name] = config }()
	}
	switch option {
	case "-setautoproxystate":
		config.pac = false
		return "", nil
	case "-setproxyautodiscovery":
		config.discovery = false
		return "", nil
	}
	for i, mode := range manualModes {
		switch option {
		case "-get" + mode.key:
			proxy := config.manual[i]
			enabled, auth := "No", "0"
			if proxy.enabled {
				enabled = "Yes"
			}
			if proxy.authenticated {
				auth = "1"
			}
			return fmt.Sprintf("Enabled: %s\nServer: %s\nPort: %d\nAuthenticated Proxy Enabled: %s",
				enabled, proxy.host, proxy.port, auth), nil
		case "-set" + mode.key:
			config.manual[i] = manualProxy{enabled: true, endpoint: endpoint{host: args[2], port: 7890}}
			return "", nil
		case "-set" + mode.key + "state":
			config.manual[i].enabled = false
			return "", nil
		}
	}
	return "", fmt.Errorf("unexpected networksetup call: %v", args)
}
