package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
)

const bypassRuleFile = "pctl-bypass-rule"

type bypassConfig struct {
	path   string
	exists bool
	dir    *os.File
}

func userBypassDirectory() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "pctl"), nil
}

func (m macOS) openBypassConfig() (bypassConfig, error) {
	if m.bypassDirectory == nil {
		return bypassConfig{}, nil
	}
	dir, err := m.bypassDirectory()
	if err != nil {
		return bypassConfig{}, err
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return bypassConfig{}, err
	}
	handle, err := os.Open(dir)
	if err != nil {
		return bypassConfig{}, err
	}
	// Serialize changes to both the rule file and the system bypass list.
	if err := syscall.Flock(int(handle.Fd()), syscall.LOCK_EX); err != nil {
		handle.Close()
		return bypassConfig{}, fmt.Errorf("lock bypass configuration in %q: %w", dir, err)
	}
	config := bypassConfig{path: filepath.Join(dir, bypassRuleFile), dir: handle}
	info, err := os.Lstat(config.path)
	if errors.Is(err, os.ErrNotExist) {
		return config, nil
	}
	if err != nil {
		config.close()
		return bypassConfig{}, err
	}
	if !info.Mode().IsRegular() {
		config.close()
		return bypassConfig{}, fmt.Errorf("bypass rule file %q is not a regular file", config.path)
	}
	config.exists = true
	return config, nil
}

func (c bypassConfig) close() {
	if c.dir != nil {
		c.dir.Close()
	}
}

func (c bypassConfig) load() ([]string, error) {
	if !c.exists {
		return nil, nil
	}
	data, err := os.ReadFile(c.path)
	if err != nil {
		return nil, err
	}
	value := strings.TrimSpace(string(data))
	if value == "" {
		return []string{}, nil
	}
	entries, err := parseBypassList(strings.ReplaceAll(value, "\n", ","))
	if err != nil {
		return nil, fmt.Errorf("read bypass rules from %q: %w", c.path, err)
	}
	return entries, nil
}

func (c bypassConfig) save(domains []string) error {
	data := strings.Join(domains, "\n")
	if len(domains) != 0 {
		data += "\n"
	}
	temp, err := os.CreateTemp(filepath.Dir(c.path), ".bypass-*")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())
	_, writeErr := temp.WriteString(data)
	closeErr := temp.Close()
	if err := errors.Join(writeErr, closeErr); err != nil {
		return err
	}
	return os.Rename(temp.Name(), c.path)
}

func runBypass(ctx context.Context, output io.Writer, system macOS, name, action string, rules []string) error {
	var config bypassConfig
	if action != "status" {
		var err error
		config, err = system.openBypassConfig()
		if err != nil {
			return err
		}
		defer config.close()
	}

	current, err := system.bypassDomains(ctx, name)
	if err != nil {
		return err
	}
	switch action {
	case "status":
		fmt.Fprintf(output, "%s: %s\n", name, formatBypassDomains(current))
		return nil
	case "save":
		if err := config.save(current); err != nil {
			return fmt.Errorf("save bypass rules: %w", err)
		}
		fmt.Fprintf(output, "Bypass rules saved to %s\n", config.path)
		return nil
	case "add", "remove":
		base := current
		if config.exists {
			base, err = config.load()
			if err != nil {
				return err
			}
		}
		if action == "add" {
			for _, rule := range rules {
				if !slices.Contains(base, rule) {
					base = append(base, rule)
				}
			}
			rules = base
		} else {
			rules = slices.DeleteFunc(slices.Clone(base), func(rule string) bool {
				return slices.Contains(rules, rule)
			})
		}
	}

	if err := system.setBypass(ctx, name, current, rules); err != nil {
		return err
	}
	if config.exists {
		if action == "clear" {
			err = os.Remove(config.path)
		} else {
			err = config.save(rules)
		}
		if err != nil {
			return fmt.Errorf("system bypass rules on %q are configured, but updating the rule file failed: %w", name, err)
		}
	}
	fmt.Fprintf(output, "%s: %s\n", name, formatBypassDomains(rules))
	return nil
}
