package config

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"os"
	"strconv"
	"strings"
)

// ReadDirectives translates line-oriented directives into the same
// validated model as YAML. Paths are relative to the process working directory.
// A malformed directive or inaccessible ACL rejects the complete candidate.
func ReadDirectives(r io.Reader) (StaticConfig, error) {
	c, err := parseDirectives(r)
	if err != nil {
		return StaticConfig{}, err
	}
	if err := validateDirectives(c); err != nil {
		return StaticConfig{}, err
	}
	if err := Validate(c); err != nil {
		return StaticConfig{}, err
	}
	return c, nil
}

func parseDirectives(r io.Reader) (StaticConfig, error) {
	c := StaticConfig{DirectiveMode: true}
	s := &c.Server
	s.MaxClients, s.UpstreamTimeout, s.LoginTimeout = 1000, 30, 30
	s.ClientTimeout, s.LastPositionCache = 48*3600, 24*3600
	s.ExpiryInterval, s.StatsInterval = 30, 60
	s.DisallowOtherQProtocols, s.DisallowUnverified = true, true
	var p directiveParser
	p.cfg = &c
	if err := scanDirectives(r, p.apply); err != nil {
		return StaticConfig{}, err
	}
	for i := range s.Listeners {
		l := &s.Listeners[i]
		l.IBufSize, l.OBufSize = p.inputKiB, p.outputKiB
	}
	return c, nil
}

func validateDirectives(c StaticConfig) error {
	s := &c.Server
	if s.Passcode == "" || c.Admin.Email == "" || c.Admin.Name == "" || s.RunDir == "" {
		return errors.New("directive configuration requires PassCode, MyAdmin, MyEmail and RunDir")
	}
	if st, err := os.Stat(s.RunDir); err != nil {
		return fmt.Errorf("RunDir: %w", err)
	} else if !st.IsDir() {
		return errors.New("RunDir must be a directory")
	}
	return nil
}

// A logical line may span physical lines. Bound both, and never include
// complete input lines in diagnostics as they may contain credentials.
func scanDirectives(r io.Reader, apply func([]string) error) error {
	scanner := bufio.NewScanner(r)
	var line strings.Builder
	var n int
	for scanner.Scan() {
		n++
		raw := strings.TrimSpace(scanner.Text())
		more := strings.HasSuffix(raw, "\\")
		if line.Len() == 0 && (raw == "" || strings.HasPrefix(raw, "#")) {
			continue
		}
		if line.Len()+len(raw) > bufio.MaxScanTokenSize {
			return fmt.Errorf("line %d: directive too long", n)
		}
		line.WriteString(strings.TrimSuffix(raw, "\\"))
		if more {
			line.WriteByte(' ')
			continue
		}
		args, err := splitArguments(line.String())
		line.Reset()
		if err != nil {
			return fmt.Errorf("line %d: %w", n, err)
		}
		if len(args) == 0 {
			continue
		}
		if err := apply(args); err != nil {
			return fmt.Errorf("line %d: %s: %w", n, args[0], err)
		}
	}
	if err := scanner.Err(); err != nil {
		return err
	}
	if line.Len() != 0 {
		return errors.New("unterminated continuation")
	}
	return nil
}

func splitArguments(line string) ([]string, error) {
	if strings.ContainsAny(line, "\r\n\x00") {
		return nil, errors.New("invalid control byte")
	}
	var args []string
	for {
		line = strings.TrimLeft(line, " \t")
		if line == "" || line[0] == '#' {
			return args, nil
		}
		if line[0] != '"' {
			i := strings.IndexAny(line, " \t")
			if i < 0 {
				return append(args, line), nil
			}
			args, line = append(args, line[:i]), line[i:]
			continue
		}
		var word strings.Builder
		i := 1
		for i < len(line) && line[i] != '"' {
			if line[i] == '\\' && i+1 < len(line) && (line[i+1] == '"' || line[i+1] == '\\') {
				i++
			}
			word.WriteByte(line[i])
			i++
		}
		if i >= len(line) || (i+1 < len(line) && !strings.ContainsRune(" \t", rune(line[i+1]))) {
			return nil, errors.New("invalid quoted argument")
		}
		args, line = append(args, word.String()), line[i+1:]
	}
}

type directiveParser struct {
	cfg                 *StaticConfig
	inputKiB, outputKiB int
}

