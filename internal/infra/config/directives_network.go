package config

import (
	"errors"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
)

func parsePort(text string) (int, error) {
	n, err := strconv.ParseUint(text, 10, 16)
	if err != nil || n == 0 {
		return 0, errors.New("expected port 1 to 65535")
	}
	return int(n), nil
}

func parseOptions(args []string, flags, values string) (map[string]string, error) {
	opts := make(map[string]string)
	for len(args) > 0 {
		k := strings.ToLower(args[0])
		args = args[1:]
		if strings.HasPrefix(k, "ssl") {
			k = "tls" + k[3:]
		}
		if k == "" || strings.ContainsAny(k, " \t") || opts[k] != "" {
			return nil, errors.New("invalid or repeated option")
		}
		if strings.Contains(" "+flags+" ", " "+k+" ") {
			opts[k] = "true"
		} else if strings.Contains(" "+values+" ", " "+k+" ") && len(args) > 0 && args[0] != "" {
			opts[k], args = args[0], args[1:]
		} else {
			return nil, fmt.Errorf("invalid option %q or missing value", k)
		}
	}
	return opts, nil
}

const tlsOptions = "tlskey tlscert tlsca tlscrl"

func (p *directiveParser) listen(a []string) error {
	if len(a) < 6 {
		return errors.New("expected name, mode, protocol, address and port")
	}
	port, err := parsePort(a[5])
	if err != nil {
		return err
	}
	opts, err := parseOptions(a[6:], "hidden nois2upgrade", "maxclients acl filter "+tlsOptions)
	if err != nil {
		return err
	}
	mode := strings.ToLower(a[2])
	l := ListenerConfig{Name: a[1], Mode: strings.TrimPrefix(mode, "is2"), Protocol: strings.ToLower(a[3]), Host: a[4], Port: port,
		IS2: strings.HasPrefix(mode, "is2"), NoIS2Upgrade: opts["nois2upgrade"] != "", MaxClients: 500,
		Filter: opts["filter"], Cert: opts["tlscert"], Key: opts["tlskey"], ClientCA: opts["tlsca"], CRL: opts["tlscrl"]}
	l.TLS = l.Cert != "" || l.Key != ""
	l.RequireClientCert = l.ClientCA != ""
	if opts["hidden"] != "" {
		l.Visible = "hidden"
	}
	if v := opts["maxclients"]; v != "" {
		l.MaxClients, err = strconv.Atoi(v)
		if err != nil {
			return err
		}
	}
	if l.Filter != "" && l.Mode != "igate" && l.Mode != "clientonly" && l.Mode != "userfilter" {
		return errors.New("filter requires a user filter listener")
	}
	if file := opts["acl"]; file != "" {
		l.ACL, err = readACL(file)
		if err != nil {
			return fmt.Errorf("ACL %q: %w", file, err)
		}
	}
	p.cfg.Server.Listeners = append(p.cfg.Server.Listeners, l)
	return nil
}

func readACL(file string) ([]string, error) {
	f, err := os.Open(file)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var rules []string
	err = scanDirectives(f, func(args []string) error {
		if len(args) != 2 {
			return errors.New("expected action and IP address or CIDR")
		}
		rules = append(rules, args[0]+" "+args[1])
		return nil
	})
	if err == nil && len(rules) == 0 {
		return nil, errors.New("empty access list")
	}
	return rules, err
}

func (p *directiveParser) uplink(a []string) error {
	if len(a) < 6 {
		return errors.New("expected name, mode, protocol, address and port")
	}
	port, err := parsePort(a[5])
	if err != nil {
		return err
	}
	opts, err := parseOptions(a[6:], "is2", tlsOptions)
	if err != nil {
		return err
	}
	u := UplinkConfig{Name: a[1], Mode: strings.ToLower(a[2]), Protocol: strings.ToLower(a[3]), Host: a[4], Port: port,
		IS2: opts["is2"] != "", Cert: opts["tlscert"], Key: opts["tlskey"], CA: opts["tlsca"], CRL: opts["tlscrl"]}
	u.TLS = u.Cert != "" || u.Key != "" || u.CA != ""
	p.cfg.Server.Uplinks = append(p.cfg.Server.Uplinks, u)
	return nil
}

func splitEndpoint(text string) (Endpoint, error) {
	host, v, err := net.SplitHostPort(text)
	if err != nil {
		return Endpoint{}, err
	}
	port, err := parsePort(v)
	return Endpoint{Host: host, Port: port}, err
}

func (p *directiveParser) peers(a []string) error {
	if len(a) < 6 || len(a)%2 != 0 {
		return errors.New("expected name, protocol, bind address and ID/address pairs")
	}
	local, err := splitEndpoint(a[3])
	if err != nil {
		return err
	}
	g := PeerGroupConfig{Name: a[1], Host: local.Host, Port: local.Port}
	for i := 4; i < len(a); i += 2 {
		addr, err := splitEndpoint(a[i+1])
		if err != nil {
			return err
		}
		if addr == local || strings.EqualFold(a[i], p.cfg.Server.ID) {
			continue
		}
		g.Peers = append(g.Peers, PeerConfig{Name: a[i], ID: a[i], Host: addr.Host, Port: addr.Port, Protocol: strings.ToLower(a[2])})
	}
	p.cfg.Server.PeerGroups = append(p.cfg.Server.PeerGroups, g)
	return nil
}
