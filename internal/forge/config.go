package forge

import (
	"bufio"
	"os"
	"strings"
)

// Config holds settings from .gitj.conf files, keyed by section, such as
// `gitlab "gitlab.example.com"`, and then by name.
//
// A file looks like a Git configuration file:
//
//	[gitlab "gitlab.example.com"]
//		token = glpat-...
type Config map[string]map[string]string

// Get returns the setting of a service on a host, or "".
func (c Config) Get(service, host, name string) string {
	return c[service+` "`+host+`"`][name]
}

// LoadConfig reads the files that exist. Files given later override
// earlier ones.
func LoadConfig(paths ...string) Config {
	c := Config{}
	for _, path := range paths {
		f, err := os.Open(path)
		if err != nil {
			continue
		}
		section := ""
		for s := bufio.NewScanner(f); s.Scan(); {
			line := strings.TrimSpace(s.Text())
			switch {
			case line == "" || line[0] == '#' || line[0] == ';':
			case line[0] == '[' && line[len(line)-1] == ']':
				section = strings.Join(strings.Fields(line[1:len(line)-1]), " ")
			default:
				if name, value, ok := strings.Cut(line, "="); ok {
					if c[section] == nil {
						c[section] = map[string]string{}
					}
					c[section][strings.TrimSpace(name)] = strings.Trim(strings.TrimSpace(value), `"`)
				}
			}
		}
		f.Close()
	}
	return c
}
