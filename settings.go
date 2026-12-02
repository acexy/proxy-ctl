package main

import "strconv"

type proxyMode struct {
	label string
	key   string
}

var manualModes = [...]proxyMode{
	{label: "HTTP", key: "webproxy"},
	{label: "HTTPS", key: "securewebproxy"},
	{label: "SOCKS", key: "socksfirewallproxy"},
}

type manualProxy struct {
	enabled       bool
	authenticated bool
	endpoint
}

func (p manualProxy) matches(target endpoint) bool {
	return p.enabled && !p.authenticated && p.endpoint == target
}

type proxySettings struct {
	manual    [len(manualModes)]manualProxy
	pac       bool
	pacURL    string
	discovery bool
}

func (s proxySettings) enabledModes() []string {
	var names []string
	for i, proxy := range s.manual {
		if proxy.enabled {
			names = append(names, manualModes[i].label)
		}
	}
	if s.pac {
		names = append(names, "PAC")
	}
	if s.discovery {
		names = append(names, "auto-discovery")
	}
	return names
}

type change struct {
	label string
	args  []string
}

// A zero endpoint means disable all modes while retaining the stored values.
func (s proxySettings) changes(target endpoint) []change {
	var steps []change
	if s.pac {
		steps = append(steps, change{"PAC", []string{"-setautoproxystate", "off"}})
	}
	if s.discovery {
		steps = append(steps, change{"auto-discovery", []string{"-setproxyautodiscovery", "off"}})
	}
	for i, mode := range manualModes {
		proxy := s.manual[i]
		if target.port == 0 && proxy.enabled {
			steps = append(steps, change{mode.label, []string{"-set" + mode.key + "state", "off"}})
		}
		if target.port != 0 && !proxy.matches(target) {
			steps = append(steps, change{mode.label, []string{"-set" + mode.key, target.host, strconv.Itoa(int(target.port)), "off"}})
		}
	}
	return steps
}
