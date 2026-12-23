package listener

import (
	"errors"
	"strconv"
	"strings"

	"github.com/APRSCN/aprsutils"
	"github.com/APRSCN/aprsutils/wire"
)

var errMissingVersion = errors.New("software name and version are not separated by a space")

func legacyWeatherClient(name string) bool {
	for _, prefix := range []string{"HR-IXPWIND", "HR-IXP-WIND", "IXP-WIND", "Oww/"} {
		if strings.HasPrefix(name, prefix) {
			return true
		}
	}
	return false
}

type loginRequest struct {
	callSign string
	passcode int
	software string
	version  string
	filter   string
	udpPort  uint16
}

func (r loginRequest) verified() bool {
	return r.passcode >= 0 && r.passcode == aprsutils.Passcode(r.callSign)
}

// parseLogin is shared by stream and submit endpoints. Missing, malformed or
// overflowing passcodes remain unverified; they must never turn into zero.
func parseLogin(line string) (loginRequest, error) {
	return parseLoginOptions(line, false)
}

func parseLoginOptions(line string, quirks bool) (loginRequest, error) {
	r := loginRequest{passcode: -1}
	if len(line) > wire.MaxCommandLength || strings.ContainsAny(line, "\r\n\x00") {
		return r, errors.New("invalid login line")
	}
	fields := strings.Fields(line)
	if len(fields) < 2 || !strings.EqualFold(fields[0], "user") || !aprsutils.ValidateCallsign(fields[1]) {
		return r, errors.New("invalid login callsign")
	}
	r.callSign = strings.ToUpper(fields[1])
	seenPass := false
	for i := 2; i < len(fields); i++ {
		switch strings.ToLower(fields[i]) {
		case "pass":
			if seenPass || i+1 >= len(fields) {
				return r, errors.New("invalid pass field")
			}
			seenPass = true
			i++
			if p, err := strconv.ParseUint(fields[i], 10, 15); err == nil {
				r.passcode = int(p)
			}
		case "udp":
			if i+1 >= len(fields) {
				return r, errors.New("invalid udp field")
			}
			i++
			port, err := strconv.ParseUint(fields[i], 10, 16)
			if err != nil || port < 1024 || (r.udpPort != 0 && r.udpPort != uint16(port)) {
				return r, errors.New("invalid udp port")
			}
			r.udpPort = uint16(port)
		case "vers":
			if i+1 >= len(fields) || r.software != "" {
				return r, errMissingVersion
			}
			i++
			r.software = fields[i]
			if i+1 >= len(fields) || strings.EqualFold(fields[i+1], serverCommandFilter) {
				if !quirks && !legacyWeatherClient(r.software) {
					return r, errMissingVersion
				}
				continue
			}
			i++
			r.version = fields[i]
		case serverCommandFilter:
			r.filter = strings.Join(fields[i+1:], " ")
			return r, nil
		}
	}
	return r, nil
}

func isLoginCommand(line string) bool {
	command, _, _ := cutCommand(line)
	return strings.EqualFold(command, "user")
}

func cutCommand(line string) (command, args string, found bool) {
	if i := strings.IndexAny(line, " \t"); i >= 0 {
		return line[:i], strings.TrimSpace(line[i+1:]), true
	}
	return line, "", false
}

// parseLoginLine provides the submit envelope's minimal login view.
func parseLoginLine(line string) (callsign string, passcode int, ok bool) {
	r, err := parseLogin(line)
	if err != nil || r.udpPort != 0 {
		return "", 0, false
	}
	return r.callSign, r.passcode, true
}