func (p *directiveParser) apply(a []string) error {
	s := &p.cfg.Server
	key := strings.ToLower(a[0])
	if len(a) < 2 {
		return errors.New("missing value")
	}
	switch key {
	case "listen":
		return p.listen(a)
	case "uplink":
		return p.uplink(a)
	case "peergroup":
		return p.peers(a)
	case "peergroupkey":
		if len(a) != 3 || a[2] == "" {
			return errors.New("expected key ID and key")
		}
		id, err := strconv.ParseUint(a[1], 10, 4)
		if err != nil {
			return errors.New("invalid key ID")
		}
		if s.PeerKeys == nil {
			s.PeerKeys = make(map[int]string)
		}
		if _, exists := s.PeerKeys[int(id)]; exists {
			return errors.New("duplicate key ID")
		}
		s.PeerKeys[int(id)] = a[2]
		return nil
	case "disallowlogincall", "disallowsourcecall", "disallowigatecall":
		dst := map[string]*[]string{"disallowlogincall": &s.DisallowLoginCall, "disallowsourcecall": &s.DisallowSourceCall, "disallowigatecall": &s.DisallowIGateCall}[key]
		*dst = append(*dst, a[1:]...)
		return nil
	case "httpstatus", "httpupload":
		if len(a) != 3 {
			return errors.New("expected address and port")
		}
		port, err := parsePort(a[2])
		if err != nil {
			return err
		}
		dst := &s.HTTPStatus
		if key == "httpupload" {
			dst = &s.HTTPUpload
		}
		*dst = append(*dst, Endpoint{Host: a[1], Port: port})
		return nil
	case "logrotate":
		if len(a) != 3 {
			return errors.New("expected size and number of backups")
		}
		var err error
		p.cfg.Log.MaxSize, err = strconv.Atoi(a[1])
		if err == nil {
			p.cfg.Log.MaxBackups, err = strconv.Atoi(a[2])
		}
		return err
	}
	if len(a) != 2 {
		return errors.New("expected a single argument")
	}
	return p.setting(key, a[1])
}

func (p *directiveParser) setting(key, v string) error {
	s := &p.cfg.Server
	switch key {
	case "serverid":
		s.ID = strings.ToUpper(v)
	case "passcode":
		s.Passcode = v
	case "myadmin":
		p.cfg.Admin.Name = v
	case "myemail":
		p.cfg.Admin.Email = v
	case "fake_version":
		s.LoginBanner = v
	case "rundir":
		s.RunDir = v
	case "q_protocol_id":
		s.QProtocolID = v
	case "httpstatusoptions":
		switch strings.ToLower(v) {
		case "showemail", "showemail=1":
			s.ShowEmail = true
		case "showemail=0":
			s.ShowEmail = false
		default:
			return errors.New("unrecognised status option")
		}
	case "uplinkbind":
		ip, err := netip.ParseAddr(v)
		if err != nil {
			return err
		}
		if ip.Is4() {
			s.UplinkBindV4 = v
		} else {
			s.UplinkBindV6 = v
		}
	default:
		return p.scalar(key, v)
	}
	return nil
}

func (p *directiveParser) scalar(key, v string) error {
	s := &p.cfg.Server
	intervals := map[string]*int{"clienttimeout": &s.ClientTimeout, "logintimeout": &s.LoginTimeout,
		"upstreamtimeout": &s.UpstreamTimeout, "statsinterval": &s.StatsInterval,
		"expiryinterval": &s.ExpiryInterval, "lastpositioncache": &s.LastPositionCache}
	if dst := intervals[key]; dst != nil {
		n, err := parseInterval(v)
		if err != nil {
			return err
		}
		*dst = n
		return nil
	}
	numbers := map[string]*int{"maxclients": &s.MaxClients, "workerthreads": &s.WorkerThreads,
		"filelimit": &s.FileLimit, "httpmaxclients": &s.HTTPMaxClients, "ibufsize": &p.inputKiB, "obufsize": &p.outputKiB,
		"peergroupkeytransmit": &s.PeerKeyTransmit}
	if dst := numbers[key]; dst != nil {
		n, err := strconv.ParseUint(v, 10, 31)
		if err != nil {
			return errors.New("invalid non-negative integer")
		}
		if key == "ibufsize" || key == "obufsize" {
			n = (n + 1023) / 1024
		}
		*dst = int(n)
		return nil
	}
	flags := map[string]*bool{"quirks_mode": &s.QuirksMode, "disallow_unverified": &s.DisallowUnverified,
		"disallow_other_q_protocols": &s.DisallowOtherQProtocols, "is2received": &s.NoReceived, "is2receivedaddr": &s.NoReceivedAddr, "is2receivedagedrop": &s.ReceivedAgeDrop}
	dst := flags[key]
	if dst == nil {
		return errors.New("unsupported directive")
	}
	var value bool
	switch strings.ToLower(v) {
	case "yes", "on", "true", "1":
		value = true
	case "no", "off", "false", "0":
	default:
		return errors.New("invalid boolean")
	}
	if key == "is2received" || key == "is2receivedaddr" {
		value = !value
	}
	*dst = value
	return nil
}

func parseInterval(text string) (int, error) {
	var total uint64
	for text != "" {
		i := 0
		for i < len(text) && text[i] >= '0' && text[i] <= '9' {
			i++
		}
		n, err := strconv.ParseUint(text[:i], 10, 31)
		if err != nil {
			return 0, errors.New("invalid interval")
		}
		text = text[i:]
		if text != "" {
			scale := map[byte]uint64{'s': 1, 'm': 60, 'h': 3600, 'd': 86400}[text[0]]
			if scale == 0 {
				return 0, errors.New("invalid interval unit")
			}
			n *= scale
			text = text[1:]
		}
		total += n
		if total > 1<<31-1 {
			return 0, errors.New("interval too large")
		}
	}
	if total == 0 {
		return 0, errors.New("expected a positive interval")
	}
	return int(total), nil
}
